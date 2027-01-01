package domain

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain/markdown"
)

const (
	PRContractCheckID = "pr-contract"

	RuleTitleEmpty            = "title-empty"
	RuleTitleNotConventional  = "title-not-conventional"
	RuleSectionMissing        = "section-missing"
	RuleClosingKeywordMissing = "closing-keyword-missing"
	RuleNegatedClosingKeyword = "negated-closing-keyword"
	RuleDraftRefused          = "draft-refused"

	pullRequestSectionLevel = 2

	defaultIssueRefPattern = `(?:[\w.-]+/[\w.-]+)?#\d+`
)

var (
	clauseBoundaryPattern = regexp.MustCompile(`[.!?;,]`)
	clauseWordPattern     = regexp.MustCompile(`[A-Za-z][A-Za-z']*`)
	stemESEndingRegex     = regexp.MustCompile(`(?:x|ch|sh|ss|zz)$`)
	spaceRunRegex         = regexp.MustCompile(` +`)
)

type NegatedCloserMatch struct {
	Reference string
	Trigger   string
}

type LinkageAnalysis struct {
	HasClosing     bool
	HasNonClosing  bool
	HasNoIssue     bool
	NegatedMatches []NegatedCloserMatch
}

type PullRequestInput struct {
	Title string
	Body  string
}

func ValidatePullRequest(input PullRequestInput, contract PullRequestContract) ([]Diagnostic, error) {
	titleDiags, err := ValidatePRTitle(input.Title, contract.Title)
	if err != nil {
		return nil, err
	}
	bodyDiags, err := ValidatePRBody(input.Body, contract.Body)
	if err != nil {
		return nil, err
	}
	all := make([]Diagnostic, 0, len(titleDiags)+len(bodyDiags))
	all = append(all, titleDiags...)
	all = append(all, bodyDiags...)
	SortDiagnostics(all)
	return all, nil
}

func ValidatePRTitle(title string, contract TitleContract) ([]Diagnostic, error) {
	if contract.Mode == TitleModeOff {
		return nil, nil
	}
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return []Diagnostic{
			{
				CheckID:     PRContractCheckID,
				Rule:        RuleTitleEmpty,
				Severity:    SeverityError,
				Message:     "PR title must not be empty.",
				Remediation: "Provide a descriptive Conventional Commits title (e.g. feat: add preflight check).",
			},
		}, nil
	}

	pattern, err := buildTitlePattern(contract)
	if err != nil {
		return nil, err
	}
	if pattern.MatchString(trimmed) {
		return nil, nil
	}

	if contract.CustomPattern != "" {
		return []Diagnostic{
			{
				CheckID:     PRContractCheckID,
				Rule:        RuleTitleNotConventional,
				Severity:    SeverityError,
				Message:     fmt.Sprintf("PR title must match repository title pattern: %s.", contract.CustomPattern),
				Remediation: "Update the PR title to match the configured repository pattern.",
			},
		}, nil
	}

	allowed := strings.Join(contract.AllowedTypes, ", ")
	msg := fmt.Sprintf(`PR title must follow Conventional Commits with an allowed type (%s).`, allowed)
	if contract.AcceptsRevert {
		msg = fmt.Sprintf(`PR title must follow Conventional Commits with an allowed type (%s) or Revert "...".`, allowed)
	}
	return []Diagnostic{
		{
			CheckID:     PRContractCheckID,
			Rule:        RuleTitleNotConventional,
			Severity:    SeverityError,
			Message:     msg,
			Remediation: fmt.Sprintf("Use `<type>(<scope>): <summary>` with one of: %s.", allowed),
		},
	}, nil
}

