package prcreate_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/prcreate"
)

func TestPRCreateRefusesTheWordsOfThePolicy(t *testing.T) {
	for name, tc := range map[string]struct {
		words    domain.RefusedWords
		text     string
		wantCode int
	}{
		"listed word":      {domain.RefusedWords{"Pending"}, "_pending_", domain.ExitFindings},
		"no refused words": {nil, "N/A", domain.ExitOK},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := domain.PreflightConfig{Contract: domain.DefaultPullRequestContract()}
			cfg.Contract.Body.RequiredSections = []string{"Goal"}
			cfg.Contract.Body.RefusedWords = tc.words
			gw := &fakeGateway{}
			var stdout, stderr bytes.Buffer
			code := prcreate.RunCLI(
				context.Background(),
				[]string{"--title", "feat: x", "--body", "Closes #1\n\n## Goal\n\n" + tc.text + "\n"},
				prcreate.CommandDeps{
					Describer:    staticDescriber{cfg: cfg},
					SlugResolver: fakeSlugResolver{slug: "acme/widget"},
					Gateway:      gw,
					Renderer:     renderer.New(),
					Stdin:        strings.NewReader(""),
					Stdout:       &stdout,
					Stderr:       &stderr,
					WorkDir:      t.TempDir(),
				},
			)
			if code != tc.wantCode || gw.called != (tc.wantCode == domain.ExitOK) {
				t.Fatalf("exit = %d, gateway called = %t, stderr = %s; want exit %d", code, gw.called, stderr.String(), tc.wantCode)
			}
		})
	}
}
