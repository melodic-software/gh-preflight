package githubcli_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
)

func TestRepositoryClientReadSharedVariable(t *testing.T) {
	const pages = `[{"variables":[{"name":"OTHER","value":"no"}]},{"variables":[{"name":"BUILD_BUDGET","value":"within-plan"}]}]`
	var captured []string
	client := &githubcli.RepositoryClient{Runner: answeringRunner(&captured, pages, "", nil)}

	got, err := client.ReadSharedVariable(context.Background(), "ghe.example/acme/widget", "build_budget")
	if err != nil || got != "within-plan" {
		t.Fatalf("got (%q, %v) want within-plan from the second page", got, err)
	}
	wantArgs := []string{"api", "--paginate", "--slurp", "repos/acme/widget/actions/organization-variables?per_page=30", "--hostname", "ghe.example"}
	if !reflect.DeepEqual(captured, wantArgs) {
		t.Fatalf("args=%v want %v", captured, wantArgs)
	}

	if _, err := client.ReadSharedVariable(context.Background(), "ghe.example/acme/widget", "unknown"); err == nil || !strings.Contains(err.Error(), "not shared") {
		t.Fatalf("err=%v want one that says not shared", err)
	}
}
