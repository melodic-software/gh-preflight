package domain_test

import (
	"reflect"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestExtractTemplateSections(t *testing.T) {
	template := `<!--
## Ignored Comment Heading
-->

# Top Level Ignored

## Summary
Describe changes.

### Subsection Ignored

` + "```md\n## Ignored Fenced Heading\n```" + `

## Verification ###
Run tests.

## summary
Duplicate heading ignored.

## Related
`
	got := domain.ExtractTemplateSections(template)
	want := []string{"Summary", "Verification", "Related"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractTemplateSections() = %#v, want %#v", got, want)
	}
}
