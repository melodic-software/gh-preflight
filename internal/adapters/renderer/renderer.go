package renderer

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type Renderer struct{}

func New() *Renderer {
	return &Renderer{}
}

func (r *Renderer) RenderDescribe(w io.Writer, report domain.DescribeReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}

	var b strings.Builder
	writeField(&b, "Repository", report.RepoRoot)
	writeField(&b, "Config sources", strings.Join(report.ConfigSources, ", "))
	writePRContract(&b, report.Contract)
	if report.Automation != nil && report.Automation.Present {
		writeAutomationSummary(&b, report.Automation)
	}
	writePolicySources(&b, report)
	writeSection(&b, "Dispatch bindings", sortedMapKeys(report.DispatchBindings), func(name string) string {
		return dispatchBindingLine(name, report.DispatchBindings[name])
	})
	writeSection(&b, "Providers", report.Providers, providerLine)

	_, err := io.WriteString(w, b.String())
	return err
}

func writeField(b *strings.Builder, name, value string) {
	if value != "" {
		fmt.Fprintf(b, "%s: %s\n", name, value)
	}
}

func writeSection[T any](b *strings.Builder, title string, items []T, line func(T) string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "%s:\n", title)
	for _, item := range items {
		fmt.Fprintf(b, "  - %s\n", line(item))
	}
}

func dispatchBindingLine(name string, binding domain.DispatchBinding) string {
	line := name + " -> " + binding.Workflow
	if binding.Provider != "" {
		line += fmt.Sprintf(" (provider: %s)", binding.Provider)
	}
	return line
}

func providerLine(p domain.ProviderDescriptor) string {
	profiles := make([]string, len(p.Profiles))
	for i, profile := range p.Profiles {
		profiles[i] = string(profile)
	}
	trust := ""
	switch {
	case p.External && p.Trusted:
		trust = ", external/trusted"
	case p.External:
		trust = ", external/UNTRUSTED"
	}
	return fmt.Sprintf("%s [profiles: %s%s]: %s", p.ID, strings.Join(profiles, ","), trust, p.Summary)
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
	if checks := auto.Checks; checks != nil {
		writeField(b, "  prePrCommand", checks.PrePrCommand)
		writeField(b, "  affectedTestCommand", checks.AffectedTestCommand)
		writeField(b, "  languages", strings.Join(checks.Languages, ", "))
	}
	if tracking := auto.WorkTracking; tracking != nil {
		writeField(b, "  workTracking", joinSettings(
			setting{"provider", tracking.Provider},
			setting{"statusField", tracking.StatusField},
			setting{"project", tracking.Project},
		))
	}
	if admission := auto.WorkAdmission; admission != nil {
		writeField(b, "  workAdmission", joinSettings(
			setting{"enabled", strconv.FormatBool(admission.IsEnabled())},
			setting{"lowWater", optionalNumber(admission.LowWater)},
			setting{"highWater", optionalNumber(admission.HighWater)},
			setting{"bypassTags", strings.Join(admission.BypassTags, ",")},
		))
	}
	writeSubsection(b, "stages", auto.Stages, stageSummary)
	writeSubsection(b, "capabilities", auto.Capabilities, capabilitySummary)
}

type setting struct{ name, value string }

func joinSettings(settings ...setting) string {
	var parts []string
	for _, s := range settings {
		if s.value != "" {
			parts = append(parts, s.name+"="+s.value)
		}
	}
	return strings.Join(parts, ", ")
}

