package configloader

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	repoPreflightFilename = ".preflight.json"
	userConfigDirName     = "gh-preflight"
	userConfigFilename    = "config.json"
	envProvidersVar       = "GH_PREFLIGHT_PROVIDERS"
	envXDGConfigHome      = "XDG_CONFIG_HOME"
	sourceControlYAMLPath = "docs/conventions/source-control.yaml"
)

var (
	automationCandidates = []string{
		"automation.json",
		".github/automation.json",
	}
	templateCandidates = []string{
		".github/PULL_REQUEST_TEMPLATE.md",
		".github/pull_request_template.md",
		"PULL_REQUEST_TEMPLATE.md",
		"pull_request_template.md",
		"docs/PULL_REQUEST_TEMPLATE.md",
		"docs/pull_request_template.md",
	}
	standardTypePatternRegex = regexp.MustCompile(`^\^\(?\(([a-z]+(?:\|[a-z]+)*)\)\(\\\(\.\+\\\)\)\?!\?: \.\+(?:\|Merge \.\+\|Revert "\.\+\))?\$?$`)
	yamlScalarLineRegex      = regexp.MustCompile(`^([a-z_]+)[ \t]*:[ \t]*(.+)$`)
	ignoredTitlePatterns     = map[string]struct{}{
		"Same as `subject_pattern`.": {},
		"Conventional Commits":       {},
	}
)

// Loader implements domain.ContractDescriber by layering repository files,
// templates, optional automation.json, user config, and env provider manifests.
type Loader struct {
	UserConfigPath string
	EnvLookup      func(string) string
}

// NewLoader creates a Loader using standard OS environment and XDG user config paths.
func NewLoader() *Loader {
	return &Loader{
		EnvLookup: os.Getenv,
	}
}

type prContractOverride struct {
	TitleMode         string                  `json:"titleMode,omitempty"`
	Types             []string                `json:"types,omitempty"`
	RequireScope      *bool                   `json:"requireScope,omitempty"`
	CustomPattern     string                  `json:"customPattern,omitempty"`
	AcceptsRevert     *bool                   `json:"acceptsRevert,omitempty"`
	RequiredSections  []string                `json:"requiredSections,omitempty"`
	OptionalSections  []string                `json:"optionalSections,omitempty"`
	BriefingMaxLines  *int                    `json:"briefingMaxLines,omitempty"`
	ClosingKeywords   []string                `json:"closingKeywords,omitempty"`
	NonClosingMarkers []string                `json:"nonClosingMarkers,omitempty"`
	NoIssueMarkers    []string                `json:"noIssueMarkers,omitempty"`
	NegatedClosers    *prPolicyNegatedClosers `json:"negatedClosers,omitempty"`
	IssueRefPattern   string                  `json:"issueRefPattern,omitempty"`
	LinkageMode       string                  `json:"linkageMode,omitempty"`
	Draft             string                  `json:"draft,omitempty"`
	HoldLabel         string                  `json:"holdLabel,omitempty"`
	EnforceHoldLabel  *bool                   `json:"enforceHoldLabel,omitempty"`
	DoNotMergeLabel   string                  `json:"doNotMergeLabel,omitempty"`
	AllowForks        *bool                   `json:"allowForks,omitempty"`
	ExemptAuthors     []string                `json:"exemptAuthors,omitempty"`
}

type repoPreflightFile struct {
	SchemaVersion           string                        `json:"schemaVersion,omitempty"`
	PRContract              *prContractOverride           `json:"prContract,omitempty"`
	Providers               []domain.ExternalProviderSpec `json:"providers,omitempty"`
	WorkspaceProbeProviders []domain.WorkspaceProbeSpec   `json:"workspaceProbeProviders,omitempty"`
	DisabledChecks          []string                      `json:"disabledChecks,omitempty"`
}

type automationFile struct {
	Checks struct {
		PRContract          *prContractOverride `json:"prContract,omitempty"`
		Languages           []string            `json:"languages,omitempty"`
		PrePrCommand        string              `json:"prePrCommand,omitempty"`
		AffectedTestCommand string              `json:"affectedTestCommand,omitempty"`
		RunChecks           *runChecksFile      `json:"runChecks,omitempty"`
	} `json:"checks"`
	Conventions struct {
		SourceControl struct {
			PRTitlePattern string `json:"prTitlePattern,omitempty"`
			SubjectPattern string `json:"subjectPattern,omitempty"`
		} `json:"sourceControl"`
	} `json:"conventions"`
	WorkTracking  *domain.WorkTrackingPolicy         `json:"workTracking,omitempty"`
	WorkAdmission *domain.WorkAdmissionPolicy        `json:"workAdmission,omitempty"`
	Stages        map[string]domain.StagePolicy      `json:"stages,omitempty"`
	Capabilities  map[string]domain.CapabilityPolicy `json:"capabilities,omitempty"`
}

