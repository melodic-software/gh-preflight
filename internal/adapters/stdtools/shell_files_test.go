package stdtools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMatchShellFilesReadsTheFirstLineOfFilesWithoutExtension(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	contents := map[string]string{
		"bin/deploy":     "#!/usr/bin/env bash\necho ok\n",
		"bin/posix":      "#! /bin/sh -eu\n",
		"bin/split":      "#!/usr/bin/env -S LANG=C dash\n",
		"bin/joined":     "#!/usr/bin/env -Sbash -e\n",
		"lib/sourced":    "# shellcheck disable=SC2034 shell=sh\n",
		"no-newline":     "#!/bin/sh",
		"run.sh":         "echo ok\n",
		"bin/tool":       "#!/usr/bin/env node\n",
		"bin/shiny":      "#!/bin/shiny\n",
		"LICENSE":        "MIT\n",
		"empty":          "",
		"template.tmpl":  "#!/bin/sh\n",
		".gitattributes": "* text=auto\n",
	}
	files := make([]string, 0, len(contents)+2)
	for name, text := range contents {
		target := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, name)
	}
	if err := os.Symlink("deploy", filepath.Join(repo, "bin", "link")); err == nil {
		files = append(files, "bin/link")
	}
	files = append(files, "bin/deleted")

	want := []string{"bin/deploy", "bin/joined", "bin/posix", "bin/split", "lib/sourced", "no-newline", "run.sh"}
	for _, match := range []func([]string) []string{
		NewShellCheckProvider(repo, "").MatchFiles,
		NewShfmtProvider(repo).MatchFiles,
	} {
		got := match(files)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("MatchFiles() = %v, want %v", got, want)
		}
	}
}
