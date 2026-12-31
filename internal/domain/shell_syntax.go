package domain

import "context"

type ShellSyntaxError struct {
	Line    int
	Message string
}

type ShellParser interface {
	ParseShell(ctx context.Context, script string) (*ShellSyntaxError, error)
}
