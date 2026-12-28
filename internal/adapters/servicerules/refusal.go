package servicerules

import (
	"fmt"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	ruleUnknownSetting = "unknown-setting"
	ruleRefusedValue   = "refused-value"
	remediation        = "For a new setting, merge and deploy the update of the service's rules first, then push this change. For a typing error, correct it. Not a fix: moving the setting elsewhere in the file."
)

func refusalsOf(failure *jsonschema.ValidationError, file string) []domain.Diagnostic {
	refusal := func(rule string, message string) domain.Diagnostic {
		return domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        rule,
			Severity:    domain.SeverityError,
			File:        file,
			Message:     message,
			Remediation: remediation,
		}
	}
	var refusals []domain.Diagnostic
	switch unknown := unknownSettings(failure); {
	case len(unknown) > 0:
		for _, setting := range unknown {
			refusals = append(refusals, refusal(ruleUnknownSetting, fmt.Sprintf("The running service does not know the setting %q, so it refuses the whole file.", setting)))
		}
	case len(failure.Causes) > 0:
		for _, cause := range failure.Causes {
			refusals = append(refusals, refusalsOf(cause, file)...)
		}
	default:
		refusals = append(refusals, refusal(ruleRefusedValue, fmt.Sprintf("The running service refuses the whole file: %v.", failure)))
	}
	return refusals
}

func unknownSettings(failure *jsonschema.ValidationError) []string {
	switch refused := failure.ErrorKind.(type) {
	case *kind.AdditionalProperties:
		settings := make([]string, 0, len(refused.Properties))
		for _, name := range refused.Properties {
			settings = append(settings, strings.Join(slices.Concat(failure.InstanceLocation, []string{name}), "."))
		}
		return settings
	case *kind.PropertyNames:
		// The location of this kind can be wrong: https://github.com/santhosh-tekuri/jsonschema/issues/276
		return []string{refused.Property}
	default:
		return nil
	}
}
