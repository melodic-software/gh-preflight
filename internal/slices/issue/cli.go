package issue

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/cliflags"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

const issueUsageText = `Usage: gh preflight issue <subcommand> [flags]

Validate and create contract-compliant GitHub issues and dependency trees.

Subcommands:
  validate   Validate an issue title and body against an issue-body contract
  create     Validate and create a single issue with type, links, fields, and artifacts
  tree       Validate and create a declarative YAML/JSON work-item tree in DAG order

Run 'gh preflight issue <subcommand> --help' for subcommand flags.
`

const validateUsageText = `Usage: gh preflight issue validate [--contract <path>] --type <type> [--title <title>] [--body <text> | --body-file <path|->] [--stdin] [--repo <dir>] [--json]

Validate an issue title and body against the configured issue-body contract JSON.
A fenced code block needs a language, and a shell block (sh, bash, dash, shell, shell-script) needs
valid syntax: bash parses it and never runs it. A code line over 80 characters is only a hint.
Exit codes: 0 ok, 1 findings, 2 usage or configuration error, 3 unverified because bash is missing.
`

const createUsageText = `Usage: gh preflight issue create [-R owner/repo] [--contract <path>] [--fields-contract <path>] --type <type> --title <title> [--body <text> | --body-file <path|->] [--field Name=Value ...] [--parent <number>] [--blocked-by <n1,n2>] [--relates-to <number|url>,...] [--artifact <name=path> ...] [--dry-run] [--json]

Validate an issue against the contract, then create it with native GitHub issue type,
sub-issue parent link, blocked-by dependencies, org issue fields, and native artifacts.

--relates-to sets GitHub's relation "Relates to" for each issue. Name an issue of the same repository
by number and one of another repository by URL. Separate several with commas, or repeat the option.

When the issue is created but something cannot be added to it, the command names what failed, shows
how to set a relation, and exits with 2. Do not run it again: that creates a second issue.
`

type Renderer interface {
	RenderIssueValidate(w io.Writer, report domain.IssueValidateReport, asJSON bool) error
	RenderIssueCreate(w io.Writer, report domain.IssueCreateReport, asJSON bool) error
	RenderIssueTree(w io.Writer, report domain.IssueTreeReport, asJSON bool) error
}

type CommandDeps struct {
	Describer    domain.ContractDescriber
	SlugResolver domain.RepoSlugResolver
	Store        domain.WorkItemStore
	ShellParser  domain.ShellParser
	Renderer     Renderer
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	WorkDir      string
}

func RunCLI(ctx context.Context, args []string, deps CommandDeps) int {
	if len(args) == 0 {
		_, _ = io.WriteString(deps.Stdout, issueUsageText)
		return domain.ExitOK
	}
	switch args[0] {
	case "-h", "--help", "help":
		_, _ = io.WriteString(deps.Stdout, issueUsageText)
		return domain.ExitOK
	case "validate":
		return runValidate(ctx, args[1:], deps)
	case "create":
		return runCreate(ctx, args[1:], deps)
	case "tree":
		return runTree(ctx, args[1:], deps)
	default:
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue: unknown subcommand %q\n\n%s", args[0], issueUsageText)
		return domain.ExitConfigError
	}
}

func runValidate(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("issue validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		contractPath string
		issueType    string
		title        string
		body         string
		bodyFile     string
		useStdin     bool
		repoDir      string
		asJSON       bool
	)

	fs.StringVar(&contractPath, "contract", "", "")
	fs.StringVar(&issueType, "type", "", "")
	fs.StringVar(&title, "title", "", "")
	fs.StringVar(&body, "body", "", "")
	fs.StringVar(&bodyFile, "body-file", "", "")
	fs.BoolVar(&useStdin, "stdin", false, "")
	fs.StringVar(&repoDir, "repo", "", "")
	fs.BoolVar(&asJSON, "json", false, "")

	if code, done := parseIssueFlags(fs, args, validateUsageText, deps); done {
		return code
	}

	if strings.TrimSpace(issueType) == "" {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue validate: --type is required\n")
		return domain.ExitConfigError
	}

	set := cliflags.NamesSet(fs)
	titleProvided := set["title"]
	resolvedBody, err := readBodySources(bodySourceInput{
		body:        body,
		bodySet:     set["body"],
		bodyFile:    bodyFile,
		bodyFileSet: set["body-file"],
		useStdin:    useStdin,
	}, deps.Stdin)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}

	target, err := loadContracts(contractPath, "", cmp.Or(repoDir, deps.WorkDir), deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}
	target.repo = localRepoSlug(ctx, cmp.Or(repoDir, deps.WorkDir), deps)

	canonicalType, _, err := lookupIssueType(target.contract, issueType)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}

	diags, err := target.validate(ctx, canonicalType, title, titleProvided, resolvedBody)
	if err != nil {
		return reportFailure(deps.Stderr, "validate", err)
	}

	if diags == nil {
		diags = []domain.Diagnostic{}
	}
	report := domain.IssueValidateReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            !domain.HasBlockingDiagnostics(diags),
		Type:          canonicalType,
		ContractPath:  target.contractPath,
		Diagnostics:   diags,
	}
	if err := deps.Renderer.RenderIssueValidate(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: render output: %v\n", err)
		return domain.ExitConfigError
	}
	if !report.OK {
		return domain.ExitFindings
	}
	return domain.ExitOK
}

