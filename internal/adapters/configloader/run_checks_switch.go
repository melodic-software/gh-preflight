package configloader

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type checkSwitch struct {
	enabled *bool
}

func (s *checkSwitch) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		s.enabled = nil
		return nil
	}
	var flag bool
	if err := json.Unmarshal(trimmed, &flag); err == nil {
		s.enabled = &flag
		return nil
	}
	var obj struct {
		Enabled *bool  `json:"enabled"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return fmt.Errorf("check switch must be a boolean or object with enabled field: %w", err)
	}
	if obj.Enabled == nil {
		return fmt.Errorf("check switch object missing required boolean enabled field")
	}
	s.enabled = obj.Enabled
	return nil
}

type runChecksFile struct {
	Markdown            *checkSwitch `json:"markdown,omitempty"`
	MarkdownExtraGlobs  string       `json:"markdownExtraGlobs,omitempty"`
	Typos               *checkSwitch `json:"typos,omitempty"`
	TyposExclude        string       `json:"typosExclude,omitempty"`
	Editorconfig        *checkSwitch `json:"editorconfig,omitempty"`
	EditorconfigExclude string       `json:"editorconfigExclude,omitempty"`
	Shellcheck          *checkSwitch `json:"shellcheck,omitempty"`
	Shfmt               *checkSwitch `json:"shfmt,omitempty"`
	Yamllint            *checkSwitch `json:"yamllint,omitempty"`
	YamllintMode        string       `json:"yamllintMode,omitempty"`
	Tombi               *checkSwitch `json:"tombi,omitempty"`
	TombiMode           string       `json:"tombiMode,omitempty"`
	Hadolint            *checkSwitch `json:"hadolint,omitempty"`
	HadolintMode        string       `json:"hadolintMode,omitempty"`
}

func (r *runChecksFile) toDomain() *domain.AutomationRunChecksPolicy {
	if r == nil {
		return nil
	}
	boolPtr := func(sw *checkSwitch) *bool {
		if sw == nil {
			return nil
		}
		return sw.enabled
	}
	return &domain.AutomationRunChecksPolicy{
		Markdown:            boolPtr(r.Markdown),
		MarkdownExtraGlobs:  strings.TrimSpace(r.MarkdownExtraGlobs),
		Typos:               boolPtr(r.Typos),
		TyposExclude:        strings.TrimSpace(r.TyposExclude),
		Editorconfig:        boolPtr(r.Editorconfig),
		EditorconfigExclude: strings.TrimSpace(r.EditorconfigExclude),
		Shellcheck:          boolPtr(r.Shellcheck),
		Shfmt:               boolPtr(r.Shfmt),
		Yamllint:            boolPtr(r.Yamllint),
		YamllintMode:        r.YamllintMode,
		Tombi:               boolPtr(r.Tombi),
		TombiMode:           r.TombiMode,
		Hadolint:            boolPtr(r.Hadolint),
		HadolintMode:        r.HadolintMode,
	}
}
