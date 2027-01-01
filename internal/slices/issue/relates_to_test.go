package issue_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/adapters/githubcli"
	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	createCall       = "api -X POST repos/acme/widget/issues --input -"
	readWidgetCall   = "api repos/acme/widget/issues/7"
	readToolCall     = "api repos/other/tool/issues/8 --hostname github.com"
	relateWidgetCall = "api -X POST repos/acme/widget/issues/101/relates_to -F issue_id=7000"
	relateToolCall   = "api -X POST repos/acme/widget/issues/101/relates_to -F issue_id=8000"
	parentCall       = "api -X POST repos/acme/widget/issues/12/sub_issues -F sub_issue_id=101000"
)

type fakeGitHub struct {
	refuse string
	calls  []string
}

func (g *fakeGitHub) run(_ context.Context, _ string, args []string, _ []byte) ([]byte, []byte, error) {
	call := strings.Join(args, " ")
	g.calls = append(g.calls, call)
	if call == g.refuse {
		return nil, []byte("gh: Validation Failed (HTTP 422)"), errors.New("exit status 1")
	}
	number := map[string]int{createCall: 101, readWidgetCall: 7, readToolCall: 8}[call]
	return fmt.Appendf(nil, `{"id":%d,"number":%d,"html_url":"https://github.com/acme/widget/issues/%d"}`, number*1000, number, number), nil, nil
}

func createTask(t *testing.T, github *fakeGitHub, flags ...string) (int, string, string) {
	t.Helper()
	tmp := t.TempDir()
	args := append([]string{
		"create", "-R", "acme/widget", "--contract", writeContractFile(t, tmp, sampleIssueContractJSON),
		"--type", "task", "--title", "Add thing", "--body", validTaskBody,
	}, flags...)
	return runIssueCLI(tmp, &githubcli.WorkItemClient{Runner: github.run}, "", args...)
}

func TestIssueCreateSetsRelatesToForEachIssue(t *testing.T) {
	github := &fakeGitHub{}
	code, stdout, stderr := createTask(
		t, github,
		"--relates-to", "7, https://github.com/other/tool/issues/8", "--relates-to", "#7", "--json",
	)
	requireExit(t, code, domain.ExitOK, stdout, stderr)

	want := []string{readWidgetCall, readToolCall, createCall, relateWidgetCall, relateToolCall}
	if !slices.Equal(github.calls, want) {
		t.Errorf("calls = %q, want %q", github.calls, want)
	}
	report := decodeReport[map[string]any](t, stdout)
	wantRelated := []any{
		map[string]any{"repo": "acme/widget", "number": 7.0},
		map[string]any{"repo": "github.com/other/tool", "number": 8.0},
	}
	if !reflect.DeepEqual(report["relatesTo"], wantRelated) {
		t.Errorf("relatesTo = %v, want %v", report["relatesTo"], wantRelated)
	}
}

func TestIssueCreateDryRunShowsRelatesToWithoutCallingGitHub(t *testing.T) {
	github := &fakeGitHub{}
	code, stdout, stderr := createTask(t, github, "--relates-to", "7,https://github.com/other/tool/issues/8", "--dry-run")
	requireExit(t, code, domain.ExitOK, stdout, stderr)
	if len(github.calls) != 0 {
		t.Errorf("calls = %q, want none", github.calls)
	}
	if want := "  relates-to: acme/widget#7, github.com/other/tool#8\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestIssueCreateSaysWhichRelationFailedAndHowToSetIt(t *testing.T) {
	for refused, name := range map[string]string{
		relateWidgetCall: "setting relates-to acme/widget#7",
		relateToolCall:   "setting relates-to github.com/other/tool#8",
		parentCall:       "linking parent #12",
	} {
		t.Run(name, func(t *testing.T) {
			github := &fakeGitHub{refuse: refused}
			code, stdout, stderr := createTask(
				t, github,
				"--parent", "12", "--relates-to", "7,https://github.com/other/tool/issues/8",
			)
			requireExit(t, code, domain.ExitConfigError, stdout, stderr)

			want := []string{readWidgetCall, readToolCall, createCall, parentCall, relateWidgetCall, relateToolCall}
			if !slices.Equal(github.calls, want) {
				t.Errorf("calls = %q, want %q", github.calls, want)
			}
			for _, part := range []string{
				"created #101 (https://github.com/acme/widget/issues/101)",
				"Do not create it again",
				"\n" + name + ": ",
				"HTTP 422",
				"\n  To set it, run: gh " + refused + "\n",
			} {
				if !strings.Contains(stderr, part) {
					t.Errorf("stderr = %q, want %q", stderr, part)
				}
			}
			if got := strings.Count(stderr, "To set it, run:"); got != 1 {
				t.Errorf("stderr names %d failed relations, want 1: %s", got, stderr)
			}
		})
	}
}

func TestIssueCreateCreatesNothingWhenARelatedIssueCannotBeRead(t *testing.T) {
	github := &fakeGitHub{refuse: readToolCall}
	code, stdout, stderr := createTask(t, github, "--relates-to", "7,https://github.com/other/tool/issues/8")
	requireExit(t, code, domain.ExitConfigError, stdout, stderr)
	if slices.Contains(github.calls, createCall) {
		t.Errorf("calls = %q, want no created issue", github.calls)
	}
	if want := "resolving related issue github.com/other/tool#8: "; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestIssueCreateRefusesInvalidRelatesTo(t *testing.T) {
	for value, want := range map[string]string{
		"x":                                    `invalid issue "x" in --relates-to (expected an issue number or URL)`,
		"0":                                    `invalid issue "0" in --relates-to (expected an issue number or URL)`,
		"https://github.com/other/tool/pull/8": `invalid issue "https://github.com/other/tool/pull/8" in --relates-to (expected an issue number or URL)`,
		"https://ghe.example/other/tool/issues/8": `issue "https://ghe.example/other/tool/issues/8" in --relates-to is on another host than acme/widget`,
	} {
		t.Run(value, func(t *testing.T) {
			github := &fakeGitHub{}
			code, stdout, stderr := createTask(t, github, "--relates-to", value)
			requireExit(t, code, domain.ExitConfigError, stdout, stderr)
			if len(github.calls) != 0 {
				t.Errorf("calls = %q, want none", github.calls)
			}
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}

func TestRelatesToFollowsTheHostThatGhUses(t *testing.T) {
	t.Setenv("GH_HOST", "ghe.example")
	sameHost, _, _ := createTask(t, &fakeGitHub{}, "--relates-to", "https://ghe.example/other/tool/issues/8", "--dry-run")
	if sameHost != domain.ExitOK {
		t.Errorf("issue on the host of gh: exit = %d, want %d", sameHost, domain.ExitOK)
	}
	otherHost, _, _ := createTask(t, &fakeGitHub{}, "--relates-to", "https://github.com/other/tool/issues/8", "--dry-run")
	if otherHost != domain.ExitConfigError {
		t.Errorf("issue on another host: exit = %d, want %d", otherHost, domain.ExitConfigError)
	}
}

func TestIssueCreateHelpDescribesRelatesTo(t *testing.T) {
	code, stdout, stderr := runIssueCLI(t.TempDir(), nil, "", "create", "--help")
	requireExit(t, code, domain.ExitOK, stdout, stderr)
	if !strings.Contains(stdout, "--relates-to <number|url>") {
		t.Errorf("help = %q, want --relates-to", stdout)
	}
}