type userConfigFile struct {
	SchemaVersion           string                            `json:"schemaVersion,omitempty"`
	TrustedRepos            []string                          `json:"trustedRepos,omitempty"`
	Providers               []domain.ExternalProviderSpec     `json:"providers,omitempty"`
	ProviderManifests       []string                          `json:"providerManifests,omitempty"`
	WorkspaceProbeProviders []domain.WorkspaceProbeSpec       `json:"workspaceProbeProviders,omitempty"`
	RelatedRepos            map[string][]string               `json:"relatedRepos,omitempty"`
	PeerClaimLabel          string                            `json:"peerClaimLabel,omitempty"`
	PRContractPolicy        string                            `json:"prContractPolicy,omitempty"`
	CheckPolicies           map[string]string                 `json:"checkPolicies,omitempty"`
	IssueBodyContract       string                            `json:"issueBodyContract,omitempty"`
	IssueFieldsContract     string                            `json:"issueFieldsContract,omitempty"`
	DispatchBindings        map[string]domain.DispatchBinding `json:"dispatchBindings,omitempty"`
	WatchInterval           string                            `json:"watchInterval,omitempty"`
}

type providerManifestFile struct {
	SchemaVersion    string                        `json:"schemaVersion"`
	PRContractPolicy string                        `json:"prContractPolicy,omitempty"`
	CheckPolicies    map[string]string             `json:"checkPolicies,omitempty"`
	Providers        []domain.ExternalProviderSpec `json:"providers"`
}

type loadedEnvironment struct {
	ConfigSources           []string
	TrustedRepos            []string
	ExternalProviders       []domain.ExternalProviderSpec
	WorkspaceProbeProviders []domain.WorkspaceProbeSpec
	RelatedRepos            map[string][]string
	PeerClaimLabel          string
	PRContractPolicy        string
	CheckPolicies           map[string]string
	IssueBodyContract       string
	IssueFieldsContract     string
	DispatchBindings        map[string]domain.DispatchBinding
	WatchInterval           string
}

// Load resolves the effective PreflightConfig for repoRoot, walking upward to the
// enclosing git repository root when invoked from a subdirectory.
func (l *Loader) Load(repoRoot string) (domain.PreflightConfig, error) {
	resolvedRoot := ""
	if strings.TrimSpace(repoRoot) != "" {
		resolved, err := resolveEnclosingRepoRoot(repoRoot)
		if err != nil {
			return domain.PreflightConfig{}, fmt.Errorf("resolve repo root %q: %w", repoRoot, err)
		}
		resolvedRoot = resolved
	}

	envCfg, err := l.loadEnvironment(true)
	if err != nil {
		return domain.PreflightConfig{}, err
	}

	cfg := domain.PreflightConfig{
		RepoRoot: resolvedRoot,
		Contract: domain.DefaultPullRequestContract(),
	}

	if err := applyBaselinePRPolicy(&cfg, envCfg.PRContractPolicy); err != nil {
		return domain.PreflightConfig{}, err
	}

	if resolvedRoot != "" {
		if err := l.layerRepositoryConfig(resolvedRoot, &cfg); err != nil {
			return domain.PreflightConfig{}, err
		}
	}

	mergeEnvironment(&cfg, envCfg)
	if err := validateExternalProviders(cfg.ExternalProviders); err != nil {
		return domain.PreflightConfig{}, err
	}
	if err := validateWorkspaceProbeProviders(cfg.WorkspaceProbeProviders); err != nil {
		return domain.PreflightConfig{}, err
	}
	return cfg, nil
}

