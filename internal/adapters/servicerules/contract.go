package servicerules

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
)

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

type contract struct {
	SourceCommit    string   `json:"source_commit"`
	IgnoredSections []string `json:"ignored_sections"`
}

func (c contract) isStated() bool {
	return fullCommit.MatchString(c.SourceCommit) && c.IgnoredSections != nil
}

func readContract(ctx context.Context, address string) (contract, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, nil)
	if err != nil {
		return contract{}, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return contract{}, err
	}
	defer func() { _ = response.Body.Close() }()

	var answer struct {
		Contract contract `json:"config_contract"`
	}
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return contract{}, fmt.Errorf("its answer (HTTP %s) states no rules: %w", response.Status, err)
	}
	if !answer.Contract.isStated() {
		return contract{}, fmt.Errorf("its answer (HTTP %s) states no rules", response.Status)
	}
	return answer.Contract, nil
}
