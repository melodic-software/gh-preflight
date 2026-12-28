package domain

type RunningServiceRules struct {
	Address          string `json:"address"`
	File             string `json:"file"`
	SchemaRepository string `json:"schemaRepository"`
	SchemaPath       string `json:"schemaPath"`
}

func (r RunningServiceRules) MissingKeys() []string {
	var missing []string
	for _, setting := range []struct{ key, value string }{
		{"address", r.Address},
		{"file", r.File},
		{"schemaRepository", r.SchemaRepository},
		{"schemaPath", r.SchemaPath},
	} {
		if setting.value == "" {
			missing = append(missing, setting.key)
		}
	}
	return missing
}
