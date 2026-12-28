package stdtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	jsonSyntaxCheckID     = "json-syntax"
	jsonSyntaxInvalidRule = "invalid-json"
	jsonSyntaxRemediation = "Correct the file so that it holds exactly one strict JSON value, without comments or trailing commas."
	jsonWhitespace        = " \t\r\n"
	utf8BOM               = "\xEF\xBB\xBF"
)

var jsonSyntaxGlobs = []string{"**/*.json"}

type JSONSyntaxProvider struct{}

func NewJSONSyntaxProvider() *JSONSyntaxProvider {
	return &JSONSyntaxProvider{}
}

func (p *JSONSyntaxProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        jsonSyntaxCheckID,
		Summary:   "Checks that JSON files hold exactly one valid JSON value",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"config"},
		FileGlobs: slices.Clone(jsonSyntaxGlobs),
		Trusted:   true,
		Source:    "built-in",
	}
}

func (p *JSONSyntaxProvider) MatchFiles(files []string) []string {
	return FilterExcludedGlobs(domain.MatchGlobs(files, jsonSyntaxGlobs), []string{scannerSkippedDirs})
}

func (p *JSONSyntaxProvider) Probe(_ context.Context, repo domain.RepoContext) domain.CapabilityProbe {
	if isRunCheckDisabled(repo.Checks.StaticAnalysisTool(jsonSyntaxCheckID).Enabled) {
		return domain.CapabilityProbe{Reason: disabledByAutomationNote}
	}
	return domain.CapabilityProbe{Available: true}
}

func (p *JSONSyntaxProvider) Run(ctx context.Context, files []string, repo domain.RepoContext) ([]domain.Diagnostic, error) {
	policy := repo.Checks.StaticAnalysisTool(jsonSyntaxCheckID)
	exclusions := compileExclusions(policy.Exclude)
	var diags []domain.Diagnostic
	for _, file := range exclusions.scannableFiles(repo.RepoRoot, files) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content, err := os.ReadFile(filepath.Join(repo.RepoRoot, filepath.FromSlash(file)))
		if err != nil {
			return nil, err
		}
		content = bytes.TrimPrefix(content, []byte(utf8BOM))
		fault := findJSONFault(content)
		if fault == nil || exclusions.matches(file, jsonSyntaxInvalidRule) {
			continue
		}
		line, column := textPosition(content, fault.offset)
		diags = append(diags, domain.Diagnostic{
			CheckID:     jsonSyntaxCheckID,
			Rule:        jsonSyntaxInvalidRule,
			Severity:    findingSeverity(policy),
			File:        file,
			Line:        line,
			Column:      column,
			Message:     fault.message,
			Remediation: jsonSyntaxRemediation,
		})
	}
	return diags, nil
}

type jsonFault struct {
	offset  int
	message string
}

func findJSONFault(content []byte) *jsonFault {
	dec := json.NewDecoder(bytes.NewReader(content))
	var value json.RawMessage
	if err := dec.Decode(&value); err != nil {
		return decodeFault(content, err)
	}
	rootEnd := int(dec.InputOffset())
	if err := dec.Decode(&value); errors.Is(err, io.EOF) {
		return nil
	}
	extraText := bytes.TrimLeft(content[rootEnd:], jsonWhitespace)
	first, _ := utf8.DecodeRune(extraText)
	return &jsonFault{
		offset:  len(content) - len(extraText),
		message: fmt.Sprintf("unexpected %q after the root JSON value", first),
	}
}

func decodeFault(content []byte, err error) *jsonFault {
	if syntax, ok := errors.AsType[*json.SyntaxError](err); ok {
		bytesReadThroughFault := int(syntax.Offset)
		return &jsonFault{offset: max(bytesReadThroughFault-1, 0), message: syntax.Error()}
	}
	end := len(bytes.TrimRight(content, jsonWhitespace))
	if errors.Is(err, io.EOF) {
		return &jsonFault{offset: end, message: "file is empty, expected a JSON value"}
	}
	return &jsonFault{offset: end, message: "unexpected end of JSON input"}
}

func textPosition(content []byte, offset int) (line, column int) {
	for offset > 0 && offset < len(content) && !utf8.RuneStart(content[offset]) {
		offset--
	}
	before := content[:min(offset, len(content))]
	lineStart := bytes.LastIndexByte(before, '\n') + 1
	return bytes.Count(before, []byte("\n")) + 1, utf8.RuneCount(before[lineStart:]) + 1
}
