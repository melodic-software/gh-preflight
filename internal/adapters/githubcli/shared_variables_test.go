package githubcli_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
)

func TestDispatcherReadSharedVariable(t *testing.T) {
	const pages = `[{"variables":[{"name":"OTHER","value":"no"}]},{"variables":[{"name":"BUILD_BUDGET","value":"within-plan"}]}]`
	for name, tc := range map[string]struct {
		repo    string
		stdout  string
		stderr  string
		runErr  error
		want    string
		wantErr string
	}{
		"found on a later page": {repo: "ghe.example/acme/widget", stdout: pages, want: "within-plan"},
		"not shared":            {repo: "acme/widget", stdout: `[{"variables":[]}]`, wantErr: "not shared"},
		"request refused":       {repo: "acme/widget", stderr: "gh: Forbidden (HTTP 403)", runErr: errors.New("exit status 1"), wantErr: "403"},
		"malformed response":    {repo: "acme/widget", stdout: "{", wantErr: "parse"},
		"invalid repository":    {repo: "widget", wantErr: "invalid repository"},
	} {
		t.Run(name, func(t *testing.T) {
			var captured []string
			d := &githubcli.Dispatcher{
				Runner: func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
					captured = args
					return []byte(tc.stdout), []byte(tc.stderr), tc.runErr
				},
			}
			got, err := d.ReadSharedVariable(context.Background(), tc.repo, "build_budget")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err=%v want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v) want %q", got, err, tc.want)
			}
			wantArgs := []string{"api", "--paginate", "--slurp", "repos/acme/widget/actions/organization-variables?per_page=30", "--hostname", "ghe.example"}
			if !reflect.DeepEqual(captured, wantArgs) {
				t.Fatalf("args=%v want %v", captured, wantArgs)
			}
		})
	}
}