func parseIssueFlags(fs *flag.FlagSet, args []string, usage string, deps CommandDeps) (int, bool) {
	var showHelp bool
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, usage)
			return domain.ExitOK, true
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight %s: %v\n", fs.Name(), err)
		return domain.ExitConfigError, true
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, usage)
		return domain.ExitOK, true
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight %s: unexpected positional arguments: %s\n", fs.Name(), strings.Join(fs.Args(), " "))
		return domain.ExitConfigError, true
	}
	return 0, false
}

func validateCreateFlags(set map[string]bool, issueType string, parentNum int) error {
	if strings.TrimSpace(issueType) == "" {
		return errors.New("--type is required")
	}
	if !set["title"] {
		return errors.New("--title is required")
	}
	if parentNum < 0 {
		return errors.New("--parent must be a positive issue number")
	}
	return nil
}

type targetFlags struct {
	repo, contract, fieldsContract string
	dryRun                         bool
}

func bindTargetFlags(fs *flag.FlagSet) *targetFlags {
	var flags targetFlags
	fs.StringVar(&flags.repo, "R", "", "")
	fs.StringVar(&flags.repo, "repo", "", "")
	fs.StringVar(&flags.contract, "contract", "", "")
	fs.StringVar(&flags.fieldsContract, "fields-contract", "", "")
	fs.BoolVar(&flags.dryRun, "dry-run", false, "")
	return &flags
}

type createFlags struct {
	issueType string
	title     string
	body      string
	bodyFile  string
	parent    int
	fields    cliflags.StringSlice
	blockedBy cliflags.StringSlice
	relatesTo cliflags.StringSlice
	artifacts cliflags.StringSlice
	labels    cliflags.StringSlice
}

func bindCreateFlags(fs *flag.FlagSet) *createFlags {
	var flags createFlags
	fs.StringVar(&flags.issueType, "type", "", "")
	fs.StringVar(&flags.title, "title", "", "")
	fs.StringVar(&flags.body, "body", "", "")
	fs.StringVar(&flags.bodyFile, "body-file", "", "")
	fs.Var(&flags.fields, "field", "")
	fs.IntVar(&flags.parent, "parent", 0, "")
	fs.Var(&flags.blockedBy, "blocked-by", "")
	fs.Var(&flags.relatesTo, "relates-to", "")
	fs.Var(&flags.artifacts, "artifact", "")
	fs.Var(&flags.labels, "label", "")
	return &flags
}

type createRequest struct {
	target    *targetFlags
	issueType string
	title     string
	input     createInput
	parent    int
	blockedBy []int
	relatesTo []string
	labels    []string
	asJSON    bool
}

func (flags *createFlags) request(set map[string]bool, stdin io.Reader) (createRequest, error) {
	if err := validateCreateFlags(set, flags.issueType, flags.parent); err != nil {
		return createRequest{}, err
	}
	body, err := readBodySources(bodySourceInput{
		body:        flags.body,
		bodySet:     set["body"],
		bodyFile:    flags.bodyFile,
		bodyFileSet: set["body-file"],
	}, stdin)
	if err != nil {
		return createRequest{}, err
	}
	blockedBy, err := parseIssueNumberList(flags.blockedBy)
	if err != nil {
		return createRequest{}, err
	}
	fields, err := parseKeyValueFlags("--field", flags.fields)
	if err != nil {
		return createRequest{}, err
	}
	artifacts, err := parseArtifactFlags(flags.artifacts)
	if err != nil {
		return createRequest{}, err
	}
	return createRequest{
		issueType: flags.issueType,
		title:     flags.title,
		input:     createInput{body, artifacts, fields},
		parent:    flags.parent,
		blockedBy: blockedBy,
		relatesTo: flags.relatesTo,
		labels:    flags.labels,
	}, nil
}