func ValidatePRBody(body string, contract BodyContract) ([]Diagnostic, error) {
	document := markdown.Parse(body)
	visible := document.Without(markdown.Comment, markdown.FoldTag)
	if contract.closesAtTheEnd() {
		closingRe, err := buildClosingKeywordPattern(contract.ClosingKeywords, contract.issueRef())
		if err != nil {
			return nil, err
		}
		visible = visible.WithoutLastLines(func(line string) bool {
			return strings.Trim(closingRe.ReplaceAllString(line, ""), " \t,.-*+") == ""
		})
	}
	diags := validateSections(document, visible, contract)
	if contract.LinkageMode == LinkModeOff {
		return diags, nil
	}

	analysis, err := AnalyzeRenderedBodyLinkage(withoutCode(document).String(), contract)
	if err != nil {
		return nil, err
	}
	problem, fix := adviseOnNegation(contract.NonClosingMarkers)
	for _, neg := range analysis.NegatedMatches {
		diags = append(diags, Diagnostic{
			CheckID:     PRContractCheckID,
			Rule:        RuleNegatedClosingKeyword,
			Severity:    SeverityError,
			Message:     fmt.Sprintf(`Negated closing reference "%s" (trigger "%s"); %s`, neg.Reference, neg.Trigger, problem),
			Remediation: fix,
		})
	}
	if contract.requiresLinkage() && !analysis.HasClosing && !analysis.HasNonClosing && !analysis.HasNoIssue {
		diags = append(diags, missingLinkage(contract))
	}
	return diags, nil
}

func (c BodyContract) issueRef() string {
	return cmp.Or(strings.TrimSpace(c.IssueRefPattern), defaultIssueRefPattern)
}

func (c BodyContract) requiresLinkage() bool {
	return len(c.NonClosingMarkers) > 0 || len(c.NoIssueMarkers) > 0
}

func (c BodyContract) closesAtTheEnd() bool {
	return c.LinkageMode != LinkModeOff && !c.requiresLinkage() && len(c.ClosingKeywords) > 0
}

func adviseOnNegation(nonClosingMarkers []string) (problem, fix string) {
	if len(nonClosingMarkers) == 0 {
		return "GitHub closes the issue anyway.", "Remove the closing keyword, or remove the negation if the pull request closes the issue."
	}
	forms := make([]string, 0, len(nonClosingMarkers))
	for _, marker := range nonClosingMarkers {
		forms = append(forms, fmt.Sprintf("`%s: #N`", marker))
	}
	return fmt.Sprintf("use a non-closing marker (%s: #N) instead.", nonClosingMarkers[0]),
		fmt.Sprintf("Replace the negated closing keyword with %s.", joinAlternatives(forms))
}

func missingLinkage(contract BodyContract) Diagnostic {
	message := fmt.Sprintf("Missing a native closing keyword (%s #N)", strings.Join(contract.ClosingKeywords, "/"))
	var options []string
	if len(contract.ClosingKeywords) > 0 {
		options = append(options, fmt.Sprintf("a closing keyword (e.g. %s #123)", contract.ClosingKeywords[0]))
	}
	if len(contract.NonClosingMarkers) > 0 {
		message += fmt.Sprintf(" or non-closing marker (%s: #N)", strings.Join(contract.NonClosingMarkers, ": #N/"))
		options = append(options, fmt.Sprintf("a non-closing marker (e.g. %s: #123)", contract.NonClosingMarkers[0]))
	}
	message += "."
	if len(contract.NoIssueMarkers) > 0 {
		message += fmt.Sprintf(` If this PR closes no GitHub issue, state "%s" in the body instead.`, contract.NoIssueMarkers[0])
		options = append(options, fmt.Sprintf("%q", contract.NoIssueMarkers[0]))
	}
	severity := SeverityError
	if contract.LinkageMode == LinkModeAdvisory {
		severity = SeverityWarning
	}
	return Diagnostic{
		CheckID:     PRContractCheckID,
		Rule:        RuleClosingKeywordMissing,
		Severity:    severity,
		Message:     message,
		Remediation: fmt.Sprintf("Add %s.", joinAlternatives(options)),
	}
}

func AnalyzeRenderedBodyLinkage(rendered string, contract BodyContract) (LinkageAnalysis, error) {
	issueRef := contract.issueRef()
	closingRe, err := buildClosingKeywordPattern(contract.ClosingKeywords, issueRef)
	if err != nil {
		return LinkageAnalysis{}, err
	}
	nonClosingRe, err := buildNonClosingMarkerPattern(contract.NonClosingMarkers, issueRef)
	if err != nil {
		return LinkageAnalysis{}, err
	}
	noIssueRe, err := buildNoIssuePattern(contract.NoIssueMarkers)
	if err != nil {
		return LinkageAnalysis{}, err
	}

	result := LinkageAnalysis{
		HasNonClosing: nonClosingRe != nil && nonClosingRe.MatchString(rendered),
		HasNoIssue:    noIssueRe != nil && noIssueRe.MatchString(rendered),
	}
	if closingRe != nil {
		negation := normalizeNegationConfig(contract.NegatedClosers)
		for _, line := range strings.Split(rendered, "\n") {
			result.addClosingReferences(line, closingRe, negation)
		}
	}
	return result, nil
}

