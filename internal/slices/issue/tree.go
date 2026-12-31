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
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const treeUsageText = `Usage: gh preflight issue tree [-R owner/repo] -f <plan.yaml|plan.json> [--contract <path>] [--fields-contract <path>] [--dry-run] [--json]

Validate a declarative YAML/JSON work-item tree (DAG acyclicity + every item's contract),
then create issues, parent links, blocked-by edges, org issue fields, and artifacts in topological order.
`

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

	ordered, dagDiags := BuildTreePlan(plan)
	fieldDefs, supportDiags, err := treeRequirements(ctx, plan, target, flags.dryRun, deps.Store)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: %v\n", err)
		return domain.ExitConfigError
	}

	preparedByID, itemDiags, err := prepareTree(ctx, itemsToValidate(plan, ordered), planBaseDir, target, fieldDefs)
	if err != nil {
		return reportFailure(deps.Stderr, "tree", err)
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
		Diagnostics:   append([]domain.Diagnostic{}, allDiags...),
	}
	if domain.HasBlockingDiagnostics(allDiags) {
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
	if err := deps.Renderer.RenderIssueTree(deps.Stdout, report, asJSON); err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "gh-preflight issue tree: render output: %v\n", err)
		return domain.ExitConfigError
	}
	return domain.ExitOK
}

func treeRequirements(ctx context.Context, plan domain.IssueTreePlan, target issueTarget, dryRun bool, store domain.WorkItemStore) ([]domain.OrgIssueField, []domain.Diagnostic, error) {
	var allDiags []domain.Diagnostic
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

func itemsToValidate(plan domain.IssueTreePlan, ordered OrderedPlan) []PlannedTreeItem {
	ids := validationOrder(plan, ordered)
	items := make([]PlannedTreeItem, 0, len(ids))
	for _, id := range ids {
		planned := plannedOrRawItem(plan, ordered, id)
		planned.Item.ID = id
		items = append(items, planned)
	}
	return items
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

func prepareTree(ctx context.Context, items []PlannedTreeItem, planBaseDir string, target issueTarget, fieldDefs []domain.OrgIssueField) (map[string]preparedItem, []domain.Diagnostic, error) {
	var allDiags []domain.Diagnostic
	preparedByID := make(map[string]preparedItem, len(items))
	for _, planned := range items {
		id := planned.Item.ID
		canonicalType, typeSpec, err := lookupIssueType(target.contract, planned.Item.Type)
		if errors.Is(err, errUnknownIssueType) {
			allDiags = append(allDiags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleUnknownIssueType,
				Severity:    domain.SeverityError,
				File:        id,
				Message:     fmt.Sprintf("Item %q has unknown issue type %q (expected one of: %s).", id, planned.Item.Type, strings.Join(sortedIssueTypes(target.contract), ", ")),
				Remediation: "Update the item's `type` to match the issue-body contract.",
			})
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("item %q: %w", id, err)
		}
		prepared := newPreparedItem(planned, typeSpec, planBaseDir)
		diags, err := prepared.resolveFieldsAndValidate(ctx, id, canonicalType, target, fieldDefs)
		if err != nil {
			return nil, nil, fmt.Errorf("item %q: %w", id, err)
		}
		allDiags = append(allDiags, diags...)
		preparedByID[id] = prepared
	}
	return preparedByID, allDiags, nil
}

func plannedOrRawItem(plan domain.IssueTreePlan, ordered OrderedPlan, id string) PlannedTreeItem {
	if planned, ok := ordered.Items[id]; ok {
		return planned
	}
	for _, raw := range plan.Items {
		if strings.TrimSpace(raw.ID) == id {
			return PlannedTreeItem{Item: raw}
		}
	}
	return PlannedTreeItem{}
}

func newPreparedItem(planned PlannedTreeItem, typeSpec domain.IssueTypeSpec, planBaseDir string) preparedItem {
	item := planned.Item
	body := item.Body
	if strings.TrimSpace(body) == "" && len(item.Sections) > 0 {
		body = RenderSectionsBody(item.Sections, typeSpec)
	}
	return preparedItem{
		planned:   planned,
		body:      body,
		typeSpec:  typeSpec,
		artifacts: sortedArtifacts(item.Artifacts, planBaseDir),
	}
}

func (p *preparedItem) resolveFieldsAndValidate(ctx context.Context, id, canonicalType string, target issueTarget, fieldDefs []domain.OrgIssueField) ([]domain.Diagnostic, error) {
	diags, err := target.validate(ctx, canonicalType, p.planned.Item.Title, true, p.body)
	if err != nil {
		return nil, err
	}

	fields, fieldDiags := ResolveFieldValues(sortedFieldKVs(p.planned.Item.Fields), fieldDefs)
	p.fields = fields
	diags = append(diags, fieldDiags...)

	for _, art := range p.artifacts {
		if _, err := os.Stat(art.Path); err != nil {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleArtifactMissing,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Item %q artifact %q file %q does not exist.", id, art.Name, art.Path),
				Remediation: "Ensure every artifact path exists relative to the plan file or as an absolute path.",
			})
		}
	}
	for i := range diags {
		diags[i].File = id
	}
	return diags, nil
}

func createTree(ctx context.Context, report *domain.IssueTreeReport, preparedByID map[string]preparedItem, store domain.WorkItemStore) error {
	if store == nil {
		return errors.New("work item store is not configured")
	}
	links := treeLinker{
		store:       store,
		repo:        report.Repo,
		createdByID: make(map[string]domain.CreatedIssue, len(report.Order)),
		externalIDs: make(map[int]int64),
	}

	for _, id := range report.Order {
		prep := preparedByID[id]
		created, err := store.CreateIssue(ctx, domain.CreateIssueRequest{
			Repo:       report.Repo,
			Title:      prep.planned.Item.Title,
			Body:       prep.body,
			NativeType: prep.typeSpec.NativeType,
			Labels:     mergeLabels(prep.typeSpec.Labels, prep.planned.Item.Labels),
		})
		if err != nil {
			return fmt.Errorf("create item %q: %w", id, err)
		}
		links.createdByID[id] = created
		report.Items[id] = domain.IssueTreeNodeResult{
			Number: created.Number,
			URL:    created.URL,
		}

		if err := links.linkTreeItem(ctx, id, prep.planned); err != nil {
			return err
		}
		if err := links.addFieldsAndArtifacts(ctx, id, prep); err != nil {
			return err
		}
	}
	return nil
}

func (l *treeLinker) addFieldsAndArtifacts(ctx context.Context, id string, prep preparedItem) error {
	number := l.createdByID[id].Number
	if len(prep.fields) > 0 {
		if err := l.store.SetIssueFieldValues(ctx, l.repo, number, prep.fields); err != nil {
			return fmt.Errorf("set fields on item %q (#%d): %w", id, number, err)
		}
	}
	for _, art := range prep.artifacts {
		if err := l.store.AttachArtifact(ctx, l.repo, number, art); err != nil {
			return fmt.Errorf("attach artifact %q on item %q (#%d): %w", art.Name, id, number, err)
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
