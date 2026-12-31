package internal_test

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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

type goFile struct {
	path   string
	syntax *ast.File
}

func (f goFile) isTest() bool { return strings.HasSuffix(f.path, "_test.go") }

func (f goFile) imports(t *testing.T) []string {
	t.Helper()
	imports := make([]string, len(f.syntax.Imports))
	for i, spec := range f.syntax.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatalf("unquote import in %s: %v", f.path, err)
		}
		imports[i] = imported
	}
	return imports
}

func parseGoFiles(t *testing.T, fset *token.FileSet, dir string, mode parser.Mode) []goFile {
	t.Helper()
	var files []goFile
	err := filepath.WalkDir(filepath.Join("..", filepath.FromSlash(dir)), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".go" {
			return err
		}
		syntax, err := parser.ParseFile(fset, path, nil, mode)
		files = append(files, goFile{strings.TrimPrefix(filepath.ToSlash(path), "../"), syntax})
		return err
	})
	if err != nil {
		t.Fatalf("read the Go files of %s: %v", dir, err)
	}
	return files
}

func TestHexagonalAndVerticalSliceBoundaries(t *testing.T) {
	internalPrefix := readModulePath(t) + "/internal/"
	filesPerLayer := map[string]int{}
	for _, file := range parseGoFiles(t, token.NewFileSet(), "internal", parser.ImportsOnly) {
		if file.isTest() {
			continue
		}
		parts := strings.Split(path.Dir(strings.TrimPrefix(file.path, "internal/")), "/")
		filesPerLayer[parts[0]]++
		for _, imported := range file.imports(t) {
			checkLayerImport(t, internalPrefix, parts, file.path, imported)
		}
	}
	for _, layer := range []string{"domain", "app", "slices", "adapters"} {
		if filesPerLayer[layer] == 0 {
			t.Errorf("expected at least one production Go file in internal/%s, found 0", layer)
		}
	}
}

func checkLayerImport(t *testing.T, internalPrefix string, parts []string, path, imp string) {
	t.Helper()
	switch parts[0] {
	case "domain":
		if imp == "os" || strings.HasPrefix(imp, "os/") ||
			imp == "net" || strings.HasPrefix(imp, "net/") ||
			imp == "path/filepath" ||
			strings.HasPrefix(imp, internalPrefix) && !strings.HasPrefix(imp, internalPrefix+"domain/") {
			t.Errorf("boundary violation: internal/domain file %s must not import %q", path, imp)
		}

	case "app":
		if strings.HasPrefix(imp, internalPrefix+"slices/") ||
			strings.HasPrefix(imp, internalPrefix+"adapters/") {
			t.Errorf("boundary violation: internal/app file %s must not import %q", path, imp)
		}

	case "slices", "adapters":
		if len(parts) >= 2 {
			checkSiblingImport(t, internalPrefix, sourcePackage{parts[0], parts[1]}, path, imp)
		}
	}
}

func TestOnlyOnePackageImportsTheMarkdownParser(t *testing.T) {
	const allowed = "internal/domain/markdown"
	importers := map[string]bool{}
	fset := token.NewFileSet()
	for _, file := range slices.Concat(parseGoFiles(t, fset, "cmd", parser.ImportsOnly), parseGoFiles(t, fset, "internal", parser.ImportsOnly)) {
		for _, imported := range file.imports(t) {
			if strings.HasPrefix(imported, "github.com/yuin/goldmark") {
				importers[path.Dir(file.path)] = true
			}
		}
	}
	if !importers[allowed] {
		t.Errorf("expected %s to import the Markdown parser", allowed)
	}
	for importer := range importers {
		if importer != allowed {
			t.Errorf("boundary violation: %s must not import the Markdown parser. Fix: use %s, and extend it when something is missing.", importer, allowed)
		}
	}
}

type sourcePackage struct {
	layer, name string
}

func checkSiblingImport(t *testing.T, prefix string, source sourcePackage, path, imp string) {
	t.Helper()
	kind, other := "slice", "adapter"
	if source.layer == "adapters" {
		kind, other = other, kind
	}
	if sub, ok := strings.CutPrefix(imp, prefix+source.layer+"/"); ok {
		target, _, _ := strings.Cut(sub, "/")
		if target != source.name {
			t.Errorf("boundary violation: %s %q (%s) must not import sibling %s %q (%q)", kind, source.name, path, kind, target, imp)
		}
	}
	if strings.HasPrefix(imp, prefix+other+"s/") {
		t.Errorf("boundary violation: %s %q (%s) must not import %s %q", kind, source.name, path, other, imp)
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
	var violations []hardcodingViolation
	check := func(pos token.Pos, text string) {
		if tok, category, bad := checkTextForHardcoding(text, hostingOrg); bad {
			violations = append(violations, hardcodingViolation{
				file:     displayPath,
				line:     fset.Position(pos).Line,
				token:    tok,
				category: category,
			})
		}
	}

	ast.Inspect(parsed, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ImportSpec:
			if node.Name != nil {
				check(node.Pos(), node.Name.Name)
			}
			return false
		case *ast.BasicLit:
			check(node.Pos(), literalText(node))
		case *ast.Ident:
			check(node.Pos(), node.Name)
		}
		return true
	})
	for _, group := range parsed.Comments {
		for _, comment := range group.List {
			check(comment.Pos(), comment.Text)
		}
	}
	return violations
}

func literalText(literal *ast.BasicLit) string {
	if literal.Kind != token.STRING {
		return ""
	}
	if text, err := strconv.Unquote(literal.Value); err == nil {
		return text
	}
	return literal.Value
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
	files := slices.DeleteFunc(
		slices.Concat(
			parseGoFiles(t, fset, "cmd", parser.ParseComments),
			parseGoFiles(t, fset, "internal", parser.ParseComments),
		),
		func(file goFile) bool { return file.path == "internal/arch_test.go" },
	)
	if len(files) == 0 {
		t.Fatal("expected to inspect at least one Go file under cmd/ or internal/")
	}
	for _, file := range files {
		for _, violation := range findHardcodingViolations(fset, file.path, file.syntax, hostingOrg) {
			t.Error(formatHardcodingViolation(violation))
		}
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
	forbidden := []string{"os/exec", "net/http", "encoding/json", "path/filepath"}
	checked := 0
	for _, file := range parseGoFiles(t, token.NewFileSet(), "cmd/gh-preflight", parser.ImportsOnly) {
		if file.isTest() {
			continue
		}
		checked++
		for _, imported := range file.imports(t) {
			if slices.Contains(forbidden, imported) {
				t.Errorf("boundary violation: %s must stay a thin composition root and not import %q. Fix: move I/O, process execution, or parsing behind internal/adapters/* or internal/slices/*.", file.path, imported)
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one production Go file in cmd/gh-preflight")
	}
}