func (a *LinkageAnalysis) addClosingReferences(line string, closingRe *regexp.Regexp, negation normalizedNegation) {
	for _, match := range closingRe.FindAllStringIndex(line, -1) {
		start, end := match[0], match[1]
		if end < len(line) && isWordByte(line[end]) {
			continue
		}
		trigger := negation.triggerBefore(line[:start])
		if trigger == "" {
			a.HasClosing = true
			continue
		}
		a.NegatedMatches = append(a.NegatedMatches, NegatedCloserMatch{Reference: line[start:end], Trigger: trigger})
	}
}

func (n normalizedNegation) triggerBefore(text string) string {
	clauses := clauseBoundaryPattern.Split(strings.ReplaceAll(text, "\u2019", "'"), -1)
	words := clauseWordPattern.FindAllString(clauses[len(clauses)-1], -1)
	return findNegationTrigger(words[max(0, len(words)-n.wordWindow):], n)
}

func ScaffoldPRBody(contract BodyContract) string {
	var parts []string
	if contract.LinkageMode != LinkModeOff && !contract.closesAtTheEnd() {
		parts = append(parts, formatLinkageHint(contract))
	}
	for _, section := range contract.RequiredSections {
		parts = append(parts, contract.scaffoldSection(section, contract.SectionGuidance[section]))
	}
	if len(contract.SectionLines) > 0 {
		for _, section := range contract.OptionalSections {
			guidance := "Optional: delete this section if not used. " + contract.OptionalSectionGuidance[section]
			parts = append(parts, contract.scaffoldSection(section, guidance))
		}
	}
	if contract.closesAtTheEnd() {
		parts = append(parts, fmt.Sprintf("<!-- Last line, only if this closes an issue: %s #N -->\n", contract.ClosingKeywords[0]))
	}
	return strings.Join(parts, "\n")
}

func (c BodyContract) scaffoldSection(section, guidance string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\n", section)
	if guidance = strings.TrimSpace(guidance); guidance != "" {
		writeGuidanceComment(&b, guidance)
		b.WriteByte('\n')
	}
	for _, line := range c.linesOf(section) {
		instruction := strings.Join(strings.Fields(line.Description), " ")
		if line.Missing != "" {
			instruction = strings.TrimSpace(fmt.Sprintf("%s If it is missing: %q.", instruction, line.Missing))
		}
		var shown []string
		if line.Label != "" {
			shown = append(shown, formatLabel(line.Label))
		}
		if instruction != "" {
			shown = append(shown, "<!-- "+instruction+" -->")
		}
		fmt.Fprintf(&b, "%s\n\n", strings.Join(shown, " "))
	}
	return b.String()
}

func (c BodyContract) linesOf(section string) []SectionLine {
	for name, lines := range c.SectionLines {
		if strings.EqualFold(name, section) {
			return lines
		}
	}
	return nil
}

func formatLinkageHint(contract BodyContract) string {
	var parts []string
	if len(contract.ClosingKeywords) > 0 {
		parts = append(parts, fmt.Sprintf("%s #N", contract.ClosingKeywords[0]))
	}
	if len(contract.NonClosingMarkers) > 0 {
		parts = append(parts, fmt.Sprintf("%s: #N", contract.NonClosingMarkers[0]))
	}
	if len(contract.NoIssueMarkers) > 0 {
		parts = append(parts, fmt.Sprintf("%q", contract.NoIssueMarkers[0]))
	}
	return fmt.Sprintf("<!-- First line: %s -->\n", strings.Join(parts, ", "))
}

