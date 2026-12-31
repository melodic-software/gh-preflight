package issue_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/renderer"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/issue"
)

func TestIssueCommandsRefuseEvidenceInAWrongPlace(t *testing.T) {
	const (
		asset = "https://github.com/acme/widget/releases/download/v1/film.webm"
		body  = "## Context\n\n" + asset + "\n\n## Acceptance criteria\n\n- [ ] Passes\n"
	)
	tmp := t.TempDir()
	contractPath := writeContractFile(t, tmp, sampleIssueContractJSON)
	plan := filepath.Join(tmp, "plan.json")
	if err := os.WriteFile(plan, []byte(`{"items":[{"id":"a","type":"task","title":"Show it","sections":{"context":"`+asset+`","acceptance":"Passes"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	evidence := domain.EvidenceContract{
		IssueGuidance: "Attach it.",
		WrongPlaces:   []domain.WrongPlace{{Rule: "No storage.", Patterns: []string{"{repository}/releases/download/\\S+"}}},
	}
	for name, args := range map[string][]string{
		"validate": {"validate", "--type", "task", "--title", "Show it", "--body", body},
		"create":   {"create", "--type", "task", "--title", "Show it", "--body", body},
		"tree":     {"tree", "--file", plan},
	} {
		for origin, wantCode := range map[string]int{"acme/widget": domain.ExitFindings, "acme/other": domain.ExitOK} {
			t.Run(name+" for "+origin, func(t *testing.T) {
				store := newFakeStore()
				var output bytes.Buffer
				code := issue.RunCLI(context.Background(), append(args, "--contract", contractPath), issue.CommandDeps{
					Describer:    staticDescriber{cfg: domain.PreflightConfig{Evidence: evidence}},
					SlugResolver: fakeSlugResolver{slug: origin},
					Store:        store,
					Renderer:     renderer.New(),
					Stdin:        strings.NewReader(""),
					Stdout:       &output,
					Stderr:       &output,
					WorkDir:      tmp,
				})
				requireExit(t, code, wantCode, output.String(), "")
				if wantCode == domain.ExitOK {
					return
				}
				requireNothingCreated(t, store)
				if !strings.Contains(output.String(), domain.RuleEvidenceMisplaced) || !strings.Contains(output.String(), "Attach it.") {
					t.Fatalf("expected the place for evidence, got %s", output.String())
				}
			})
		}
	}
}
