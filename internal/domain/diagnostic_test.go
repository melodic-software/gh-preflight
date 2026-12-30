package domain_test

import (
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestFindingsOnOneLineAreListedFromLeftToRight(t *testing.T) {
	diags := []domain.Diagnostic{
		{CheckID: "a-check", Severity: domain.SeverityError, File: "a.json", Line: 2, Column: 10},
		{CheckID: "b-check", Severity: domain.SeverityError, File: "a.json", Line: 2, Column: 3},
	}
	domain.SortDiagnostics(diags)
	if diags[0].Column != 3 || diags[1].Column != 10 {
		t.Fatalf("columns = %d, %d, want 3, 10", diags[0].Column, diags[1].Column)
	}
}
