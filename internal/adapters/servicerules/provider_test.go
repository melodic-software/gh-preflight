package servicerules

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	runningCommit = "0123456789abcdef0123456789abcdef01234567"
	unknownCommit = "ffffffffffffffffffffffffffffffffffffffff"
	stuckCommit   = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	newestCommit  = "main"
	schemaFolder  = "schemas"
	schemaName    = "service.schema.json"
	settingsFile  = "service.json"
	testTimeLimit = 200 * time.Millisecond
	contractBody  = `{"error":"denied","config_contract":{"source_commit":"` + runningCommit + `","ignored_sections":["checks"]}}`

	runningSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["version"],
  "properties": {
    "version": {"const": 1},
    "checks": {"type": "object", "additionalProperties": false},
    "jobs": {"$ref": "./jobs.schema.json"}
  }
}`
	jobsSchema = `{
  "propertyNames": {"enum": ["build", "deploy"]},
  "additionalProperties": {
    "type": "object",
    "additionalProperties": false,
    "properties": {"host": {"type": "string", "pattern": "^(?!localhost$).+$"}}
  }
}`
)

type publishedRules map[string]map[string]string

func (p publishedRules) ReadRepoDirectory(ctx context.Context, _ string, directory string, ref string) (map[string]string, error) {
	if ref == stuckCommit {
		waitPastTheLimit(ctx)
		return nil, ctx.Err()
	}
	if directory != schemaFolder {
		return nil, nil
	}
	return p[ref], nil
}

func waitPastTheLimit(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(20 * testTimeLimit):
	}
}

func serviceAnswering(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func providerFor(t *testing.T, address string, settings string) *Provider {
	t.Helper()
	repoRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoRoot, settingsFile), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	return New(domain.RunningServiceRules{
		Address:          address,
		File:             settingsFile,
		SchemaRepository: "acme/rules",
		SchemaPath:       schemaFolder + "/" + schemaName,
	}, publishedRules{
		runningCommit: {schemaName: runningSchema, "jobs.schema.json": jobsSchema},
		newestCommit:  {schemaName: `{}`},
	}, domain.RepoContext{RepoRoot: repoRoot, Profile: domain.ProfileFast, ChangedOnly: true})
}

func run(t *testing.T, provider *Provider) []domain.Diagnostic {
	t.Helper()
	findings, err := provider.Run(context.Background(), []string{settingsFile}, provider.repoCtx)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	return findings
}

func TestSettingsWithinTheRulesOfTheRunningServicePass(t *testing.T) {
	address := serviceAnswering(t, contractBody)
	for name, settings := range map[string]string{
		"known settings":     `{"version":1,"jobs":{"build":{"host":"ci.example"}}}`,
		"an ignored section": `{"version":1,"checks":{"newer":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if findings := run(t, providerFor(t, address, settings)); len(findings) != 0 {
				t.Fatalf("findings = %+v, want none", findings)
			}
		})
	}
}

func TestSettingsAreHeldToTheRulesOfTheRunningService(t *testing.T) {
	address := serviceAnswering(t, contractBody)
	for name, tc := range map[string]struct {
		settings string
		rule     string
		message  string
	}{
		"an unknown section fails by name":               {`{"version":1,"setup":{"command":"prepare"}}`, ruleUnknownSetting, `does not know the setting "setup"`},
		"an unknown nested setting fails by its path":    {`{"version":1,"jobs":{"build":{"retries":2}}}`, ruleUnknownSetting, `does not know the setting "jobs.build.retries"`},
		"an unknown name in a closed list fails by name": {`{"version":1,"jobs":{"nightly":{}}}`, ruleUnknownSetting, `does not know the setting "nightly"`},
		"a refused value fails with its place":           {`{"version":1,"jobs":{"build":{"host":"localhost"}}}`, ruleRefusedValue, `/jobs/build/host`},
	} {
		t.Run(name, func(t *testing.T) {
			findings := run(t, providerFor(t, address, tc.settings))
			if len(findings) != 1 {
				t.Fatalf("findings = %+v, want exactly one", findings)
			}
			got := findings[0]
			if got.Severity != domain.SeverityError || got.Rule != tc.rule || got.File != settingsFile || !strings.Contains(got.Message, tc.message) {
				t.Fatalf("finding = %+v, want an error %q about %s", got, tc.rule, tc.message)
			}
			if !strings.Contains(got.Remediation, "merge and deploy the update of the service's rules first") {
				t.Fatalf("remediation %q does not say to update the service first", got.Remediation)
			}
		})
	}
}