func (l *Loader) layerRepositoryConfig(repoRoot string, cfg *domain.PreflightConfig) error {
	// 1. Optional docs/conventions/source-control.yaml title pattern.
	if yamlPattern := readSourceControlYAMLPattern(repoRoot); yamlPattern != "" {
		applyTitlePattern(&cfg.Contract.Title, yamlPattern, sourceControlYAMLPath)
		cfg.ConfigSources = append(cfg.ConfigSources, sourceControlYAMLPath)
	}

	// 2. Optional automation.json or .github/automation.json.
	for _, candidate := range automationCandidates {
		fullPath := filepath.Join(repoRoot, candidate)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("read %s: %w", candidate, err)
		}
		if err := applyAutomationBytes(raw, candidate, cfg); err != nil {
			return err
		}
		break
	}

	// 3. Standard GitHub PR template locations.
	for _, candidate := range templateCandidates {
		fullPath := filepath.Join(repoRoot, candidate)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("read %s: %w", candidate, err)
		}
		sections := domain.ExtractTemplateSections(string(raw))
		if len(sections) > 0 {
			cfg.Contract.Body.RequiredSections = sections
			cfg.Contract.Body.TemplateSource = candidate
			cfg.ConfigSources = append(cfg.ConfigSources, candidate)
		}
		break
	}

	// 4. Optional repository .preflight.json (highest repo-level precedence).
	preflightPath := filepath.Join(repoRoot, repoPreflightFilename)
	raw, err := os.ReadFile(preflightPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("read %s: %w", repoPreflightFilename, err)
		}
		return nil
	}

	var repoFile repoPreflightFile
	if err := json.Unmarshal(raw, &repoFile); err != nil {
		return fmt.Errorf("parse %s: %w", repoPreflightFilename, err)
	}
	if repoFile.SchemaVersion != "" && repoFile.SchemaVersion != domain.SchemaVersionExternalProvider {
		return fmt.Errorf("%s has unsupported schemaVersion %q (expected %q)", repoPreflightFilename, repoFile.SchemaVersion, domain.SchemaVersionExternalProvider)
	}
	cfg.ConfigSources = append(cfg.ConfigSources, repoPreflightFilename)

	if repoFile.PRContract != nil {
		applyPRContractOverride(&cfg.Contract, repoFile.PRContract, repoPreflightFilename)
	}
	if len(repoFile.DisabledChecks) > 0 {
		cfg.DefaultDisabled = append(cfg.DefaultDisabled, repoFile.DisabledChecks...)
	}
	for _, spec := range repoFile.Providers {
		spec.ID = strings.TrimSpace(spec.ID)
		spec.Source = domain.ExternalSourceRepo
		spec.ProviderDir = repoRoot
		spec.ManifestPath = preflightPath
		cfg.ExternalProviders = append(cfg.ExternalProviders, spec)
	}
	for _, spec := range repoFile.WorkspaceProbeProviders {
		spec.ID = strings.TrimSpace(spec.ID)
		spec.Source = domain.ExternalSourceRepo
		spec.ProviderDir = repoRoot
		spec.ManifestPath = preflightPath
		cfg.WorkspaceProbeProviders = append(cfg.WorkspaceProbeProviders, spec)
	}
	return nil
}

func (l *Loader) loadEnvironment(includeEnvProviders bool) (loadedEnvironment, error) {
	var envCfg loadedEnvironment
	if err := l.readUserConfig(&envCfg); err != nil {
		return loadedEnvironment{}, err
	}
	if includeEnvProviders {
		if err := l.readEnvProviders(&envCfg); err != nil {
			return loadedEnvironment{}, err
		}
	}
	return envCfg, nil
}

func applyBaselinePRPolicy(cfg *domain.PreflightConfig, policyPath string) error {
	if strings.TrimSpace(policyPath) == "" {
		return nil
	}
	policy, err := loadPRContractPolicy(policyPath)
	if err != nil {
		return err
	}
	applyPRContractPolicy(&cfg.Contract, policy, policyPath)
	cfg.PRContractPolicy = policyPath
	cfg.ConfigSources = append(cfg.ConfigSources, policyPath)
	return nil
}

func mergeEnvironment(cfg *domain.PreflightConfig, envCfg loadedEnvironment) {
	cfg.ConfigSources = append(cfg.ConfigSources, envCfg.ConfigSources...)
	cfg.TrustedRepos = append(cfg.TrustedRepos, envCfg.TrustedRepos...)
	cfg.ExternalProviders = append(cfg.ExternalProviders, envCfg.ExternalProviders...)
	cfg.WorkspaceProbeProviders = append(cfg.WorkspaceProbeProviders, envCfg.WorkspaceProbeProviders...)
	if envCfg.PeerClaimLabel != "" {
		cfg.PeerClaimLabel = envCfg.PeerClaimLabel
	}
	if len(envCfg.RelatedRepos) > 0 {
		if cfg.RelatedRepos == nil {
			cfg.RelatedRepos = make(map[string][]string, len(envCfg.RelatedRepos))
		}
		for k, v := range envCfg.RelatedRepos {
			cfg.RelatedRepos[k] = append([]string(nil), v...)
		}
	}
	cfg.CheckPolicies = envCfg.CheckPolicies
	if envCfg.PRContractPolicy != "" {
		cfg.PRContractPolicy = envCfg.PRContractPolicy
	}
	if envCfg.IssueBodyContract != "" {
		cfg.IssueBodyContract = envCfg.IssueBodyContract
	}
	if envCfg.IssueFieldsContract != "" {
		cfg.IssueFieldsContract = envCfg.IssueFieldsContract
	}
	if len(envCfg.DispatchBindings) > 0 {
		if cfg.DispatchBindings == nil {
			cfg.DispatchBindings = make(map[string]domain.DispatchBinding, len(envCfg.DispatchBindings))
		}
		for k, v := range envCfg.DispatchBindings {
			cfg.DispatchBindings[k] = v
		}
	}
	if envCfg.WatchInterval != "" {
		cfg.WatchInterval = envCfg.WatchInterval
	}
}

