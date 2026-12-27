package configloader

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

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

func LoadRemoteConfig(ctx context.Context, repo string, ref string, reader domain.RemoteFileReader) (domain.PreflightConfig, error) {
	cfg := domain.PreflightConfig{
		Contract: domain.DefaultPullRequestContract(),
	}
	if err := layerRemoteRepositoryConfig(ctx, repo, ref, reader, &cfg); err != nil {
		return domain.PreflightConfig{}, err
	}
	return cfg, nil
}

func (l *Loader) LoadRemoteAutomation(ctx context.Context, repo string, reader domain.RemoteFileReader) (domain.AutomationConfig, error) {
	raw, source, err := readRemoteAutomation(ctx, repo, "", reader)
	if err != nil || source == "" {
		return domain.AutomationConfig{}, err
	}
	return ParseAutomationJSON(raw, source)
}

func readRemoteAutomation(ctx context.Context, repo string, ref string, reader domain.RemoteFileReader) ([]byte, string, error) {
	for _, candidate := range automationCandidates {
		raw, found, err := reader.ReadRepoFile(ctx, repo, candidate, ref)
		if err != nil {
			return nil, "", fmt.Errorf("read remote %s:%s: %w", repo, candidate, err)
		}
		if found {
			return raw, repo + ":" + candidate, nil
		}
	}
	return nil, "", nil
}

func layerRemoteRepositoryConfig(ctx context.Context, repo string, ref string, reader domain.RemoteFileReader, cfg *domain.PreflightConfig) error {
	if reader == nil {
		return nil
	}

	if raw, found, err := reader.ReadRepoFile(ctx, repo, sourceControlYAMLPath, ref); err != nil {
		return fmt.Errorf("read remote %s:%s: %w", repo, sourceControlYAMLPath, err)
	} else if found {
		if yamlPattern := parseSourceControlYAMLPattern(raw); yamlPattern != "" {
			applyTitlePattern(&cfg.Contract.Title, yamlPattern, repo+":"+sourceControlYAMLPath)
			cfg.ConfigSources = append(cfg.ConfigSources, repo+":"+sourceControlYAMLPath)
		}
	}

	raw, source, err := readRemoteAutomation(ctx, repo, ref, reader)
	if err != nil {
		return err
	}
	if source != "" {
		if err := applyAutomationBytes(raw, source, cfg); err != nil {
			return err
		}
	}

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
