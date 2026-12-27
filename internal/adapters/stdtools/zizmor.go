package stdtools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	// ZizmorCheckID identifies the zizmor check, for example in checkPolicies.
	ZizmorCheckID     = "zizmor"
	zizmorRemediation = "Install zizmor on PATH to run offline GitHub Actions security audits."
)

var (
	zizmorGlobs = []string{
		".github/workflows/*.{yml,yaml}",
		".github/actions/**/action.{yml,yaml}",
		".github/dependabot.{yml,yaml}",
		"action.{yml,yaml}",
	}
	zizmorConfigCandidates = []string{
		".github/zizmor.yaml",
		".github/zizmor.yml",
	}
)

// ZizmorProvider runs offline GitHub Actions security audits via `zizmor --offline`.
type ZizmorProvider struct {
	Binary         string
	BaselineConfig string
}

// NewZizmorProvider returns a ZizmorProvider. baselineConfig is the policy file that
// applies to every repository, or empty for zizmor's own defaults.
func NewZizmorProvider(baselineConfig string) *ZizmorProvider {
	return &ZizmorProvider{Binary: "zizmor", BaselineConfig: baselineConfig}
}

// Descriptor describes the zizmor check (fast and full profiles; zero cost when no workflows changed).
func (p *ZizmorProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        ZizmorCheckID,
		Summary:   "Runs zizmor --offline security audits on GitHub Actions files",
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Surfaces:  []string{"describe", "check"},
		FileGlobs: append([]string(nil), zizmorGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters workflow, action, and dependabot YAML files.
func (p *ZizmorProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, zizmorGlobs)
}

// Probe checks whether `zizmor` is installed on PATH.
func (p *ZizmorProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable("zizmor", zizmorRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type zizmorFinding struct {
	Ident          string `json:"ident"`
	Desc           string `json:"desc"`
	URL            string `json:"url"`
	Determinations struct {
		Severity string `json:"severity"`
	} `json:"determinations"`
	Locations []struct {
		Symbolic struct {
			Key struct {
				Local struct {
					VerbatimPath string `json:"verbatim_path"`
				} `json:"Local"`
			} `json:"key"`
		} `json:"symbolic"`
		Concrete struct {
			Location struct {
				StartPoint struct {
					Row int `json:"row"`
				} `json:"start_point"`
			} `json:"location"`
		} `json:"concrete"`
	} `json:"locations"`
}

// Run executes `zizmor --offline` on matched workflow/action files.
func (p *ZizmorProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": zizmor not found on PATH",
			Remediation: zizmorRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if len(existing) == 0 {
		return nil, nil
	}

	configPath, cleanup, prepErr := prepareZizmorConfig(p.BaselineConfig, resolveRepoZizmorConfig(repoCtx.RepoRoot))
	if prepErr != nil {
		return []domain.Diagnostic{
			{
				CheckID:     ZizmorCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("failed to prepare zizmor config: %v", prepErr),
				Remediation: "Verify the baseline policy, the repository zizmor config, and temporary directory permissions.",
			},
		}, nil
	}
	defer cleanup()
	var diags []domain.Diagnostic
	for start := 0; start < len(existing); start += commandBatchSize {
		end := start + commandBatchSize
		if end > len(existing) {
			end = len(existing)
		}
		args := []string{"--offline", "--no-progress", "--quiet", "--format", "json"}
		if configPath != "" {
			args = append(args, "--config", configPath)
		}
		args = append(args, "--")
		args = append(args, existing[start:end]...)

		out, err := runCommand(ctx, repoCtx.RepoRoot, repoCtx.Env, bin, args...)
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": zizmor could not be executed",
				Remediation: zizmorRemediation,
			}
		}
		if strings.TrimSpace(out.Stdout) == "" {
			if out.ExitCode != 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     ZizmorCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("zizmor failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Verify zizmor installation and any repository zizmor config.",
				})
				return diags, nil
			}
			continue
		}
		parsed, okParsed := ParseZizmorJSON(out.Stdout)
		if okParsed {
			if out.ExitCode != 0 && len(parsed) == 0 {
				diags = append(diags, domain.Diagnostic{
					CheckID:     ZizmorCheckID,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("zizmor failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
					Remediation: "Verify zizmor installation and any repository zizmor config.",
				})
				return diags, nil
			}
			diags = append(diags, parsed...)
			continue
		}
		if out.ExitCode != 0 {
			diags = append(diags, domain.Diagnostic{
				CheckID:     ZizmorCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("zizmor failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
				Remediation: "Verify zizmor installation and any repository zizmor config.",
			})
			return diags, nil
		}
	}
	return diags, nil
}

// ParseZizmorJSON parses JSON output from `zizmor --format json`.
func ParseZizmorJSON(stdout string) ([]domain.Diagnostic, bool) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil, true
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var findings []zizmorFinding
	if err := json.Unmarshal([]byte(trimmed), &findings); err != nil {
		return nil, false
	}
	diags := make([]domain.Diagnostic, 0, len(findings))
	for _, item := range findings {
		file := ""
		line := 0
		if len(item.Locations) > 0 {
			file = filepath.ToSlash(item.Locations[0].Symbolic.Key.Local.VerbatimPath)
			line = item.Locations[0].Concrete.Location.StartPoint.Row + 1
		}
		remediation := "Address the zizmor workflow security finding."
		if item.URL != "" {
			remediation = "See " + item.URL
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     ZizmorCheckID,
			Rule:        item.Ident,
			Severity:    mapZizmorSeverity(item.Determinations.Severity),
			File:        file,
			Line:        line,
			Message:     fmt.Sprintf("[%s] %s", item.Ident, item.Desc),
			Remediation: remediation,
		})
	}
	return diags, true
}