func (l *Loader) readUserConfig(envCfg *loadedEnvironment) error {
	configPath := l.resolveUserConfigPath()
	if configPath == "" {
		return nil
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read user config %s: %w", configPath, err)
	}

	var userCfg userConfigFile
	if err := json.Unmarshal(raw, &userCfg); err != nil {
		return fmt.Errorf("parse user config %s: %w", configPath, err)
	}
	envCfg.ConfigSources = append(envCfg.ConfigSources, configPath)

	for _, trusted := range userCfg.TrustedRepos {
		expanded := expandHomePath(trusted)
		if abs, err := filepath.Abs(expanded); err == nil {
			envCfg.TrustedRepos = append(envCfg.TrustedRepos, abs)
		}
	}

	configDir := filepath.Dir(configPath)
	for _, spec := range userCfg.Providers {
		spec.ID = strings.TrimSpace(spec.ID)
		spec.Source = domain.ExternalSourceUser
		if spec.ProviderDir == "" {
			spec.ProviderDir = configDir
		} else {
			spec.ProviderDir = expandHomePath(spec.ProviderDir)
		}
		spec.ManifestPath = configPath
		envCfg.ExternalProviders = append(envCfg.ExternalProviders, spec)
	}

	for _, spec := range userCfg.WorkspaceProbeProviders {
		spec.ID = strings.TrimSpace(spec.ID)
		spec.Source = domain.ExternalSourceUser
		if spec.ProviderDir == "" {
			spec.ProviderDir = configDir
		} else {
			spec.ProviderDir = expandHomePath(spec.ProviderDir)
		}
		spec.ManifestPath = configPath
		envCfg.WorkspaceProbeProviders = append(envCfg.WorkspaceProbeProviders, spec)
	}
	if trimmed := strings.TrimSpace(userCfg.PeerClaimLabel); trimmed != "" {
		envCfg.PeerClaimLabel = trimmed
	}
	if len(userCfg.RelatedRepos) > 0 {
		if envCfg.RelatedRepos == nil {
			envCfg.RelatedRepos = make(map[string][]string, len(userCfg.RelatedRepos))
		}
		for repoKey, targets := range userCfg.RelatedRepos {
			normKey := strings.TrimSpace(repoKey)
			if normKey == "" {
				continue
			}
			cleaned := cleanStringSlice(targets)
			if len(cleaned) > 0 {
				envCfg.RelatedRepos[normKey] = cleaned
			}
		}
	}

	for _, manifestPath := range userCfg.ProviderManifests {
		expanded := resolveRelativePath(configDir, manifestPath)
		loaded, err := loadProviderManifest(expanded, domain.ExternalSourceUser)
		if err != nil {
			return err
		}
		envCfg.ExternalProviders = append(envCfg.ExternalProviders, loaded.Providers...)
		envCfg.ConfigSources = append(envCfg.ConfigSources, expanded)
		if loaded.PRContractPolicy != "" {
			envCfg.PRContractPolicy = loaded.PRContractPolicy
		}
		envCfg.CheckPolicies = layerCheckPolicies(envCfg.CheckPolicies, loaded.CheckPolicies)
	}
	envCfg.CheckPolicies = layerCheckPolicies(envCfg.CheckPolicies, resolveCheckPolicies(configDir, userCfg.CheckPolicies))

	if trimmed := strings.TrimSpace(userCfg.PRContractPolicy); trimmed != "" {
		envCfg.PRContractPolicy = resolveRelativePath(configDir, trimmed)
	}
	if trimmed := strings.TrimSpace(userCfg.IssueBodyContract); trimmed != "" {
		envCfg.IssueBodyContract = resolveRelativePath(configDir, trimmed)
	}
	if trimmed := strings.TrimSpace(userCfg.IssueFieldsContract); trimmed != "" {
		envCfg.IssueFieldsContract = resolveRelativePath(configDir, trimmed)
	}
	if len(userCfg.DispatchBindings) > 0 {
		if envCfg.DispatchBindings == nil {
			envCfg.DispatchBindings = make(map[string]domain.DispatchBinding, len(userCfg.DispatchBindings))
		}
		for k, v := range userCfg.DispatchBindings {
			envCfg.DispatchBindings[k] = v
		}
	}
	if trimmed := strings.TrimSpace(userCfg.WatchInterval); trimmed != "" {
		envCfg.WatchInterval = trimmed
	}

	return nil
}

func (l *Loader) readEnvProviders(envCfg *loadedEnvironment) error {
	raw := l.lookupEnv(envProvidersVar)
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	for _, entry := range filepath.SplitList(raw) {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		expanded := expandHomePath(trimmed)
		abs, err := filepath.Abs(expanded)
		if err != nil {
			return fmt.Errorf("resolve %s entry %q: %w", envProvidersVar, trimmed, err)
		}
		loaded, err := loadProviderManifest(abs, domain.ExternalSourceEnv)
		if err != nil {
			return err
		}
		envCfg.ExternalProviders = append(envCfg.ExternalProviders, loaded.Providers...)
		envCfg.ConfigSources = append(envCfg.ConfigSources, abs)
		if envCfg.PRContractPolicy == "" && loaded.PRContractPolicy != "" {
			envCfg.PRContractPolicy = loaded.PRContractPolicy
		}
		envCfg.CheckPolicies = layerCheckPolicies(loaded.CheckPolicies, envCfg.CheckPolicies)
	}
	return nil
}

