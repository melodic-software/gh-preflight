package internal_test

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

type hardcodingViolation struct {
	file     string
	line     int
	token    string
	category string
}

var (
	homePathPatterns = []string{
		"/home/",
		"/users/",
		`c:\users\`,
		"c:/users/",
	}
	harnessTokenPattern = regexp.MustCompile(`(?i)\b(?:claude|codex|antigravity|cursor|copilot|windsurf)\b`)
)

func extractHostingOrg(modulePath string) string {
	parts := strings.Split(strings.TrimSpace(modulePath), "/")
	if len(parts) >= 3 && parts[1] != "" {
		return parts[1]
	}
	return ""
}

func checkTextForHardcoding(text string, hostingOrg string) (string, string, bool) {
	lower := strings.ToLower(text)
	if hostingOrg != "" && strings.Contains(lower, strings.ToLower(hostingOrg)) {
		return hostingOrg, "hosting-org", true
	}
	for _, prefix := range homePathPatterns {
		if strings.Contains(lower, prefix) {
			return prefix, "machine-home-path", true
		}
	}
	if match := harnessTokenPattern.FindString(text); match != "" {
		return match, "harness-identifier", true
	}
	return "", "", false
}

func findHardcodingViolations(fset *token.FileSet, displayPath string, parsed *ast.File, hostingOrg string) []hardcodingViolation {
	importPaths := make(map[*ast.BasicLit]struct{}, len(parsed.Imports))
	for _, imp := range parsed.Imports {
		importPaths[imp.Path] = struct{}{}
	}

	var violations []hardcodingViolation
	add := func(pos token.Pos, tok string, category string) {
		violations = append(violations, hardcodingViolation{
			file:     displayPath,
			line:     fset.Position(pos).Line,
			token:    tok,
			category: category,
		})
	}

	ast.Inspect(parsed, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BasicLit:
			if node.Kind != token.STRING {
				return true
			}
			if _, isImport := importPaths[node]; isImport {
				return true
			}
			val, err := strconv.Unquote(node.Value)
			if err != nil {
				val = node.Value
			}
			if tok, cat, bad := checkTextForHardcoding(val, hostingOrg); bad {
				add(node.Pos(), tok, cat)
			}
		case *ast.Ident:
			if tok, cat, bad := checkTextForHardcoding(node.Name, hostingOrg); bad {
				add(node.Pos(), tok, cat)
			}
		}
		return true
	})

	for _, cg := range parsed.Comments {
		for _, c := range cg.List {
			if tok, cat, bad := checkTextForHardcoding(c.Text, hostingOrg); bad {
				add(c.Pos(), tok, cat)
			}
		}
	}

	return violations
}

func formatHardcodingViolation(v hardcodingViolation) string {
	return "vendor/machine hardcoding in " + v.file + ":" + strconv.Itoa(v.line) +
		": found " + strconv.Quote(v.token) + " (" + v.category + "). " +
		"Fix: accept this value via user config, CLI flag, or environment variable instead of hardcoding org, user, machine, or harness identifiers. " +
		"Not a fix: renaming the identifier to an alias or adding an exclusion for production code."
}

func TestNoVendorOrMachineHardcoding(t *testing.T) {
	modulePath := readModulePath(t)
	hostingOrg := extractHostingOrg(modulePath)
	if hostingOrg == "" {
		t.Fatalf("could not derive hosting org from module path %q", modulePath)
	}

	fset := token.NewFileSet()
	roots := []struct {
		dir    string
		prefix string
	}{
		{dir: filepath.Join("..", "cmd"), prefix: "cmd"},
		{dir: ".", prefix: "internal"},
	}

	checkedFiles := 0
	for _, root := range roots {
		err := filepath.WalkDir(root.dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			rel, relErr := filepath.Rel(root.dir, path)
			if relErr != nil {
				return relErr
			}
			displayPath := filepath.ToSlash(filepath.Join(root.prefix, rel))
			if displayPath == "internal/arch_test.go" {
				return nil
			}
			checkedFiles++

			parsed, parseErr := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if parseErr != nil {
				t.Errorf("parse %s: %v", displayPath, parseErr)
				return nil
			}
			for _, v := range findHardcodingViolations(fset, displayPath, parsed, hostingOrg) {
				t.Error(formatHardcodingViolation(v))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root.dir, err)
		}
	}

	if checkedFiles == 0 {
		t.Fatal("expected to inspect at least one Go file under cmd/ or internal/")
	}
}

func TestScanGoFileForHardcodingCatchesViolations(t *testing.T) {
	fset := token.NewFileSet()
	syntheticHome := "/" + "home" + "/alice/.config/tool"
	src := "package sample\n\n" +
		"import \"github.com/example-org/gh-preflight/internal/domain\"\n\n" +
		"var _ = domain.ExitOK\n\n" +
		"const (\n" +
		"\torgLeak     = \"example-org\"\n" +
		"\thomeLeak    = " + strconv.Quote(syntheticHome) + "\n" +
		"\tharnessLeak = \"claude\"\n" +
		")\n"
	parsed, err := parser.ParseFile(fset, "sample.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse synthetic fixture: %v", err)
	}
	violations := findHardcodingViolations(fset, "sample.go", parsed, "example-org")
	if len(violations) != 3 {
		t.Fatalf("expected 3 hardcoding violations (hosting-org, machine-home-path, harness-identifier), got %d: %+v", len(violations), violations)
	}
}

func TestCmdCompositionRootThin(t *testing.T) {
	forbidden := map[string]bool{
		"os/exec":       true,
		"net/http":      true,
		"encoding/json": true,
		"path/filepath": true,
	}
	fset := token.NewFileSet()
	cmdDir := filepath.Join("..", "cmd", "gh-preflight")
	checked := 0
	err := filepath.WalkDir(cmdDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		checked++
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
			if forbidden[imp] {
				t.Errorf("boundary violation: cmd/gh-preflight/%s must stay a thin composition root and not import %q. Fix: move I/O, process execution, or parsing behind internal/adapters/* or internal/slices/*.", d.Name(), imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", cmdDir, err)
	}
	if checked == 0 {
		t.Fatal("expected at least one production Go file in cmd/gh-preflight")
	}
}
