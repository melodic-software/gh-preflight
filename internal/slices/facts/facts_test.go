package facts_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/facts"
)

const (
	publicVisibility   = "public"
	privateVisibility  = "private"
	internalVisibility = "internal"
)

type fakeRepo struct {
	files         map[string]string
	visibility    string
	userConfig    string
	variable      string
	metaErr       error
	readErr       error
	variableErr   error
	reads         []string
	variableReads []string
}

func (f *fakeRepo) GetRepositoryMetadata(context.Context, string) (domain.RepositoryMetadata, error) {
	visibility := cmp.Or(f.visibility, publicVisibility)
	return domain.RepositoryMetadata{ID: 1, Visibility: visibility, Private: visibility != publicVisibility}, f.metaErr
}

func (f *fakeRepo) ReadSharedVariable(_ context.Context, _ string, name string) (string, error) {
	f.variableReads = append(f.variableReads, name)
	return f.variable, f.variableErr
}

func (f *fakeRepo) ReadRepoFile(_ context.Context, _ string, path string, _ string) ([]byte, bool, error) {
	f.reads = append(f.reads, path)
	content, ok := f.files[path]
	return []byte(content), ok, f.readErr
}

func run(t *testing.T, repo *fakeRepo, args ...string) (int, string, string) {
	t.Helper()
	loader := &configloader.Loader{UserConfigPath: filepath.Join(t.TempDir(), "config.json")}
	if repo.userConfig != "" {
		if err := os.WriteFile(loader.UserConfigPath, []byte(repo.userConfig), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	code := facts.RunCLI(context.Background(), args, facts.CommandDeps{
		Metadata:   repo,
		Automation: loader,
		Files:      repo,
		Signal:     loader,
		Variables:  repo,
		Stdout:     &stdout,
		Stderr:     &stderr,
	})
	return code, stdout.String(), stderr.String()
}

func TestFactsProjectsDeclaredPolicy(t *testing.T) {
	const prefix = `{"schemaVersion":"repository-facts.v1","repository":"acme/widget","visibility":"public","usageAllowance":"available","changesAllowed":null,`
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no policy": {nil, `"changeLimit":null,"crossRepositoryRead":false}`},
		"everything declared": {
			map[string]string{"automation.json": `{"workAdmission":{"enabled":true,"highWater":2},"discovery":{"crossRepoRead":true}}`},
			`"changeLimit":2,"crossRepositoryRead":true}`,
		},
		"admission applies unless turned off": {
			map[string]string{"automation.json": `{"workAdmission":{"highWater":25},"discovery":{}}`},
			`"changeLimit":25,"crossRepositoryRead":false}`,
		},
		"no limit when admission is turned off": {
			map[string]string{"automation.json": `{"workAdmission":{"enabled":false,"highWater":2}}`},
			`"changeLimit":null,"crossRepositoryRead":false}`,
		},
		"no limit when undeclared": {
			map[string]string{"automation.json": `{"workAdmission":{"enabled":true},"discovery":{"crossRepoRead":false}}`},
			`"changeLimit":null,"crossRepositoryRead":false}`,
		},
		"fallback location": {
			map[string]string{".github/automation.json": `{"workAdmission":{"highWater":7}}`},
			`"changeLimit":7,"crossRepositoryRead":false}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, &fakeRepo{files: tc.files}, "-R", "acme/widget")
			if code != domain.ExitOK {
				t.Fatalf("exit=%d stderr=%s", code, stderr)
			}
			var got, want map[string]any
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout, err)
			}
			if err := json.Unmarshal([]byte(prefix+tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %s\nwant %s", stdout, prefix+tc.want)
			}
		})
	}
}

func factsFor(t *testing.T, repo *fakeRepo, args ...string) (domain.RepositoryFacts, string) {
	t.Helper()
	code, stdout, stderr := run(t, repo, append([]string{"-R", "acme/widget"}, args...)...)
	if code != domain.ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	var got domain.RepositoryFacts
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", stdout, err)
	}
	return got, stderr
}

func TestFactsReportsUsageAllowance(t *testing.T) {
	const signal = `{"usageAllowanceSignal":{"variable":"BUILD_BUDGET","availableValue":"within-plan"}}`
	readsSignal := []string{"BUILD_BUDGET"}
	for name, tc := range map[string]struct {
		repo   *fakeRepo
		want   domain.UsageAllowance
		reads  []string
		stderr string
	}{
		"public repository needs no signal":    {&fakeRepo{userConfig: "{"}, domain.UsageAllowanceAvailable, nil, ""},
		"signal holds the available value":     {&fakeRepo{visibility: privateVisibility, userConfig: signal, variable: "within-plan"}, domain.UsageAllowanceAvailable, readsSignal, ""},
		"signal holds another value":           {&fakeRepo{visibility: privateVisibility, userConfig: signal, variable: "overflow"}, domain.UsageAllowanceExhausted, readsSignal, ""},
		"internal repository needs the signal": {&fakeRepo{visibility: internalVisibility, userConfig: signal, variable: "overflow"}, domain.UsageAllowanceExhausted, readsSignal, ""},
		"signal cannot be read":                {&fakeRepo{visibility: privateVisibility, userConfig: signal, variableErr: errors.New("HTTP 403")}, domain.UsageAllowanceUnknown, readsSignal, "403"},
		"no user config":                       {&fakeRepo{visibility: privateVisibility}, domain.UsageAllowanceUnknown, nil, "usageAllowanceSignal"},
		"no signal configured":                 {&fakeRepo{visibility: privateVisibility, userConfig: `{}`}, domain.UsageAllowanceUnknown, nil, "usageAllowanceSignal"},
		"no available value configured":        {&fakeRepo{visibility: privateVisibility, userConfig: `{"usageAllowanceSignal":{"variable":"BUILD_BUDGET"}}`}, domain.UsageAllowanceUnknown, nil, "usageAllowanceSignal"},
		"malformed user config":                {&fakeRepo{visibility: privateVisibility, userConfig: "{"}, domain.UsageAllowanceUnknown, nil, "parse"},
	} {
		t.Run(name, func(t *testing.T) {
			got, stderr := factsFor(t, tc.repo)
			if got.UsageAllowance != tc.want || !reflect.DeepEqual(tc.repo.variableReads, tc.reads) {
				t.Fatalf("allowance=%q reads=%v, want %q %v", got.UsageAllowance, tc.repo.variableReads, tc.want, tc.reads)
			}
			if (tc.stderr == "") != (stderr == "") || !strings.Contains(stderr, tc.stderr) {
				t.Fatalf("stderr=%q want %q", stderr, tc.stderr)
			}
		})
	}
}

func TestFactsReportsWhetherACapabilityMayOpenPullRequests(t *testing.T) {
	yes, no := true, false
	forWorker := []string{"--capability", "worker"}
	const bothEffects = `"allowedEffects":["read-only","branch-push","pull-request-write"]`
	for name, tc := range map[string]struct {
		capabilities string
		args         []string
		want         *bool
	}{
		"allowed":                             {`{"worker":{"enabled":true,` + bothEffects + `}}`, forWorker, &yes},
		"effects not listed":                  {`{"worker":{"enabled":true}}`, forWorker, nil},
		"turned off without effects":          {`{"worker":{"enabled":false}}`, forWorker, &no},
		"turned off":                          {`{"worker":{"enabled":false,` + bothEffects + `}}`, forWorker, &no},
		"may push but not open pull requests": {`{"worker":{"enabled":true,"allowedEffects":["branch-push"]}}`, forWorker, &no},
		"may open pull requests but not push": {`{"worker":{"enabled":true,"allowedEffects":["pull-request-write"]}}`, forWorker, &no},
		"no effects":                          {`{"worker":{"enabled":true,"allowedEffects":[]}}`, forWorker, &no},
		"effects withheld without a switch":   {`{"worker":{"allowedEffects":["read-only"]}}`, forWorker, &no},
		"no switch":                           {`{"worker":{` + bothEffects + `}}`, forWorker, nil},
		"undeclared capability":               {`{"worker":{"enabled":true}}`, []string{"--capability", "other"}, nil},
		"no capability requested":             {`{"worker":{"enabled":true}}`, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			repo := &fakeRepo{files: map[string]string{"automation.json": `{"capabilities":` + tc.capabilities + `}`}}
			if got, _ := factsFor(t, repo, tc.args...); !reflect.DeepEqual(got.ChangesAllowed, tc.want) {
				t.Fatalf("changesAllowed=%v want %v", got.ChangesAllowed, tc.want)
			}
		})
	}
}

func TestFactsReadsOnlyTheAutomationPolicy(t *testing.T) {
	repo := &fakeRepo{files: map[string]string{"automation.json": `{}`, ".preflight.json": `not json`}}
	if code, _, stderr := run(t, repo, "--repo", "acme/widget"); code != domain.ExitOK {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	if want := []string{"automation.json"}; !reflect.DeepEqual(repo.reads, want) {
		t.Fatalf("reads=%v want %v", repo.reads, want)
	}
}

func TestFactsFailsWithoutOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		repo   *fakeRepo
		args   []string
		stderr string
	}{
		"unreadable repository is not reported as undeclared": {&fakeRepo{metaErr: errors.New("HTTP 404")}, []string{"-R", "acme/typo"}, "404"},
		"unreadable file":     {&fakeRepo{readErr: errors.New("HTTP 500")}, []string{"-R", "acme/widget"}, "500"},
		"malformed policy":    {&fakeRepo{files: map[string]string{"automation.json": "{"}}, []string{"-R", "acme/widget"}, "parse"},
		"missing repository":  {&fakeRepo{}, nil, "requires"},
		"invalid repository":  {&fakeRepo{}, []string{"-R", "widget"}, "requires"},
		"positional argument": {&fakeRepo{}, []string{"-R", "acme/widget", "extra"}, "unexpected"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, tc.repo, tc.args...)
			if code != domain.ExitConfigError || stdout != "" || !strings.Contains(stderr, tc.stderr) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
		})
	}
}