// resolveCheckPolicies resolves the policy file of each check ID against baseDir.
func resolveCheckPolicies(baseDir string, policies map[string]string) map[string]string {
	resolved := make(map[string]string, len(policies))
	for checkID, policyPath := range policies {
		if trimmed := strings.TrimSpace(policyPath); trimmed != "" {
			resolved[checkID] = resolveRelativePath(baseDir, trimmed)
		}
	}
	return resolved
}

// layerCheckPolicies returns lower with every entry of higher on top.
func layerCheckPolicies(lower map[string]string, higher map[string]string) map[string]string {
	if len(lower) == 0 && len(higher) == 0 {
		return nil
	}
	layered := make(map[string]string, len(lower)+len(higher))
	maps.Copy(layered, lower)
	maps.Copy(layered, higher)
	return layered
}

func resolveRelativePath(baseDir string, rawPath string) string {
	expanded := expandHomePath(rawPath)
	if !filepath.IsAbs(expanded) {
		expanded = filepath.Join(baseDir, expanded)
	}
	return filepath.Clean(expanded)
}

func (l *Loader) resolveUserConfigPath() string {
	if l.UserConfigPath != "" {
		return expandHomePath(l.UserConfigPath)
	}
	if xdg := strings.TrimSpace(l.lookupEnv(envXDGConfigHome)); xdg != "" {
		return filepath.Join(xdg, userConfigDirName, userConfigFilename)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", userConfigDirName, userConfigFilename)
}

func (l *Loader) lookupEnv(key string) string {
	if l.EnvLookup != nil {
		return l.EnvLookup(key)
	}
	return os.Getenv(key)
}

type loadedProviderManifest struct {
	Providers        []domain.ExternalProviderSpec
	PRContractPolicy string
	CheckPolicies    map[string]string
}

func loadProviderManifest(manifestPath string, source domain.ExternalProviderSource) (loadedProviderManifest, error) {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return loadedProviderManifest{}, fmt.Errorf("read provider manifest %s: %w", manifestPath, err)
	}
	var manifest providerManifestFile
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return loadedProviderManifest{}, fmt.Errorf("parse provider manifest %s: %w", manifestPath, err)
	}
	if manifest.SchemaVersion != domain.SchemaVersionExternalProvider {
		return loadedProviderManifest{}, fmt.Errorf("provider manifest %s has unsupported schemaVersion %q (expected %q)", manifestPath, manifest.SchemaVersion, domain.SchemaVersionExternalProvider)
	}
	dir := filepath.Dir(manifestPath)
	specs := make([]domain.ExternalProviderSpec, 0, len(manifest.Providers))
	for _, spec := range manifest.Providers {
		spec.ID = strings.TrimSpace(spec.ID)
		spec.Source = source
		if spec.ProviderDir == "" {
			spec.ProviderDir = dir
		} else {
			spec.ProviderDir = expandHomePath(spec.ProviderDir)
		}
		spec.ManifestPath = manifestPath
		specs = append(specs, spec)
	}
	policyPath := ""
	if trimmed := strings.TrimSpace(manifest.PRContractPolicy); trimmed != "" {
		policyPath = resolveRelativePath(dir, trimmed)
	}
	return loadedProviderManifest{
		Providers:        specs,
		PRContractPolicy: policyPath,
		CheckPolicies:    resolveCheckPolicies(dir, manifest.CheckPolicies),
	}, nil
}

