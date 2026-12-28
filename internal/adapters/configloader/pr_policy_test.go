package configloader_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func loadWithPRPolicyBody(t *testing.T, body string) (domain.PreflightConfig, error) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("policy.json", `{"body":`+body+`}`)
	userConfig := write("config.json", `{"prContractPolicy":"policy.json"}`)
	loader := &configloader.Loader{
		UserConfigPath: userConfig,
		EnvLookup:      func(string) string { return "" },
	}
	return loader.Load(t.TempDir())
}

func TestLoaderParsesPRPolicySectionAliases(t *testing.T) {
	cases := []struct {
		name string
		body string
		want map[string][]string
	}{
		{
			name: "omitted",
			body: `{"requiredSections":["Fix"]}`,
		},
		{
			name: "empty lists",
			body: `{"requiredSections":["Fix"],"sectionAliases":{"Fix":[]}}`,
		},
		{
			name: "trimmed and keyed by the declared spelling",
			body: `{"requiredSections":["Summary","Fix"],"sectionAliases":{" fix ":[" Changes ","Changelog"]}}`,
			want: map[string][]string{"Fix": {"Changes", "Changelog"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWithPRPolicyBody(t, tc.body)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.Contract.Body.SectionAliases; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("SectionAliases = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestLoaderRejectsInvalidPRPolicySectionAliases(t *testing.T) {
	const sections = `"requiredSections":["Summary","Fix"],"optionalSections":["Follow-ups"]`
	cases := []struct {
		name    string
		aliases string
		wantErr string
	}{
		{"unknown canonical", `{"Fixes":["Changes"]}`, "not a required section"},
		{"optional canonical", `{"Follow-ups":["Later"]}`, "not a required section"},
		{"blank alias", `{"Fix":["  "]}`, "blank alias"},
		{"overlaps required", `{"Fix":["summary"]}`, "already declared"},
		{"overlaps optional", `{"Fix":["Follow-ups"]}`, "already declared"},
		{"overlaps itself", `{"Fix":["Fix"]}`, "already declared"},
		{"shared by two sections", `{"Fix":["Changes"],"Summary":["changes"]}`, "already declared"},
		{"repeated alias", `{"Fix":["Changes","Changes"]}`, "already declared"},
		{"wrong type", `{"Fix":"Changes"}`, "parse PR contract policy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWithPRPolicyBody(t, `{`+sections+`,"sectionAliases":`+tc.aliases+`}`)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}
