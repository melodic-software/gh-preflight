package issue

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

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
`

const createUsageText = `Usage: gh preflight issue create [-R owner/repo] [--contract <path>] [--fields-contract <path>] --type <type> --title <title> [--body <text> | --body-file <path|->] [--field Name=Value ...] [--parent <number>] [--blocked-by <n1,n2>] [--artifact <name=path> ...] [--dry-run] [--json]

Validate an issue against the contract, then create it with native GitHub issue type,
sub-issue parent link, blocked-by dependencies, org issue fields, and native artifacts.
`

const treeUsageText = `Usage: gh preflight issue tree [-R owner/repo] -f <plan.yaml|plan.json> [--contract <path>] [--fields-contract <path>] [--dry-run] [--json]

Validate a declarative YAML/JSON work-item tree (DAG acyclicity + every item's contract),
then create issues, parent links, blocked-by edges, org issue fields, and artifacts in topological order.
`

// Renderer formats issue slice outputs for human or machine consumers.
type Renderer interface {
	RenderIssueValidate(w io.Writer, report domain.IssueValidateReport, asJSON bool) error
	RenderIssueCreate(w io.Writer, report domain.IssueCreateReport, asJSON bool) error
	RenderIssueTree(w io.Writer, report domain.IssueTreeReport, asJSON bool) error
}

// CommandDeps bundles the ports required by the `issue` vertical slice.
type CommandDeps struct {
	Describer    domain.ContractDescriber
	SlugResolver domain.RepoSlugResolver
	Store        domain.WorkItemStore
	Renderer     Renderer
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	WorkDir      string
}

// RunCLI dispatches `gh preflight issue <validate|create|tree>`.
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
		return runValidate(args[1:], deps)
	case "create":
		return runCreate(ctx, args[1:], deps)
	case "tree":
		return runTree(ctx, args[1:], deps)
	default:
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue: unknown subcommand %q\n\n%s", args[0], issueUsageText)
		return domain.ExitConfigError
	}
}

func runValidate(args []string, deps CommandDeps) int {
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
		showHelp     bool
	)

	fs.StringVar(&contractPath, "contract", "", "")
	fs.StringVar(&issueType, "type", "", "")
	fs.StringVar(&title, "title", "", "")
	fs.StringVar(&body, "body", "", "")
	fs.StringVar(&bodyFile, "body-file", "", "")
	fs.BoolVar(&useStdin, "stdin", false, "")
	fs.StringVar(&repoDir, "repo", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, validateUsageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, validateUsageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	if strings.TrimSpace(issueType) == "" {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue validate: --type is required\n")
		return domain.ExitConfigError
	}

	titleProvided := cliflags.Present(args, "--title")
	resolvedBody, err := readBodySources(bodySourceInput{
		body:        body,
		bodySet:     cliflags.Present(args, "--body"),
		bodyFile:    bodyFile,
		bodyFileSet: cliflags.Present(args, "--body-file"),
		useStdin:    useStdin,
	}, deps.Stdin)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}

	resolvedContractPath, _, err := resolveContractPaths(contractPath, "", repoDir, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}

	contract, err := LoadBodyContract(resolvedContractPath)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}

	diags, err := ValidateIssue(issueType, title, titleProvided, resolvedBody, contract)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue validate: %v\n", err)
		return domain.ExitConfigError
	}

	if diags == nil {
		diags = []domain.Diagnostic{}
	}
	report := domain.IssueValidateReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            !domain.HasBlockingDiagnostics(diags),
		Type:          issueType,
		ContractPath:  resolvedContractPath,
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

func validateCreateFlags(args []string, issueType string, parentNum int) error {
	if strings.TrimSpace(issueType) == "" {
		return errors.New("--type is required")
	}
	if !cliflags.Present(args, "--title") {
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

func runCreate(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("issue create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		issueType      string
		title          string
		body           string
		bodyFile       string
		parentNum      int
		asJSON         bool
		fieldFlags     cliflags.StringSlice
		blockedByFlags cliflags.StringSlice
		artifactFlags  cliflags.StringSlice
		labelFlags     cliflags.StringSlice
	)

	flags := bindTargetFlags(fs)
	fs.StringVar(&issueType, "type", "", "")
	fs.StringVar(&title, "title", "", "")
	fs.StringVar(&body, "body", "", "")
	fs.StringVar(&bodyFile, "body-file", "", "")
	fs.Var(&fieldFlags, "field", "")
	fs.IntVar(&parentNum, "parent", 0, "")
	fs.Var(&blockedByFlags, "blocked-by", "")
	fs.Var(&artifactFlags, "artifact", "")
	fs.Var(&labelFlags, "label", "")
	fs.BoolVar(&asJSON, "json", false, "")
	if code, done := parseIssueFlags(fs, args, createUsageText, deps); done {
		return code
	}

	if err := validateCreateFlags(args, issueType, parentNum); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	resolvedBody, err := readBodySources(bodySourceInput{
		body:        body,
		bodySet:     cliflags.Present(args, "--body"),
		bodyFile:    bodyFile,
		bodyFileSet: cliflags.Present(args, "--body-file"),
	}, deps.Stdin)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	blockedByNums, err := parseIssueNumberList(blockedByFlags)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}
	requestedFields, err := parseKeyValueFlags("--field", fieldFlags)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}
	artifacts, err := parseArtifactFlags(artifactFlags)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	target, err := loadIssueTarget(ctx, flags, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	typeSpec := target.contract.Types[issueType]
	report := domain.IssueCreateReport{
		SchemaVersion: domain.SchemaVersionOutput,
		DryRun:        flags.dryRun,
		Repo:          target.repo,
		Type:          issueType,
		NativeType:    typeSpec.NativeType,
		Title:         title,
	}
	input := createInput{resolvedBody, artifacts, requestedFields}
	fields, diags, err := validateCreate(ctx, target, report, input, deps.Store)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	if domain.HasBlockingDiagnostics(diags) {
		report.Diagnostics = diags
		out := deps.Stderr
		if asJSON {
			out = deps.Stdout
		}
		_ = deps.Renderer.RenderIssueCreate(out, report, asJSON)
		return domain.ExitFindings
	}

	report.Parent = parentNum
	report.BlockedBy = blockedByNums
	report.Fields = fields
	report.Artifacts = artifacts
	if !flags.dryRun {
		if err := createIssue(ctx, &report, resolvedBody, mergeLabels(typeSpec.Labels, labelFlags), deps.Store); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
			return domain.ExitConfigError
		}
	}
	report.OK = true
	report.Diagnostics = []domain.Diagnostic{}
	if err := deps.Renderer.RenderIssueCreate(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}

type issueTarget struct {
	repo       string
	contract   domain.IssueBodyContract
	fieldsPath string
}

func loadIssueTarget(ctx context.Context, flags *targetFlags, deps CommandDeps) (issueTarget, error) {
	resolvedBodyContractPath, resolvedFieldsContractPath, err := resolveContractPaths(flags.contract, flags.fieldsContract, "", deps)
	if err != nil {
		return issueTarget{}, err
	}
	contract, err := LoadBodyContract(resolvedBodyContractPath)
	if err != nil {
		return issueTarget{}, err
	}

	repoSlug, err := resolveTargetRepoSlug(ctx, flags.repo, flags.dryRun, deps)
	if err != nil {
		return issueTarget{}, err
	}
	return issueTarget{repo: repoSlug, contract: contract, fieldsPath: resolvedFieldsContractPath}, nil
}

type createInput struct {
	body      string
	artifacts []domain.IssueArtifactSpec
	fields    []fieldKV
}

func validateCreate(ctx context.Context, target issueTarget, report domain.IssueCreateReport, input createInput, store domain.WorkItemStore) ([]domain.IssueFieldValue, []domain.Diagnostic, error) {
	// 1. Validate title & body against the issue-body contract (fail-fast).
	diags, err := ValidateIssue(report.Type, report.Title, true, input.body, target.contract)
	if err != nil {
		return nil, nil, err
	}
	// 2. Validate artifact files exist locally and check gh artifact support before creating anything.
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

	// 3. Load and validate org issue fields if requested.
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
	repoSlug := report.Repo
	created, err := store.CreateIssue(ctx, domain.CreateIssueRequest{
		Repo:       repoSlug,
		Title:      report.Title,
		Body:       resolvedBody,
		NativeType: report.NativeType,
		Labels:     labels,
	})
	if err != nil {
		return err
	}

	if report.Parent > 0 {
		if err := store.LinkSubIssue(ctx, repoSlug, report.Parent, created.ID); err != nil {
			return fmt.Errorf("created #%d (%s) but failed linking parent #%d: %w", created.Number, created.URL, report.Parent, err)
		}
	}

	for _, blockerNum := range report.BlockedBy {
		blocker, err := store.GetIssue(ctx, repoSlug, blockerNum)
		if err != nil {
			return fmt.Errorf("created #%d (%s) but failed resolving blocker #%d: %w", created.Number, created.URL, blockerNum, err)
		}
		if err := store.LinkBlockedBy(ctx, repoSlug, created.Number, blocker.ID); err != nil {
			return fmt.Errorf("created #%d (%s) but failed linking blocked-by #%d: %w", created.Number, created.URL, blockerNum, err)
		}
	}

	if len(report.Fields) > 0 {
		if err := store.SetIssueFieldValues(ctx, repoSlug, created.Number, report.Fields); err != nil {
			return fmt.Errorf("created #%d (%s) but failed setting issue fields: %w", created.Number, created.URL, err)
		}
	}

	for _, art := range report.Artifacts {
		if err := store.AttachArtifact(ctx, repoSlug, created.Number, art); err != nil {
			return fmt.Errorf("created #%d (%s) but failed attaching artifact %q: %w", created.Number, created.URL, art.Name, err)
		}
	}
	report.Number, report.URL = created.Number, created.URL
	return nil
}

func runTree(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("issue tree", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var planFile string
	var asJSON bool
	flags := bindTargetFlags(fs)
	fs.StringVar(&planFile, "f", "", "")
	fs.StringVar(&planFile, "file", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	if code, done := parseIssueFlags(fs, args, treeUsageText, deps); done {
		return code
	}
	if strings.TrimSpace(planFile) == "" {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue tree: -f / --file <plan.yaml|plan.json> is required\n")
		return domain.ExitConfigError
	}

	plan, planBaseDir, err := loadTreePlanFile(planFile, deps.Stdin)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	target, err := loadIssueTarget(ctx, flags, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	// 1. Validate DAG structure & topological order before anything else.
	ordered, dagDiags := BuildTreePlan(plan)
	fieldDefs, supportDiags, err := treeRequirements(ctx, plan, target, flags.dryRun, deps.Store)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	// 3. Validate EVERY item against the issue-body contract, field schema, and artifact paths before creating anything.
	preparedByID, itemDiags, err := prepareTree(plan, ordered, planBaseDir, target.contract, fieldDefs)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	allDiags := append(dagDiags, supportDiags...)
	allDiags = append(allDiags, itemDiags...)
	domain.SortDiagnostics(allDiags)
	report := domain.IssueTreeReport{
		SchemaVersion: domain.SchemaVersionOutput,
		DryRun:        flags.dryRun,
		Repo:          target.repo,
		Order:         ordered.Order,
		Items:         map[string]domain.IssueTreeNodeResult{},
	}
	if domain.HasBlockingDiagnostics(allDiags) {
		report.Diagnostics = allDiags
		out := deps.Stderr
		if asJSON {
			out = deps.Stdout
		}
		_ = deps.Renderer.RenderIssueTree(out, report, asJSON)
		return domain.ExitFindings
	}

	if flags.dryRun {
		for _, id := range ordered.Order {
			report.Items[id] = domain.IssueTreeNodeResult{}
		}
	} else if err := createTree(ctx, &report, preparedByID, deps.Store); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	report.OK = true
	report.Diagnostics = []domain.Diagnostic{}
	if err := deps.Renderer.RenderIssueTree(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}

func treeRequirements(ctx context.Context, plan domain.IssueTreePlan, target issueTarget, dryRun bool, store domain.WorkItemStore) ([]domain.OrgIssueField, []domain.Diagnostic, error) {
	var allDiags []domain.Diagnostic
	// 2. Check if any item uses org fields or artifacts; preflight capabilities once up front.
	anyFields := false
	anyArtifacts := false
	for _, item := range plan.Items {
		if len(item.Fields) > 0 {
			anyFields = true
		}
		if len(item.Artifacts) > 0 {
			anyArtifacts = true
		}
	}
	if anyArtifacts && store != nil {
		if artErr := store.CheckArtifactSupport(ctx); artErr != nil {
			allDiags = append(allDiags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleArtifactUnsupported,
				Severity:    domain.SeverityError,
				Message:     artErr.Error(),
				Remediation: "Upgrade the GitHub CLI (`gh`) to a version supporting `gh issue artifact create`, or remove `artifacts` from the plan.",
			})
		}
	}

	if !anyFields {
		return nil, allDiags, nil
	}
	defs, err := loadOrgFieldDefs(ctx, target.repo, target.fieldsPath, dryRun, store)
	return defs, allDiags, err
}

type preparedItem struct {
	planned   PlannedTreeItem
	body      string
	typeSpec  domain.IssueTypeSpec
	fields    []domain.IssueFieldValue
	artifacts []domain.IssueArtifactSpec
}

func validationOrder(plan domain.IssueTreePlan, ordered OrderedPlan) []string {
	if len(ordered.Order) != 0 {
		return ordered.Order
	}
	var ids []string
	for _, item := range plan.Items {
		if id := strings.TrimSpace(item.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func prepareTree(plan domain.IssueTreePlan, ordered OrderedPlan, planBaseDir string, contract domain.IssueBodyContract, fieldDefs []domain.OrgIssueField) (map[string]preparedItem, []domain.Diagnostic, error) {
	var allDiags []domain.Diagnostic
	preparedByID := make(map[string]preparedItem, len(plan.Items))
	for _, id := range validationOrder(plan, ordered) {
		planned, ok := ordered.Items[id]
		if !ok {
			// DAG failed; still validate raw item contract to batch all findings.
			for _, raw := range plan.Items {
				if strings.TrimSpace(raw.ID) == id {
					planned = PlannedTreeItem{Item: raw}
					break
				}
			}
		}
		item := planned.Item
		typeSpec, typeOK := lookupIssueType(contract, item.Type)
		if !typeOK {
			allDiags = append(allDiags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleUnknownIssueType,
				Severity:    domain.SeverityError,
				File:        id,
				Message:     fmt.Sprintf("Item %q has unknown issue type %q (expected one of: %s).", id, item.Type, strings.Join(sortedIssueTypes(contract), ", ")),
				Remediation: "Update the item's `type` to match the issue-body contract.",
			})
			continue
		}

		bodyText := item.Body
		if strings.TrimSpace(bodyText) == "" && len(item.Sections) > 0 {
			bodyText = RenderSectionsBody(item.Sections, typeSpec)
		}

		itemDiags, valErr := ValidateIssue(item.Type, item.Title, true, bodyText, contract)
		if valErr != nil {
			return nil, nil, fmt.Errorf("item %q: %w", id, valErr)
		}
		for i := range itemDiags {
			itemDiags[i].File = id
		}
		allDiags = append(allDiags, itemDiags...)

		// Validate fields.
		var resolvedFields []domain.IssueFieldValue
		if len(item.Fields) > 0 {
			reqKVs := sortedFieldKVs(item.Fields)
			var fDiags []domain.Diagnostic
			resolvedFields, fDiags = ResolveFieldValues(reqKVs, fieldDefs)
			for i := range fDiags {
				fDiags[i].File = id
			}
			allDiags = append(allDiags, fDiags...)
		}

		// Validate artifacts.
		artifacts := sortedArtifacts(item.Artifacts, planBaseDir)
		for _, art := range artifacts {
			if _, statErr := os.Stat(art.Path); statErr != nil {
				allDiags = append(allDiags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleArtifactMissing,
					Severity:    domain.SeverityError,
					File:        id,
					Message:     fmt.Sprintf("Item %q artifact %q file %q does not exist.", id, art.Name, art.Path),
					Remediation: "Ensure every artifact path exists relative to the plan file or as an absolute path.",
				})
			}
		}

		preparedByID[id] = preparedItem{
			planned:   planned,
			body:      bodyText,
			typeSpec:  typeSpec,
			fields:    resolvedFields,
			artifacts: artifacts,
		}
	}
	return preparedByID, allDiags, nil
}

func createTree(ctx context.Context, report *domain.IssueTreeReport, preparedByID map[string]preparedItem, store domain.WorkItemStore) error {
	if store == nil {
		return errors.New("work item store is not configured")
	}
	repoSlug := report.Repo
	// 4. Execute creation in topological order.
	links := treeLinker{
		store:       store,
		repo:        repoSlug,
		createdByID: make(map[string]domain.CreatedIssue, len(report.Order)),
		externalIDs: make(map[int]int64),
	}

	for _, id := range report.Order {
		prep := preparedByID[id]
		labels := mergeLabels(prep.typeSpec.Labels, prep.planned.Item.Labels)
		created, createErr := store.CreateIssue(ctx, domain.CreateIssueRequest{
			Repo:       repoSlug,
			Title:      prep.planned.Item.Title,
			Body:       prep.body,
			NativeType: prep.typeSpec.NativeType,
			Labels:     labels,
		})
		if createErr != nil {
			return fmt.Errorf("create item %q: %w", id, createErr)
		}
		links.createdByID[id] = created
		report.Items[id] = domain.IssueTreeNodeResult{
			Number: created.Number,
			URL:    created.URL,
		}

		if err := links.linkTreeItem(ctx, id, prep.planned); err != nil {
			return err
		}
		if len(prep.fields) > 0 {
			if err := store.SetIssueFieldValues(ctx, repoSlug, created.Number, prep.fields); err != nil {
				return fmt.Errorf("set fields on item %q (#%d): %w", id, created.Number, err)
			}
		}

		for _, art := range prep.artifacts {
			if err := store.AttachArtifact(ctx, repoSlug, created.Number, art); err != nil {
				return fmt.Errorf("attach artifact %q on item %q (#%d): %w", art.Name, id, created.Number, err)
			}
		}
	}
	return nil
}

type treeLinker struct {
	store       domain.WorkItemStore
	repo        string
	createdByID map[string]domain.CreatedIssue
	externalIDs map[int]int64
}

func (l *treeLinker) blockerID(ctx context.Context, ref ItemRef) (int64, error) {
	if ref.LocalID != "" {
		return l.createdByID[ref.LocalID].ID, nil
	}
	if cached, ok := l.externalIDs[ref.ExternalNumber]; ok {
		return cached, nil
	}
	fetched, err := l.store.GetIssue(ctx, l.repo, ref.ExternalNumber)
	if err != nil {
		return 0, err
	}
	l.externalIDs[ref.ExternalNumber] = fetched.ID
	return fetched.ID, nil
}

func (l *treeLinker) linkTreeItem(ctx context.Context, id string, planned PlannedTreeItem) error {
	created := l.createdByID[id]
	if planned.Parent != nil {
		parentNumber := planned.Parent.ExternalNumber
		if planned.Parent.LocalID != "" {
			parentNumber = l.createdByID[planned.Parent.LocalID].Number
		}
		if err := l.store.LinkSubIssue(ctx, l.repo, parentNumber, created.ID); err != nil {
			return fmt.Errorf("link item %q (#%d) under parent #%d: %w", id, created.Number, parentNumber, err)
		}
	}

	for _, blockerRef := range planned.BlockedBy {
		blockerID, err := l.blockerID(ctx, blockerRef)
		if err != nil {
			return fmt.Errorf("resolve external blocker #%d for %q: %w", blockerRef.ExternalNumber, id, err)
		}
		if err := l.store.LinkBlockedBy(ctx, l.repo, created.Number, blockerID); err != nil {
			return fmt.Errorf("link blocked-by on item %q (#%d): %w", id, created.Number, err)
		}
	}
	return nil
}

func resolveContractPaths(bodyOverride string, fieldsOverride string, repoDir string, deps CommandDeps) (string, string, error) {
	bodyPath := strings.TrimSpace(bodyOverride)
	fieldsPath := strings.TrimSpace(fieldsOverride)

	if (bodyPath == "" || fieldsPath == "") && deps.Describer != nil {
		targetDir := repoDir
		if targetDir == "" {
			targetDir = deps.WorkDir
		}
		cfg, err := deps.Describer.Load(targetDir)
		if err != nil {
			return "", "", err
		}
		if bodyPath == "" {
			bodyPath = cfg.IssueBodyContract
		}
		if fieldsPath == "" {
			fieldsPath = cfg.IssueFieldsContract
		}
	}

	if bodyPath == "" {
		return "", "", errors.New("no issue body contract configured: pass --contract <path> or set \"issueBodyContract\" in ~/.config/gh-preflight/config.json")
	}
	return bodyPath, fieldsPath, nil
}

func resolveTargetRepoSlug(ctx context.Context, override string, dryRun bool, deps CommandDeps) (string, error) {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		canonical, ok := domain.FormatRepoRef(trimmed)
		if !ok {
			return "", fmt.Errorf("invalid -R/--repo %q (expected [HOST/]OWNER/REPO)", trimmed)
		}
		return canonical, nil
	}
	if deps.SlugResolver != nil && deps.WorkDir != "" {
		if slug, err := deps.SlugResolver.ResolveSlug(ctx, deps.WorkDir); err == nil && slug != "" {
			return slug, nil
		}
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

	// If dry-run, prefer local contract definitions without touching network.
	if dryRun {
		return contractDefs, nil
	}

	// If contract definitions already carry numeric field IDs for every field, no API lookup needed.
	if len(contractDefs) > 0 && allHaveFieldIDs(contractDefs) {
		return contractDefs, nil
	}

	// Otherwise resolve field IDs from GitHub org issue-fields endpoint.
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

func loadTreePlanFile(path string, stdin io.Reader) (domain.IssueTreePlan, string, error) {
	var raw []byte
	var err error
	baseDir := ""
	if path == "-" {
		raw, err = io.ReadAll(stdin)
		if err != nil {
			return domain.IssueTreePlan{}, "", fmt.Errorf("read plan from stdin: %w", err)
		}
	} else {
		raw, err = os.ReadFile(path)
		if err != nil {
			return domain.IssueTreePlan{}, "", fmt.Errorf("read plan file %q: %w", path, err)
		}
		baseDir = filepath.Dir(path)
	}

	var plan domain.IssueTreePlan
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal(raw, &plan); err != nil {
			return domain.IssueTreePlan{}, "", fmt.Errorf("parse JSON plan %q: %w", path, err)
		}
		return plan, baseDir, nil
	}
	if err := yaml.Unmarshal(raw, &plan); err != nil {
		return domain.IssueTreePlan{}, "", fmt.Errorf("parse YAML plan %q: %w", path, err)
	}
	return plan, baseDir, nil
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

func sortedFieldKVs(m map[string]string) []fieldKV {
	out := make([]fieldKV, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, fieldKV{Name: k, Value: m[k]})
	}
	return out
}

func sortedArtifacts(m map[string]string, baseDir string) []domain.IssueArtifactSpec {
	if len(m) == 0 {
		return nil
	}
	out := make([]domain.IssueArtifactSpec, 0, len(m))
	for _, name := range slices.Sorted(maps.Keys(m)) {
		p := strings.TrimSpace(m[name])
		if p != "" && baseDir != "" && !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		out = append(out, domain.IssueArtifactSpec{Name: name, Path: p})
	}
	return out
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
