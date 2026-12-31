package domain_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

var evidenceContract = domain.EvidenceContract{
	ExampleGuidance: "Fence an example.",
	WrongPlaces: []domain.WrongPlace{
		{Rule: "No storage.", Patterns: []string{"https://github\\.com/{repository}/releases/download/[^\\s)`]+"}},
		{Rule: "Local only.", Patterns: []string{"(?:^|[^\\w/])(/tmp/[^\\s)`]+)"}},
		{Rule: "Cannot be found."},
	},
}

func TestValidateEvidence(t *testing.T) {
	const asset = "https://github.com/acme/widget/releases/download/v1/film.webm"
	for name, tc := range map[string]struct {
		body       string
		repository string
		attached   []string
		want       []string
	}{
		"file of a release of another repository": {
			body: "[film](" + asset + ")", repository: "acme/other",
		},
		"file of a release of the same repository": {
			body: "[film](" + asset + ")", repository: "github.com/acme/widget",
			want: []string{"Wrong place for evidence: §" + asset + "§. No storage."},
		},
		"unknown repository": {body: asset},
		"path in the text": {
			body: "The images are in /tmp/shots.",
			want: []string{"Wrong place for evidence: §/tmp/shots§. Local only."},
		},
		"path alone in a code span, in a nested list": {
			body: "- Images\n    - §/tmp/shots/a.png§",
			want: []string{"Wrong place for evidence: §/tmp/shots/a.png§. Local only."},
		},
		"each path once, the first three by name": {
			body: "/tmp/a /tmp/a /tmp/b\n/tmp/c /tmp/d /tmp/e",
			want: []string{"Wrong place for evidence: §/tmp/a§, §/tmp/b§, §/tmp/c§ and 2 more. Local only."},
		},
		"command in a code span": {body: "Run §cat /tmp/shots/log.txt§."},
		"fenced example":         {body: "§§§text\n/tmp/shots\n§§§"},
		"fenced example in a nested list": {
			body: "- Example\n    - Path\n\n        §§§\n        /tmp/shots\n        §§§",
		},
		"fenced example that shows a block in a list": {
			body: "§§§md\n- Example\n\n    §§§sh\n    ls\n    §§§\n\n/tmp/shots\n§§§",
		},
		"fenced example on the line of a list marker": {body: "- §§§text\n  /tmp/shots\n  §§§"},
		"path in indented code": {
			body: "    /tmp/shots",
			want: []string{"Wrong place for evidence: §/tmp/shots§. Local only."},
		},
		"comment": {body: "<!-- /tmp/shots -->"},
		"attached with the command": {
			body: "![before](/tmp/shots/a.png)", attached: []string{"/tmp/shots/a.png"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			diags, err := domain.ValidateEvidence(domain.EvidenceInput{
				CheckID:    "check",
				Guidance:   "Attach it.",
				Body:       strings.ReplaceAll(tc.body, "§", "`"),
				Repository: tc.repository,
				Attached:   tc.attached,
			}, evidenceContract)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diags {
				got = append(got, strings.ReplaceAll(d.Message, "`", "§"))
				if d.CheckID != "check" || d.Severity != domain.SeverityError || d.Rule != domain.RuleEvidenceMisplaced || d.Remediation != "Attach it. Fence an example." {
					t.Errorf("diagnostic = %+v", d)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("messages = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateEvidenceRejectsAnInvalidPattern(t *testing.T) {
	_, err := domain.ValidateEvidence(domain.EvidenceInput{Body: "text"}, domain.EvidenceContract{
		WrongPlaces: []domain.WrongPlace{{Rule: "Broken.", Patterns: []string{"(?!x)"}}},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid evidence pattern") {
		t.Fatalf("err = %v, want an invalid evidence pattern", err)
	}
}