func resolveRepoZizmorConfig(repoRoot string) string {
	for _, candidate := range zizmorConfigCandidates {
		full := filepath.Join(repoRoot, filepath.FromSlash(candidate))
		if _, err := os.Stat(full); err == nil {
			return full
		}
	}
	return ""
}

// prepareZizmorConfig returns the config file for `zizmor --config`: the repository's own
// config on top of the baseline. It writes a temporary file only when the two have to be
// joined, or when `#<selector>` entries inside `rules.<rule>.ignore` (for example
// `workflow.yml#job.step`) have to be cut to the form zizmor accepts (`workflow.yml`).
func prepareZizmorConfig(baselinePath string, repoPath string) (string, func(), error) {
	noop := func() {}
	baselinePath = strings.TrimSpace(baselinePath)
	repoPath = strings.TrimSpace(repoPath)

	if baselinePath == "" {
		return prepareSingleZizmorConfig(repoPath)
	}
	baseline, err := readZizmorConfig(baselinePath)
	if err != nil {
		return "", noop, fmt.Errorf("baseline policy: %w", err)
	}
	if repoPath == "" {
		if !normalizeZizmorIgnoreSelectors(baseline) {
			return baselinePath, noop, nil
		}
		return writeZizmorConfig(baseline)
	}
	own, err := readZizmorConfig(repoPath)
	if err != nil {
		return "", noop, fmt.Errorf("repository config: %w", err)
	}
	joined := joinZizmorConfigs(baseline, own)
	normalizeZizmorIgnoreSelectors(joined)
	return writeZizmorConfig(joined)
}

func prepareSingleZizmorConfig(configPath string) (string, func(), error) {
	noop := func() {}
	if configPath == "" {
		return "", noop, nil
	}
	// zizmor itself reports a config that cannot be read.
	if root, err := readZizmorConfig(configPath); err == nil && normalizeZizmorIgnoreSelectors(root) {
		return writeZizmorConfig(root)
	}
	return configPath, noop, nil
}

func readZizmorConfig(configPath string) (*yaml.Node, error) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read zizmor config: %w", err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("parse zizmor config %s: %w", configPath, err)
	}
	return &root, nil
}