func TestRulesThatDeclareTheirOwnAddressStillFindTheirSiblings(t *testing.T) {
	const declaredAddress = `{"$id": "https://rules.example/v1/` + schemaName + `",`
	provider := providerFor(t, serviceAnswering(t, contractBody), `{"version":1,"jobs":{"nightly":{}}}`)
	provider.reader = publishedRules{runningCommit: {
		schemaName:         strings.Replace(runningSchema, "{", declaredAddress, 1),
		"jobs.schema.json": jobsSchema,
	}}
	findings := run(t, provider)
	if len(findings) != 1 || findings[0].Rule != ruleUnknownSetting {
		t.Fatalf("findings = %+v, want the unknown setting", findings)
	}
}

func TestUnansweredQuestionWarnsAndPasses(t *testing.T) {
	const settings = `{"version":1,"setup":{}}`
	const nothingListens = "http://127.0.0.1:1"
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		waitPastTheLimit(r.Context())
	}))
	t.Cleanup(silent.Close)

	contract := func(commit string, ignored string) string {
		return `{"config_contract":{"source_commit":"` + commit + `","ignored_sections":` + ignored + `}}`
	}
	cases := map[string]struct {
		address string
		reason  string
	}{
		"unreachable":              {address: nothingListens, reason: "refused"},
		"silent":                   {address: silent.URL, reason: "deadline exceeded"},
		"no contract":              {address: serviceAnswering(t, `{"error":"denied"}`), reason: "states no rules"},
		"no JSON":                  {address: serviceAnswering(t, `<html></html>`), reason: "states no rules"},
		"a branch, not a commit":   {address: serviceAnswering(t, contract(newestCommit, "[]")), reason: "states no rules"},
		"no ignored sections":      {address: serviceAnswering(t, contract(runningCommit, "null")), reason: "states no rules"},
		"rules that are not there": {address: serviceAnswering(t, contract(unknownCommit, "[]")), reason: unknownCommit},
		"rules that do not arrive": {address: serviceAnswering(t, contract(stuckCommit, "[]")), reason: "deadline exceeded"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			provider := providerFor(t, tc.address, settings)
			provider.timeLimit = testTimeLimit
			findings := run(t, provider)
			if len(findings) != 1 || findings[0].Severity != domain.SeverityWarning {
				t.Fatalf("findings = %+v, want one warning", findings)
			}
			if message := findings[0].Message; !strings.Contains(message, "Not checked") || !strings.Contains(message, tc.reason) {
				t.Fatalf("message = %q, want it to say why: %q", message, tc.reason)
			}
		})
	}
}

func TestSettingsThatAreNotJSONFail(t *testing.T) {
	provider := providerFor(t, serviceAnswering(t, contractBody), `{"version":`)
	_, err := provider.Run(context.Background(), []string{settingsFile}, provider.repoCtx)
	if err == nil || !strings.Contains(err.Error(), settingsFile) {
		t.Fatalf("Run() error = %v, want one that names %s", err, settingsFile)
	}
}

func TestRunsForAChangedFileOrTheFullProfile(t *testing.T) {
	other := []string{"main.go"}
	withSettings := []string{"main.go", settingsFile}
	cases := map[string]struct {
		profile     domain.Profile
		changedOnly bool
		files       []string
		removed     bool
		want        bool
	}{
		"changed":                          {profile: domain.ProfileFast, changedOnly: true, files: withSettings, want: true},
		"unchanged":                        {profile: domain.ProfileFast, changedOnly: true, files: other},
		"fast profile over all files":      {profile: domain.ProfileFast, files: withSettings},
		"full profile over all files":      {profile: domain.ProfileFull, files: withSettings, want: true},
		"full profile with it unchanged":   {profile: domain.ProfileFull, changedOnly: true, files: other, want: true},
		"changed by removal":               {profile: domain.ProfileFast, changedOnly: true, files: withSettings, removed: true},
		"full profile without such a file": {profile: domain.ProfileFull, files: other, removed: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			provider := providerFor(t, "", `{}`)
			provider.repoCtx.Profile = tc.profile
			provider.repoCtx.ChangedOnly = tc.changedOnly
			if tc.removed {
				if err := os.Remove(filepath.Join(provider.repoCtx.RepoRoot, settingsFile)); err != nil {
					t.Fatal(err)
				}
			}
			if got := len(provider.MatchFiles(tc.files)) > 0; got != tc.want {
				t.Fatalf("runs = %t, want %t", got, tc.want)
			}
		})
	}
}
