package prcontract

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// Diagnostic check and rule identifiers for PR contract validation.
const (
	CheckID = "pr-contract"

	RuleTitleEmpty            = "title-empty"
	RuleTitleNotConventional  = "title-not-conventional"
	RuleSectionMissing        = "section-missing"
	RuleSectionEmpty          = "section-empty"
	RuleClosingKeywordMissing = "closing-keyword-missing"
	RuleNegatedClosingKeyword = "negated-closing-keyword"
	RuleDraftRefused          = "draft-refused"

	defaultIssueRefPattern = `(?:[\w.-]+/[\w.-]+)?#\d+`
)

var (
	clauseBoundaryPattern = regexp.MustCompile(`[.!?;,]`)
	clauseWordPattern     = regexp.MustCompile(`[A-Za-z][A-Za-z']*`)
	sectionBoundaryRegex  = regexp.MustCompile(`^#{1,2}\s+\S`)
	stemESEndingRegex     = regexp.MustCompile(`(?:x|ch|sh|ss|zz)$`)
	spaceRunRegex         = regexp.MustCompile(` +`)
)

// NegatedCloserMatch captures a closing keyword negated in the same clause.
type NegatedCloserMatch struct {
	Reference string
	Trigger   string
}

// LinkageAnalysis summarizes issue linkage signals found in a rendered PR body.
type LinkageAnalysis struct {
	HasClosing     bool
	HasNonClosing  bool
	HasNoIssue     bool
	NegatedMatches []NegatedCloserMatch
}

// Input holds the PR title and body to validate.
type Input struct {
	Title string
	Body  string
}

// Validate checks PR title and body against the effective PullRequestContract.
func Validate(input Input, contract domain.PullRequestContract) ([]domain.Diagnostic, error) {
	titleDiags, err := ValidateTitle(input.Title, contract.Title)
	if err != nil {
		return nil, err
	}
	bodyDiags, err := ValidateBody(input.Body, contract.Body)
	if err != nil {
		return nil, err
	}
	all := make([]domain.Diagnostic, 0, len(titleDiags)+len(bodyDiags))
	all = append(all, titleDiags...)
	all = append(all, bodyDiags...)
	domain.SortDiagnostics(all)
	return all, nil
}

// ValidateTitle validates a PR title against TitleContract.
func ValidateTitle(title string, contract domain.TitleContract) ([]domain.Diagnostic, error) {
	if contract.Mode == domain.TitleModeOff {
		return nil, nil
	}
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleTitleEmpty,
				Severity:    domain.SeverityError,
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
		return []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleTitleNotConventional,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("PR title must match repository title pattern: %s.", contract.CustomPattern),
				Remediation: "Update the PR title to match the configured repository pattern.",
			},
		}, nil
	}

	allowed := strings.Join(contract.AllowedTypes, ", ")
	return []domain.Diagnostic{
		{
			CheckID:     CheckID,
			Rule:        RuleTitleNotConventional,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf(`PR title must follow Conventional Commits with an allowed type (%s) or Revert "...".`, allowed),
			Remediation: fmt.Sprintf("Use `<type>(<scope>): <summary>` with one of: %s.", allowed),
		},
	}, nil
}

// ValidateBody validates PR body sections, issue linkage, and negated closing keywords.
func ValidateBody(body string, contract domain.BodyContract) ([]domain.Diagnostic, error) {
	rendered := domain.MaskNonRendered(body)
	var diags []domain.Diagnostic

	diags = append(diags, validateSections(rendered, body, contract)...)

	if contract.LinkageMode != domain.LinkModeOff {
		analysis, err := AnalyzeRenderedBodyLinkage(rendered, contract)
		if err != nil {
			return nil, err
		}

		for _, neg := range analysis.NegatedMatches {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleNegatedClosingKeyword,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf(`Negated closing reference "%s" (trigger "%s"); use a non-closing marker (Refs: #N) instead.`, neg.Reference, neg.Trigger),
				Remediation: "Replace the negated closing keyword with `Refs: #N` or `Relates to: #N`.",
			})
		}

		if !analysis.HasClosing && !analysis.HasNonClosing && !analysis.HasNoIssue {
			keywords := strings.Join(contract.ClosingKeywords, "/")
			nonClosing := make([]string, 0, len(contract.NonClosingMarkers))
			for _, m := range contract.NonClosingMarkers {
				nonClosing = append(nonClosing, m+": #N")
			}
			nonClosingHint := ""
			if len(nonClosing) > 0 {
				nonClosingHint = fmt.Sprintf(" or non-closing marker (%s)", strings.Join(nonClosing, "/"))
			}
			escapeMarker := "No related issue"
			if len(contract.NoIssueMarkers) > 0 {
				escapeMarker = contract.NoIssueMarkers[0]
			}
			missingSeverity := domain.SeverityError
			if contract.LinkageMode == domain.LinkModeAdvisory {
				missingSeverity = domain.SeverityWarning
			}
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleClosingKeywordMissing,
				Severity:    missingSeverity,
				Message:     fmt.Sprintf(`Missing a native closing keyword (%s #N)%s. If this PR closes no GitHub issue, state "%s" in the body instead.`, keywords, nonClosingHint, escapeMarker),
				Remediation: fmt.Sprintf(`Add a closing keyword (e.g. Closes #123), a non-closing marker (e.g. Refs: #123), or "%s".`, escapeMarker),
			})
		}
	}

	return diags, nil
}

