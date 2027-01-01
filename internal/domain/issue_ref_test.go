package domain_test

import (
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestParseIssueRef(t *testing.T) {
	for raw, want := range map[string]string{
		"7":                                      "acme/widget#7",
		"#7":                                     "acme/widget#7",
		"https://github.com/other/tool/issues/8": "github.com/other/tool#8",
		"https://github.com/other/tool/issues/8/?a=b#comment-1": "github.com/other/tool#8",
		"https://GHE.example:8443/other/issues/issues/8":        "ghe.example/other/issues#8",
		"":                                       "",
		"-7":                                     "",
		"other/tool#8":                           "",
		"github.com/other/tool/issues/8":         "",
		"https://github.com/other/tool/pull/8":   "",
		"https://github.com/other/tool/issues/x": "",
		"https://github.com/other/tool/issues":   "",
	} {
		t.Run(raw, func(t *testing.T) {
			got, ok := domain.ParseIssueRef(raw, "acme/widget")
			if ok != (want != "") || ok && got.String() != want {
				t.Errorf("ParseIssueRef(%q) = (%s, %t), want %q", raw, got, ok, want)
			}
		})
	}
}

func TestIssueRefMatches(t *testing.T) {
	ref := domain.IssueRef{Repo: "acme/widget", Number: 7}
	for other, want := range map[domain.IssueRef]bool{
		{Repo: "github.com/Acme/widget", Number: 7}: true,
		{Repo: "acme/widget", Number: 8}:            false,
		{Repo: "other/tool", Number: 7}:             false,
	} {
		if got := ref.Matches(other); got != want {
			t.Errorf("%s matches %s = %t, want %t", ref, other, got, want)
		}
	}
	if unknown := (domain.IssueRef{Number: 7}); !unknown.Matches(unknown) {
		t.Error("an issue of an unknown repository does not match itself")
	}
}
