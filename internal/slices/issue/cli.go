package issue

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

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

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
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

	titleProvided := hasFlag(args, "--title")
	resolvedBody, err := readBodySources(bodySourceInput{
		body:        body,
		bodySet:     hasFlag(args, "--body"),
		bodyFile:    bodyFile,
		bodyFileSet: hasFlag(args, "--body-file"),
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

func runCreate(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("issue create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoOverride       string
		contractPath       string
		fieldsContractPath string
		issueType          string
		title              string
		body               string
		bodyFile           string
		parentNum          int
		dryRun             bool
		asJSON             bool
		showHelp           bool
		fieldFlags         stringSliceFlag
		blockedByFlags     stringSliceFlag
		artifactFlags      stringSliceFlag
		labelFlags         stringSliceFlag
	)

	fs.StringVar(&repoOverride, "R", "", "")
	fs.StringVar(&repoOverride, "repo", "", "")
	fs.StringVar(&contractPath, "contract", "", "")
	fs.StringVar(&fieldsContractPath, "fields-contract", "", "")
	fs.StringVar(&issueType, "type", "", "")
	fs.StringVar(&title, "title", "", "")
	fs.StringVar(&body, "body", "", "")
	fs.StringVar(&bodyFile, "body-file", "", "")
	fs.Var(&fieldFlags, "field", "")
	fs.IntVar(&parentNum, "parent", 0, "")
	fs.Var(&blockedByFlags, "blocked-by", "")
	fs.Var(&artifactFlags, "artifact", "")
	fs.Var(&labelFlags, "label", "")
	fs.BoolVar(&dryRun, "dry-run", false, "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, createUsageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, createUsageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
	}

	if strings.TrimSpace(issueType) == "" {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue create: --type is required\n")
		return domain.ExitConfigError
	}
	if !hasFlag(args, "--title") {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue create: --title is required\n")
		return domain.ExitConfigError
	}
	if parentNum < 0 {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue create: --parent must be a positive issue number\n")
		return domain.ExitConfigError
	}

	resolvedBody, err := readBodySources(bodySourceInput{
		body:        body,
		bodySet:     hasFlag(args, "--body"),
		bodyFile:    bodyFile,
		bodyFileSet: hasFlag(args, "--body-file"),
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

	resolvedBodyContractPath, resolvedFieldsContractPath, err := resolveContractPaths(contractPath, fieldsContractPath, "", deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}
	contract, err := LoadBodyContract(resolvedBodyContractPath)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	repoSlug, err := resolveTargetRepoSlug(ctx, repoOverride, dryRun, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	// 1. Validate title & body against the issue-body contract (fail-fast).
	diags, err := ValidateIssue(issueType, title, true, resolvedBody, contract)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	// 2. Validate artifact files exist locally and check gh artifact support before creating anything.
	for _, art := range artifacts {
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
	if len(artifacts) > 0 && deps.Store != nil {
		if artErr := deps.Store.CheckArtifactSupport(ctx); artErr != nil {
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
	if len(requestedFields) > 0 {
		fieldDefs, defErr := loadOrgFieldDefs(ctx, repoSlug, resolvedFieldsContractPath, dryRun, deps.Store)
		if defErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", defErr)
			return domain.ExitConfigError
		}
		var fieldDiags []domain.Diagnostic
		resolvedFields, fieldDiags = ResolveFieldValues(requestedFields, fieldDefs)
		diags = append(diags, fieldDiags...)
	}

	domain.SortDiagnostics(diags)
	typeSpec := contract.Types[issueType]

	if domain.HasBlockingDiagnostics(diags) {
		report := domain.IssueCreateReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            false,
			DryRun:        dryRun,
			Repo:          repoSlug,
			Type:          issueType,
			NativeType:    typeSpec.NativeType,
			Title:         title,
			Diagnostics:   diags,
		}
		out := deps.Stderr
		if asJSON {
			out = deps.Stdout
		}
		_ = deps.Renderer.RenderIssueCreate(out, report, asJSON)
		return domain.ExitFindings
	}

	if dryRun {
		report := domain.IssueCreateReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            true,
			DryRun:        true,
			Repo:          repoSlug,
			Type:          issueType,
			NativeType:    typeSpec.NativeType,
			Title:         title,
			Parent:        parentNum,
			BlockedBy:     blockedByNums,
			Fields:        resolvedFields,
			Artifacts:     artifacts,
			Diagnostics:   []domain.Diagnostic{},
		}
		if err := deps.Renderer.RenderIssueCreate(deps.Stdout, report, asJSON); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: render output: %v\n", err)
			return domain.ExitConfigError
		}
		return domain.ExitOK
	}

	if deps.Store == nil {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue create: work item store is not configured\n")
		return domain.ExitConfigError
	}

	labels := mergeLabels(typeSpec.Labels, labelFlags)
	created, err := deps.Store.CreateIssue(ctx, domain.CreateIssueRequest{
		Repo:       repoSlug,
		Title:      title,
		Body:       resolvedBody,
		NativeType: typeSpec.NativeType,
		Labels:     labels,
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: %v\n", err)
		return domain.ExitConfigError
	}

	if parentNum > 0 {
		if err := deps.Store.LinkSubIssue(ctx, repoSlug, parentNum, created.ID); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: created #%d (%s) but failed linking parent #%d: %v\n", created.Number, created.URL, parentNum, err)
			return domain.ExitConfigError
		}
	}

	for _, blockerNum := range blockedByNums {
		blocker, err := deps.Store.GetIssue(ctx, repoSlug, blockerNum)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: created #%d (%s) but failed resolving blocker #%d: %v\n", created.Number, created.URL, blockerNum, err)
			return domain.ExitConfigError
		}
		if err := deps.Store.LinkBlockedBy(ctx, repoSlug, created.Number, blocker.ID); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: created #%d (%s) but failed linking blocked-by #%d: %v\n", created.Number, created.URL, blockerNum, err)
			return domain.ExitConfigError
		}
	}

	if len(resolvedFields) > 0 {
		if err := deps.Store.SetIssueFieldValues(ctx, repoSlug, created.Number, resolvedFields); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: created #%d (%s) but failed setting issue fields: %v\n", created.Number, created.URL, err)
			return domain.ExitConfigError
		}
	}

	for _, art := range artifacts {
		if err := deps.Store.AttachArtifact(ctx, repoSlug, created.Number, art); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: created #%d (%s) but failed attaching artifact %q: %v\n", created.Number, created.URL, art.Name, err)
			return domain.ExitConfigError
		}
	}

	report := domain.IssueCreateReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            true,
		DryRun:        false,
		Repo:          repoSlug,
		Type:          issueType,
		NativeType:    typeSpec.NativeType,
		Title:         title,
		Number:        created.Number,
		URL:           created.URL,
		Parent:        parentNum,
		BlockedBy:     blockedByNums,
		Fields:        resolvedFields,
		Artifacts:     artifacts,
		Diagnostics:   []domain.Diagnostic{},
	}
	if err := deps.Renderer.RenderIssueCreate(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue create: render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}

