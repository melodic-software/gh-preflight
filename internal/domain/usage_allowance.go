package domain

import "context"

type UsageAllowance string

const (
	UsageAllowanceAvailable UsageAllowance = "available"
	UsageAllowanceExhausted UsageAllowance = "exhausted"
	UsageAllowanceUnknown   UsageAllowance = "unknown"
)

type UsageAllowanceSignal struct {
	Variable       string `json:"variable"`
	AvailableValue string `json:"availableValue"`
}

type UsageAllowanceSignalReader interface {
	UsageAllowanceSignal() (UsageAllowanceSignal, error)
}

type SharedVariableReader interface {
	ReadSharedVariable(ctx context.Context, repo string, name string) (string, error)
}
