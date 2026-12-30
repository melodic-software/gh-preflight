package dispatch

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	CheckID = "dispatch-preflight"

	RuleCapabilityDisabled       = "capability-disabled"
	RuleStageDisabled            = "stage-disabled"
	RuleEffectNotAllowed         = "effect-not-allowed"
	RuleWorkflowNotFound         = "workflow-not-found"
	RuleWorkflowNotDispatchable  = "workflow-not-dispatchable"
	RuleUnsupportedWorkflowInput = "unsupported-workflow-input"
	RuleInvalidInputChoice       = "invalid-input-choice"
	RuleInvalidInputBoolean      = "invalid-input-boolean"
	RuleRequiredInputMissing     = "required-input-missing"
	RuleWatchRunIDMissing        = "watch-run-id-missing"
	RuleWatchTimeout             = "watch-timeout"
	RuleWatchFailed              = "watch-failed"
	RuleWatchRunFailed           = "watch-run-failed"
)

const (
	ModeReadonly = "readonly"
	ModeDraftPR  = "draft-pr"
	ModePR       = "pr"
)

type ValidationInput struct {
	Automation       domain.AutomationConfig
	PolicyCapability string
	PolicyStage      string
	Mode             string
	Hold             bool
	WorkflowFound    bool
	WorkflowPath     string
	WorkflowSchema   domain.WorkflowSchema
	RequestedInputs  map[string]string
}

func RequiredEffects(mode string, hold bool) []string {
	var effects []string
	switch mode {
	case ModeReadonly:
		effects = append(effects, domain.EffectReadOnly)
	case ModeDraftPR, ModePR:
		effects = append(effects, domain.ChangeEffects()...)
	}
	if hold {
		effects = append(effects, domain.EffectLabel)
	}
	return effects
}

func ValidateDispatch(in ValidationInput) []domain.Diagnostic {
	var diags []domain.Diagnostic

	if in.Automation.Present && in.PolicyStage != "" {
		if st, exists := in.Automation.Stages[in.PolicyStage]; exists && st.IsDisabled() {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleStageDisabled,
				Severity:    domain.SeverityError,
				File:        in.Automation.Source,
				Message:     fmt.Sprintf("Stage %q is disabled in %s.", in.PolicyStage, sourceLabel(in.Automation.Source)),
				Remediation: fmt.Sprintf("Enable stages.%s in automation.json before dispatching.", in.PolicyStage),
			})
		}
	}

	if in.Automation.Present && in.PolicyCapability != "" {
		diags = append(diags, validateCapability(in)...)
	}
	if !in.WorkflowFound {
		diags = append(diags, domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        RuleWorkflowNotFound,
			Severity:    domain.SeverityError,
			File:        in.WorkflowPath,
			Message:     fmt.Sprintf("Target workflow %q was not found in repository.", in.WorkflowPath),
			Remediation: "Verify the --workflow filename or dispatchBindings configuration for the target repository.",
		})
		domain.SortDiagnostics(diags)
		return diags
	}

	if !in.WorkflowSchema.Dispatchable {
		diags = append(diags, domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        RuleWorkflowNotDispatchable,
			Severity:    domain.SeverityError,
			File:        in.WorkflowPath,
			Message:     fmt.Sprintf("Workflow %q does not declare an `on.workflow_dispatch` trigger.", in.WorkflowPath),
			Remediation: "Add `workflow_dispatch` under `on:` in the target workflow or choose a dispatchable workflow.",
		})
		domain.SortDiagnostics(diags)
		return diags
	}

	diags = append(diags, validateWorkflowInputs(in)...)
	domain.SortDiagnostics(diags)
	return diags
}

func validateCapability(in ValidationInput) []domain.Diagnostic {
	policy, exists := in.Automation.Capabilities[in.PolicyCapability]
	if !exists {
		return []domain.Diagnostic{capabilityDisabled(in, "not enabled")}
	}
	if !policy.IsEnabled() {
		return []domain.Diagnostic{capabilityDisabled(in, "disabled")}
	}
	var diags []domain.Diagnostic
	for _, effect := range RequiredEffects(in.Mode, in.Hold) {
		if policy.RefusesEffect(effect) {
			diags = append(diags, effectNotAllowed(in, effect, policy.AllowedEffects))
		}
	}
	return diags
}

