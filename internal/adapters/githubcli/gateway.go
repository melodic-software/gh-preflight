package githubcli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const ghBinary = "gh"

type Gateway struct {
	Binary string
}

func NewGateway() *Gateway {
	return &Gateway{Binary: ghBinary}
}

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