func runCreate(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("issue create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var asJSON bool
	target := bindTargetFlags(fs)
	flags := bindCreateFlags(fs)
	fs.BoolVar(&asJSON, "json", false, "")
	if code, done := parseIssueFlags(fs, args, createUsageText, deps); done {
		return code
	}

	request, err := flags.request(cliflags.NamesSet(fs), deps.Stdin)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}
	request.target = target
	request.asJSON = asJSON

	code, err := createFromRequest(ctx, request, deps)
	if err != nil {
		return reportFailure(deps.Stderr, "create", err)
	}
	return code
}

func reportFailure(stderr io.Writer, subcommand string, err error) int {
	_, _ = fmt.Fprintf(stderr, "gh-preflight issue %s: %v\n", subcommand, err)
	var unverified *domain.UnverifiedError
	if !errors.As(err, &unverified) {
		return domain.ExitConfigError
	}
	_, _ = fmt.Fprintf(stderr, "  %s\n", unverified.Remediation)
	return domain.ExitUnverified
}

func createFromRequest(ctx context.Context, request createRequest, deps CommandDeps) (int, error) {
	target, err := loadIssueTarget(ctx, request.target, deps)
	if err != nil {
		return 0, err
	}
	relatesTo, err := parseRelatesTo(request.relatesTo, target.repo)
	if err != nil {
		return 0, err
	}
	canonicalType, typeSpec, err := lookupIssueType(target.contract, request.issueType)
	if err != nil {
		return 0, err
	}

	report := domain.IssueCreateReport{
		SchemaVersion: domain.SchemaVersionOutput,
		DryRun:        request.target.dryRun,
		Repo:          target.repo,
		Type:          canonicalType,
		NativeType:    typeSpec.NativeType,
		Title:         request.title,
	}
	fields, diags, err := validateCreate(ctx, target, report, request.input, deps.Store)
	if err != nil {
		return 0, err
	}
	report.Diagnostics = append([]domain.Diagnostic{}, diags...)
	if domain.HasBlockingDiagnostics(diags) {
		out := deps.Stderr
		if request.asJSON {
			out = deps.Stdout
		}
		_ = deps.Renderer.RenderIssueCreate(out, report, request.asJSON)
		return domain.ExitFindings, nil
	}

	report.Parent = request.parent
	report.BlockedBy = request.blockedBy
	report.RelatesTo = relatesTo
	report.Fields = fields
	report.Artifacts = request.input.artifacts
	if !request.target.dryRun {
		labels := mergeLabels(typeSpec.Labels, request.labels)
		if err := createIssue(ctx, &report, request.input.body, labels, deps.Store); err != nil {
			return 0, err
		}
	}
	report.OK = true
	if err := deps.Renderer.RenderIssueCreate(deps.Stdout, report, request.asJSON); err != nil {
		return 0, fmt.Errorf("render output: %w", err)
	}
	return domain.ExitOK, nil
}

type issueTarget struct {
	repo         string
	contract     domain.IssueBodyContract
	contractPath string
	fieldsPath   string
	evidence     domain.EvidenceContract
	shellParser  domain.ShellParser
}

func (t issueTarget) validate(ctx context.Context, issueType, title string, titleProvided bool, body string) ([]domain.Diagnostic, error) {
	diags, err := ValidateIssue(issueType, title, titleProvided, body, t.contract)
	if err != nil {
		return nil, err
	}
	evidenceDiags, err := domain.ValidateEvidence(domain.EvidenceInput{
		CheckID:    CheckID,
		Guidance:   t.evidence.IssueGuidance,
		Body:       body,
		Repository: t.repo,
	}, t.evidence)
	if err != nil {
		return nil, err
	}
	diags = append(diags, evidenceDiags...)
	codeDiags, err := ValidateCodeBlocks(ctx, body, t.shellParser)
	if err != nil {
		return nil, err
	}
	diags = append(diags, codeDiags...)
	domain.SortDiagnostics(diags)
	return diags, nil
}

func loadIssueTarget(ctx context.Context, flags *targetFlags, deps CommandDeps) (issueTarget, error) {
	target, err := loadContracts(flags.contract, flags.fieldsContract, deps.WorkDir, deps)
	if err != nil {
		return issueTarget{}, err
	}
	target.repo, err = resolveTargetRepoSlug(ctx, flags.repo, flags.dryRun, deps)
	return target, err
}

type createInput struct {
	body      string
	artifacts []domain.IssueArtifactSpec
	fields    []fieldKV
}

