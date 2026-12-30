package issue

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	CheckID = "issue-contract"

	RuleTitleEmpty              = "title-empty"
	RuleTitleConventionalPrefix = "title-conventional-prefix"
	RuleTitleNotVerbFirst       = "title-not-verb-first"
	RuleTitleForbiddenPrefix    = "title-forbidden-prefix"
	RuleTitlePatternMismatch    = "title-pattern-mismatch"
	RuleSectionMissing          = "section-missing"
	RuleSectionEmpty            = "section-empty"
	RuleDropdownInvalidOption   = "dropdown-invalid-option"
	RuleFieldUnknown            = "field-unknown"
	RuleFieldInvalidOption      = "field-invalid-option"
	RuleArtifactMissing         = "artifact-missing"
	RuleArtifactUnsupported     = "artifact-unsupported"
	RuleDuplicateItemID         = "duplicate-item-id"
	RuleEmptyItemID             = "empty-item-id"
	RuleUnknownIssueType        = "unknown-issue-type"
	RuleUnknownReference        = "unknown-reference"
	RuleSelfReference           = "self-reference"
	RuleDependencyCycle         = "dependency-cycle"
)

var (
	conventionalPrefixRegex = regexp.MustCompile(`(?i)^(?:feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert|security)(?:\([^)]+\))?!?:(?:\s|$)`)
	bracketPrefixRegex      = regexp.MustCompile(`^\s*\[[^\]]+\]`)
	fenceLineRegex          = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")
	whitespaceOnlyRegex     = regexp.MustCompile(`^\s*$`)
	headingLineRegex        = regexp.MustCompile(`^ {0,3}(#{1,6})\s+(.+?)\s*#*\s*$`)
	sectionBoundaryRegex    = regexp.MustCompile(`^ {0,3}(#{1,6})\s+\S`)
	noResponseRegex         = regexp.MustCompile(`(?i)^_?no response_?$`)
)

func LoadBodyContract(path string) (domain.IssueBodyContract, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.IssueBodyContract{}, fmt.Errorf("read issue body contract %q: %w", path, err)
	}
	var contract domain.IssueBodyContract
	if err := json.Unmarshal(raw, &contract); err != nil {
		return domain.IssueBodyContract{}, fmt.Errorf("parse issue body contract %q: %w", path, err)
	}
	if len(contract.Types) == 0 {
		return domain.IssueBodyContract{}, fmt.Errorf("issue body contract %q is missing a non-empty \"types\" map", path)
	}
	if err := resolveSections(&contract); err != nil {
		return domain.IssueBodyContract{}, fmt.Errorf("issue body contract %q: %w", path, err)
	}
	if _, err := buildIssueTypeIndex(contract); err != nil {
		return domain.IssueBodyContract{}, fmt.Errorf("issue body contract %q: %w", path, err)
	}
	return contract, nil
}

func resolveSections(contract *domain.IssueBodyContract) error {
	for _, id := range slices.Sorted(maps.Keys(contract.Sections)) {
		section := contract.Sections[id]
		if strings.TrimSpace(section.Heading) == "" {
			return fmt.Errorf("section %q has no heading", id)
		}
		switch section.RequiredFrom {
		case domain.RequiredFromFiling, domain.RequiredFromReady, domain.RequiredFromNever:
		default:
			return fmt.Errorf("section %q needs \"requiredFrom\" set to %q, %q or %q, not %q", id, domain.RequiredFromFiling, domain.RequiredFromReady, domain.RequiredFromNever, section.RequiredFrom)
		}
	}

	for _, name := range sortedIssueTypes(*contract) {
		spec := contract.Types[name]
		if spec.Fields != nil && spec.Sections != nil {
			return fmt.Errorf("type %q has both \"fields\" and \"sections\"; keep one", name)
		}
		if len(spec.Fields) == 0 && len(spec.Sections) == 0 {
			return fmt.Errorf("type %q has neither \"fields\" nor \"sections\", so it would check nothing", name)
		}
		for _, id := range spec.Sections {
			section, ok := contract.Sections[id]
			if !ok {
				return fmt.Errorf("type %q lists undefined section %q", name, id)
			}
			spec.Fields = append(spec.Fields, domain.IssueFieldSpec{
				ID:          id,
				Heading:     section.Heading,
				Kind:        section.Kind,
				Required:    section.RequiredFrom == domain.RequiredFromFiling,
				Description: section.Description,
				Placeholder: section.Placeholder,
				Options:     section.Options,
			})
		}
		spec.Sections = nil
		contract.Types[name] = spec
	}
	contract.Sections = nil
	return nil
}