func runTree(ctx context.Context, args []string, deps CommandDeps) int {
	fs := flag.NewFlagSet("issue tree", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoOverride       string
		planFile           string
		contractPath       string
		fieldsContractPath string
		dryRun             bool
		asJSON             bool
		showHelp           bool
	)

	fs.StringVar(&repoOverride, "R", "", "")
	fs.StringVar(&repoOverride, "repo", "", "")
	fs.StringVar(&planFile, "f", "", "")
	fs.StringVar(&planFile, "file", "", "")
	fs.StringVar(&contractPath, "contract", "", "")
	fs.StringVar(&fieldsContractPath, "fields-contract", "", "")
	fs.BoolVar(&dryRun, "dry-run", false, "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&showHelp, "help", false, "")
	fs.BoolVar(&showHelp, "h", false, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(deps.Stdout, treeUsageText)
			return domain.ExitOK
		}
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}
	if showHelp {
		_, _ = io.WriteString(deps.Stdout, treeUsageText)
		return domain.ExitOK
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return domain.ExitConfigError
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

	resolvedBodyContractPath, resolvedFieldsContractPath, err := resolveContractPaths(contractPath, fieldsContractPath, "", deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}
	contract, err := LoadBodyContract(resolvedBodyContractPath)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	repoSlug, err := resolveTargetRepoSlug(ctx, repoOverride, dryRun, deps)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	// 1. Validate DAG structure & topological order before anything else.
	ordered, dagDiags := BuildTreePlan(plan)
	var allDiags []domain.Diagnostic
	allDiags = append(allDiags, dagDiags...)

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
	if anyArtifacts && deps.Store != nil {
		if artErr := deps.Store.CheckArtifactSupport(ctx); artErr != nil {
			allDiags = append(allDiags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleArtifactUnsupported,
				Severity:    domain.SeverityError,
				Message:     artErr.Error(),
				Remediation: "Upgrade the GitHub CLI (`gh`) to a version supporting `gh issue artifact create`, or remove `artifacts` from the plan.",
			})
		}
	}
	var fieldDefs []domain.OrgIssueField
	if anyFields {
		fieldDefs, err = loadOrgFieldDefs(ctx, repoSlug, resolvedFieldsContractPath, dryRun, deps.Store)
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
			return domain.ExitConfigError
		}
	}

	// 3. Validate EVERY item against the issue-body contract, field schema, and artifact paths before creating anything.
	type preparedItem struct {
		planned   PlannedTreeItem
		body      string
		typeSpec  domain.IssueTypeSpec
		fields    []domain.IssueFieldValue
		artifacts []domain.IssueArtifactSpec
	}
	preparedByID := make(map[string]preparedItem, len(plan.Items))

	validateOrder := ordered.Order
	if len(validateOrder) == 0 {
		for _, item := range plan.Items {
			if strings.TrimSpace(item.ID) != "" {
				validateOrder = append(validateOrder, strings.TrimSpace(item.ID))
			}
		}
	}

	for _, id := range validateOrder {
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
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: item %q: %v\n", id, valErr)
			return domain.ExitConfigError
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

	domain.SortDiagnostics(allDiags)
	if domain.HasBlockingDiagnostics(allDiags) {
		report := domain.IssueTreeReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            false,
			DryRun:        dryRun,
			Repo:          repoSlug,
			Order:         ordered.Order,
			Items:         map[string]domain.IssueTreeNodeResult{},
			Diagnostics:   allDiags,
		}
		out := deps.Stderr
		if asJSON {
			out = deps.Stdout
		}
		_ = deps.Renderer.RenderIssueTree(out, report, asJSON)
		return domain.ExitFindings
	}

	if dryRun {
		dryItems := make(map[string]domain.IssueTreeNodeResult, len(ordered.Order))
		for _, id := range ordered.Order {
			dryItems[id] = domain.IssueTreeNodeResult{
				Number: 0,
				URL:    "",
			}
		}
		report := domain.IssueTreeReport{
			SchemaVersion: domain.SchemaVersionOutput,
			OK:            true,
			DryRun:        true,
			Repo:          repoSlug,
			Order:         ordered.Order,
			Items:         dryItems,
			Diagnostics:   []domain.Diagnostic{},
		}
		if err := deps.Renderer.RenderIssueTree(deps.Stdout, report, asJSON); err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: render output: %v\n", err)
			return domain.ExitConfigError
		}
		return domain.ExitOK
	}

	if deps.Store == nil {
		_, _ = io.WriteString(deps.Stderr, "gh-preflight issue tree: work item store is not configured\n")
		return domain.ExitConfigError
	}

	// 4. Execute creation in topological order.
	createdByID := make(map[string]domain.CreatedIssue, len(ordered.Order))
	externalCache := make(map[int]domain.CreatedIssue)
	resultMap := make(map[string]domain.IssueTreeNodeResult, len(ordered.Order))

	resolveExternal := func(num int) (domain.CreatedIssue, error) {
		if cached, ok := externalCache[num]; ok {
			return cached, nil
		}
		fetched, fetchErr := deps.Store.GetIssue(ctx, repoSlug, num)
		if fetchErr != nil {
			return domain.CreatedIssue{}, fetchErr
		}
		externalCache[num] = fetched
		return fetched, nil
	}

	for _, id := range ordered.Order {
		prep := preparedByID[id]
		labels := mergeLabels(prep.typeSpec.Labels, prep.planned.Item.Labels)
		created, createErr := deps.Store.CreateIssue(ctx, domain.CreateIssueRequest{
			Repo:       repoSlug,
			Title:      prep.planned.Item.Title,
			Body:       prep.body,
			NativeType: prep.typeSpec.NativeType,
			Labels:     labels,
		})
		if createErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: create item %q: %v\n", id, createErr)
			return domain.ExitConfigError
		}
		createdByID[id] = created
		resultMap[id] = domain.IssueTreeNodeResult{
			Number: created.Number,
			URL:    created.URL,
		}

		if prep.planned.Parent != nil {
			parentNumber := prep.planned.Parent.ExternalNumber
			if prep.planned.Parent.LocalID != "" {
				parentNumber = createdByID[prep.planned.Parent.LocalID].Number
			}
			if err := deps.Store.LinkSubIssue(ctx, repoSlug, parentNumber, created.ID); err != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: link item %q (#%d) under parent #%d: %v\n", id, created.Number, parentNumber, err)
				return domain.ExitConfigError
			}
		}

		for _, blockerRef := range prep.planned.BlockedBy {
			var blockerID int64
			if blockerRef.LocalID != "" {
				blockerID = createdByID[blockerRef.LocalID].ID
			} else {
				ext, extErr := resolveExternal(blockerRef.ExternalNumber)
				if extErr != nil {
					_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: resolve external blocker #%d for %q: %v\n", blockerRef.ExternalNumber, id, extErr)
					return domain.ExitConfigError
				}
				blockerID = ext.ID
			}
			if err := deps.Store.LinkBlockedBy(ctx, repoSlug, created.Number, blockerID); err != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: link blocked-by on item %q (#%d): %v\n", id, created.Number, err)
				return domain.ExitConfigError
			}
		}

		if len(prep.fields) > 0 {
			if err := deps.Store.SetIssueFieldValues(ctx, repoSlug, created.Number, prep.fields); err != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: set fields on item %q (#%d): %v\n", id, created.Number, err)
				return domain.ExitConfigError
			}
		}

		for _, art := range prep.artifacts {
			if err := deps.Store.AttachArtifact(ctx, repoSlug, created.Number, art); err != nil {
				_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: attach artifact %q on item %q (#%d): %v\n", art.Name, id, created.Number, err)
				return domain.ExitConfigError
			}
		}
	}

	report := domain.IssueTreeReport{
		SchemaVersion: domain.SchemaVersionOutput,
		OK:            true,
		DryRun:        false,
		Repo:          repoSlug,
		Order:         ordered.Order,
		Items:         resultMap,
		Diagnostics:   []domain.Diagnostic{},
	}
	if err := deps.Renderer.RenderIssueTree(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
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
	if in.bodyFileSet {
		if in.bodyFile == "-" {
			raw, err := io.ReadAll(stdin)
			if err != nil {
				return "", fmt.Errorf("read stdin: %w", err)
			}
			return string(raw), nil
		}
		raw, err := os.ReadFile(in.bodyFile)
		if err != nil {
			return "", fmt.Errorf("read --body-file %q: %w", in.bodyFile, err)
		}
		return string(raw), nil
	}
	if in.useStdin {
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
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
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]fieldKV, 0, len(keys))
	for _, k := range keys {
		out = append(out, fieldKV{Name: k, Value: m[k]})
	}
	return out
}

func sortedArtifacts(m map[string]string, baseDir string) []domain.IssueArtifactSpec {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]domain.IssueArtifactSpec, 0, len(keys))
	for _, name := range keys {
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

func hasFlag(args []string, name string) bool {
	prefix := name + "="
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == name || strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}