func validateCreate(ctx context.Context, target issueTarget, report domain.IssueCreateReport, input createInput, store domain.WorkItemStore) ([]domain.IssueFieldValue, []domain.Diagnostic, error) {
	diags, err := target.validate(ctx, report.Type, report.Title, true, input.body)
	if err != nil {
		return nil, nil, err
	}
	for _, art := range input.artifacts {
		if _, statErr := os.Stat(art.Path); statErr != nil {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleArtifactMissing,
				Severity:    domain.SeverityError,
				File:        art.Path,
				Message:     fmt.Sprintf("Artifact %q file %q does not exist.", art.Name, art.Path),
				Remediation: "Verify the artifact file path before creating the issue.",
			})
		}
	}
	if len(input.artifacts) > 0 && store != nil {
		if artErr := store.CheckArtifactSupport(ctx); artErr != nil {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleArtifactUnsupported,
				Severity:    domain.SeverityError,
				Message:     artErr.Error(),
				Remediation: "Upgrade the GitHub CLI (`gh`) to a version supporting `gh issue artifact create`, or omit `--artifact`.",
			})
		}
	}

	var resolvedFields []domain.IssueFieldValue
	if len(input.fields) > 0 {
		fieldDefs, defErr := loadOrgFieldDefs(ctx, target.repo, target.fieldsPath, report.DryRun, store)
		if defErr != nil {
			return nil, nil, defErr
		}
		var fieldDiags []domain.Diagnostic
		resolvedFields, fieldDiags = ResolveFieldValues(input.fields, fieldDefs)
		diags = append(diags, fieldDiags...)
	}

	domain.SortDiagnostics(diags)
	return resolvedFields, diags, nil
}

func createIssue(ctx context.Context, report *domain.IssueCreateReport, resolvedBody string, labels []string, store domain.WorkItemStore) error {
	if store == nil {
		return errors.New("work item store is not configured")
	}
	relations, err := resolveRelations(ctx, report, store)
	if err != nil {
		return err
	}
	created, err := store.CreateIssue(ctx, domain.CreateIssueRequest{
		Repo:       report.Repo,
		Title:      report.Title,
		Body:       resolvedBody,
		NativeType: report.NativeType,
		Labels:     labels,
	})
	if err != nil {
		return err
	}
	if err := completeCreatedIssue(ctx, report, created, relations, store); err != nil {
		return fmt.Errorf("created #%d (%s), but not everything was added to it. Do not create it again; add what is missing:\n%w", created.Number, created.URL, err)
	}
	report.Number, report.URL = created.Number, created.URL
	return nil
}

func completeCreatedIssue(ctx context.Context, report *domain.IssueCreateReport, created domain.CreatedIssue, relations []relation, store domain.WorkItemStore) error {
	var failures []error
	if report.Parent > 0 {
		if err := store.LinkSubIssue(ctx, report.Repo, report.Parent, created.ID); err != nil {
			failures = append(failures, fmt.Errorf("linking parent #%d: %w", report.Parent, err))
		}
	}

	for _, relation := range relations {
		if err := relation.add(ctx, report.Repo, created.Number, relation.issueID); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", relation.step, err))
		}
	}

	if len(report.Fields) > 0 {
		if err := store.SetIssueFieldValues(ctx, report.Repo, created.Number, report.Fields); err != nil {
			failures = append(failures, fmt.Errorf("setting issue fields: %w", err))
		}
	}

	for _, art := range report.Artifacts {
		if err := store.AttachArtifact(ctx, report.Repo, created.Number, art); err != nil {
			failures = append(failures, fmt.Errorf("attaching artifact %q: %w", art.Name, err))
		}
	}
	return errors.Join(failures...)
}

func loadContracts(bodyOverride, fieldsOverride, targetDir string, deps CommandDeps) (issueTarget, error) {
	var cfg domain.PreflightConfig
	if deps.Describer != nil {
		loaded, err := deps.Describer.Load(targetDir)
		if err != nil {
			return issueTarget{}, err
		}
		cfg = loaded
	}

	bodyPath := cmp.Or(strings.TrimSpace(bodyOverride), cfg.IssueBodyContract)
	if bodyPath == "" {
		return issueTarget{}, errors.New("no issue body contract configured: pass --contract <path> or set \"issueBodyContract\" in ~/.config/gh-preflight/config.json")
	}
	contract, err := LoadBodyContract(bodyPath)
	if err != nil {
		return issueTarget{}, err
	}
	contract.RefusedWords = cfg.Contract.Body.RefusedWords
	return issueTarget{
		contract:     contract,
		contractPath: bodyPath,
		fieldsPath:   cmp.Or(strings.TrimSpace(fieldsOverride), cfg.IssueFieldsContract),
		evidence:     cfg.Evidence,
		shellParser:  deps.ShellParser,
	}, nil
}

