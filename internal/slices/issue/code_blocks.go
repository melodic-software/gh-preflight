package issue

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	RuleCodeBlockLanguageMissing = "code-block-language-missing"
	RuleCodeBlockLineTooLong     = "code-block-line-too-long"
	RuleCodeBlockShellSyntax     = "code-block-shell-syntax"

	maxCodeLineLength = 80
)

var shellLanguages = []string{"sh", "bash", "dash", "shell", "shell-script"}

func ValidateCodeBlocks(ctx context.Context, body string, parser domain.ShellParser) ([]domain.Diagnostic, error) {
	var diags []domain.Diagnostic
	for _, block := range domain.FencedCodeBlocks(body) {
		if block.Language == "" {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleCodeBlockLanguageMissing,
				Severity:    domain.SeverityError,
				Line:        block.FenceLine,
				Message:     fmt.Sprintf("The code block at line %d of the body has no language.", block.FenceLine),
				Remediation: "Name the language after the opening fence, for example `sh`, `json` or `text`.",
			})
		}
		diags = append(diags, longLineDiagnostics(block)...)
		if !slices.Contains(shellLanguages, block.Language) {
			continue
		}
		syntaxErr, err := parser.ParseShell(ctx, strings.Join(block.Lines, "\n")+"\n")
		if err != nil {
			return nil, fmt.Errorf("check the shell code block at line %d of the body: %w", block.FenceLine, err)
		}
		if syntaxErr != nil {
			diags = append(diags, shellSyntaxDiagnostic(block, *syntaxErr))
		}
	}
	return diags, nil
}

func longLineDiagnostics(block domain.CodeBlock) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for i, text := range block.Lines {
		length := utf8.RuneCountInString(text)
		if length <= maxCodeLineLength {
			continue
		}
		line := block.FenceLine + 1 + i
		diags = append(diags, domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        RuleCodeBlockLineTooLong,
			Severity:    domain.SeverityInfo,
			Line:        line,
			Message:     fmt.Sprintf("Line %d of the body, in a code block, has %d characters; more than %d can need scrolling.", line, length, maxCodeLineLength),
			Remediation: "Break the line, in a shell command with a backslash at the end of the line.",
		})
	}
	return diags
}

func shellSyntaxDiagnostic(block domain.CodeBlock, syntaxErr domain.ShellSyntaxError) domain.Diagnostic {
	// Why: for an unclosed construct, bash names the line after the last one.
	line := block.FenceLine + min(syntaxErr.Line, len(block.Lines))
	return domain.Diagnostic{
		CheckID:     CheckID,
		Rule:        RuleCodeBlockShellSyntax,
		Severity:    domain.SeverityError,
		Line:        line,
		Message:     fmt.Sprintf("Shell syntax error at line %d of the body: %s", line, syntaxErr.Message),
		Remediation: "Correct the command. Quote a placeholder such as '<number>', and use the language `text` or `console` for text that is not a script.",
	}
}