func applyPRContractOverride(contract *domain.PullRequestContract, ov *prContractOverride, source string) {
	if ov.TitleMode == string(domain.TitleModeOff) {
		contract.Title.Mode = domain.TitleModeOff
	} else if ov.TitleMode == string(domain.TitleModeEnforce) {
		contract.Title.Mode = domain.TitleModeEnforce
	}
	if ov.RequireScope != nil {
		contract.Title.RequireScope = *ov.RequireScope
	}
	if types := cleanStringSlice(ov.Types); len(types) > 0 {
		contract.Title.AllowedTypes = types
		contract.Title.CustomPattern = ""
		contract.Title.AcceptsRevert = true
		contract.Title.Source = source + ".types"
	}
	if strings.TrimSpace(ov.CustomPattern) != "" {
		applyTitlePattern(&contract.Title, strings.TrimSpace(ov.CustomPattern), source+".customPattern")
	}
	if ov.AcceptsRevert != nil {
		contract.Title.AcceptsRevert = *ov.AcceptsRevert
	}

	if ov.RequiredSections != nil {
		contract.Body.RequiredSections = cleanStringSlice(ov.RequiredSections)
		contract.Body.TemplateSource = source
	}
	if ov.OptionalSections != nil {
		contract.Body.OptionalSections = cleanStringSlice(ov.OptionalSections)
	}
	if ov.BriefingMaxLines != nil && *ov.BriefingMaxLines > 0 {
		contract.Body.BriefingMaxLines = *ov.BriefingMaxLines
	}
	if kw := cleanStringSlice(ov.ClosingKeywords); len(kw) > 0 {
		contract.Body.ClosingKeywords = kw
	}
	if nc := cleanStringSlice(ov.NonClosingMarkers); len(nc) > 0 {
		contract.Body.NonClosingMarkers = nc
	}
	if ni := cleanStringSlice(ov.NoIssueMarkers); len(ni) > 0 {
		contract.Body.NoIssueMarkers = ni
	}
	applyNegatedClosers(&contract.Body.NegatedClosers, ov.NegatedClosers)
	if strings.TrimSpace(ov.IssueRefPattern) != "" {
		contract.Body.IssueRefPattern = strings.TrimSpace(ov.IssueRefPattern)
	}
	switch domain.LinkMode(ov.LinkageMode) {
	case domain.LinkModeEnforce, domain.LinkModeAdvisory, domain.LinkModeOff:
		contract.Body.LinkageMode = domain.LinkMode(ov.LinkageMode)
	}

	if ov.Draft == string(domain.DraftPolicyRefuse) {
		contract.Lifecycle.Draft = domain.DraftPolicyRefuse
	} else if ov.Draft == string(domain.DraftPolicyAllow) {
		contract.Lifecycle.Draft = domain.DraftPolicyAllow
	}
	if strings.TrimSpace(ov.HoldLabel) != "" {
		contract.Lifecycle.HoldLabel = strings.TrimSpace(ov.HoldLabel)
	}
	if ov.EnforceHoldLabel != nil {
		contract.Lifecycle.EnforceHoldLabel = *ov.EnforceHoldLabel
	}
	if strings.TrimSpace(ov.DoNotMergeLabel) != "" {
		contract.Lifecycle.DoNotMergeLabel = strings.TrimSpace(ov.DoNotMergeLabel)
	}
	if ov.AllowForks != nil {
		contract.Lifecycle.AllowForks = *ov.AllowForks
	}
	if authors := cleanStringSlice(ov.ExemptAuthors); len(authors) > 0 {
		contract.Lifecycle.ExemptAuthors = authors
	}
}

func applyTitlePattern(title *domain.TitleContract, pattern string, source string) {
	if m := standardTypePatternRegex.FindStringSubmatch(pattern); m != nil {
		title.AllowedTypes = strings.Split(m[1], "|")
		title.CustomPattern = ""
		title.AcceptsRevert = true
		title.Source = source
		return
	}
	title.CustomPattern = pattern
	title.AcceptsRevert = false
	title.Source = source
}

func readSourceControlYAMLPattern(repoRoot string) string {
	raw, err := os.ReadFile(filepath.Join(repoRoot, sourceControlYAMLPath))
	if err != nil {
		return ""
	}
	return parseSourceControlYAMLPattern(raw)
}

func pickTitlePattern(prTitlePattern string, subjectPattern string) string {
	for _, candidate := range []string{prTitlePattern, subjectPattern} {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			continue
		}
		if _, ignored := ignoredTitlePatterns[trimmed]; ignored {
			continue
		}
		return trimmed
	}
	return ""
}

func unquoteYAMLScalar(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && strings.HasPrefix(trimmed, "'") && strings.HasSuffix(trimmed, "'") {
		return strings.ReplaceAll(trimmed[1:len(trimmed)-1], "''", "'")
	}
	if len(trimmed) >= 2 && strings.HasPrefix(trimmed, `"`) && strings.HasSuffix(trimmed, `"`) {
		var unquoted string
		if err := json.Unmarshal([]byte(trimmed), &unquoted); err == nil {
			return unquoted
		}
		return trimmed[1 : len(trimmed)-1]
	}
	if idx := strings.Index(trimmed, " #"); idx != -1 {
		return strings.TrimSpace(trimmed[:idx])
	}
	if idx := strings.Index(trimmed, "\t#"); idx != -1 {
		return strings.TrimSpace(trimmed[:idx])
	}
	return trimmed
}

func cleanStringSlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func expandHomePath(raw string) string {
	if raw == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return raw
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, raw[2:])
		}
	}
	return raw
}

func resolveEnclosingRepoRoot(startDir string) (string, error) {
	abs, err := filepath.Abs(startDir)
	if err != nil {
		return "", err
	}
	current := abs
	for {
		if _, statErr := os.Stat(filepath.Join(current, ".git")); statErr == nil {
			return current, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs, nil
		}
		current = parent
	}
}

