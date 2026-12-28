package servicerules

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	CheckID          = "running-service-rules"
	defaultTimeLimit = 10 * time.Second
)

type Provider struct {
	rules     domain.RunningServiceRules
	reader    domain.RemoteDirectoryReader
	repoCtx   domain.RepoContext
	timeLimit time.Duration
}

func New(rules domain.RunningServiceRules, reader domain.RemoteDirectoryReader, repoCtx domain.RepoContext) *Provider {
	return &Provider{rules: rules, reader: reader, repoCtx: repoCtx, timeLimit: defaultTimeLimit}
}

func (p *Provider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        CheckID,
		Summary:   fmt.Sprintf("Validates %s with the rules that the running service uses", p.rules.File),
		Profiles:  []domain.Profile{domain.ProfileFast, domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"config"},
		FileGlobs: []string{p.rules.File},
		Trusted:   true,
		Source:    string(domain.ExternalSourceUser),
	}
}

func (p *Provider) MatchFiles(files []string) []string {
	changed := p.repoCtx.ChangedOnly && slices.Contains(files, p.rules.File)
	if !changed && p.repoCtx.Profile != domain.ProfileFull {
		return nil
	}
	if _, err := os.Stat(p.settingsPath()); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return []string{p.rules.File}
}

func (p *Provider) Probe(context.Context, domain.RepoContext) domain.CapabilityProbe {
	return domain.CapabilityProbe{Available: true}
}

func (p *Provider) Run(ctx context.Context, _ []string, _ domain.RepoContext) ([]domain.Diagnostic, error) {
	content, err := os.ReadFile(p.settingsPath())
	if err != nil {
		return nil, err
	}
	settings, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", p.rules.File, err)
	}

	ctx, cancel := context.WithTimeout(ctx, p.timeLimit)
	defer cancel()
	stated, err := readContract(ctx, p.rules.Address)
	if err != nil {
		return p.notChecked(err), nil
	}
	schema, err := p.readSchema(ctx, stated.SourceCommit)
	if err != nil {
		return p.notChecked(fmt.Errorf("its rules at commit %s: %w", stated.SourceCommit, err)), nil
	}

	if sections, ok := settings.(map[string]any); ok {
		for _, ignored := range stated.IgnoredSections {
			delete(sections, ignored)
		}
	}
	err = schema.Validate(settings)
	var failure *jsonschema.ValidationError
	if errors.As(err, &failure) {
		return refusalsOf(failure, p.rules.File), nil
	}
	return nil, err
}

func (p *Provider) readSchema(ctx context.Context, commit string) (*jsonschema.Schema, error) {
	files, err := p.reader.ReadRepoDirectory(ctx, p.rules.SchemaRepository, path.Dir(p.rules.SchemaPath), commit)
	if err != nil {
		return nil, err
	}
	return compileSchema(files, path.Base(p.rules.SchemaPath))
}

func (p *Provider) settingsPath() string {
	return filepath.Join(p.repoCtx.RepoRoot, filepath.FromSlash(p.rules.File))
}

func (p *Provider) notChecked(reason error) []domain.Diagnostic {
	return []domain.Diagnostic{{
		CheckID:  CheckID,
		Severity: domain.SeverityWarning,
		File:     p.rules.File,
		Message:  fmt.Sprintf("Not checked whether the running service knows every setting in %s: %v.", p.rules.File, reason),
	}}
}
