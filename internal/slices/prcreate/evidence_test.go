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

func TestPRCreateRefusesEvidenceInAWrongPlace(t *testing.T) {
	const (
		image = "/tmp/shots/before.png"
		asset = "https://github.com/acme/widget/releases/download/v1/film.webm"
	)
	cfg := domain.PreflightConfig{
		Contract: domain.DefaultPullRequestContract(),
		Evidence: domain.EvidenceContract{
			PullRequestGuidance: "Publish it.",
			WrongPlaces:         []domain.WrongPlace{{Rule: "Wrong.", Patterns: []string{"/tmp/[^\\s)]+", "{repository}/releases/download/\\S+"}}},
		},
	}
	for name, tc := range map[string]struct {
		body     string
		args     []string
		wantCode int
	}{
		"path on this computer":           {body: "![before](" + image + ")", wantCode: domain.ExitFindings},
		"image that the command attaches": {body: "![before](" + image + ")", args: []string{"--attach", image + "#Before"}},
		"attached relative to the folder": {body: "![before](" + image + ")", args: []string{"--attach=before.png"}},
		"release of the current checkout": {body: asset, wantCode: domain.ExitFindings},
		"release of another repository":   {body: asset, args: []string{"-R", "acme/other"}},
	} {
		t.Run(name, func(t *testing.T) {
			gw := &fakeGateway{}
			var stdout, stderr bytes.Buffer
			code := prcreate.RunCLI(
				context.Background(),
				append([]string{"--title", "feat: x", "--body", "Closes #1\n\n" + tc.body}, tc.args...),
				prcreate.CommandDeps{
					Describer:       staticDescriber{cfg: cfg},
					RemoteDescriber: &fakeRemoteDescriber{cfg: cfg},
					RemoteReader:    noopRemoteReader{},
					SlugResolver:    fakeSlugResolver{slug: "acme/widget"},
					Gateway:         gw,
					Renderer:        renderer.New(),
					Stdin:           strings.NewReader(""),
					Stdout:          &stdout,
					Stderr:          &stderr,
					WorkDir:         "/tmp/shots",
				},
			)
			refused := strings.Contains(stderr.String(), domain.RuleEvidenceMisplaced) && strings.Contains(stderr.String(), "fix: Publish it.")
			if code != tc.wantCode || gw.called == refused || refused != (tc.wantCode != domain.ExitOK) {
				t.Fatalf("exit = %d, gateway called = %t, stderr = %s; want exit %d", code, gw.called, stderr.String(), tc.wantCode)
			}
		})
	}
}
