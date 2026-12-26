package stdtools

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestPrepareZizmorConfigNormalizesSelectorIgnores(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "zizmor.yaml")
	raw := `rules:
  example-rule:
    ignore:
      - deploy.yml#build.token
      - deploy.yml#release.sign
      - ci.yml:12:4
      - other.yml
  preserved-rule:
    config:
      threshold: 2
    ignore:
      - audit.yml
`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	effectivePath, cleanup, err := prepareZizmorConfig(cfgPath)
	if err != nil {
		t.Fatalf("prepareZizmorConfig() error: %v", err)
	}
	if effectivePath == cfgPath {
		t.Fatalf("expected temp file path when #selector entries are rewritten, got original %q", effectivePath)
	}

	normalizedBytes, err := os.ReadFile(effectivePath)
	if err != nil {
		t.Fatalf("read temp config %q: %v", effectivePath, err)
	}

	var parsed struct {
		Rules map[string]struct {
			Config map[string]int `yaml:"config"`
			Ignore []string       `yaml:"ignore"`
		} `yaml:"rules"`
	}
	if err := yaml.Unmarshal(normalizedBytes, &parsed); err != nil {
		t.Fatalf("unmarshal normalized YAML: %v\n%s", err, string(normalizedBytes))
	}

	wantIgnore := []string{"deploy.yml", "ci.yml:12:4", "other.yml"}
	if !reflect.DeepEqual(parsed.Rules["example-rule"].Ignore, wantIgnore) {
		t.Fatalf("example-rule.ignore = %v, want %v", parsed.Rules["example-rule"].Ignore, wantIgnore)
	}
	if parsed.Rules["preserved-rule"].Config["threshold"] != 2 {
		t.Fatalf("expected preserved-rule.config.threshold=2, got %+v", parsed.Rules["preserved-rule"].Config)
	}
	if !reflect.DeepEqual(parsed.Rules["preserved-rule"].Ignore, []string{"audit.yml"}) {
		t.Fatalf("preserved-rule.ignore = %v, want [audit.yml]", parsed.Rules["preserved-rule"].Ignore)
	}

	cleanup()
	if _, statErr := os.Stat(effectivePath); !os.IsNotExist(statErr) {
		t.Fatalf("expected cleanup to remove temp file %q, statErr=%v", effectivePath, statErr)
	}
}

func TestPrepareZizmorConfigNoOpForStandardOrInvalidYAML(t *testing.T) {
	tmp := t.TempDir()

	standardPath := filepath.Join(tmp, "standard.yaml")
	standardYAML := `rules:
  example-rule:
    ignore:
      - ci.yml
      - release.yml:10:5
`
	if err := os.WriteFile(standardPath, []byte(standardYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	effectivePath, cleanup, err := prepareZizmorConfig(standardPath)
	if err != nil {
		t.Fatalf("prepareZizmorConfig(standard) error: %v", err)
	}
	if effectivePath != standardPath {
		cleanup()
		t.Fatalf("expected original path %q when no #selector entries exist, got %q", standardPath, effectivePath)
	}
	cleanup()
	if _, statErr := os.Stat(standardPath); statErr != nil {
		t.Fatalf("cleanup must not remove original config file: %v", statErr)
	}

	invalidPath := filepath.Join(tmp, "invalid.yaml")
	if err := os.WriteFile(invalidPath, []byte("rules: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	effectiveInvalid, cleanupInvalid, err := prepareZizmorConfig(invalidPath)
	if err != nil {
		t.Fatalf("prepareZizmorConfig(invalid) error: %v", err)
	}
	if effectiveInvalid != invalidPath {
		cleanupInvalid()
		t.Fatalf("expected original path on invalid YAML, got %q", effectiveInvalid)
	}
	cleanupInvalid()
}

func TestZizmorProviderRunUsesNormalizedTempConfigAndCleansUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stub uses POSIX sh")
	}
	tmp := t.TempDir()
	wfDir := filepath.Join(tmp, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "deploy.yml"), []byte("name: deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	repoConfigPath := filepath.Join(tmp, ".github", "zizmor.yaml")
	repoConfig := `rules:
  example-rule:
    ignore:
      - deploy.yml#attest.token
      - deploy.yml:14:2
`
	if err := os.WriteFile(repoConfigPath, []byte(repoConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	recordedConfigPathFile := filepath.Join(tmp, "recorded-config-path.txt")
	recordedConfigBodyFile := filepath.Join(tmp, "recorded-config-body.yaml")
	stubBin := filepath.Join(tmp, "fake-zizmor")
	script := `#!/bin/sh
cfg=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--config" ]; then
    cfg="$2"
    shift 2
    continue
  fi
  shift
done
printf '%s' "$cfg" > "` + recordedConfigPathFile + `"
cp "$cfg" "` + recordedConfigBodyFile + `"
echo '[]'
exit 0
`
	if err := os.WriteFile(stubBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	provider := &ZizmorProvider{Binary: stubBin}
	diags, err := provider.Run(context.Background(), []string{".github/workflows/deploy.yml"}, domain.RepoContext{
		RepoRoot: tmp,
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics, got %+v", diags)
	}

	usedPathBytes, err := os.ReadFile(recordedConfigPathFile)
	if err != nil {
		t.Fatalf("read recorded config path: %v", err)
	}
	usedPath := strings.TrimSpace(string(usedPathBytes))
	if usedPath == "" || usedPath == repoConfigPath {
		t.Fatalf("expected normalized temp config path, got %q", usedPath)
	}

	usedBodyBytes, err := os.ReadFile(recordedConfigBodyFile)
	if err != nil {
		t.Fatalf("read recorded config body: %v", err)
	}
	usedBody := string(usedBodyBytes)
	if strings.Contains(usedBody, "#attest.token") {
		t.Fatalf("expected #selector stripped from config passed to zizmor:\n%s", usedBody)
	}
	if !strings.Contains(usedBody, "deploy.yml") || !strings.Contains(usedBody, "deploy.yml:14:2") {
		t.Fatalf("expected normalized workflow filename and line ignore preserved:\n%s", usedBody)
	}

	if _, statErr := os.Stat(usedPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected temp config %q to be removed after Run(), statErr=%v", usedPath, statErr)
	}
}
