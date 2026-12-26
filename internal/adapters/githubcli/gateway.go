package githubcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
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
func (g *Gateway) Create(
	ctx context.Context,
	workDir string,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
) (int, error) {
	bin := g.Binary
	if bin == "" {
		bin = ghBinary
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return 0, fmt.Errorf("gh executable not found on PATH: %w", err)
	}

	fullArgs := append([]string{"pr", "create"}, args...)
	cmd := exec.CommandContext(ctx, resolved, fullArgs...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 0, fmt.Errorf("execute gh pr create: %w", err)
	}
	return 0, nil
}
