package githubcli_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
)

func TestRepositoryClientReadRepoDirectory(t *testing.T) {
	const listing = `{"data":{"repository":{"object":{"entries":[{"name":"a.json","object":{"text":"{}"}},{"name":"nested","object":{}}]}}}}`
	for name, tc := range map[string]struct {
		directory      string
		stdout         string
		want           map[string]string
		wantExpression string
	}{
		"text files by name": {"schemas/v1", listing, map[string]string{"a.json": "{}"}, "expression=abc:schemas/v1"},
		"root directory":     {".", listing, map[string]string{"a.json": "{}"}, "expression=abc:"},
		"no such directory":  {"gone", `{"data":{"repository":{"object":null}}}`, map[string]string{}, "expression=abc:gone"},
	} {
		t.Run(name, func(t *testing.T) {
			var captured []string
			client := &githubcli.RepositoryClient{Runner: answeringRunner(&captured, tc.stdout, "", nil)}
			got, err := client.ReadRepoDirectory(context.Background(), "ghe.example/acme/widget", tc.directory, "abc")
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got (%v, %v) want %v", got, err, tc.want)
			}
			for _, arg := range []string{"owner=acme", "name=widget", tc.wantExpression, "ghe.example"} {
				if !slices.Contains(captured, arg) {
					t.Fatalf("args=%v lack %q", captured, arg)
				}
			}
		})
	}
}

func TestRepositoryClientReadsFailWithTheirCause(t *testing.T) {
	reads := map[string]func(client *githubcli.RepositoryClient, repo string) error{
		"directory": func(client *githubcli.RepositoryClient, repo string) error {
			_, err := client.ReadRepoDirectory(context.Background(), repo, "schemas", "abc")
			return err
		},
		"shared variable": func(client *githubcli.RepositoryClient, repo string) error {
			_, err := client.ReadSharedVariable(context.Background(), repo, "build_budget")
			return err
		},
	}
	for name, tc := range map[string]struct {
		repo   string
		stdout string
		stderr string
		runErr error
		want   string
	}{
		"request refused":          {repo: "acme/widget", stderr: "gh: Forbidden (HTTP 403)", runErr: errors.New("exit status 1"), want: "403"},
		"response that is no JSON": {repo: "acme/widget", stdout: "{", want: "parse"},
		"invalid repository":       {repo: "widget", want: "invalid repository"},
	} {
		for source, read := range reads {
			t.Run(source+"/"+name, func(t *testing.T) {
				client := &githubcli.RepositoryClient{Runner: answeringRunner(new([]string), tc.stdout, tc.stderr, tc.runErr)}
				if err := read(client, tc.repo); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err=%v want %q", err, tc.want)
				}
			})
		}
	}
}

func answeringRunner(captured *[]string, stdout, stderr string, err error) func(context.Context, string, []string, []byte) ([]byte, []byte, error) {
	return func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
		*captured = args
		return []byte(stdout), []byte(stderr), err
	}
}
