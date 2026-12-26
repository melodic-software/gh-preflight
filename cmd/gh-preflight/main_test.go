package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestRootRouterCommands(t *testing.T) {
	tmp := t.TempDir()

	t.Run("help and version", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		if code := run(context.Background(), []string{"--help"}, tmp, strings.NewReader(""), &out, &errBuf); code != domain.ExitOK {
			t.Fatalf("help exit = %d", code)
		}
		if !strings.Contains(out.String(), "gh preflight") {
			t.Fatalf("unexpected help output: %s", out.String())
		}

		out.Reset()
		if code := run(context.Background(), []string{"--version"}, tmp, strings.NewReader(""), &out, &errBuf); code != domain.ExitOK {
			t.Fatalf("version exit = %d", code)
		}
		if !strings.Contains(out.String(), "gh-preflight ") {
			t.Fatalf("unexpected version output: %s", out.String())
		}
	})

	t.Run("describe on clean repo", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{"describe", "--repo", tmp, "--json"}, tmp, strings.NewReader(""), &out, &errBuf)
		if code != domain.ExitOK {
			t.Fatalf("describe exit = %d stderr=%s", code, errBuf.String())
		}
		if !strings.Contains(out.String(), `"schemaVersion": "gh-preflight.v1"`) {
			t.Fatalf("unexpected describe output: %s", out.String())
		}
	})

	t.Run("pr validation via root router", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{"pr", "--repo", tmp, "--title", "feat: demo", "--body", "Closes #1"}, tmp, strings.NewReader(""), &out, &errBuf)
		if code != domain.ExitOK {
			t.Fatalf("pr exit = %d stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
	})

	t.Run("unknown command exits 2", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{"unknown-cmd"}, tmp, strings.NewReader(""), &out, &errBuf)
		if code != domain.ExitConfigError {
			t.Fatalf("unknown exit = %d, want %d", code, domain.ExitConfigError)
		}
	})
}
