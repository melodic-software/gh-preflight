package stdtools

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	yamllintBinary       = domain.YamllintCheckID
	yamllintGlob         = "**/*.{yml,yaml,winget}"
	yamllintFormat       = "parsable"
	yamllintConfigFlag   = "--config-file"
	yamllintWarningsExit = 2
)

var yamllintFinding = regexp.MustCompile(`^(.+?):([0-9]+):[0-9]+:[ \t]+\[(?:error|warning)\][ \t]+(.+)[ \t]+\(([^()]+)\)$`)

func NewYamllintProvider(config string) *StaticAnalysisProvider {
	return &StaticAnalysisProvider{
		staticAnalysisCheck: staticAnalysisCheck{
			id:      domain.YamllintCheckID,
			summary: "Lints YAML files, including WinGet configurations, with shared yamllint rules",
			globs:   []string{yamllintGlob},
		},
		Binary:        yamllintBinary,
		configFile:    domain.YamllintConfigFile,
		configPath:    config,
		args:          []string{scannerFormatFlag, yamllintFormat, yamllintConfigFlag, config},
		findingsExits: []int{scannerFindingsExit, yamllintWarningsExit},
		parse:         parseYamllint,
	}
}

func parseYamllint(out commandOutput) []domain.Diagnostic {
	var findings []domain.Diagnostic
	for line := range strings.Lines(out.Stdout) {
		m := yamllintFinding.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		message, rule := strings.TrimSpace(m[3]), strings.TrimSpace(m[4])
		if message != "" && rule != "" {
			findings = append(findings, domain.Diagnostic{
				CheckID: domain.YamllintCheckID, File: m[1], Line: n,
				Rule: rule, Message: message,
			})
		}
	}
	return findings
}