// ParseAutomationJSON parses raw automation.json bytes into a domain.AutomationConfig.
func ParseAutomationJSON(raw []byte, source string) (domain.AutomationConfig, error) {
	var auto automationFile
	if err := json.Unmarshal(raw, &auto); err != nil {
		return domain.AutomationConfig{}, fmt.Errorf("parse %s: %w", source, err)
	}
	return buildAutomationConfig(&auto, source), nil
}

// LoadRemote implements domain.RemoteContractDescriber by loading PR contract and automation
// configuration from a remote repository and layering local user config (without remote providers).
func (l *Loader) LoadRemote(ctx context.Context, repo string, ref string, reader domain.RemoteFileReader) (domain.PreflightConfig, error) {
	envCfg, err := l.loadEnvironment(false)
	if err != nil {
		return domain.PreflightConfig{}, err
	}
	cfg := domain.PreflightConfig{
		Contract: domain.DefaultPullRequestContract(),
	}
	if err := applyBaselinePRPolicy(&cfg, envCfg.PRContractPolicy); err != nil {
		return domain.PreflightConfig{}, err
	}
	if err := layerRemoteRepositoryConfig(ctx, repo, ref, reader, &cfg); err != nil {
		return domain.PreflightConfig{}, err
	}
	mergeEnvironment(&cfg, envCfg)
	if err := validateExternalProviders(cfg.ExternalProviders); err != nil {
		return domain.PreflightConfig{}, err
	}
	if err := validateWorkspaceProbeProviders(cfg.WorkspaceProbeProviders); err != nil {
		return domain.PreflightConfig{}, err
	}
	return cfg, nil
}

func validateExternalProviders(specs []domain.ExternalProviderSpec) error {
	seen := make(map[string]string, len(specs))
	for i, spec := range specs {
		id := strings.TrimSpace(spec.ID)
		manifest := spec.ManifestPath
		if manifest == "" {
			manifest = string(spec.Source)
		}
		if id == "" {
			return fmt.Errorf("external provider at index %d in %s has empty id", i, manifest)
		}
		if prev, exists := seen[id]; exists {
			return fmt.Errorf("duplicate external provider id %q declared in %s and %s", id, prev, manifest)
		}
		seen[id] = manifest
	}
	return nil
}

func validateWorkspaceProbeProviders(specs []domain.WorkspaceProbeSpec) error {
	seen := make(map[string]string, len(specs))
	for i, spec := range specs {
		id := strings.TrimSpace(spec.ID)
		manifest := spec.ManifestPath
		if manifest == "" {
			manifest = string(spec.Source)
		}
		if id == "" {
			return fmt.Errorf("workspace probe provider at index %d in %s has empty id", i, manifest)
		}
		if prev, exists := seen[id]; exists {
			return fmt.Errorf("duplicate workspace probe provider id %q declared in %s and %s", id, prev, manifest)
		}
		seen[id] = manifest
	}
	return nil
}

// LoadRemoteConfig layers PR contract and automation configuration for a remote owner/repo
// using a RemoteFileReader without touching local cwd repository files.
// Remote .preflight.json external providers are intentionally never loaded or executed.
func LoadRemoteConfig(ctx context.Context, repo string, ref string, reader domain.RemoteFileReader) (domain.PreflightConfig, error) {
	cfg := domain.PreflightConfig{
		Contract: domain.DefaultPullRequestContract(),
	}
	if err := layerRemoteRepositoryConfig(ctx, repo, ref, reader, &cfg); err != nil {
		return domain.PreflightConfig{}, err
	}
	return cfg, nil
}