func LoadFieldsContract(path string) ([]domain.OrgIssueField, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read issue fields contract %q: %w", path, err)
	}
	return ParseFieldsContract(raw)
}

type rawOrgFieldOption struct {
	ID   json.RawMessage `json:"id,omitempty"`
	Name string          `json:"name"`
}

type rawOrgField struct {
	ID       json.RawMessage     `json:"id,omitempty"`
	Name     string              `json:"name"`
	DataType string              `json:"data_type,omitempty"`
	DataTyp2 string              `json:"dataType,omitempty"`
	Type     string              `json:"type,omitempty"`
	Options  []rawOrgFieldOption `json:"options,omitempty"`
}

func ParseFieldsContract(raw []byte) ([]domain.OrgIssueField, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}

	var rawFields []rawOrgField
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &rawFields); err != nil {
			return nil, fmt.Errorf("parse issue fields array: %w", err)
		}
	} else {
		var wrapper struct {
			Fields []rawOrgField `json:"fields"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return nil, fmt.Errorf("parse issue fields object: %w", err)
		}
		rawFields = wrapper.Fields
	}

	out := make([]domain.OrgIssueField, 0, len(rawFields))
	for _, rf := range rawFields {
		dataType := rf.DataType
		if dataType == "" {
			dataType = rf.DataTyp2
		}
		if dataType == "" {
			dataType = rf.Type
		}
		opts := make([]domain.OrgIssueFieldOption, 0, len(rf.Options))
		for _, o := range rf.Options {
			opts = append(opts, domain.OrgIssueFieldOption{
				ID:   parseFlexibleInt64(o.ID),
				Name: strings.TrimSpace(o.Name),
			})
		}
		out = append(out, domain.OrgIssueField{
			ID:       parseFlexibleInt64(rf.ID),
			Name:     strings.TrimSpace(rf.Name),
			DataType: strings.TrimSpace(dataType),
			Options:  opts,
		})
	}
	return out, nil
}

func parseFlexibleInt64(raw json.RawMessage) int64 {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0
	}
	s = strings.Trim(s, `"`)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func ValidateIssue(
	issueType string,
	title string,
	titleProvided bool,
	body string,
	contract domain.IssueBodyContract,
) ([]domain.Diagnostic, error) {
	canonicalType, typeSpec, err := lookupIssueType(contract, issueType)
	if err != nil {
		return nil, err
	}

	var diags []domain.Diagnostic
	if titleProvided {
		titleDiags, err := ValidateTitle(title, contract.TitlePolicy)
		if err != nil {
			return nil, err
		}
		diags = append(diags, titleDiags...)
	}

	parsedLines := parseIssueLines(body)
	headingLevels := contract.HeadingLevels
	if len(headingLevels) == 0 {
		headingLevels = []int{2, 3}
	}
	emptyAnswer := contract.EmptyAnswer
	if strings.TrimSpace(emptyAnswer) == "" {
		emptyAnswer = "_No response_"
	}

	for _, field := range typeSpec.Fields {
		content, found := extractIssueSection(parsedLines, field.Heading, headingLevels)
		if !found || isBlankOrNoResponse(content, emptyAnswer) {
			if !field.Required {
				continue
			}
			if !found {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleSectionMissing,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf(`Missing required "## %s" section for issue type %q.`, field.Heading, canonicalType),
					Remediation: fmt.Sprintf(`Add a non-empty "## %s" section.`, field.Heading),
				})
			} else {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleSectionEmpty,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf(`Required "## %s" section is empty for issue type %q.`, field.Heading, canonicalType),
					Remediation: fmt.Sprintf(`Populate "## %s" with concrete content (not %q).`, field.Heading, emptyAnswer),
				})
			}
			continue
		}

		if strings.EqualFold(field.Kind, "dropdown") && len(field.Options) > 0 {
			if !containsExactOption(field.Options, content) {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleDropdownInvalidOption,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf(`"## %s" value %q is not one of: %s.`, field.Heading, content, strings.Join(field.Options, ", ")),
					Remediation: fmt.Sprintf(`Set "## %s" to one of: %s.`, field.Heading, strings.Join(field.Options, ", ")),
				})
			}
		}
	}

	domain.SortDiagnostics(diags)
	return diags, nil
}

