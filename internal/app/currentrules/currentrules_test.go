package currentrules_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/melodic-software/gh-preflight/internal/app/currentrules"
)

type fakeCheckout struct {
	held       string
	remote     string
	refreshErr error
	holds      int
	background int
}

func (f *fakeCheckout) Hold(context.Context, string) (string, func()) {
	f.holds++
	return f.held, func() { f.holds-- }
}

func (f *fakeCheckout) Refresh(context.Context, string) (string, error) {
	if f.holds != 0 {
		return "", errors.New("the check still holds the rules")
	}
	if f.refreshErr == nil {
		f.held = f.remote
	}
	return f.held, f.refreshErr
}

func (f *fakeCheckout) RefreshInBackground(string) error {
	f.background++
	return nil
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name           string
		checkout       fakeCheckout
		passesWith     string
		wantRuns       string
		wantBackground int
		wantNote       string
	}{
		{name: "passes", checkout: fakeCheckout{held: "old", remote: "new"}, passesWith: "old", wantRuns: "old", wantBackground: 1},
		{name: "fails by outdated rules", checkout: fakeCheckout{held: "old", remote: "new"}, passesWith: "new", wantRuns: "old new"},
		{name: "fails by a mistake", checkout: fakeCheckout{held: "old", remote: "new"}, passesWith: "none", wantRuns: "old new"},
		{name: "fails by current rules", checkout: fakeCheckout{held: "new", remote: "new"}, passesWith: "none", wantRuns: "new"},
		{
			name: "fails offline", checkout: fakeCheckout{held: "old", refreshErr: errors.New("last fetched yesterday")}, passesWith: "none",
			wantRuns: "old", wantNote: "may come from outdated rules, so run this again when the rules can be fetched: last fetched yesterday",
		},
		{name: "has no hook checkout", checkout: fakeCheckout{remote: "new"}, passesWith: "none", wantRuns: "configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var notes strings.Builder
			var runs []string
			currentrules.Check(t.Context(), "repo", currentrules.Deps{Checkout: &tc.checkout, Notes: &notes}, func() bool {
				version := tc.checkout.held
				if version == "" {
					version = "configured"
				}
				runs = append(runs, version)
				return version == tc.passesWith
			})
			if got := strings.Join(runs, " "); got != tc.wantRuns {
				t.Errorf("checks ran with %q, want %q", got, tc.wantRuns)
			}
			if tc.checkout.background != tc.wantBackground {
				t.Errorf("background refreshes = %d, want %d", tc.checkout.background, tc.wantBackground)
			}
			if got := notes.String(); (tc.wantNote == "") != (got == "") || !strings.Contains(got, tc.wantNote) {
				t.Errorf("notes = %q, want %q", got, tc.wantNote)
			}
		})
	}
}
