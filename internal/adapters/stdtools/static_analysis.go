package stdtools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	scannerFormatFlag   = "-f"
	scannerSeparator    = "--"
	scannerFailureRule  = "scanner-failed"
	scannerFindingsExit = 1
	scannerSkippedDirs  = "**/{node_modules,vendor,fixtures,testdata,__snapshots__,__pycache__,.venv,.git}/**"
)

type staticAnalysisCheck struct {
	id      string
	summary string
	globs   []string
}

func (c staticAnalysisCheck) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        c.id,
		Summary:   c.summary,
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"config"},
		FileGlobs: slices.Clone(c.globs),
		Trusted:   true,
		Source:    "built-in",
	}
}

func (c staticAnalysisCheck) MatchFiles(files []string) []string {
	return FilterExcludedGlobs(domain.MatchGlobs(files, c.globs), []string{scannerSkippedDirs})
}

type StaticAnalysisProvider struct {
	staticAnalysisCheck
	Binary        string
	args          []string
	configFile    string
	configPath    string
	findingsExits []int
	parse         func(commandOutput) []domain.Diagnostic
	stdinArgs     func(string) []string
}

func (p *StaticAnalysisProvider) installHint() string {
	return fmt.Sprintf("Install %s to run this check: mise use -g %s", p.id, p.id)
}

func (p *StaticAnalysisProvider) Probe(_ context.Context, repo domain.RepoContext) domain.CapabilityProbe {
	if isRunCheckDisabled(repo.Checks.StaticAnalysisTool(p.id).Enabled) {
		return domain.CapabilityProbe{Reason: disabledByAutomationNote}
	}
	if _, ok := lookupBinary(p.Binary); !ok {
		return capabilityUnavailable(p.id, p.installHint())
	}
	return domain.CapabilityProbe{Available: true}
}

func (p *StaticAnalysisProvider) WithoutExcluded(files []string, repo domain.RepoContext) []string {
	return compileExclusions(repo.Checks.StaticAnalysisTool(p.id).Exclude).scannableFiles(repo.RepoRoot, files)
}

func (p *StaticAnalysisProvider) Run(ctx context.Context, files []string, repo domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.Binary)
	if !ok {
		probe := capabilityUnavailable(p.id, p.installHint())
		return nil, &domain.CapabilityUnavailableError{Reason: probe.Reason, Remediation: probe.Remediation}
	}
	policy := repo.Checks.StaticAnalysisTool(p.id)
	exclusions := compileExclusions(policy.Exclude)
	targets := p.WithoutExcluded(files, repo)
	if len(targets) == 0 {
		return nil, nil
	}
	if p.configFile != "" {
		if info, err := os.Stat(p.configPath); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s requires shared rules from %s. Set %s to the shared policy directory or configure checkPolicies.%s", p.id, p.configFile, domain.StandardsDirEnv, p.id)
		}
	}
	spec := batchToolSpec{
		CheckID:         p.id,
		ToolLabel:       p.id,
		FailureRule:     scannerFailureRule,
		ExecRemediation: p.installHint(),
		FailRemediation: "Verify the scanner installation and configuration.",
		BuildArgs:       func(batch []string) []string { return slices.Concat(p.args, []string{scannerSeparator}, batch) },
		ParseOutput: func(out commandOutput) ([]domain.Diagnostic, bool) {
			if out.ExitCode != 0 && !slices.Contains(p.findingsExits, out.ExitCode) {
				return nil, false
			}
			return p.parse(out), true
		},
	}
	diags, err := p.scan(ctx, repo, bin, targets, spec)
	if err != nil {
		return nil, err
	}
	for i := range diags {
		d := &diags[i]
		if d.File == "" {
			continue
		}
		d.File = findingPath(d.File, repo.RepoRoot)
		d.Severity = findingSeverity(policy)
	}
	return slices.DeleteFunc(diags, func(d domain.Diagnostic) bool {
		return d.File != "" && exclusions.matches(d.File, d.Rule)
	}), nil
}

func (p *StaticAnalysisProvider) scan(ctx context.Context, repo domain.RepoContext, bin string, files []string, spec batchToolSpec) ([]domain.Diagnostic, error) {
	if p.stdinArgs == nil {
		return runBatchedTool(ctx, repo, bin, files, spec)
	}
	var ordinary, configs []string
	for _, file := range files {
		if p.stdinArgs(file) == nil {
			ordinary = append(ordinary, file)
		} else {
			configs = append(configs, file)
		}
	}
	diags, err := runBatchedTool(ctx, repo, bin, ordinary, spec)
	if err != nil {
		return nil, err
	}
	for _, file := range configs {
		content, err := readRepoFile(repo.RepoRoot, file)
		if err != nil {
			return nil, err
		}
		spec.Stdin = content
		spec.BuildArgs = func([]string) []string { return slices.Concat(p.args, p.stdinArgs(file)) }
		got, err := runBatchedTool(ctx, repo, bin, []string{file}, spec)
		if err != nil {
			return nil, err
		}
		diags = append(diags, got...)
	}
	return diags, nil
}

func readRepoFile(repoRoot, file string) ([]byte, error) {
	// Why: DirFS errors name the relative path, so they never expose the checkout location.
	return fs.ReadFile(os.DirFS(repoRoot), filepath.ToSlash(file))
}

func findingSeverity(policy domain.StaticAnalysisToolPolicy) domain.Severity {
	if policy.Mode == domain.StaticAnalysisAdvisory {
		return domain.SeverityWarning
	}
	return domain.SeverityError
}

func findingPath(file, root string) string {
	file = strings.ReplaceAll(file, `\`, "/")
	root = strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/")
	if root != "" {
		file = strings.TrimPrefix(file, root+"/")
	}
	return strings.TrimPrefix(file, "./")
}

type scannerExclusions []struct {
	pattern *regexp.Regexp
	rule    string
}

func compileExclusions(entries []domain.StaticAnalysisExclusion) scannerExclusions {
	out := make(scannerExclusions, len(entries))
	for i, entry := range entries {
		glob := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(entry.Glob), `\`, "/"), "./")
		out[i].pattern, _ = domain.CompileGlob(escapeBraces(glob))
		out[i].rule = strings.TrimSpace(entry.Rule)
	}
	return out
}

func escapeBraces(glob string) string {
	// Why: CI matches braces literally. CompileGlob has no backslash escape, but its one-item group "{{}" is a literal "{".
	return strings.ReplaceAll(glob, "{", "{{}")
}

func (e scannerExclusions) matches(file, rule string) bool {
	for _, entry := range e {
		if (entry.rule == "" || entry.rule == rule) && entry.pattern != nil && entry.pattern.MatchString(file) {
			return true
		}
	}
	return false
}

func (e scannerExclusions) scannableFiles(root string, files []string) []string {
	return slices.DeleteFunc(filterExistingFiles(root, files), func(file string) bool { return e.matches(file, "") })
}
