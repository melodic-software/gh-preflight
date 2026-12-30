package configloader

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

var (
	synopsisBracketFlagPattern = regexp.MustCompile(`\[-[A-Za-z-]`)
	synopsisPlaceholderPattern = regexp.MustCompile(`(?:^|\s)--?[A-Za-z][A-Za-z0-9-]*\s+<[^>\n]+>`)
)

func decodeStrictJSON(raw string, target any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected content after JSON value")
	}
	return nil
}

func extractSectionJSONBlock(t *testing.T, markdown string, headingPrefix string) string {
	t.Helper()
	lines := strings.Split(markdown, "\n")
	inSection := false
	inJSON := false
	var buf bytes.Buffer
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inSection {
			if strings.HasPrefix(trimmed, headingPrefix) {
				inSection = true
			}
			continue
		}
		if !inJSON {
			if strings.HasPrefix(trimmed, "#") {
				break
			}
			if trimmed == "```json" {
				inJSON = true
			}
			continue
		}
		if trimmed == "```" {
			return buf.String()
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	t.Fatalf("README.md section %q missing a ```json code block", headingPrefix)
	return ""
}

func findMirroredCLISynopses(markdown string) []string {
	lines := strings.Split(markdown, "\n")
	inShellBlock := false
	var joined []string
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			joined = append(joined, strings.TrimSpace(current.String()))
			current.Reset()
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inShellBlock {
			if trimmed == "```bash" || trimmed == "```sh" || trimmed == "```shell" {
				inShellBlock = true
			}
			continue
		}
		if trimmed == "```" {
			flush()
			inShellBlock = false
			continue
		}
		if strings.HasSuffix(trimmed, `\`) {
			if current.Len() > 0 {
				current.WriteByte(' ')
			}
			current.WriteString(strings.TrimSpace(strings.TrimSuffix(trimmed, `\`)))
			continue
		}
		if current.Len() > 0 {
			current.WriteByte(' ')
		}
		current.WriteString(trimmed)
		flush()
	}
	flush()

	var matches []string
	for _, cmd := range joined {
		if !strings.HasPrefix(cmd, "gh preflight ") {
			continue
		}
		if synopsisBracketFlagPattern.MatchString(cmd) || synopsisPlaceholderPattern.MatchString(cmd) {
			matches = append(matches, cmd)
		}
	}
	return matches
}

func TestReadmeJSONExamplesMatchGoContracts(t *testing.T) {
	rawBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	markdown := string(rawBytes)

	var userCfg userConfigFile
	userJSON := extractSectionJSONBlock(t, markdown, "### User Config")
	if err := decodeStrictJSON(userJSON, &userCfg); err != nil {
		t.Errorf("README.md User Config JSON does not match userConfigFile: %v. Fix: update the README.md JSON example or configloader.userConfigFile so they match.", err)
	}

	var manifest providerManifestFile
	manifestJSON := extractSectionJSONBlock(t, markdown, "### External Provider Manifest")
	if err := decodeStrictJSON(manifestJSON, &manifest); err != nil {
		t.Errorf("README.md External Provider Manifest JSON does not match providerManifestFile: %v. Fix: update the README.md JSON example or configloader.providerManifestFile so they match.", err)
	}

	var facts domain.RepositoryFacts
	factsJSON := extractSectionJSONBlock(t, markdown, "### `gh preflight facts`")
	if err := decodeStrictJSON(factsJSON, &facts); err != nil {
		t.Errorf("README.md facts JSON does not match domain.RepositoryFacts: %v. Fix: update the README.md JSON example or domain.RepositoryFacts so they match.", err)
	}
}

func TestReadmeDoesNotMirrorCLIFlagSynopses(t *testing.T) {
	rawBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	matches := findMirroredCLISynopses(string(rawBytes))
	if len(matches) > 0 {
		t.Errorf("README.md mirrors CLI flag synopses that duplicate `gh preflight <command> --help` (%d found): %q. Fix: remove duplicated flag synopses from README.md and point readers to `gh preflight <command> --help`.", len(matches), matches)
	}
}

func TestFindMirroredCLISynopses(t *testing.T) {
	cases := []struct {
		name      string
		markdown  string
		wantCount int
	}{
		{
			name:      "rejects required-flag synopsis on any subcommand",
			markdown:  "```bash\ngh preflight facts -R [HOST/]OWNER/REPO --capability <name>\n```\n",
			wantCount: 1,
		},
		{
			name:      "rejects backslash-wrapped bracketed flag synopsis",
			markdown:  "```bash\ngh preflight future-cmd \\\n  [-C <dir>] [--json]\n```\n",
			wantCount: 1,
		},
		{
			name:      "rejects a synopsis in a shell fence",
			markdown:  "```shell\ngh preflight facts -R <OWNER/REPO>\n```\n",
			wantCount: 1,
		},
		{
			name:      "allows concrete examples and gh extension install",
			markdown:  "```bash\ngh extension install org/gh-preflight --pin <tag>\ngh preflight check --changed\n```\n",
			wantCount: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := findMirroredCLISynopses(tc.markdown)
			if len(got) != tc.wantCount {
				t.Fatalf("findMirroredCLISynopses() = %q (%d), want %d", got, len(got), tc.wantCount)
			}
		})
	}
}

func TestDecodeStrictJSONRejectsInvalidAndTrailingContent(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "unknown field", raw: `{"unknownFutureKey": true}`},
		{name: "trailing garbage", raw: `{} oops`},
		{name: "trailing second object", raw: `{} {"a": 1}`},
		{name: "trailing empty object", raw: `{} {}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg userConfigFile
			if err := decodeStrictJSON(tc.raw, &cfg); err == nil {
				t.Fatalf("expected decodeStrictJSON(%q) to fail", tc.raw)
			}
		})
	}
}
