package domain

import "slices"

type RunningServiceRules struct {
	Address          string `json:"address"`
	File             string `json:"file"`
	SchemaRepository string `json:"schemaRepository"`
	SchemaPath       string `json:"schemaPath"`
}

func (r RunningServiceRules) IsComplete() bool {
	return !slices.Contains([]string{r.Address, r.File, r.SchemaRepository, r.SchemaPath}, "")
}
