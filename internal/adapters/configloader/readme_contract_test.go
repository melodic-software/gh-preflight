package configloader

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

var readmeFlagSynopsisPattern = regexp.MustCompile(`(?m)^gh preflight (?:describe|facts|pr(?: scaffold| create)?|check|issue (?:validate|create|tree)|dispatch|peers|\[\-C [^\]]+\] peers)\b[^\n]*\[--`)

func decodeStrictJSON(raw string, target any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		return os.ErrInvalid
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
	matches := readmeFlagSynopsisPattern.FindAllString(string(rawBytes), -1)
	if len(matches) > 0 {
		t.Errorf("README.md mirrors CLI flag synopses that duplicate `gh preflight <command> --help` (%d found): %q. Fix: remove duplicated flag synopses from README.md and point readers to `gh preflight <command> --help`.", len(matches), matches)
	}
}

func TestDecodeStrictJSONRejectsUnknownField(t *testing.T) {
	var cfg userConfigFile
	if err := decodeStrictJSON(`{"unknownFutureKey": true}`, &cfg); err == nil {
		t.Fatal("expected decodeStrictJSON to reject unknown key")
	}
}
