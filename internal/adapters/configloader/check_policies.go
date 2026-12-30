package configloader

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func (l *Loader) discoverCheckPolicies(cfg *domain.PreflightConfig) {
	if cfg.RepoRoot == "" {
		return
	}
	shared := sharedPolicyRoot(cfg)
	if _, err := os.Stat(filepath.Join(cfg.RepoRoot, domain.MarkdownlintConfigFile)); err == nil {
		discoverCheckPolicy(cfg, shared, domain.MarkdownlintCheckID, domain.MarkdownlintConfigFile)
	}
	if dir := strings.TrimSpace(l.lookupEnv(domain.StandardsDirEnv)); dir != "" {
		shared, _ = filepath.Abs(dir)
	}
	discoverCheckPolicy(cfg, shared, domain.YamllintCheckID, domain.YamllintConfigFile)
	discoverCheckPolicy(cfg, shared, domain.HadolintCheckID, domain.HadolintConfigFile)
}

func sharedPolicyRoot(cfg *domain.PreflightConfig) string {
	if cfg.PRContractPolicy == "" {
		return ""
	}
	root, err := resolveEnclosingRepoRoot(filepath.Dir(cfg.PRContractPolicy))
	if err != nil || root == cfg.RepoRoot {
		return ""
	}
	return root
}

func discoverCheckPolicy(cfg *domain.PreflightConfig, dir, checkID, filename string) {
	if dir == "" || cfg.CheckPolicies[checkID] != "" {
		return
	}
	path := filepath.Join(dir, filename)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return
	}
	if cfg.CheckPolicies == nil {
		cfg.CheckPolicies = make(map[string]string)
	}
	cfg.CheckPolicies[checkID] = path
}