func writeZizmorConfig(root *yaml.Node) (string, func(), error) {
	noop := func() {}
	encoded, err := yaml.Marshal(root)
	if err != nil {
		return "", noop, fmt.Errorf("marshal zizmor config: %w", err)
	}

	tmpFile, err := os.CreateTemp("", "gh-preflight-zizmor-*.yaml")
	if err != nil {
		return "", noop, fmt.Errorf("create temp zizmor config: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(encoded); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", noop, fmt.Errorf("write temp zizmor config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", noop, fmt.Errorf("close temp zizmor config: %w", err)
	}
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}

// joinZizmorConfigs lays own over baseline: mappings are joined key by key, `ignore` lists
// add up, and for everything else own wins.
func joinZizmorConfigs(baseline *yaml.Node, own *yaml.Node) *yaml.Node {
	switch {
	case baseline.Kind == yaml.DocumentNode && own.Kind == yaml.DocumentNode &&
		len(baseline.Content) > 0 && len(own.Content) > 0:
		joined := *baseline
		joined.Content = []*yaml.Node{joinZizmorConfigs(baseline.Content[0], own.Content[0])}
		return &joined
	case own.IsZero():
		return baseline
	case baseline.Kind != yaml.MappingNode || own.Kind != yaml.MappingNode:
		return own
	}

	joined := *baseline
	joined.Content = append([]*yaml.Node(nil), baseline.Content...)
	for i := 0; i+1 < len(own.Content); i += 2 {
		key, value := own.Content[i], own.Content[i+1]
		at := yamlMappingIndex(&joined, key.Value)
		if at < 0 {
			joined.Content = append(joined.Content, key, value)
			continue
		}
		under := joined.Content[at]
		if key.Value == "ignore" && under.Kind == yaml.SequenceNode && value.Kind == yaml.SequenceNode {
			both := *under
			both.Content = append(append([]*yaml.Node(nil), under.Content...), value.Content...)
			joined.Content[at] = &both
			continue
		}
		joined.Content[at] = joinZizmorConfigs(under, value)
	}
	return &joined
}

func normalizeZizmorIgnoreSelectors(root *yaml.Node) bool {
	if root == nil || len(root.Content) == 0 {
		return false
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return false
	}
	rulesNode := yamlMappingValue(doc, "rules")
	if rulesNode == nil || rulesNode.Kind != yaml.MappingNode {
		return false
	}

	changed := false
	for i := 0; i+1 < len(rulesNode.Content); i += 2 {
		ruleVal := rulesNode.Content[i+1]
		if ruleVal.Kind != yaml.MappingNode {
			continue
		}
		ignoreNode := yamlMappingValue(ruleVal, "ignore")
		if ignoreNode == nil || ignoreNode.Kind != yaml.SequenceNode {
			continue
		}
		if rewriteZizmorIgnoreSequence(ignoreNode) {
			changed = true
		}
	}
	return changed
}

func rewriteZizmorIgnoreSequence(ignoreNode *yaml.Node) bool {
	changed := false
	seen := make(map[string]bool, len(ignoreNode.Content))
	filtered := make([]*yaml.Node, 0, len(ignoreNode.Content))

	for _, entry := range ignoreNode.Content {
		if entry.Kind != yaml.ScalarNode {
			filtered = append(filtered, entry)
			continue
		}
		val := entry.Value
		if before, _, hasHash := strings.Cut(val, "#"); hasHash {
			if normalized := strings.TrimSpace(before); normalized != "" {
				entry.Value = normalized
				val = normalized
				changed = true
			}
		}
		if seen[val] {
			continue
		}
		seen[val] = true
		filtered = append(filtered, entry)
	}

	if changed {
		ignoreNode.Content = filtered
	}
	return changed
}

func yamlMappingValue(m *yaml.Node, key string) *yaml.Node {
	if at := yamlMappingIndex(m, key); at >= 0 {
		return m.Content[at]
	}
	return nil
}

// yamlMappingIndex returns where the value of key stands in m.Content, or -1.
func yamlMappingIndex(m *yaml.Node, key string) int {
	if m == nil || m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i + 1
		}
	}
	return -1
}

func mapZizmorSeverity(raw string) domain.Severity {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "informational":
		return domain.SeverityInfo
	case "low":
		return domain.SeverityWarning
	default:
		return domain.SeverityError
	}
}

func (p *ZizmorProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return "zizmor"
}
