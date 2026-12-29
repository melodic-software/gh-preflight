package currentrules

import (
	"context"
	"fmt"
	"io"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type Deps struct {
	Checkout domain.RulesCheckout
	Notes    io.Writer
}

func Check(ctx context.Context, repoRoot string, deps Deps, check func() bool) {
	if deps.Checkout == nil {
		check()
		return
	}
	version, passed := checkHeld(ctx, repoRoot, deps, check)
	if hasCheckout := version != ""; !hasCheckout {
		return
	}
	if passed {
		if err := deps.Checkout.RefreshInBackground(repoRoot); err != nil {
			_, _ = fmt.Fprintf(deps.Notes, "gh-preflight: %v\n", err)
		}
		return
	}
	current, err := deps.Checkout.Refresh(ctx, repoRoot)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Notes, "gh-preflight: the findings may come from outdated rules, so run this again when the rules can be fetched: %v\n", err)
		return
	}
	if current != version {
		checkHeld(ctx, repoRoot, deps, check)
	}
}

func checkHeld(ctx context.Context, repoRoot string, deps Deps, check func() bool) (version string, passed bool) {
	version, release := deps.Checkout.Hold(ctx, repoRoot)
	defer release()
	return version, check()
}
