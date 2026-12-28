package githubcli_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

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
	assertPayloadContains(t, calls[1].stdin, `"sub_issue_id":9001`)

	blocker, err := client.GetIssue(ctx, "acme/widget", 7)
	if err != nil || blocker.ID != 7001 {
		t.Fatalf("GetIssue = (%+v, %v)", blocker, err)
	}

	if err := client.LinkBlockedBy(ctx, "acme/widget", 42, 7001); err != nil {
		t.Fatalf("LinkBlockedBy error: %v", err)
	}
	assertPayloadContains(t, calls[3].stdin, `"issue_id":7001`)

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

func TestDispatcherReadRepoFileAndDispatchWorkflow(t *testing.T) {
	var captured []string
	d := &githubcli.Dispatcher{
		Runner: func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
			captured = append([]string(nil), args...)
			if args[0] == "api" && strings.Contains(args[1], "missing.json") {
				return nil, []byte("gh: Not Found (HTTP 404)"), errors.New("exit status 1")
			}
			if args[0] == "api" {
				return []byte(`{"schemaVersion":1}`), nil, nil
			}
			return []byte("Created workflow_dispatch event for task.yml at main\nhttps://github.com/acme/widget/actions/runs/12345\n"), nil, nil
		},
	}

	ctx := context.Background()
	content, found, err := d.ReadRepoFile(ctx, "acme/widget", "automation.json", "main")
	if err != nil || !found || string(content) != `{"schemaVersion":1}` {
		t.Fatalf("ReadRepoFile(found) = (%q, %t, %v)", string(content), found, err)
	}
	if !strings.Contains(captured[1], "repos/acme/widget/contents/automation.json?ref=main") {
		t.Fatalf("unexpected endpoint args: %v", captured)
	}

	_, found, err = d.ReadRepoFile(ctx, "acme/widget", "missing.json", "")
	if err != nil || found {
		t.Fatalf("ReadRepoFile(404) = (found=%t, err=%v), want (false, nil)", found, err)
	}

	res, err := d.DispatchWorkflow(ctx, domain.WorkflowDispatchRequest{
		Repo:     "acme/widget",
		Workflow: "task.yml",
		Ref:      "main",
		Inputs: map[string]string{
			"mode":       "readonly",
			"capability": "code-audit",
		},
	})
	if err != nil {
		t.Fatalf("DispatchWorkflow error: %v", err)
	}
	if res.RunURL != "https://github.com/acme/widget/actions/runs/12345" {
		t.Fatalf("RunURL = %q", res.RunURL)
	}
	wantArgs := []string{
		"workflow", "run", "task.yml",
		"-R", "acme/widget",
		"-r", "main",
		"-f", "capability=code-audit",
		"-f", "mode=readonly",
	}
	if !reflect.DeepEqual(captured, wantArgs) {
		t.Fatalf("dispatch args = %v, want %v", captured, wantArgs)
	}
}