// AnalyzeRenderedBodyLinkage inspects already-masked PR body text for linkage signals.
func AnalyzeRenderedBodyLinkage(rendered string, contract domain.BodyContract) (LinkageAnalysis, error) {
	issueRef := defaultIssueRefPattern
	if strings.TrimSpace(contract.IssueRefPattern) != "" {
		issueRef = strings.TrimSpace(contract.IssueRefPattern)
	}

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

	negConfig := normalizeNegationConfig(contract.NegatedClosers)
	result := LinkageAnalysis{}

	if closingRe != nil {
		for _, line := range strings.Split(rendered, "\n") {
			indices := closingRe.FindAllStringIndex(line, -1)
			for _, idx := range indices {
				start, end := idx[0], idx[1]
				if end < len(line) && isWordByte(line[end]) {
					continue
				}
				before := strings.ReplaceAll(line[:start], "\u2019", "'")
				clauses := clauseBoundaryPattern.Split(before, -1)
				clause := ""
				if len(clauses) > 0 {
					clause = clauses[len(clauses)-1]
				}
				words := clauseWordPattern.FindAllString(clause, -1)
				if len(words) > negConfig.wordWindow {
					words = words[len(words)-negConfig.wordWindow:]
				}
				trigger := findNegationTrigger(words, negConfig)
				if trigger == "" {
					result.HasClosing = true
				} else {
					result.NegatedMatches = append(result.NegatedMatches, NegatedCloserMatch{
						Reference: line[start:end],
						Trigger:   trigger,
					})
				}
			}
		}
	}

	if nonClosingRe != nil {
		result.HasNonClosing = nonClosingRe.MatchString(rendered)
	}
	if noIssueRe != nil {
		result.HasNoIssue = noIssueRe.MatchString(rendered)
	}
	return result, nil
}

func buildTitlePattern(contract domain.TitleContract) (*regexp.Regexp, error) {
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
	expr := fmt.Sprintf(`^(?:(?:%s)%s!?: +\S.*|Revert "[^\s"].*)$`, strings.Join(types, "|"), scope)
	compiled, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("failed to compile title pattern: %w", err)
	}
	return compiled, nil
}

func validateSections(rendered string, rawBody string, contract domain.BodyContract) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, section := range contract.RequiredSections {
		content, found := extractSection(rendered, rawBody, section)
		if !found {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleSectionMissing,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf(`Missing a "## %s" section.`, section),
				Remediation: fmt.Sprintf(`Add a non-empty "## %s" section to the PR body.`, section),
			})
		} else if content == "" {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleSectionEmpty,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf(`The "## %s" section is empty.`, section),
				Remediation: fmt.Sprintf(`Fill in the "## %s" section before opening the PR.`, section),
			})
		}
	}
	for _, section := range contract.OptionalSections {
		content, found := extractSection(rendered, rawBody, section)
		if found && content == "" {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleSectionEmpty,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf(`The "## %s" section is empty.`, section),
				Remediation: fmt.Sprintf(`Either populate "## %s" or omit the optional section.`, section),
			})
		}
	}
	return diags
}

var htmlCommentBlockRegex = regexp.MustCompile(`(?s)<!--.*?-->`)

func extractSection(rendered string, rawBody string, heading string) (string, bool) {
	headingRe := regexp.MustCompile(`(?i)^##\s+` + regexp.QuoteMeta(heading) + `$`)
	renderedLines := strings.Split(rendered, "\n")
	rawLines := strings.Split(strings.ReplaceAll(rawBody, "\r\n", "\n"), "\n")

	start := -1
	for i, line := range renderedLines {
		if headingRe.MatchString(strings.TrimSpace(line)) {
			start = i
			break
		}
	}
	if start == -1 {
		return "", false
	}
	end := len(renderedLines)
	for i := start + 1; i < len(renderedLines); i++ {
		if sectionBoundaryRegex.MatchString(strings.TrimSpace(renderedLines[i])) {
			end = i
			break
		}
	}
	renderedContent := strings.TrimSpace(strings.Join(renderedLines[start+1:end], "\n"))
	if renderedContent != "" {
		return renderedContent, true
	}
	// Preserve visible code blocks or inline code as non-empty section content while
	// still treating HTML-comment-only sections as empty.
	if end <= len(rawLines) {
		rawSlice := strings.Join(rawLines[start+1:end], "\n")
		withoutComments := htmlCommentBlockRegex.ReplaceAllString(rawSlice, "")
		if idx := strings.Index(withoutComments, "<!--"); idx != -1 {
			withoutComments = withoutComments[:idx]
		}
		return strings.TrimSpace(withoutComments), true
	}
	return "", true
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

func normalizeNegationConfig(cfg domain.NegatedCloserContract) normalizedNegation {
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
		window = domain.DefaultNegatedWordWindow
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