func ValidateTitle(title string, policy *domain.IssueTitlePolicy) ([]domain.Diagnostic, error) {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleTitleEmpty,
				Severity:    domain.SeverityError,
				Message:     "Issue title must not be empty.",
				Remediation: "Provide a concise, plain verb-first issue title.",
			},
		}, nil
	}

	var diags []domain.Diagnostic

	forbidConv := true
	if policy != nil && policy.ForbidConventionalPrefix != nil {
		forbidConv = *policy.ForbidConventionalPrefix
	}
	if forbidConv && conventionalPrefixRegex.MatchString(trimmed) {
		diags = append(diags, domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        RuleTitleConventionalPrefix,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("Issue title %q uses a Conventional Commit prefix; use a plain verb-first title instead.", trimmed),
			Remediation: "Remove the `<type>:` prefix and start with a plain action verb (e.g. 'Add ...', 'Fix ...').",
		})
	}

	if policy != nil {
		if policy.RequireVerbFirst {
			firstRune := []rune(trimmed)[0]
			if bracketPrefixRegex.MatchString(trimmed) || !unicode.IsLetter(firstRune) {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleTitleNotVerbFirst,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Issue title %q must start with a plain verb without bracketed prefixes.", trimmed),
					Remediation: "Start the title directly with an action verb (e.g. 'Add ...', 'Fix ...', 'Update ...').",
				})
			}
		}
		diags = append(diags, forbiddenPrefixDiagnostics(trimmed, policy.ForbiddenPrefixes)...)
		if strings.TrimSpace(policy.Pattern) != "" {
			re, err := regexp.Compile(policy.Pattern)
			if err != nil {
				return nil, fmt.Errorf("invalid issue titlePolicy.pattern %q: %w", policy.Pattern, err)
			}
			if !re.MatchString(trimmed) {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleTitlePatternMismatch,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Issue title %q does not match required pattern %s.", trimmed, policy.Pattern),
					Remediation: "Update the issue title to satisfy the configured title pattern.",
				})
			}
		}
	}

	return diags, nil
}

func forbiddenPrefixDiagnostics(trimmed string, prefixes []string) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, prefix := range prefixes {
		p := strings.TrimSpace(prefix)
		if p != "" && strings.HasPrefix(strings.ToLower(trimmed), strings.ToLower(p)) {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleTitleForbiddenPrefix,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Issue title %q starts with forbidden prefix %q.", trimmed, p),
				Remediation: fmt.Sprintf("Remove the %q prefix from the issue title.", p),
			})
		}
	}
	return diags
}

func RenderSectionsBody(sections map[string]string, typeSpec domain.IssueTypeSpec) string {
	if len(sections) == 0 {
		return ""
	}
	byLower := make(map[string]string, len(sections))
	origKey := make(map[string]string, len(sections))
	for k, v := range sections {
		lk := strings.ToLower(strings.TrimSpace(k))
		byLower[lk] = v
		origKey[lk] = strings.TrimSpace(k)
	}

	used := make(map[string]bool)
	var parts []string

	for _, field := range typeSpec.Fields {
		idKey := strings.ToLower(strings.TrimSpace(field.ID))
		headKey := strings.ToLower(strings.TrimSpace(field.Heading))
		var val string
		var found bool
		if v, ok := byLower[headKey]; ok {
			val, found = v, true
			used[headKey] = true
		} else if v, ok := byLower[idKey]; ok {
			val, found = v, true
			used[idKey] = true
		}
		if found {
			parts = append(parts, fmt.Sprintf("## %s\n\n%s", field.Heading, strings.TrimSpace(val)))
		}
	}

	var extraKeys []string
	for lk := range byLower {
		if !used[lk] {
			extraKeys = append(extraKeys, lk)
		}
	}
	sort.Strings(extraKeys)
	for _, lk := range extraKeys {
		parts = append(parts, fmt.Sprintf("## %s\n\n%s", origKey[lk], strings.TrimSpace(byLower[lk])))
	}

	return strings.Join(parts, "\n\n") + "\n"
}

