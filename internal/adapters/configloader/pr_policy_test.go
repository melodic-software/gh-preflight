package configloader_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

func loadWithPRPolicyBody(t *testing.T, body string) (domain.PreflightConfig, error) {
	t.Helper()
	return loadWithPRPolicy(t, `{"body":`+body+`}`)
}

func loadWithPRPolicy(t *testing.T, policy string) (domain.PreflightConfig, error) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("policy.json", policy)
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

func TestLoaderReadsWhereEvidenceBelongs(t *testing.T) {
	const evidence = `{
		"guidance": "Use {place}: {command}.",
		"exampleGuidance": "Fence an example.",
		"places": {
			"pullRequest": {"section": "Proof", "place": "a document", "command": "publish <number>"},
			"issue": {"section": "goal", "place": "a note", "command": "create <number>"}
		},
		"wrongPlaces": [{"rule": "No storage.", "patterns": ["/store/"]}, {"rule": "No branch."}],
		"later": true
	}`
	cfg, err := loadWithPRPolicy(t, `{"body":{"requiredSections":["Proof"],"sectionGuidance":{"Proof":"Show it."}},"evidence":`+evidence+`}`)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.EvidenceContract{
		PullRequestGuidance: "Use a document: publish <number>.",
		IssueGuidance:       "Use a note: create <number>.",
		ExampleGuidance:     "Fence an example.",
		WrongPlaces:         []domain.WrongPlace{{Rule: "No storage.", Patterns: []string{"/store/"}}, {Rule: "No branch."}},
	}
	if !reflect.DeepEqual(cfg.Evidence, want) {
		t.Errorf("Evidence = %+v, want %+v", cfg.Evidence, want)
	}
	if scaffold := domain.ScaffoldPRBody(cfg.Contract.Body); !strings.Contains(scaffold, "## Proof\n\n<!-- Show it. Use a document: publish <number>. -->\n") {
		t.Errorf("scaffold = %s, want the place of evidence in its section", scaffold)
	}
}

func TestLoaderReadsSectionLines(t *testing.T) {
	cfg, err := loadWithPRPolicyBody(t, `{"requiredSections":["Proof"],"optionalSections":["Later"],"sectionLines":{
		"Proof":[{"description":"One per criterion."},{"label":"Not checked","description":"What and why.","missing":"Nothing"}],
		"later":[{"missing":"None"}]
	}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]domain.SectionLine{
		"Proof": {{Description: "One per criterion."}, {Label: "Not checked", Description: "What and why.", Missing: "Nothing"}},
		"later": {{Missing: "None"}},
	}
	if got := cfg.Contract.Body.SectionLines; !reflect.DeepEqual(got, want) {
		t.Errorf("SectionLines = %+v, want %+v", got, want)
	}

	for lines, wantErr := range map[string]string{
		`{"Other":[{"label":"Commit"}]}`:                    "not a declared section",
		`{"Proof":[{"label":"Commit"},{"label":"Commit"}]}`: "is repeated",
	} {
		if _, err := loadWithPRPolicyBody(t, `{"requiredSections":["Proof"],"sectionLines":`+lines+`}`); err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%s: error = %v, want it to contain %q", lines, err, wantErr)
		}
	}
}

func TestEmptyMarkerListAllowsNoMarkerAndAbsentListKeepsTheDefault(t *testing.T) {
	defaults := domain.DefaultPullRequestContract().Body
	for policy, want := range map[string][2][]string{
		`{}`:                       {defaults.NonClosingMarkers, defaults.NoIssueMarkers},
		`{"nonClosingMarkers":[]}`: {{}, defaults.NoIssueMarkers},
		`{"noIssueMarkers":[]}`:    {defaults.NonClosingMarkers, {}},
		`{"nonClosingMarkers":[],"noIssueMarkers":[]}`: {{}, {}},
	} {
		cfg, err := loadWithPRPolicyBody(t, policy)
		if err != nil {
			t.Fatal(err)
		}
		if got := [2][]string{cfg.Contract.Body.NonClosingMarkers, cfg.Contract.Body.NoIssueMarkers}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: markers = %q, want %q", policy, got, want)
		}
	}
}

func TestLoaderReadsRefusedWordsFromTheTopLevelOfThePolicy(t *testing.T) {
	for policy, want := range map[string]domain.RefusedWords{
		`{"refusedWords":["Pending"," N/A "]}`:           {"Pending", "N/A"},
		`{"refusedWords":["Pending"],"body":{}}`:         {"Pending"},
		`{"body":{"refusedWords":["Pending"]}}`:          nil,
		`{"body":{"requiredSections":["Verification"]}}`: nil,
	} {
		cfg, err := loadWithPRPolicy(t, policy)
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.Contract.Body.RefusedWords; !slices.Equal(got, want) {
			t.Errorf("%s: RefusedWords = %q, want %q", policy, got, want)
		}
	}
}