func layerRemoteRepositoryConfig(ctx context.Context, repo string, ref string, reader domain.RemoteFileReader, cfg *domain.PreflightConfig) error {
	if reader == nil {
		return nil
	}

	// 1. Optional docs/conventions/source-control.yaml.
	if raw, found, err := reader.ReadRepoFile(ctx, repo, sourceControlYAMLPath, ref); err != nil {
		return fmt.Errorf("read remote %s:%s: %w", repo, sourceControlYAMLPath, err)
	} else if found {
		if yamlPattern := parseSourceControlYAMLPattern(raw); yamlPattern != "" {
			applyTitlePattern(&cfg.Contract.Title, yamlPattern, repo+":"+sourceControlYAMLPath)
			cfg.ConfigSources = append(cfg.ConfigSources, repo+":"+sourceControlYAMLPath)
		}
	}

	// 2. Optional automation.json or .github/automation.json.
	for _, candidate := range automationCandidates {
		raw, found, err := reader.ReadRepoFile(ctx, repo, candidate, ref)
		if err != nil {
			return fmt.Errorf("read remote %s:%s: %w", repo, candidate, err)
		}
		if !found {
			continue
		}
		if err := applyAutomationBytes(raw, repo+":"+candidate, cfg); err != nil {
			return err
		}
		break
	}

	// 3. Standard GitHub PR template locations.
	for _, candidate := range templateCandidates {
		raw, found, err := reader.ReadRepoFile(ctx, repo, candidate, ref)
		if err != nil {
			return fmt.Errorf("read remote %s:%s: %w", repo, candidate, err)
		}
		if !found {
			continue
		}
		sections := domain.ExtractTemplateSections(string(raw))
		if len(sections) > 0 {
			cfg.Contract.Body.RequiredSections = sections
			cfg.Contract.Body.TemplateSource = repo + ":" + candidate
			cfg.ConfigSources = append(cfg.ConfigSources, repo+":"+candidate)
		}
		break
	}

	// 4. Optional .preflight.json PR contract override (never trusting/executing remote providers).
	if raw, found, err := reader.ReadRepoFile(ctx, repo, repoPreflightFilename, ref); err != nil {
		return fmt.Errorf("read remote %s:%s: %w", repo, repoPreflightFilename, err)
	} else if found {
		var repoFile repoPreflightFile
		if err := json.Unmarshal(raw, &repoFile); err != nil {
			return fmt.Errorf("parse remote %s:%s: %w", repo, repoPreflightFilename, err)
		}
		if repoFile.SchemaVersion != "" && repoFile.SchemaVersion != domain.SchemaVersionExternalProvider {
			return fmt.Errorf("remote %s:%s has unsupported schemaVersion %q", repo, repoPreflightFilename, repoFile.SchemaVersion)
		}
		cfg.ConfigSources = append(cfg.ConfigSources, repo+":"+repoPreflightFilename)
		if repoFile.PRContract != nil {
			applyPRContractOverride(&cfg.Contract, repoFile.PRContract, repo+":"+repoPreflightFilename)
		}
	}

	return nil
}

func applyAutomationBytes(raw []byte, source string, cfg *domain.PreflightConfig) error {
	var auto automationFile
	if err := json.Unmarshal(raw, &auto); err != nil {
		return fmt.Errorf("parse %s: %w", source, err)
	}
	cfg.ConfigSources = append(cfg.ConfigSources, source)
	if pattern := pickTitlePattern(auto.Conventions.SourceControl.PRTitlePattern, auto.Conventions.SourceControl.SubjectPattern); pattern != "" {
		applyTitlePattern(&cfg.Contract.Title, pattern, source+":conventions.sourceControl")
	}
	if auto.Checks.PRContract != nil {
		applyPRContractOverride(&cfg.Contract, auto.Checks.PRContract, source+":checks.prContract")
	}
	cfg.Automation = buildAutomationConfig(&auto, source)
	return nil
}

func buildAutomationConfig(auto *automationFile, source string) domain.AutomationConfig {
	result := domain.AutomationConfig{
		Present: true,
		Source:  source,
	}
	langs := cleanStringSlice(auto.Checks.Languages)
	prePrCmd := strings.TrimSpace(auto.Checks.PrePrCommand)
	affectedCmd := strings.TrimSpace(auto.Checks.AffectedTestCommand)
	runChecks := auto.Checks.RunChecks.toDomain()
	if len(langs) > 0 || prePrCmd != "" || affectedCmd != "" || runChecks != nil {
		result.Checks = &domain.AutomationChecksPolicy{
			Languages:           langs,
			PrePrCommand:        prePrCmd,
			AffectedTestCommand: affectedCmd,
			RunChecks:           runChecks,
		}
	}
	if auto.WorkTracking != nil {
		wt := *auto.WorkTracking
		wt.Provider = strings.TrimSpace(wt.Provider)
		wt.StatusField = strings.TrimSpace(wt.StatusField)
		wt.Project = strings.TrimSpace(wt.Project)
		result.WorkTracking = &wt
	}
	if auto.WorkAdmission != nil {
		wa := *auto.WorkAdmission
		wa.BypassTags = cleanStringSlice(wa.BypassTags)
		result.WorkAdmission = &wa
	}
	if len(auto.Stages) > 0 {
		result.Stages = make(map[string]domain.StagePolicy, len(auto.Stages))
		for name, st := range auto.Stages {
			st.Mode = strings.TrimSpace(st.Mode)
			result.Stages[name] = st
		}
	}
	if len(auto.Capabilities) > 0 {
		result.Capabilities = make(map[string]domain.CapabilityPolicy, len(auto.Capabilities))
		for name, capPolicy := range auto.Capabilities {
			capPolicy.AllowedEffects = cleanStringSlice(capPolicy.AllowedEffects)
			result.Capabilities[name] = capPolicy
		}
	}
	return result
}

func parseSourceControlYAMLPattern(raw []byte) string {
	fields := make(map[string]string)
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		m := yamlScalarLineRegex.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key := m[1]
		if key != "pr_title_pattern" && key != "subject_pattern" {
			continue
		}
		val := unquoteYAMLScalar(m[2])
		if val == "" {
			continue
		}
		if _, ignored := ignoredTitlePatterns[val]; ignored {
			continue
		}
		fields[key] = val
	}
	if v := fields["pr_title_pattern"]; v != "" {
		return v
	}
	return fields["subject_pattern"]
}
