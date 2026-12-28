package domain_test

import (
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// TestMatchGlobs exercises domain.MatchGlobs against sample repository paths.
func TestMatchGlobs(t *testing.T) {
	files := []string{
		".github/workflows/ci.yml",
		".github/workflows/release.yaml",
		".github/workflows/actions.lock",
		".github/actions/setup/action.yml",
		`scripts\build.ps1`,
		"internal/app/main.go",
		"README.md",
	}

	got := domain.MatchGlobs(files, []string{
		".github/workflows/*.{yml,yaml}",
		".github/actions/**/action.{yml,yaml}",
	})
	want := []string{
		".github/workflows/ci.yml",
		".github/workflows/release.yaml",
		".github/actions/setup/action.yml",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MatchGlobs() = %v, want %v", got, want)
	}

	psGot := domain.MatchGlobs(files, []string{"**/*.{ps1,psm1,psd1}"})
	if !reflect.DeepEqual(psGot, []string{"scripts/build.ps1"}) {
		t.Fatalf("pssa glob = %v, want [scripts/build.ps1]", psGot)
	}
}

func TestCompileGlobEdgeCases(t *testing.T) {
	re, err := domain.CompileGlob("docs/?/guide.{md,txt}")
	if err != nil {
		t.Fatalf("CompileGlob error: %v", err)
	}
	if !re.MatchString("docs/a/guide.md") || !re.MatchString("docs/1/guide.txt") {
		t.Fatalf("expected matches for docs/?/guide.{md,txt}")
	}
	if re.MatchString("docs/ab/guide.md") || re.MatchString("docs/a/guide.rst") {
		t.Fatalf("unexpected match for docs/?/guide.{md,txt}")
	}

	unclosed, err := domain.CompileGlob("foo/{bar")
	if err != nil {
		t.Fatalf("CompileGlob unclosed brace error: %v", err)
	}
	if !unclosed.MatchString("foo/{bar") {
		t.Fatalf("expected literal unclosed brace match")
	}
}