func ResolveFieldValues(requested []fieldKV, defs []domain.OrgIssueField) ([]domain.IssueFieldValue, []domain.Diagnostic) {
	if len(requested) == 0 {
		return nil, nil
	}
	byName := make(map[string]domain.OrgIssueField, len(defs))
	for _, d := range defs {
		byName[strings.ToLower(strings.TrimSpace(d.Name))] = d
	}

	resolved := make([]domain.IssueFieldValue, 0, len(requested))
	var diags []domain.Diagnostic

	for _, kv := range requested {
		def, exists := byName[strings.ToLower(strings.TrimSpace(kv.Name))]
		if !exists {
			if len(defs) > 0 {
				names := make([]string, 0, len(defs))
				for _, d := range defs {
					names = append(names, d.Name)
				}
				sort.Strings(names)
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleFieldUnknown,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Unknown org issue field %q (known: %s).", kv.Name, strings.Join(names, ", ")),
					Remediation: "Use one of the configured organization issue field names.",
				})
				continue
			}
			resolved = append(resolved, domain.IssueFieldValue{
				FieldName: kv.Name,
				Value:     kv.Value,
			})
			continue
		}

		val := kv.Value
		var optionID int64
		if len(def.Options) > 0 {
			matched := false
			for _, opt := range def.Options {
				if strings.EqualFold(opt.Name, kv.Value) || (opt.ID > 0 && strconv.FormatInt(opt.ID, 10) == kv.Value) {
					val = opt.Name
					optionID = opt.ID
					matched = true
					break
				}
			}
			if !matched {
				optNames := make([]string, 0, len(def.Options))
				for _, opt := range def.Options {
					optNames = append(optNames, opt.Name)
				}
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleFieldInvalidOption,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Invalid value %q for issue field %q (allowed: %s).", kv.Value, def.Name, strings.Join(optNames, ", ")),
					Remediation: fmt.Sprintf("Choose one of: %s.", strings.Join(optNames, ", ")),
				})
				continue
			}
		}

		resolved = append(resolved, domain.IssueFieldValue{
			FieldID:   def.ID,
			FieldName: def.Name,
			OptionID:  optionID,
			Value:     val,
		})
	}

	return resolved, diags
}

type fieldKV struct {
	Name  string
	Value string
}

type parsedLine struct {
	text    string
	inFence bool
}

type activeFence struct {
	char   byte
	length int
}

type lineScanState struct {
	commentOpen bool
	fence       *activeFence
	inlineTicks int
}

func parseIssueLines(text string) []parsedLine {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	parsed := make([]parsedLine, 0, len(lines))
	state := &lineScanState{}

	for lineIdx, line := range lines {
		if state.fence != nil {
			parsed = append(parsed, parsedLine{text: line, inFence: true})
			if isFenceClose(line, state.fence) {
				state.fence = nil
			}
			continue
		}
		if !state.commentOpen && state.inlineTicks == 0 {
			if opened := matchFenceOpen(line); opened != nil {
				state.fence = opened
				parsed = append(parsed, parsedLine{text: line, inFence: true})
				continue
			}
			if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
				parsed = append(parsed, parsedLine{text: line, inFence: false})
				continue
			}
		}
		parsed = append(parsed, parsedLine{
			text:    stripCommentsFromLine(line, lines, lineIdx, state),
			inFence: false,
		})
	}
	return parsed
}

func matchFenceOpen(line string) *activeFence {
	m := fenceLineRegex.FindStringSubmatch(line)
	if m == nil {
		return nil
	}
	if m[1][0] == '`' && strings.ContainsRune(m[2], '`') {
		return nil
	}
	return &activeFence{char: m[1][0], length: len(m[1])}
}

func isFenceClose(line string, fence *activeFence) bool {
	m := fenceLineRegex.FindStringSubmatch(line)
	return m != nil && m[1][0] == fence.char && len(m[1]) >= fence.length && whitespaceOnlyRegex.MatchString(m[2])
}

func stripCommentsFromLine(line string, lines []string, lineIdx int, state *lineScanState) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		if state.commentOpen {
			closeIdx := strings.Index(line[i:], "-->")
			if closeIdx == -1 {
				return b.String()
			}
			state.commentOpen = false
			i += closeIdx + 3
			continue
		}
		if line[i] == '`' {
			end := i + 1
			for end < len(line) && line[end] == '`' {
				end++
			}
			ticks := end - i
			if state.inlineTicks == 0 && hasClosingTickRun(lines, lineIdx, end, ticks) {
				state.inlineTicks = ticks
			} else if state.inlineTicks == ticks {
				state.inlineTicks = 0
			}
			b.WriteString(line[i:end])
			i = end
			continue
		}
		if state.inlineTicks == 0 && strings.HasPrefix(line[i:], "<!--") {
			state.commentOpen = true
			i += 4
			continue
		}
		b.WriteByte(line[i])
		i++
	}
	return b.String()
}

