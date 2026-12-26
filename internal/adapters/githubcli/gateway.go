package githubcli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const ghBinary = "gh"

// Gateway implements domain.PullRequestGateway by delegating to `gh pr create`.
type Gateway struct {
	Binary string
}

// NewGateway returns a Gateway invoking `gh` from PATH.
func NewGateway() *Gateway {
	return &Gateway{Binary: ghBinary}
}

// Create invokes `gh pr create` with the given arguments and returns its exit code.
func (g *Gateway) Create(ctx context.Context, req domain.PullRequestCreateRequest) (int, error) {
	bin := g.Binary
	if bin == "" {
		bin = ghBinary
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return 0, fmt.Errorf("gh executable not found on PATH: %w", err)
	}

	fullArgs := append([]string{"pr", "create"}, req.Args...)
	cmd := exec.CommandContext(ctx, resolved, fullArgs...)
	if req.WorkDir != "" {
		cmd.Dir = req.WorkDir
	}
	cmd.Stdin = req.Stdin
	cmd.Stdout = req.Stdout
	cmd.Stderr = req.Stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 0, fmt.Errorf("execute gh pr create: %w", err)
	}
	return 0, nil
}