func optionalNumber(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

func writeSubsection[V any](b *strings.Builder, title string, entries map[string]V, summary func(V) string) {
	if len(entries) == 0 {
		return
	}
	fmt.Fprintf(b, "  %s:\n", title)
	for _, name := range sortedMapKeys(entries) {
		fmt.Fprintf(b, "    - %s: %s\n", name, summary(entries[name]))
	}
}

func stageSummary(stage domain.StagePolicy) string {
	state := "disabled"
	switch {
	case stage.IsEnabled():
		state = "enabled"
	case stage.Enabled == nil && stage.Mode == "":
		state = "default"
	}
	if stage.Mode == "" {
		return state
	}
	return fmt.Sprintf("%s (mode=%s)", state, stage.Mode)
}

func capabilitySummary(policy domain.CapabilityPolicy) string {
	state := "disabled"
	if policy.IsEnabled() {
		state = "enabled"
	}
	effects := cmp.Or(strings.Join(policy.AllowedEffects, ", "), "(none)")
	if policy.AllowedEffects == nil {
		effects = "automation's default"
	}
	return fmt.Sprintf("%s (effects: %s)", state, effects)
}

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

func (r *Renderer) RenderPRScaffold(w io.Writer, report domain.PullRequestScaffoldReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	_, err := io.WriteString(w, report.Body)
	return err
}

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

func (r *Renderer) RenderDispatch(w io.Writer, report domain.DispatchReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}
	var b strings.Builder
	if report.OK {
		writeDispatch(&b, report)
	} else {
		writeRefusedDispatch(&b, report)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeRefusedDispatch(b *strings.Builder, report domain.DispatchReport) {
	fmt.Fprintf(b, "gh-preflight dispatch: %d finding(s)\n", len(report.Diagnostics))
	writeField(b, "  run", report.RunURL)
	if report.Watch {
		writeWatchResult(b, report)
	}
	writeDiagnostics(b, report.Diagnostics)
}

func writeDispatch(b *strings.Builder, report domain.DispatchReport) {
	action := "dispatched"
	if report.DryRun {
		action = "dry-run ok"
	}
	fmt.Fprintf(b, "gh-preflight dispatch: %s (%s)\n", action, joinSettings(
		setting{"workflow", report.Workflow},
		setting{"repo", report.Repo},
		setting{"ref", report.Ref},
		setting{"mode", report.Mode},
	))
	for _, name := range sortedMapKeys(report.Inputs) {
		fmt.Fprintf(b, "  input %s=%s\n", name, report.Inputs[name])
	}
	writeField(b, "  run", report.RunURL)
	switch {
	case report.Watch && report.DryRun:
		fmt.Fprintf(b, "  watch: enabled (%s)\n", joinSettings(
			setting{"timeout", report.WatchTimeout},
			setting{"interval", report.WatchInterval},
		))
	case report.Watch:
		writeWatchResult(b, report)
	}
}

func (r *Renderer) RenderPeers(w io.Writer, report domain.PeersReport, asJSON bool) error {
	if asJSON {
		return writeJSON(w, report)
	}

	var b strings.Builder
	b.WriteString(report.SummaryLine)
	b.WriteByte('\n')
	writeSection(&b, "Worktrees", report.Workspaces, worktreeLine)
	writeSection(&b, "Open PRs", report.OpenPRs, func(pr domain.PeerPR) string {
		draft := ""
		if pr.IsDraft {
			draft = " [draft]"
		}
		return fmt.Sprintf("%s#%d%s %s (branch: %s) %s", pr.Repo, pr.Number, draft, pr.Title, pr.HeadRefName, pr.URL)
	})
	writeSection(&b, fmt.Sprintf("Claimed Issues (%s)", report.ClaimLabel), report.ClaimedIssues, func(issue domain.PeerIssue) string {
		return fmt.Sprintf("%s#%d %s %s", issue.Repo, issue.Number, issue.Title, issue.URL)
	})
	writeSection(&b, fmt.Sprintf("Recent Branches (<%dm)", report.RecentWindowMinutes), report.RecentBranches, func(branch domain.RecentBranch) string {
		author := ""
		if branch.Author != "" {
			author = " by " + branch.Author
		}
		return fmt.Sprintf("%s:%s%s (%s)", branch.Repo, branch.Name, author, branch.CommittedDate)
	})
	writeSection(&b, "Unverified", report.Unverified, func(source domain.ProbeFailure) string {
		return source.Source + ": " + source.Reason
	})
	writeSection(&b, "Remediation", report.Remediations, func(fix string) string {
		return "fix: " + fix
	})

	_, err := io.WriteString(w, b.String())
	return err
}

func worktreeLine(ws domain.WorkspaceEntry) string {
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
	return fmt.Sprintf("[%s] %s%s (%s)", ws.Host, ws.Path, tag, state)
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
