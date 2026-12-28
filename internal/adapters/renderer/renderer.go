package renderer

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// Renderer implements domain.DiagnosticRenderer and slice-specific renderers
// for human-readable and JSON output.
type Renderer struct{}

// New returns a new Renderer.
func New() *Renderer {
	return &Renderer{}
}

// RenderDescribe formats the output of `gh preflight describe`.
func (r *Renderer) RenderDescribe(w io.Writer, report domain.DescribeReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}

	var b strings.Builder
	if report.RepoRoot != "" {
		fmt.Fprintf(&b, "Repository: %s\n", report.RepoRoot)
	}
	if len(report.ConfigSources) > 0 {
		fmt.Fprintf(&b, "Config sources: %s\n", strings.Join(report.ConfigSources, ", "))
	}

	writePRContract(&b, report.Contract)

	if report.Automation != nil && report.Automation.Present {
		writeAutomationSummary(&b, report.Automation)
	}

	writePolicySources(&b, report)

	if len(report.DispatchBindings) > 0 {
		b.WriteString("Dispatch bindings:\n")
		keys := sortedMapKeys(report.DispatchBindings)
		for _, k := range keys {
			binding := report.DispatchBindings[k]
			fmt.Fprintf(&b, "  - %s -> %s", k, binding.Workflow)
			if binding.Provider != "" {
				fmt.Fprintf(&b, " (provider: %s)", binding.Provider)
			}
			b.WriteByte('\n')
		}
	}

	if len(report.Providers) > 0 {
		b.WriteString("Providers:\n")
		for _, p := range report.Providers {
			profiles := make([]string, len(p.Profiles))
			for i, prof := range p.Profiles {
				profiles[i] = string(prof)
			}
			trustTag := ""
			if p.External {
				if p.Trusted {
					trustTag = ", external/trusted"
				} else {
					trustTag = ", external/UNTRUSTED"
				}
			}
			fmt.Fprintf(&b, "  - %s [profiles: %s%s]: %s\n", p.ID, strings.Join(profiles, ","), trustTag, p.Summary)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writePolicySources(b *strings.Builder, report domain.DescribeReport) {
	if report.PRContractPolicy != "" {
		fmt.Fprintf(b, "PR contract policy: %s\n", report.PRContractPolicy)
	}

	if len(report.CheckPolicies) > 0 {
		b.WriteString("Check policies:\n")
		for _, checkID := range sortedMapKeys(report.CheckPolicies) {
			fmt.Fprintf(b, "  %s: %s\n", checkID, report.CheckPolicies[checkID])
		}
	}

	if report.IssueBodyContract != "" || report.IssueFieldsContract != "" {
		b.WriteString("Issue contracts:\n")
		if report.IssueBodyContract != "" {
			fmt.Fprintf(b, "  body: %s\n", report.IssueBodyContract)
		}
		if report.IssueFieldsContract != "" {
			fmt.Fprintf(b, "  fields: %s\n", report.IssueFieldsContract)
		}
	}
}

func writePRContract(b *strings.Builder, c domain.PullRequestContract) {
	fmt.Fprintf(b, "Title (%s, source: %s):\n", c.Title.Mode, c.Title.Source)
	if c.Title.CustomPattern != "" {
		fmt.Fprintf(b, "  pattern: %s\n", c.Title.CustomPattern)
	} else {
		scopeLabel := "optional"
		if c.Title.RequireScope {
			scopeLabel = "required"
		}
		revertLabel := `Revert "..." allowed`
		if !c.Title.AcceptsRevert {
			revertLabel = `Revert "..." disallowed`
		}
		fmt.Fprintf(b, "  types: %s (scope: %s, %s)\n", strings.Join(c.Title.AllowedTypes, ", "), scopeLabel, revertLabel)
	}

	fmt.Fprintf(b, "Body (linkage: %s, template: %s):\n", c.Body.LinkageMode, c.Body.TemplateSource)
	if len(c.Body.RequiredSections) > 0 {
		fmt.Fprintf(b, "  required sections: %s\n", formatHeadings(c.Body.RequiredSections))
	} else {
		b.WriteString("  required sections: (none)\n")
	}
	if len(c.Body.OptionalSections) > 0 {
		fmt.Fprintf(b, "  optional sections: %s\n", formatHeadings(c.Body.OptionalSections))
	}
	if c.Body.BriefingMaxLines > 0 {
		fmt.Fprintf(b, "  briefing target: <=%d lines\n", c.Body.BriefingMaxLines)
	}
	fmt.Fprintf(b, "  closing keywords: %s\n", strings.Join(c.Body.ClosingKeywords, ", "))
	fmt.Fprintf(b, "  non-closing markers: %s\n", strings.Join(c.Body.NonClosingMarkers, ", "))
	fmt.Fprintf(b, "  no-issue markers: %s\n", strings.Join(c.Body.NoIssueMarkers, ", "))
	if c.Body.IssueRefPattern != "" {
		fmt.Fprintf(b, "  issue ref pattern: %s\n", c.Body.IssueRefPattern)
	}

	fmt.Fprintf(b, "Lifecycle: draft=%s, hold-label=%s (enforce=%t), do-not-merge=%s\n",
		c.Lifecycle.Draft, c.Lifecycle.HoldLabel, c.Lifecycle.EnforceHoldLabel, c.Lifecycle.DoNotMergeLabel)
}

func writeAutomationSummary(b *strings.Builder, auto *domain.AutomationConfig) {
	fmt.Fprintf(b, "Automation (source: %s):\n", auto.Source)
	if auto.Checks != nil {
		if auto.Checks.PrePrCommand != "" {
			fmt.Fprintf(b, "  prePrCommand: %s\n", auto.Checks.PrePrCommand)
		}
		if auto.Checks.AffectedTestCommand != "" {
			fmt.Fprintf(b, "  affectedTestCommand: %s\n", auto.Checks.AffectedTestCommand)
		}
		if len(auto.Checks.Languages) > 0 {
			fmt.Fprintf(b, "  languages: %s\n", strings.Join(auto.Checks.Languages, ", "))
		}
	}
	if auto.WorkTracking != nil {
		parts := []string{}
		if auto.WorkTracking.Provider != "" {
			parts = append(parts, "provider="+auto.WorkTracking.Provider)
		}
		if auto.WorkTracking.StatusField != "" {
			parts = append(parts, "statusField="+auto.WorkTracking.StatusField)
		}
		if auto.WorkTracking.Project != "" {
			parts = append(parts, "project="+auto.WorkTracking.Project)
		}
		if len(parts) > 0 {
			fmt.Fprintf(b, "  workTracking: %s\n", strings.Join(parts, ", "))
		}
	}
	if auto.WorkAdmission != nil {
		parts := []string{fmt.Sprintf("enabled=%t", auto.WorkAdmission.IsEnabled())}
		if auto.WorkAdmission.LowWater != nil {
			parts = append(parts, fmt.Sprintf("lowWater=%d", *auto.WorkAdmission.LowWater))
		}
		if auto.WorkAdmission.HighWater != nil {
			parts = append(parts, fmt.Sprintf("highWater=%d", *auto.WorkAdmission.HighWater))
		}
		if len(auto.WorkAdmission.BypassTags) > 0 {
			parts = append(parts, "bypassTags="+strings.Join(auto.WorkAdmission.BypassTags, ","))
		}
		fmt.Fprintf(b, "  workAdmission: %s\n", strings.Join(parts, ", "))
	}
	writeStagesAndCapabilities(b, auto)
}

func writeStagesAndCapabilities(b *strings.Builder, auto *domain.AutomationConfig) {
	if len(auto.Stages) > 0 {
		b.WriteString("  stages:\n")
		for _, name := range sortedMapKeys(auto.Stages) {
			st := auto.Stages[name]
			state := "disabled"
			if st.IsEnabled() {
				state = "enabled"
			} else if st.Enabled == nil && st.Mode == "" {
				state = "default"
			}
			if st.Mode != "" {
				fmt.Fprintf(b, "    - %s: %s (mode=%s)\n", name, state, st.Mode)
			} else {
				fmt.Fprintf(b, "    - %s: %s\n", name, state)
			}
		}
	}
	if len(auto.Capabilities) > 0 {
		b.WriteString("  capabilities:\n")
		for _, name := range sortedMapKeys(auto.Capabilities) {
			capPolicy := auto.Capabilities[name]
			state := "disabled"
			if capPolicy.IsEnabled() {
				state = "enabled"
			}
			effects := "(none)"
			if capPolicy.AllowedEffects == nil {
				effects = "automation's default"
			} else if len(capPolicy.AllowedEffects) > 0 {
				effects = strings.Join(capPolicy.AllowedEffects, ", ")
			}
			fmt.Fprintf(b, "    - %s: %s (effects: %s)\n", name, state, effects)
		}
	}
}

// RenderPRCheck formats the output of `gh preflight pr`.
func (r *Renderer) RenderPRCheck(w io.Writer, report domain.PullRequestCheckReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	if len(report.Diagnostics) == 0 && len(report.Unverified) == 0 {
		_, err := io.WriteString(w, "gh-preflight pr: ok (0 findings)\n")
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "gh-preflight pr: %d finding(s)", len(report.Diagnostics))
	if len(report.Unverified) > 0 {
		fmt.Fprintf(&b, ", %d unverified check(s)", len(report.Unverified))
	}
	b.WriteByte('\n')
	writeDiagnostics(&b, report.Diagnostics)
	for _, res := range report.Unverified {
		writeUnverified(&b, res)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderPRScaffold formats the output of `gh preflight pr scaffold`.
func (r *Renderer) RenderPRScaffold(w io.Writer, report domain.PullRequestScaffoldReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	_, err := io.WriteString(w, report.Body)
	return err
}

// RenderCheckSummary formats the output of `gh preflight check`.
func (r *Renderer) RenderCheckSummary(w io.Writer, summary domain.RunSummary, asJSON bool) error {
	if asJSON {
		return writeJSON(w, summary)
	}

	var b strings.Builder
	scope := "all tracked files"
	if summary.ChangedOnly {
		scope = "changed files"
		if summary.BaseRef != "" {
			scope = fmt.Sprintf("changed files (base: %s)", summary.BaseRef)
		}
	}
	var status string
	switch domain.CheckExitCode(summary.Diagnostics, summary.Results) {
	case domain.ExitOK:
		status = "ok"
	case domain.ExitUnverified:
		status = "unverified"
	default:
		status = "failed"
	}
	timing := fmt.Sprintf(", total=%dms", summary.DurationMs)
	if summary.BudgetMs > 0 {
		timing = fmt.Sprintf(", total=%dms/%dms", summary.DurationMs, summary.BudgetMs)
	}
	fmt.Fprintf(&b, "gh-preflight check: %s (profile=%s, %s, files=%d%s)\n", status, summary.Profile, scope, summary.FileCount, timing)

	for _, res := range summary.Results {
		switch res.Status {
		case domain.StatusPassed:
			fmt.Fprintf(&b, "  [pass] %s (%d files, %dms)\n", res.CheckID, res.MatchedFiles, res.DurationMs)
		case domain.StatusFailed:
			fmt.Fprintf(&b, "  [fail] %s (%d finding(s), %dms)\n", res.CheckID, len(res.Diagnostics), res.DurationMs)
		case domain.StatusSkipped:
			fmt.Fprintf(&b, "  [skip] %s (%s)\n", res.CheckID, res.Reason)
		case domain.StatusUnverified:
			writeUnverified(&b, res)
		}
	}

	if len(summary.Diagnostics) > 0 {
		b.WriteString("\nDiagnostics:\n")
		writeDiagnostics(&b, summary.Diagnostics)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// RenderIssueValidate formats the output of `gh preflight issue validate`.
func (r *Renderer) RenderIssueValidate(w io.Writer, report domain.IssueValidateReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	if len(report.Diagnostics) == 0 {
		_, err := fmt.Fprintf(w, "gh-preflight issue validate: ok (%s, 0 findings)\n", report.Type)
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "gh-preflight issue validate: %d finding(s) (%s)\n", len(report.Diagnostics), report.Type)
	writeDiagnostics(&b, report.Diagnostics)
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderIssueCreate formats the output of `gh preflight issue create`.
func (r *Renderer) RenderIssueCreate(w io.Writer, report domain.IssueCreateReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	var b strings.Builder
	switch {
	case !report.OK:
		fmt.Fprintf(&b, "gh-preflight issue create: %d finding(s)\n", len(report.Diagnostics))
		writeDiagnostics(&b, report.Diagnostics)
	case report.DryRun:
		fmt.Fprintf(&b, "gh-preflight issue create: dry-run ok (%s, type=%s", report.Repo, report.Type)
		if report.NativeType != "" {
			fmt.Fprintf(&b, ", nativeType=%s", report.NativeType)
		}
		b.WriteString(")\n")
		fmt.Fprintf(&b, "  title: %s\n", report.Title)
		if report.Parent > 0 {
			fmt.Fprintf(&b, "  parent: #%d\n", report.Parent)
		}
		if len(report.BlockedBy) > 0 {
			fmt.Fprintf(&b, "  blocked-by: %s\n", formatIssueNumbers(report.BlockedBy))
		}
		for _, f := range report.Fields {
			fmt.Fprintf(&b, "  field: %s=%s\n", f.FieldName, f.Value)
		}
		for _, a := range report.Artifacts {
			fmt.Fprintf(&b, "  artifact: %s=%s\n", a.Name, a.Path)
		}
	default:
		fmt.Fprintf(&b, "Created #%d: %s\n", report.Number, report.URL)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderIssueTree formats the output of `gh preflight issue tree`.
func (r *Renderer) RenderIssueTree(w io.Writer, report domain.IssueTreeReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	var b strings.Builder
	switch {
	case !report.OK:
		fmt.Fprintf(&b, "gh-preflight issue tree: %d finding(s)\n", len(report.Diagnostics))
		writeDiagnostics(&b, report.Diagnostics)
	case report.DryRun:
		fmt.Fprintf(&b, "gh-preflight issue tree: dry-run ok (%d item(s) in topological order)\n", len(report.Order))
		for i, id := range report.Order {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, id)
		}
	default:
		fmt.Fprintf(&b, "gh-preflight issue tree: created %d item(s)\n", len(report.Order))
		for _, id := range report.Order {
			node := report.Items[id]
			fmt.Fprintf(&b, "  - %s -> #%d (%s)\n", id, node.Number, node.URL)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderDispatch formats the output of `gh preflight dispatch`.
func (r *Renderer) RenderDispatch(w io.Writer, report domain.DispatchReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	var b strings.Builder
	if !report.OK {
		fmt.Fprintf(&b, "gh-preflight dispatch: %d finding(s)\n", len(report.Diagnostics))
		if report.RunURL != "" {
			fmt.Fprintf(&b, "  run: %s\n", report.RunURL)
		}
		if report.Watch {
			writeWatchResult(&b, report)
		}
		writeDiagnostics(&b, report.Diagnostics)
		_, err := io.WriteString(w, b.String())
		return err
	}
	action := "dispatched"
	if report.DryRun {
		action = "dry-run ok"
	}
	fmt.Fprintf(&b, "gh-preflight dispatch: %s (workflow=%s", action, report.Workflow)
	if report.Repo != "" {
		fmt.Fprintf(&b, ", repo=%s", report.Repo)
	}
	if report.Ref != "" {
		fmt.Fprintf(&b, ", ref=%s", report.Ref)
	}
	if report.Mode != "" {
		fmt.Fprintf(&b, ", mode=%s", report.Mode)
	}
	b.WriteString(")\n")
	if len(report.Inputs) > 0 {
		for _, k := range sortedMapKeys(report.Inputs) {
			fmt.Fprintf(&b, "  input %s=%s\n", k, report.Inputs[k])
		}
	}
	if report.RunURL != "" {
		fmt.Fprintf(&b, "  run: %s\n", report.RunURL)
	}
	if report.Watch {
		if report.DryRun {
			if report.WatchInterval == "" {
				fmt.Fprintf(&b, "  watch: enabled (timeout=%s)\n", report.WatchTimeout)
			} else {
				fmt.Fprintf(&b, "  watch: enabled (timeout=%s, interval=%s)\n", report.WatchTimeout, report.WatchInterval)
			}
		} else {
			writeWatchResult(&b, report)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// RenderPeers formats the output of `gh preflight peers`, placing the canonical
// one-line `Peer overlap:` gate summary on line 1 followed by concise details.
func (r *Renderer) RenderPeers(w io.Writer, report domain.PeersReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}

	var b strings.Builder
	b.WriteString(report.SummaryLine)
	b.WriteByte('\n')

	writeWorktrees(&b, report.Workspaces)

	if len(report.OpenPRs) > 0 {
		b.WriteString("Open PRs:\n")
		for _, pr := range report.OpenPRs {
			draft := ""
			if pr.IsDraft {
				draft = " [draft]"
			}
			fmt.Fprintf(&b, "  - %s#%d%s %s (branch: %s) %s\n", pr.Repo, pr.Number, draft, pr.Title, pr.HeadRefName, pr.URL)
		}
	}

	if len(report.ClaimedIssues) > 0 {
		fmt.Fprintf(&b, "Claimed Issues (%s):\n", report.ClaimLabel)
		for _, iss := range report.ClaimedIssues {
			fmt.Fprintf(&b, "  - %s#%d %s %s\n", iss.Repo, iss.Number, iss.Title, iss.URL)
		}
	}

	if len(report.RecentBranches) > 0 {
		fmt.Fprintf(&b, "Recent Branches (<%dm):\n", report.RecentWindowMinutes)
		for _, br := range report.RecentBranches {
			author := ""
			if br.Author != "" {
				author = " by " + br.Author
			}
			fmt.Fprintf(&b, "  - %s:%s%s (%s)\n", br.Repo, br.Name, author, br.CommittedDate)
		}
	}

	if len(report.Unverified) > 0 {
		b.WriteString("Unverified:\n")
		for _, uv := range report.Unverified {
			fmt.Fprintf(&b, "  - %s: %s\n", uv.Source, uv.Reason)
		}
	}

	if len(report.Remediations) > 0 {
		b.WriteString("Remediation:\n")
		for _, fix := range report.Remediations {
			fmt.Fprintf(&b, "  - fix: %s\n", fix)
		}
	}

	_, err := io.WriteString(w, b.String())
	return err
}

func writeWorktrees(b *strings.Builder, workspaces []domain.WorkspaceEntry) {
	if len(workspaces) > 0 {
		b.WriteString("Worktrees:\n")
		for _, ws := range workspaces {
			tag := ""
			if ws.CurrentTarget {
				tag = " (current)"
			}
			state := fmt.Sprintf("branch=%s, dirty=%d", ws.Branch, ws.DirtyCount)
			if ws.Ahead > 0 || ws.Behind > 0 {
				state += fmt.Sprintf(", ahead=%d, behind=%d", ws.Ahead, ws.Behind)
			}
			if ws.Error != "" {
				state += fmt.Sprintf(", error=%s", ws.Error)
			}
			fmt.Fprintf(b, "  - [%s] %s%s (%s)\n", ws.Host, ws.Path, tag, state)
		}
	}
}

func writeWatchResult(b *strings.Builder, report domain.DispatchReport) {
	if report.WatchStatus == "" && report.WatchConclusion == "" {
		return
	}
	fmt.Fprintf(b, "  watch: status=%s, conclusion=%s", report.WatchStatus, report.WatchConclusion)
	if report.DurationMs > 0 {
		fmt.Fprintf(b, ", duration=%dms", report.DurationMs)
	}
	b.WriteByte('\n')
}

func writeUnverified(b *strings.Builder, res domain.CheckResult) {
	fmt.Fprintf(b, "  [unverified] %s (%s)\n", res.CheckID, res.Reason)
	if res.Remediation != "" {
		fmt.Fprintf(b, "    fix: %s\n", res.Remediation)
	}
}

func writeDiagnostics(b *strings.Builder, diags []domain.Diagnostic) {
	for _, d := range diags {
		location := ""
		if d.File != "" {
			location = d.File
			if d.Line > 0 {
				location = fmt.Sprintf("%s:%d", d.File, d.Line)
				if d.Column > 0 {
					location = fmt.Sprintf("%s:%d", location, d.Column)
				}
			}
			location += " "
		}
		ruleTag := ""
		if d.Rule != "" {
			ruleTag = "/" + d.Rule
		}
		fmt.Fprintf(b, "  [%s] %s%s%s: %s\n", d.Severity, location, d.CheckID, ruleTag, d.Message)
		if d.Remediation != "" {
			fmt.Fprintf(b, "    fix: %s\n", d.Remediation)
		}
	}
}

func formatHeadings(sections []string) string {
	parts := make([]string, len(sections))
	for i, s := range sections {
		parts[i] = "## " + s
	}
	return strings.Join(parts, ", ")
}

func formatIssueNumbers(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = "#" + strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}

func sortedMapKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}
