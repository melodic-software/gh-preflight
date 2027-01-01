package githubcli_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

type recordedCall struct {
	args  []string
	stdin string
}

func TestWorkItemClientOperations(t *testing.T) {
	var calls []recordedCall
	client := &githubcli.WorkItemClient{
		Runner: func(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
			calls = append(calls, recordedCall{args: append([]string(nil), args...), stdin: string(stdin)})
			return workItemResponse(args)
		},
	}

	ctx := context.Background()
	created, err := client.CreateIssue(ctx, domain.CreateIssueRequest{
		Repo:       "acme/widget",
		Title:      "Add feature",
		Body:       "## Summary\n\nDetails",
		NativeType: "Feature",
		Labels:     []string{"triage"},
	})
	if err != nil {
		t.Fatalf("CreateIssue error: %v", err)
	}
	assertIssueCreated(t, created, calls[0].stdin)

	if err := client.LinkSubIssue(ctx, "acme/widget", 10, 9001); err != nil {
		t.Fatalf("LinkSubIssue error: %v", err)
	}
	assertArgs(t, calls[1], "api -X POST repos/acme/widget/issues/10/sub_issues -F sub_issue_id=9001")

	blocker, err := client.GetIssue(ctx, "acme/widget", 7)
	if err != nil || blocker.ID != 7001 {
		t.Fatalf("GetIssue = (%+v, %v)", blocker, err)
	}

	if err := client.LinkBlockedBy(ctx, "acme/widget", 42, 7001); err != nil {
		t.Fatalf("LinkBlockedBy error: %v", err)
	}
	assertArgs(t, calls[3], "api -X POST repos/acme/widget/issues/42/dependencies/blocked_by -F issue_id=7001")

	fields, err := client.ListOrgIssueFields(ctx, "", "acme")
	if err != nil {
		t.Fatalf("ListOrgIssueFields error: %v", err)
	}
	assertPriorityField(t, fields)

	if err := client.SetIssueFieldValues(ctx, "acme/widget", 42, []domain.IssueFieldValue{
		{FieldID: 501, FieldName: "Priority", OptionID: 601, Value: "High"},
	}); err != nil {
		t.Fatalf("SetIssueFieldValues error: %v", err)
	}
	assertPayloadContains(t, calls[5].stdin, `"field_id":501`, `"value":"High"`)

	if err := client.AttachArtifact(ctx, "acme/widget", 42, domain.IssueArtifactSpec{
		Name: "spec",
		Path: "/tmp/spec.md",
	}); err != nil {
		t.Fatalf("AttachArtifact error: %v", err)
	}
	wantArtifactArgs := []string{"issue", "artifact", "create", "42", "--body-file", "/tmp/spec.md", "--name", "spec", "-R", "acme/widget"}
	if !reflect.DeepEqual(calls[6].args, wantArtifactArgs) {
		t.Fatalf("artifact args = %v, want %v", calls[6].args, wantArtifactArgs)
	}
}