func writeGuidanceComment(b *strings.Builder, guidance string) {
	lines := strings.Split(strings.ReplaceAll(guidance, "\r\n", "\n"), "\n")
	if len(lines) == 1 {
		fmt.Fprintf(b, "<!-- %s -->\n", strings.TrimSpace(lines[0]))
		return
	}
	b.WriteString("<!--\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			b.WriteByte('\n')
			continue
		}
		fmt.Fprintf(b, "%s\n", trimmed)
	}
	b.WriteString("-->\n")
}

func buildTitlePattern(contract TitleContract) (*regexp.Regexp, error) {
	if contract.CustomPattern != "" {
		compiled, err := regexp.Compile(contract.CustomPattern)
		if err != nil {
			return nil, fmt.Errorf("invalid custom title pattern %q: %w", contract.CustomPattern, err)
		}
		return compiled, nil
	}
	types := make([]string, 0, len(contract.AllowedTypes))
	for _, t := range contract.AllowedTypes {
		types = append(types, regexp.QuoteMeta(t))
	}
	scope := `(?:\([^)]+\))?`
	if contract.RequireScope {
		scope = `\([^)]+\)`
	}
	var expr string
	if contract.AcceptsRevert {
		expr = fmt.Sprintf(`^(?:(?:%s)%s!?: +\S.*|Revert "[^\s"].*)$`, strings.Join(types, "|"), scope)
	} else {
		expr = fmt.Sprintf(`^(?:%s)%s!?: +\S.*$`, strings.Join(types, "|"), scope)
	}
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("failed to compile title pattern: %w", err)
	}
	return compiled, nil
}

func validateSections(document *markdown.Document, visible markdown.View, contract BodyContract) []Diagnostic {
	check := func(section markdown.Section, heading, aliasHint string, optional bool) []Diagnostic {
		return ValidateSection(document, visible, section, SectionRules{
			CheckID:       PRContractCheckID,
			Heading:       heading,
			MessageEnd:    aliasHint,
			Optional:      optional,
			Lines:         contract.linesOf(heading),
			IsPlaceholder: contract.isPlaceholder,
		})
	}

	var diags []Diagnostic
	headings := withoutCode(document)
	for _, heading := range contract.RequiredSections {
		aliases := acceptedAliases(heading, contract)
		hint := aliasHint(aliases)
		section, found := contract.findSection(headings, visible, append([]string{heading}, aliases...))
		if !found {
			diags = append(diags, Diagnostic{
				CheckID:     PRContractCheckID,
				Rule:        RuleSectionMissing,
				Severity:    SeverityError,
				Message:     fmt.Sprintf(`Missing a "## %s" section%s.`, heading, hint),
				Remediation: fmt.Sprintf(`Add a non-empty "## %s" section to the PR body%s.`, heading, hint),
			})
			continue
		}
		diags = append(diags, check(section, heading, hint, false)...)
	}
	for _, heading := range contract.OptionalSections {
		if section, found := headings.Section(heading, pullRequestSectionLevel); found {
			diags = append(diags, check(section, heading, "", true)...)
		}
	}
	return diags
}

func (c BodyContract) isPlaceholder(text string) bool {
	return len(c.SectionLines) > 0 && IsPlaceholder(text)
}

func (c BodyContract) findSection(headings, visible markdown.View, accepted []string) (first markdown.Section, found bool) {
	for _, heading := range accepted {
		section, ok := headings.Section(heading, pullRequestSectionLevel)
		if !ok {
			continue
		}
		if text := visible.SectionText(section); text != "" && !c.isPlaceholder(text) {
			return section, true
		}
		if !found {
			first, found = section, true
		}
	}
	return first, found
}

func acceptedAliases(section string, contract BodyContract) []string {
	var accepted []string
	for canonical, aliases := range contract.SectionAliases {
		if !strings.EqualFold(canonical, section) {
			continue
		}
		for _, alias := range aliases {
			if !ContainsHeading(contract.RequiredSections, alias) && !ContainsHeading(contract.OptionalSections, alias) {
				accepted = append(accepted, alias)
			}
		}
	}
	return accepted
}

func ContainsHeading(headings []string, target string) bool {
	for _, heading := range headings {
		if strings.EqualFold(heading, target) {
			return true
		}
	}
	return false
}

