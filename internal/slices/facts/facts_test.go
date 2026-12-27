package facts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/configloader"
	"github.com/melodic-software/gh-preflight/internal/domain"
	"github.com/melodic-software/gh-preflight/internal/slices/facts"
)

type fakeRepo struct {
	files   map[string]string
	metaErr error
	readErr error
	reads   []string
}

func (f *fakeRepo) GetRepositoryMetadata(context.Context, string) (domain.RepositoryMetadata, error) {
	return domain.RepositoryMetadata{ID: 1, Visibility: "public"}, f.metaErr
}

func (f *fakeRepo) ReadRepoFile(_ context.Context, _ string, path string, _ string) ([]byte, bool, error) {
	f.reads = append(f.reads, path)
	content, ok := f.files[path]
	return []byte(content), ok, f.readErr
}

func run(repo *fakeRepo, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := facts.RunCLI(context.Background(), args, facts.CommandDeps{
		Metadata:   repo,
		Automation: &configloader.Loader{},
		Files:      repo,
		Stdout:     &stdout,
		Stderr:     &stderr,
	})
	return code, stdout.String(), stderr.String()
}

func TestFactsProjectsDeclaredPolicy(t *testing.T) {
	const prefix = `{"schemaVersion":"repository-facts.v1","repository":"acme/widget","visibility":"public",`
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
			code, stdout, stderr := run(&fakeRepo{files: tc.files}, "-R", "acme/widget")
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

func TestFactsReadsOnlyTheAutomationPolicy(t *testing.T) {
	repo := &fakeRepo{files: map[string]string{"automation.json": `{}`, ".preflight.json": `not json`}}
	if code, _, stderr := run(repo, "--repo", "acme/widget"); code != domain.ExitOK {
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
			code, stdout, stderr := run(tc.repo, tc.args...)
			if code != domain.ExitConfigError || stdout != "" || !strings.Contains(stderr, tc.stderr) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
		})
	}
}