func assertArgs(t *testing.T, call recordedCall, want string) {
	t.Helper()
	if got := strings.Join(call.args, " "); got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func assertPriorityField(t *testing.T, fields []domain.OrgIssueField) {
	t.Helper()
	if len(fields) != 1 || fields[0].ID != 501 || len(fields[0].Options) != 1 || fields[0].Options[0].Name != "High" {
		t.Fatalf("unexpected fields: %+v", fields)
	}
}

func assertIssueCreated(t *testing.T, created domain.CreatedIssue, payload string) {
	t.Helper()
	if created.ID != 9001 || created.Number != 42 || created.URL != "https://github.com/acme/widget/issues/42" {
		t.Fatalf("unexpected CreatedIssue: %+v", created)
	}
	var createPayload map[string]any
	if err := json.Unmarshal([]byte(payload), &createPayload); err != nil {
		t.Fatalf("invalid create payload JSON: %v", err)
	}
	if createPayload["type"] != "Feature" {
		t.Fatalf("expected native type 'Feature', got %v", createPayload["type"])
	}
}

func workItemResponse(args []string) ([]byte, []byte, error) {
	switch {
	case len(args) >= 4 && args[0] == "api" && args[2] == "POST" && strings.HasSuffix(args[3], "/issues"):
		return []byte(`{"id":9001,"number":42,"html_url":"https://github.com/acme/widget/issues/42"}`), nil, nil
	case len(args) >= 2 && args[0] == "api" && strings.HasSuffix(args[1], "/issues/7"):
		return []byte(`{"id":7001,"number":7,"html_url":"https://github.com/acme/widget/issues/7"}`), nil, nil
	case len(args) >= 2 && args[0] == "api" && strings.HasPrefix(args[1], "orgs/acme/issue-fields"):
		return []byte(`[{"id":501,"name":"Priority","data_type":"single_select","options":[{"id":601,"name":"High"}]}]`), nil, nil
	default:
		return []byte(`{}`), nil, nil
	}
}

func TestRepositoryClientReadRepoFile(t *testing.T) {
	var captured []string
	client := &githubcli.RepositoryClient{
		Runner: func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
			captured = append([]string(nil), args...)
			if strings.Contains(args[1], "missing.json") {
				return nil, []byte("gh: Not Found (HTTP 404)"), errors.New("exit status 1")
			}
			return []byte(`{"schemaVersion":1}`), nil, nil
		},
	}

	ctx := context.Background()
	content, found, err := client.ReadRepoFile(ctx, "acme/widget", "automation.json", "main")
	if err != nil || !found || string(content) != `{"schemaVersion":1}` {
		t.Fatalf("ReadRepoFile(found) = (%q, %t, %v)", string(content), found, err)
	}
	if !strings.Contains(captured[1], "repos/acme/widget/contents/automation.json?ref=main") {
		t.Fatalf("unexpected endpoint args: %v", captured)
	}

	_, found, err = client.ReadRepoFile(ctx, "acme/widget", "missing.json", "")
	if err != nil || found {
		t.Fatalf("ReadRepoFile(404) = (found=%t, err=%v), want (false, nil)", found, err)
	}

}

func TestRepositoryClientGetRepositoryMetadata(t *testing.T) {
	var calls [][]string
	client := &githubcli.RepositoryClient{
		Runner: func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
			calls = append(calls, append([]string(nil), args...))
			switch {
			case len(args) >= 2 && args[1] == "repos/acme/private-app":
				return []byte(`{"id":424242,"visibility":"private","private":true}`), nil, nil
			case len(args) >= 2 && args[1] == "repos/acme/legacy-priv":
				return []byte(`{"id":525252,"private":true}`), nil, nil
			case len(args) >= 2 && args[1] == "repos/acme/missing":
				return nil, []byte("gh: Not Found (HTTP 404)"), errors.New("exit status 1")
			default:
				return []byte(`{"id":0,"visibility":"public","private":false}`), nil, nil
			}
		},
	}

	ctx := context.Background()
	for _, repo := range []string{"ghe.example/acme/private-app", "acme/legacy-priv"} {
		meta, err := client.GetRepositoryMetadata(ctx, repo)
		if err != nil {
			t.Fatalf("GetRepositoryMetadata(%s) error: %v", repo, err)
		}
		if meta.Visibility != "private" || !meta.Private {
			t.Fatalf("unexpected meta for %s: %+v", repo, meta)
		}
	}
	if !strings.Contains(strings.Join(calls[0], " "), "--hostname ghe.example") {
		t.Fatalf("expected --hostname ghe.example in %v", calls[0])
	}

	if _, err := client.GetRepositoryMetadata(ctx, "acme/missing"); err == nil {
		t.Fatalf("expected error for missing repo")
	}
	if _, err := client.GetRepositoryMetadata(ctx, "acme/zero-id"); err == nil {
		t.Fatalf("expected error for invalid zero id")
	}
}