func aliasHint(aliases []string) string {
	if len(aliases) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		quoted = append(quoted, fmt.Sprintf(`"## %s"`, alias))
	}
	return fmt.Sprintf(" (accepted aliases: %s)", strings.Join(quoted, ", "))
}

func buildClosingKeywordPattern(keywords []string, issueRef string) (*regexp.Regexp, error) {
	if len(keywords) == 0 {
		return nil, nil
	}
	alts := make([]string, 0, len(keywords))
	for _, kw := range keywords {
		lower := strings.ToLower(kw)
		switch {
		case strings.HasSuffix(lower, "es"):
			stem := lower[:len(lower)-2]
			ending := "e[sd]?"
			if stemESEndingRegex.MatchString(stem) {
				ending = "(?:e[sd])?"
			}
			alts = append(alts, regexp.QuoteMeta(stem)+ending)
		case strings.HasSuffix(lower, "s"):
			alts = append(alts, regexp.QuoteMeta(lower[:len(lower)-1])+"[sd]?")
		default:
			alts = append(alts, regexp.QuoteMeta(lower)+"(?:e[sd]?|s)?")
		}
	}
	expr := fmt.Sprintf(`(?i)\b(?:%s)[ \t]*:?[ \t]*(?:%s)`, strings.Join(alts, "|"), issueRef)
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid closing keyword / issueRef pattern: %w", err)
	}
	return compiled, nil
}

func buildNonClosingMarkerPattern(markers []string, issueRef string) (*regexp.Regexp, error) {
	if len(markers) == 0 {
		return nil, nil
	}
	alts := make([]string, 0, len(markers))
	for _, m := range markers {
		escaped := regexp.QuoteMeta(m)
		alts = append(alts, spaceRunRegex.ReplaceAllString(escaped, `[ \t]+`))
	}
	expr := fmt.Sprintf(`(?im)^[ \t]*(?:[-*+][ \t]+)?(?:%s):[ \t]*(?:%s)[ \t\r]*$`, strings.Join(alts, "|"), issueRef)
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid non-closing marker pattern: %w", err)
	}
	return compiled, nil
}

func buildNoIssuePattern(markers []string) (*regexp.Regexp, error) {
	if len(markers) == 0 {
		return nil, nil
	}
	alts := make([]string, 0, len(markers))
	for _, m := range markers {
		alts = append(alts, regexp.QuoteMeta(m))
	}
	expr := fmt.Sprintf(`(?i)\b(?:%s)\b`, strings.Join(alts, "|"))
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid no-issue marker pattern: %w", err)
	}
	return compiled, nil
}

type normalizedNegation struct {
	triggerWords    map[string]struct{}
	triggerSuffixes []string
	affirmative     []string
	wordWindow      int
}

func normalizeNegationConfig(cfg NegatedCloserContract) normalizedNegation {
	words := make(map[string]struct{}, len(cfg.TriggerWords))
	for _, w := range cfg.TriggerWords {
		words[strings.ToLower(w)] = struct{}{}
	}
	suffixes := make([]string, 0, len(cfg.TriggerSuffixes))
	for _, s := range cfg.TriggerSuffixes {
		suffixes = append(suffixes, strings.ToLower(s))
	}
	affirmative := make([]string, 0, len(cfg.AffirmativePhrases))
	for _, p := range cfg.AffirmativePhrases {
		affirmative = append(affirmative, strings.ToLower(p))
	}
	window := cfg.WordWindow
	if window <= 0 {
		window = DefaultNegatedWordWindow
	}
	return normalizedNegation{
		triggerWords:    words,
		triggerSuffixes: suffixes,
		affirmative:     affirmative,
		wordWindow:      window,
	}
}

func findNegationTrigger(words []string, cfg normalizedNegation) string {
	for i := 0; i < len(words); i++ {
		lower := strings.ToLower(words[i])
		if i+1 < len(words) {
			pair := lower + " " + strings.ToLower(words[i+1])
			if containsString(cfg.affirmative, pair) {
				i++
				continue
			}
		}
		if _, found := cfg.triggerWords[lower]; found {
			return words[i]
		}
		for _, suffix := range cfg.triggerSuffixes {
			if strings.HasSuffix(lower, suffix) {
				return words[i]
			}
		}
	}
	return ""
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
