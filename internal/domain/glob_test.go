package domain_test

import (
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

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

func TestCompileGlobDoubleStar(t *testing.T) {
	for pattern, paths := range map[string]map[string]bool{
		"a**z":     {"az": true, "a/b/z": true, "a/b": false},
		"**/x.go":  {"x.go": true, "a/b/x.go": true, "ax.go": false},
		"a/{b,}/c": {"a/b/c": true, "a//c": true, "a/,/c": false},
	} {
		re, err := domain.CompileGlob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for path, want := range paths {
			if got := re.MatchString(path); got != want {
				t.Errorf("%q matches %q = %t, want %t", pattern, path, got, want)
			}
		}
	}
}

func TestCompileGlobKeepsMultibyteCharacters(t *testing.T) {
	files := []string{"conf/a.toml", "conf/é.toml", "conf/{a,é}.toml", "日本/é.toml", "conf/Ã©.toml"}
	want := map[string][]string{
		"conf/{a,é}.toml":   {"conf/a.toml", "conf/é.toml"},
		"conf/{{}a,é}.toml": {"conf/{a,é}.toml"},
		"conf/é.toml":       {"conf/é.toml"},
		"日本/?.toml":         {"日本/é.toml"},
	}
	got := map[string][]string{}
	for pattern := range want {
		got[pattern] = domain.MatchGlobs(files, []string{pattern})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MatchGlobs() = %q, want %q", got, want)
	}
}