func TestWorkItemAndRepositoryClientsPreserveExplicitHostname(t *testing.T) {
	var calls [][]string
	runner := func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return enterpriseResponse(args)
	}

	ctx := context.Background()
	repo := "ghe.example/team/project"

	repositories := &githubcli.RepositoryClient{Runner: runner}
	if _, found, err := repositories.ReadRepoFile(ctx, repo, "automation.json", "main"); err != nil || !found {
		t.Fatalf("ReadRepoFile error=%v found=%t", err, found)
	}

	client := &githubcli.WorkItemClient{Runner: runner}
	if _, err := client.CreateIssue(ctx, domain.CreateIssueRequest{Repo: repo, Title: "Test", Body: "Body"}); err != nil {
		t.Fatalf("CreateIssue error: %v", err)
	}
	if _, err := client.GetIssue(ctx, repo, 7); err != nil {
		t.Fatalf("GetIssue error: %v", err)
	}
	if err := client.LinkSubIssue(ctx, repo, 1, 9001); err != nil {
		t.Fatalf("LinkSubIssue error: %v", err)
	}
	if err := client.LinkBlockedBy(ctx, repo, 42, 7001); err != nil {
		t.Fatalf("LinkBlockedBy error: %v", err)
	}
	if err := client.LinkRelatesTo(ctx, repo, 42, 7001); err != nil {
		t.Fatalf("LinkRelatesTo error: %v", err)
	}
	if _, err := client.ListOrgIssueFields(ctx, "ghe.example", "team"); err != nil {
		t.Fatalf("ListOrgIssueFields error: %v", err)
	}
	if err := client.SetIssueFieldValues(ctx, repo, 42, []domain.IssueFieldValue{{FieldID: 501, FieldName: "Priority", Value: "High"}}); err != nil {
		t.Fatalf("SetIssueFieldValues error: %v", err)
	}
	if err := client.AttachArtifact(ctx, repo, 42, domain.IssueArtifactSpec{Name: "plan", Path: "/tmp/plan.md"}); err != nil {
		t.Fatalf("AttachArtifact error: %v", err)
	}

	for i := 0; i < 8; i++ {
		joined := strings.Join(calls[i], " ")
		if !strings.Contains(joined, "--hostname ghe.example") {
			t.Fatalf("call[%d] missing --hostname ghe.example: %v", i, calls[i])
		}
	}
	artCall := strings.Join(calls[8], " ")
	if !strings.Contains(artCall, "-R ghe.example/team/project") {
		t.Fatalf("AttachArtifact missing host-qualified -R: %v", calls[8])
	}
}

func enterpriseResponse(args []string) ([]byte, []byte, error) {
	switch {
	case len(args) >= 4 && args[0] == "api" && args[2] == "POST" && strings.HasSuffix(args[3], "/issues"):
		return []byte(`{"id":9001,"number":42,"html_url":"https://ghe.example/team/project/issues/42"}`), nil, nil
	case len(args) >= 2 && args[0] == "api" && strings.HasSuffix(args[1], "/issues/7"):
		return []byte(`{"id":7001,"number":7,"html_url":"https://ghe.example/team/project/issues/7"}`), nil, nil
	case len(args) >= 2 && args[0] == "api" && strings.HasPrefix(args[1], "orgs/team/issue-fields"):
		return []byte(`[{"id":501,"name":"Priority","data_type":"single_select","options":[{"id":601,"name":"High"}]}]`), nil, nil
	case len(args) >= 2 && args[0] == "api" && strings.Contains(args[1], "contents/automation.json"):
		return []byte(`{"schemaVersion":1}`), nil, nil
	default:
		return []byte(`{}`), nil, nil
	}
}

func TestWorkItemClientCheckArtifactSupport(t *testing.T) {
	ctx := context.Background()

	supported := &githubcli.WorkItemClient{
		Runner: func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
			want := []string{"issue", "artifact", "create", "--help"}
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("CheckArtifactSupport args = %v, want %v", args, want)
			}
			return []byte("Create issue artifacts"), nil, nil
		},
	}
	if err := supported.CheckArtifactSupport(ctx); err != nil {
		t.Fatalf("expected CheckArtifactSupport nil, got %v", err)
	}

	unsupported := &githubcli.WorkItemClient{
		Runner: func(_ context.Context, _ string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(`unknown command "artifact" for "gh issue"`), errors.New("exit status 1")
		},
	}
	err := unsupported.CheckArtifactSupport(ctx)
	if err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("expected unsupported artifact error, got %v", err)
	}
}

func assertPayloadContains(t *testing.T, payload string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(payload, fragment) {
			t.Fatalf("missing %s in payload: %s", fragment, payload)
		}
	}
}
