package stdtools

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	tombiBinary        = domain.TombiCheckID
	tombiGlob          = "**/*.toml"
	tombiLint          = "lint"
	tombiOfflineFlag   = "--offline"
	tombiFormatFlag    = "--diagnostics-format"
	tombiFormat        = "github"
	tombiStdinFlag     = "--stdin-filename"
	tombiStdin         = "-"
	tombiConfig        = "tombi.toml"
	tombiHiddenConfig  = ".tombi.toml"
	tombiNestedConfig  = ".config/tombi.toml"
	tombiProjectConfig = "pyproject.toml"
)

var (
	tombiFinding = regexp.MustCompile(`^::(?:error|warning)[ \t]+file=([^,]+),line=([0-9]+)(?:,[^:]*)?::([^\r\n]+)$`)
	tombiRule    = regexp.MustCompile(`title=tombi[ \t]+\(([^)]+)\)`)
)

func NewTombiProvider() *StaticAnalysisProvider {
	return &StaticAnalysisProvider{
		staticAnalysisCheck: staticAnalysisCheck{
			id:      domain.TombiCheckID,
			summary: "Lints TOML files offline with tombi",
			globs:   []string{tombiGlob},
		},
		Binary:        tombiBinary,
		args:          []string{tombiLint, tombiOfflineFlag, tombiFormatFlag, tombiFormat},
		findingsExits: []int{scannerFindingsExit},
		stdinArgs:     tombiStdinArgs,
		parse:         parseTombi,
	}
}

// Why: Tombi can exclude its own settings from file scans.
func tombiStdinArgs(file string) []string {
	switch file {
	case tombiConfig, tombiHiddenConfig, tombiNestedConfig, tombiProjectConfig:
		return []string{tombiStdinFlag, file, tombiStdin}
	}
	return nil
}

func parseTombi(out commandOutput) []domain.Diagnostic {
	var findings []domain.Diagnostic
	for line := range strings.Lines(out.Stdout + "\n" + out.Stderr) {
		m := tombiFinding.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		rule := domain.TombiCheckID
		if title := tombiRule.FindStringSubmatch(m[0]); title != nil && strings.TrimSpace(title[1]) != "" {
			rule = strings.TrimSpace(title[1])
		}
		findings = append(findings, domain.Diagnostic{
			CheckID: domain.TombiCheckID, File: m[1], Line: n,
			Rule: rule, Message: strings.TrimSpace(m[3]),
		})
	}
	return findings
}