func TestDispatcherGetRepositoryMetadata(t *testing.T) {
	var calls [][]string
	d := &githubcli.Dispatcher{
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
	for _, tc := range []struct {
		repo string
		id   int64
	}{
		{"ghe.example/acme/private-app", 424242},
		{"acme/legacy-priv", 525252},
	} {
		meta, err := d.GetRepositoryMetadata(ctx, tc.repo)
		if err != nil {
			t.Fatalf("GetRepositoryMetadata(%s) error: %v", tc.repo, err)
		}
		if meta.ID != tc.id || meta.Visibility != "private" || !meta.Private {
			t.Fatalf("unexpected meta for %s: %+v", tc.repo, meta)
		}
	}
	if !strings.Contains(strings.Join(calls[0], " "), "--hostname ghe.example") {
		t.Fatalf("expected --hostname ghe.example in %v", calls[0])
	}

	if _, err := d.GetRepositoryMetadata(ctx, "acme/missing"); err == nil {
		t.Fatalf("expected error for missing repo")
	}
	if _, err := d.GetRepositoryMetadata(ctx, "acme/zero-id"); err == nil {
		t.Fatalf("expected error for invalid zero id")
	}
}

func TestWorkItemClientAndDispatcherPreserveExplicitHostname(t *testing.T) {
	var calls [][]string
	runner := func(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return enterpriseResponse(args)
	}

	ctx := context.Background()
	repo := "ghe.example/team/project"

	disp := &githubcli.Dispatcher{Runner: runner}
	if _, found, err := disp.ReadRepoFile(ctx, repo, "automation.json", "main"); err != nil || !found {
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
	if _, err := client.ListOrgIssueFields(ctx, "ghe.example", "team"); err != nil {
		t.Fatalf("ListOrgIssueFields error: %v", err)
	}
	if err := client.SetIssueFieldValues(ctx, repo, 42, []domain.IssueFieldValue{{FieldID: 501, FieldName: "Priority", Value: "High"}}); err != nil {
		t.Fatalf("SetIssueFieldValues error: %v", err)
	}
	if err := client.AttachArtifact(ctx, repo, 42, domain.IssueArtifactSpec{Name: "plan", Path: "/tmp/plan.md"}); err != nil {
		t.Fatalf("AttachArtifact error: %v", err)
	}

	// All 7 `gh api` calls must pass `--hostname ghe.example`.
	for i := 0; i < 7; i++ {
		joined := strings.Join(calls[i], " ")
		if !strings.Contains(joined, "--hostname ghe.example") {
			t.Fatalf("call[%d] missing --hostname ghe.example: %v", i, calls[i])
		}
	}
	// `gh issue artifact create` must preserve `-R ghe.example/team/project`.
	artCall := strings.Join(calls[7], " ")
	if !strings.Contains(artCall, "-R ghe.example/team/project") {
		t.Fatalf("AttachArtifact missing host-qualified -R: %v", calls[7])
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

func TestDispatcherWatchRun(t *testing.T) {
	t.Run("success on default host", testWatchDefaultHost)

	t.Run("propagates GH_HOST and queries gh run view for authoritative conclusion on non-zero exit", testWatchEnterpriseHost)

	t.Run("returns error when gh run view fails or reports non-completed status", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			viewOut  string
			viewErr  error
			watchErr string
		}{
			{
				name:     "view fails due to auth error",
				viewErr:  errors.New("exit status 1"),
				watchErr: "HTTP 403: Resource not accessible by personal access token",
			},
			{
				name:     "run still in_progress after watch lost connection",
				viewOut:  `{"status":"in_progress","conclusion":""}`,
				watchErr: "connection reset by peer",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d := &githubcli.Dispatcher{
					EnvRunner: func(_ context.Context, _ string, args []string, _ []byte, _ []string) ([]byte, []byte, error) {
						if len(args) >= 2 && args[1] == "watch" {
							return nil, []byte(tc.watchErr), errors.New("exit status 1")
						}
						return []byte(tc.viewOut), nil, tc.viewErr
					},
				}

				_, err := d.WatchRun(context.Background(), domain.WatchRunRequest{
					Repo:   "acme/widget",
					RunID:  "12345",
					RunURL: "https://github.com/acme/widget/actions/runs/12345",
				})
				if err == nil {
					t.Fatalf("expected observation error, got nil")
				}
				if !strings.Contains(err.Error(), tc.watchErr) {
					t.Fatalf("expected error to include original watch stderr %q, got %q", tc.watchErr, err.Error())
				}
			})
		}
	})

	t.Run("returns deadline exceeded on context timeout", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		d := &githubcli.Dispatcher{
			EnvRunner: func(ctx context.Context, _ string, _ []string, _ []byte, _ []string) ([]byte, []byte, error) {
				return nil, nil, ctx.Err()
			},
		}
		res, err := d.WatchRun(ctx, domain.WatchRunRequest{
			Repo:  "acme/widget",
			RunID: "12345",
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if res.Status != "timed_out" || res.Conclusion != "timed_out" {
			t.Fatalf("unexpected WatchRunResult on timeout: %+v", res)
		}
	})

	t.Run("forwards -i <seconds> when Interval is configured", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			interval time.Duration
			wantSec  string
		}{
			{name: "default 30s interval", interval: 30 * time.Second, wantSec: "30"},
			{name: "custom 90s interval", interval: 90 * time.Second, wantSec: "90"},
			{name: "sub-second clamps to 1s", interval: 500 * time.Millisecond, wantSec: "1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var gotArgs []string
				d := &githubcli.Dispatcher{
					EnvRunner: func(_ context.Context, _ string, args []string, _ []byte, _ []string) ([]byte, []byte, error) {
						gotArgs = append([]string(nil), args...)
						return []byte("✓ Run Task (12345) completed with 'success'\n"), nil, nil
					},
				}
				_, err := d.WatchRun(context.Background(), domain.WatchRunRequest{
					Repo:     "acme/widget",
					RunID:    "12345",
					RunURL:   "https://github.com/acme/widget/actions/runs/12345",
					Interval: tc.interval,
				})
				if err != nil {
					t.Fatalf("WatchRun error: %v", err)
				}
				wantArgs := []string{"run", "watch", "12345", "-R", "acme/widget", "-i", tc.wantSec, "--exit-status"}
				if !reflect.DeepEqual(gotArgs, wantArgs) {
					t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
				}
			})
		}
	})
}

