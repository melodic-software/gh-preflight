package stdtools

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	hadolintBinary       = domain.HadolintCheckID
	dockerfile           = "Dockerfile"
	dockerfileGlob       = "**/" + dockerfile
	dockerfileSuffixGlob = dockerfileGlob + ".?*"
	dockerfilePrefixGlob = "**/?*.{" + dockerfile + ",dockerfile}"
	hadolintFormat       = "json"
	hadolintConfigFlag   = "--config"
)

func NewHadolintProvider(config string) *StaticAnalysisProvider {
	return &StaticAnalysisProvider{
		staticAnalysisCheck: staticAnalysisCheck{
			id:      domain.HadolintCheckID,
			summary: "Lints Dockerfiles with shared hadolint rules",
			globs:   []string{dockerfileGlob, dockerfileSuffixGlob, dockerfilePrefixGlob},
		},
		Binary:        hadolintBinary,
		configFile:    domain.HadolintConfigFile,
		configPath:    config,
		args:          []string{scannerFormatFlag, hadolintFormat, hadolintConfigFlag, config},
		findingsExits: []int{scannerFindingsExit},
		parse:         parseHadolint,
	}
}

func parseHadolint(out commandOutput) []domain.Diagnostic {
	var rows []*struct {
		File    string `json:"file"`
		Line    int    `json:"line"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	start := strings.IndexAny(out.Stdout, "[{")
	if start < 0 || json.Unmarshal([]byte(out.Stdout[start:]), &rows) != nil {
		return nil
	}
	var findings []domain.Diagnostic
	for _, row := range rows {
		if row == nil {
			continue
		}
		findings = append(findings, domain.Diagnostic{
			CheckID: domain.HadolintCheckID,
			File:    cmp.Or(row.File, dockerfile),
			Line:    max(0, row.Line),
			Rule:    cmp.Or(row.Code, domain.HadolintCheckID),
			Message: cmp.Or(row.Message, row.Code, "hadolint diagnostic"),
		})
	}
	return findings
}