func hasClosingTickRun(lines []string, startLine int, startCol int, ticks int) bool {
	for li := startLine; li < len(lines); li++ {
		candidate := lines[li]
		if li > startLine && strings.TrimSpace(candidate) == "" {
			return false
		}
		col := 0
		if li == startLine {
			col = startCol
		}
		for i := col; i < len(candidate); {
			if candidate[i] != '`' {
				i++
				continue
			}
			end := i + 1
			for end < len(candidate) && candidate[end] == '`' {
				end++
			}
			if end-i == ticks {
				return true
			}
			i = end
		}
	}
	return false
}

func extractIssueSection(parsed []parsedLine, heading string, headingLevels []int) (string, bool) {
	allowed := make(map[int]bool, len(headingLevels))
	for _, lvl := range headingLevels {
		allowed[lvl] = true
	}
	target := strings.ToLower(strings.TrimSpace(heading))
	start := -1
	matchedDepth := 2

	for i, entry := range parsed {
		if entry.inFence {
			continue
		}
		m := headingLineRegex.FindStringSubmatch(entry.text)
		if m != nil && allowed[len(m[1])] && strings.ToLower(strings.TrimSpace(m[2])) == target {
			start = i
			matchedDepth = len(m[1])
			break
		}
	}
	if start == -1 {
		return "", false
	}

	end := len(parsed)
	for i := start + 1; i < len(parsed); i++ {
		if parsed[i].inFence {
			continue
		}
		m := sectionBoundaryRegex.FindStringSubmatch(parsed[i].text)
		if m != nil && len(m[1]) <= matchedDepth {
			end = i
			break
		}
	}

	sectionLines := make([]string, 0, end-start-1)
	for i := start + 1; i < end; i++ {
		sectionLines = append(sectionLines, parsed[i].text)
	}
	return strings.TrimSpace(strings.Join(sectionLines, "\n")), true
}

func isBlankOrNoResponse(content string, emptyAnswer string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return true
	}
	if strings.EqualFold(trimmed, strings.TrimSpace(emptyAnswer)) {
		return true
	}
	return noResponseRegex.MatchString(trimmed)
}

func containsExactOption(options []string, value string) bool {
	for _, opt := range options {
		if opt == value {
			return true
		}
	}
	return false
}

var errUnknownIssueType = errors.New("unknown issue type")

func normalizeIssueTypeToken(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func buildIssueTypeIndex(contract domain.IssueBodyContract) (map[string]string, error) {
	index := make(map[string]string, len(contract.Types)*3)
	for _, key := range sortedIssueTypes(contract) {
		if strings.TrimSpace(key) == "" {
			return nil, errors.New("issue type key must not be empty")
		}
		spec := contract.Types[key]
		for _, candidate := range []string{key, spec.Name, spec.NativeType} {
			trimmed := strings.TrimSpace(candidate)
			if trimmed == "" {
				continue
			}
			folded := normalizeIssueTypeToken(trimmed)
			if existing, exists := index[folded]; exists && existing != key {
				return nil, fmt.Errorf("ambiguous issue type %q: matches both %q and %q", trimmed, existing, key)
			}
			index[folded] = key
		}
	}
	return index, nil
}

func lookupIssueType(contract domain.IssueBodyContract, issueType string) (string, domain.IssueTypeSpec, error) {
	index, err := buildIssueTypeIndex(contract)
	if err != nil {
		return "", domain.IssueTypeSpec{}, err
	}
	canonicalKey, ok := index[normalizeIssueTypeToken(issueType)]
	if !ok {
		return "", domain.IssueTypeSpec{}, fmt.Errorf("%w %q; expected one of: %s", errUnknownIssueType, issueType, strings.Join(sortedIssueTypes(contract), ", "))
	}
	return canonicalKey, contract.Types[canonicalKey], nil
}

func sortedIssueTypes(contract domain.IssueBodyContract) []string {
	out := make([]string, 0, len(contract.Types))
	for k := range contract.Types {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
