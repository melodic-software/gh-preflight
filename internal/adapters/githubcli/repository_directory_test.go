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

func TestDispatcherReadRepoDirectory(t *testing.T) {
	const listing = `{"data":{"repository":{"object":{"entries":[{"name":"a.json","object":{"text":"{}"}},{"name":"nested","object":{}}]}}}}`
	for name, tc := range map[string]struct {
		repo           string
		directory      string
		stdout         string
		stderr         string
		runErr         error
		want           map[string]string
		wantExpression string
		wantErr        string
	}{
		"text files by name":       {repo: "ghe.example/acme/widget", directory: "schemas/v1", stdout: listing, want: map[string]string{"a.json": "{}"}, wantExpression: "expression=abc:schemas/v1"},
		"root directory":           {repo: "ghe.example/acme/widget", directory: ".", stdout: listing, want: map[string]string{"a.json": "{}"}, wantExpression: "expression=abc:"},
		"no such directory":        {repo: "ghe.example/acme/widget", directory: "gone", stdout: `{"data":{"repository":{"object":null}}}`, want: map[string]string{}, wantExpression: "expression=abc:gone"},
		"request refused":          {repo: "acme/widget", stderr: "gh: Forbidden (HTTP 403)", runErr: errors.New("exit status 1"), wantErr: "403"},
		"response that is no JSON": {repo: "acme/widget", stdout: "{", wantErr: "parse"},
		"invalid repository":       {repo: "widget", wantErr: "invalid repository"},
	} {
		t.Run(name, func(t *testing.T) {
			var captured []string
			d := &githubcli.Dispatcher{
				Runner: func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
					captured = args
					return []byte(tc.stdout), []byte(tc.stderr), tc.runErr
				},
			}
			got, err := d.ReadRepoDirectory(context.Background(), tc.repo, tc.directory, "abc")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err=%v want %q", err, tc.wantErr)
				}
				return
			}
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