func capabilityDisabled(in ValidationInput, state string) domain.Diagnostic {
	return domain.Diagnostic{
		CheckID:     CheckID,
		Rule:        RuleCapabilityDisabled,
		Severity:    domain.SeverityError,
		File:        in.Automation.Source,
		Message:     fmt.Sprintf("Capability %q is %s in %s.", in.PolicyCapability, state, sourceLabel(in.Automation.Source)),
		Remediation: fmt.Sprintf("Set capabilities.%s.enabled to true in automation.json.", in.PolicyCapability),
	}
}

func effectNotAllowed(in ValidationInput, effect string, allowed []string) domain.Diagnostic {
	reason := fmt.Sprintf("mode=%s", in.Mode)
	if effect == domain.EffectLabel && in.Hold {
		reason = "--hold"
	}
	return domain.Diagnostic{
		CheckID:     CheckID,
		Rule:        RuleEffectNotAllowed,
		Severity:    domain.SeverityError,
		File:        in.Automation.Source,
		Message:     fmt.Sprintf("Capability %q lacks required allowedEffect %q for %s (allowed: %s).", in.PolicyCapability, effect, reason, listOrNone(allowed)),
		Remediation: fmt.Sprintf("Add %q to capabilities.%s.allowedEffects in automation.json, or choose a mode permitted by the repository.", effect, in.PolicyCapability),
	}
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "(none)"
	}
	return strings.Join(items, ", ")
}

func validateWorkflowInputs(in ValidationInput) []domain.Diagnostic {
	var diags []domain.Diagnostic
	supportedKeys := slices.Sorted(maps.Keys(in.WorkflowSchema.Inputs))
	for _, key := range slices.Sorted(maps.Keys(in.RequestedInputs)) {
		spec, supported := in.WorkflowSchema.Inputs[key]
		if !supported {
			diags = append(diags, inputDiagnostic(in, RuleUnsupportedWorkflowInput,
				fmt.Sprintf("Input %q is not supported by workflow %q (supported inputs: %s).", key, in.WorkflowPath, listOrNone(supportedKeys)),
				"Remove the unsupported flag/input or update dispatchBindings.inputMap to match the workflow schema.",
			))
			continue
		}
		diags = append(diags, validateInputValue(in, key, spec)...)
	}

	for _, key := range supportedKeys {
		spec := in.WorkflowSchema.Inputs[key]
		if spec.Required && !spec.HasDefault && strings.TrimSpace(in.RequestedInputs[key]) == "" {
			diags = append(diags, inputDiagnostic(in, RuleRequiredInputMissing,
				fmt.Sprintf("Workflow %q requires input %q, which was not provided.", in.WorkflowPath, key),
				fmt.Sprintf("Provide input %q via the corresponding flag or --input %s=<value>.", key, key),
			))
		}
	}
	return diags
}

func validateInputValue(in ValidationInput, key string, spec domain.WorkflowInputSpec) []domain.Diagnostic {
	val := in.RequestedInputs[key]
	switch {
	case spec.Type == "choice" && len(spec.Options) > 0 && !containsOption(spec.Options, val):
		options := strings.Join(spec.Options, ", ")
		return []domain.Diagnostic{inputDiagnostic(in, RuleInvalidInputChoice,
			fmt.Sprintf("Input %q value %q is not allowed by workflow %q (options: %s).", key, val, in.WorkflowPath, options),
			fmt.Sprintf("Set %s to one of: %s.", key, options),
		)}
	case spec.Type == "boolean" && val != "true" && val != "false":
		return []domain.Diagnostic{inputDiagnostic(in, RuleInvalidInputBoolean,
			fmt.Sprintf("Boolean input %q received %q (expected \"true\" or \"false\").", key, val),
			fmt.Sprintf("Pass \"true\" or \"false\" for input %q.", key),
		)}
	default:
		return nil
	}
}

func inputDiagnostic(in ValidationInput, rule, message, remediation string) domain.Diagnostic {
	return domain.Diagnostic{
		CheckID:     CheckID,
		Rule:        rule,
		Severity:    domain.SeverityError,
		File:        in.WorkflowPath,
		Message:     message,
		Remediation: remediation,
	}
}

func sourceLabel(src string) string {
	if strings.TrimSpace(src) == "" {
		return "automation.json"
	}
	return src
}

func containsOption(options []string, target string) bool {
	for _, opt := range options {
		if opt == target {
			return true
		}
	}
	return false
}