func assertPayloadContains(t *testing.T, payload string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(payload, fragment) {
			t.Fatalf("missing %s in payload: %s", fragment, payload)
		}
	}
}

func testWatchDefaultHost(t *testing.T) {
	var gotArgs []string
	var gotEnv []string
	d := &githubcli.Dispatcher{
		EnvRunner: func(_ context.Context, _ string, args []string, _ []byte, extraEnv []string) ([]byte, []byte, error) {
			gotArgs = append([]string(nil), args...)
			gotEnv = append([]string(nil), extraEnv...)
			return []byte("✓ Run Task (12345) completed with 'success'\n"), nil, nil
		},
	}

	res, err := d.WatchRun(context.Background(), domain.WatchRunRequest{
		Repo:   "acme/widget",
		RunID:  "12345",
		RunURL: "https://github.com/acme/widget/actions/runs/12345",
	})
	if err != nil {
		t.Fatalf("WatchRun error: %v", err)
	}
	wantArgs := []string{"run", "watch", "12345", "-R", "acme/widget", "--exit-status"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
	}
	if len(gotEnv) != 0 {
		t.Fatalf("expected empty extraEnv for default host, got %v", gotEnv)
	}
	assertWatchCompleted(t, res, "success", 0)
}

func testWatchEnterpriseHost(t *testing.T) {
	var calls [][]string
	var envs [][]string
	d := &githubcli.Dispatcher{
		EnvRunner: func(_ context.Context, _ string, args []string, _ []byte, extraEnv []string) ([]byte, []byte, error) {
			calls = append(calls, append([]string(nil), args...))
			envs = append(envs, append([]string(nil), extraEnv...))
			if len(args) >= 2 && args[1] == "watch" {
				return []byte("X Run Task (9988) completed with 'cancelled'\n"), nil, errors.New("exit status 1")
			}
			return []byte(`{"status":"completed","conclusion":"cancelled"}`), nil, nil
		},
	}

	res, err := d.WatchRun(context.Background(), domain.WatchRunRequest{
		Repo:   "ghe.example/team/project",
		RunID:  "9988",
		RunURL: "https://ghe.example/team/project/actions/runs/9988",
	})
	if err != nil {
		t.Fatalf("WatchRun returned unexpected error for completed non-zero run: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 gh calls (watch + view), got %d: %v", len(calls), calls)
	}
	wantWatchArgs := []string{"run", "watch", "9988", "-R", "ghe.example/team/project", "--exit-status"}
	if !reflect.DeepEqual(calls[0], wantWatchArgs) {
		t.Fatalf("watch args = %v, want %v", calls[0], wantWatchArgs)
	}
	wantViewArgs := []string{"run", "view", "9988", "-R", "ghe.example/team/project", "--json", "status,conclusion"}
	if !reflect.DeepEqual(calls[1], wantViewArgs) {
		t.Fatalf("view args = %v, want %v", calls[1], wantViewArgs)
	}
	wantEnv := []string{"GH_HOST=ghe.example"}
	for i, env := range envs {
		if !reflect.DeepEqual(env, wantEnv) {
			t.Fatalf("call[%d] extraEnv = %v, want %v", i, env, wantEnv)
		}
	}
	assertWatchCompleted(t, res, "cancelled", 1)
}

func assertWatchCompleted(t *testing.T, res domain.WatchRunResult, conclusion string, code int) {
	t.Helper()
	if res.Status != "completed" || res.Conclusion != conclusion || res.ExitCode != code {
		t.Fatalf("unexpected WatchRunResult: %+v", res)
	}
}
