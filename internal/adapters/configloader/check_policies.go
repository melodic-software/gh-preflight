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
	var shared string
	if cfg.PRContractPolicy != "" {
		root, err := resolveEnclosingRepoRoot(filepath.Dir(cfg.PRContractPolicy))
		if err == nil && root != cfg.RepoRoot {
			shared = root
		}
	}
	discover := func(dir, id, filename string) {
		if dir == "" || cfg.CheckPolicies[id] != "" {
			return
		}
		base := filepath.Join(dir, filename)
		if info, err := os.Lstat(base); err == nil && info.Mode().IsRegular() {
			if cfg.CheckPolicies == nil {
				cfg.CheckPolicies = make(map[string]string)
			}
			cfg.CheckPolicies[id] = base
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.RepoRoot, domain.MarkdownlintConfigFile)); err == nil {
		discover(shared, domain.MarkdownlintCheckID, domain.MarkdownlintConfigFile)
	}
	if dir := strings.TrimSpace(l.lookupEnv(domain.StandardsDirEnv)); dir != "" {
		shared, _ = filepath.Abs(dir)
	}
	discover(shared, domain.YamllintCheckID, domain.YamllintConfigFile)
	discover(shared, domain.HadolintCheckID, domain.HadolintConfigFile)
}