func localRepoSlug(ctx context.Context, dir string, deps CommandDeps) string {
	if deps.SlugResolver == nil || dir == "" {
		return ""
	}
	slug, err := deps.SlugResolver.ResolveSlug(ctx, dir)
	if err != nil {
		return ""
	}
	return slug
}

func resolveTargetRepoSlug(ctx context.Context, override string, dryRun bool, deps CommandDeps) (string, error) {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		canonical, ok := domain.FormatRepoRef(trimmed)
		if !ok {
			return "", fmt.Errorf("invalid -R/--repo %q (expected [HOST/]OWNER/REPO)", trimmed)
		}
		return canonical, nil
	}
	if slug := localRepoSlug(ctx, deps.WorkDir, deps); slug != "" {
		return slug, nil
	}
	if dryRun {
		return "", nil
	}
	return "", errors.New("unable to determine target repository: pass -R [HOST/]OWNER/REPO or run inside a git repository with an origin remote")
}

func loadOrgFieldDefs(ctx context.Context, repoSlug string, fieldsContractPath string, dryRun bool, store domain.WorkItemStore) ([]domain.OrgIssueField, error) {
	var contractDefs []domain.OrgIssueField
	if strings.TrimSpace(fieldsContractPath) != "" {
		var err error
		contractDefs, err = LoadFieldsContract(fieldsContractPath)
		if err != nil {
			return nil, err
		}
	}

	if dryRun {
		return contractDefs, nil
	}

	if len(contractDefs) > 0 && allHaveFieldIDs(contractDefs) {
		return contractDefs, nil
	}

	if store != nil && repoSlug != "" {
		host, org, _, ok := domain.SplitHostOwnerRepo(repoSlug)
		if ok {
			liveDefs, err := store.ListOrgIssueFields(ctx, host, org)
			if err != nil {
				return nil, fmt.Errorf("list org issue fields for %q: %w", org, err)
			}
			return liveDefs, nil
		}
	}
	return contractDefs, nil
}

func allHaveFieldIDs(defs []domain.OrgIssueField) bool {
	for _, d := range defs {
		if d.ID <= 0 {
			return false
		}
	}
	return true
}

type bodySourceInput struct {
	body        string
	bodySet     bool
	bodyFile    string
	bodyFileSet bool
	useStdin    bool
}

func readBodySources(in bodySourceInput, stdin io.Reader) (string, error) {
	sources := 0
	if in.bodySet {
		sources++
	}
	if in.bodyFileSet {
		sources++
	}
	if in.useStdin {
		sources++
	}
	if sources > 1 {
		return "", errors.New("pass at most one of --body, --body-file, or --stdin")
	}
	if in.useStdin || (in.bodyFileSet && in.bodyFile == "-") {
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
		return string(raw), nil
	}
	if in.bodyFileSet {
		raw, err := os.ReadFile(in.bodyFile)
		if err != nil {
			return "", fmt.Errorf("read --body-file %q: %w", in.bodyFile, err)
		}
		return string(raw), nil
	}
	return in.body, nil
}

func parseIssueNumberList(rawEntries []string) ([]int, error) {
	var nums []int
	seen := make(map[int]bool)
	for _, entry := range rawEntries {
		for _, part := range strings.Split(entry, ",") {
			trimmed := strings.TrimPrefix(strings.TrimSpace(part), "#")
			if trimmed == "" {
				continue
			}
			n, err := strconv.Atoi(trimmed)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("invalid issue number %q in --blocked-by", part)
			}
			if !seen[n] {
				seen[n] = true
				nums = append(nums, n)
			}
		}
	}
	return nums, nil
}

func parseKeyValueFlags(flagName string, entries []string) ([]fieldKV, error) {
	out := make([]fieldKV, 0, len(entries))
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("invalid %s %q (expected Name=Value)", flagName, entry)
		}
		out = append(out, fieldKV{Name: k, Value: v})
	}
	return out, nil
}

func parseArtifactFlags(entries []string) ([]domain.IssueArtifactSpec, error) {
	out := make([]domain.IssueArtifactSpec, 0, len(entries))
	for _, entry := range entries {
		name, p, ok := strings.Cut(entry, "=")
		name = strings.TrimSpace(name)
		p = strings.TrimSpace(p)
		if !ok || name == "" || p == "" {
			return nil, fmt.Errorf("invalid --artifact %q (expected name=path)", entry)
		}
		out = append(out, domain.IssueArtifactSpec{Name: name, Path: p})
	}
	return out, nil
}

func mergeLabels(base []string, extra []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range [][]string{base, extra} {
		for _, lbl := range list {
			trimmed := strings.TrimSpace(lbl)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	return out
}
