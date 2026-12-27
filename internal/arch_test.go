package internal_test

import (
	"bufio"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func readModulePath(t *testing.T) string {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "go.mod"))
	if err != nil {
		t.Fatalf("open go.mod: %v", err)
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if mod, ok := strings.CutPrefix(line, "module "); ok {
			return strings.TrimSpace(mod)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan go.mod: %v", err)
	}
	t.Fatal("module directive not found in go.mod")
	return ""
}

func TestHexagonalAndVerticalSliceBoundaries(t *testing.T) {
	modulePath := readModulePath(t)
	internalPrefix := modulePath + "/internal/"

	fset := token.NewFileSet()
	seenLayers := map[string]int{
		"domain":   0,
		"app":      0,
		"slices":   0,
		"adapters": 0,
	}

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}

		relDir := filepath.ToSlash(filepath.Dir(path))
		if relDir == "." {
			return nil
		}
		parts := strings.Split(relDir, "/")
		layer := parts[0]
		if _, tracked := seenLayers[layer]; tracked {
			seenLayers[layer]++
		}

		parsed, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Errorf("parse %s: %v", path, parseErr)
			return nil
		}

		for _, impSpec := range parsed.Imports {
			imp, unquoteErr := strconv.Unquote(impSpec.Path.Value)
			if unquoteErr != nil {
				t.Errorf("unquote import in %s: %v", path, unquoteErr)
				continue
			}

			switch layer {
			case "domain":
				if imp == "os" || strings.HasPrefix(imp, "os/") ||
					imp == "net" || strings.HasPrefix(imp, "net/") ||
					imp == "path/filepath" ||
					strings.HasPrefix(imp, internalPrefix) {
					t.Errorf("boundary violation: internal/domain file %s must not import %q", path, imp)
				}

			case "app":
				if strings.HasPrefix(imp, internalPrefix+"slices/") ||
					strings.HasPrefix(imp, internalPrefix+"adapters/") {
					t.Errorf("boundary violation: internal/app file %s must not import %q", path, imp)
				}

			case "slices":
				if len(parts) < 2 {
					continue
				}
				ownSlice := parts[1]
				if sub, ok := strings.CutPrefix(imp, internalPrefix+"slices/"); ok {
					targetSlice := strings.Split(sub, "/")[0]
					if targetSlice != ownSlice {
						t.Errorf("boundary violation: slice %q (%s) must not import sibling slice %q (%q)", ownSlice, path, targetSlice, imp)
					}
				}
				if strings.HasPrefix(imp, internalPrefix+"adapters/") {
					t.Errorf("boundary violation: slice %q (%s) must not import adapter %q", ownSlice, path, imp)
				}

			case "adapters":
				if len(parts) < 2 {
					continue
				}
				ownAdapter := parts[1]
				if sub, ok := strings.CutPrefix(imp, internalPrefix+"adapters/"); ok {
					targetAdapter := strings.Split(sub, "/")[0]
					if targetAdapter != ownAdapter {
						t.Errorf("boundary violation: adapter %q (%s) must not import sibling adapter %q (%q)", ownAdapter, path, targetAdapter, imp)
					}
				}
				if strings.HasPrefix(imp, internalPrefix+"slices/") {
					t.Errorf("boundary violation: adapter %q (%s) must not import slice %q", ownAdapter, path, imp)
				}
			}
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}

	for layer, count := range seenLayers {
		if count == 0 {
			t.Errorf("expected at least one production Go file in internal/%s, found 0", layer)
		}
	}
}
