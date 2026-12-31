package domain

import "context"

type ShellSyntaxError struct {
	Line    int
	Message string
}

type ShellParser interface {
	// ParseShell never runs the script. It returns nil when the syntax is valid.
	ParseShell(ctx context.Context, script string) (*ShellSyntaxError, error)
}
