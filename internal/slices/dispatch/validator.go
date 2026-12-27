package dispatch

import (
	"fmt"
	"sort"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// Diagnostic check and rule identifiers for the dispatch slice.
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

// Supported dispatch execution modes.
const (
	ModeReadonly = "readonly"
	ModeDraftPR  = "draft-pr"
	ModePR       = "pr"
)

// ValidationInput bundles all policy and workflow schema inputs for dispatch preflight validation.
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

// RequiredEffects returns the automation.json allowedEffects required for mode and hold.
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

// ValidateDispatch checks automation.json capability/stage/effect policies and workflow_dispatch input schema.
func ValidateDispatch(in ValidationInput) []domain.Diagnostic {
	var diags []domain.Diagnostic

	// 1. Check automation.json stage policy if a stage name is targeted or matches PolicyStage.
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

	// 2. Check automation.json capability enabled status and allowedEffects.
	if in.Automation.Present && in.PolicyCapability != "" {
		capPolicy, exists := in.Automation.Capabilities[in.PolicyCapability]
		if !exists {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleCapabilityDisabled,
				Severity:    domain.SeverityError,
				File:        in.Automation.Source,
				Message:     fmt.Sprintf("Capability %q is not enabled in %s.", in.PolicyCapability, sourceLabel(in.Automation.Source)),
				Remediation: fmt.Sprintf("Configure capabilities.%s with enabled=true and required allowedEffects in automation.json.", in.PolicyCapability),
			})
		} else if !capPolicy.IsEnabled() {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleCapabilityDisabled,
				Severity:    domain.SeverityError,
				File:        in.Automation.Source,
				Message:     fmt.Sprintf("Capability %q is disabled in %s.", in.PolicyCapability, sourceLabel(in.Automation.Source)),
				Remediation: fmt.Sprintf("Set capabilities.%s.enabled to true in automation.json.", in.PolicyCapability),
			})
		} else {
			for _, reqEffect := range RequiredEffects(in.Mode, in.Hold) {
				if !capPolicy.HasEffect(reqEffect) {
					allowed := "(none)"
					if len(capPolicy.AllowedEffects) > 0 {
						allowed = strings.Join(capPolicy.AllowedEffects, ", ")
					}
					reason := fmt.Sprintf("mode=%s", in.Mode)
					if reqEffect == domain.EffectLabel && in.Hold {
						reason = "--hold"
					}
					diags = append(diags, domain.Diagnostic{
						CheckID:     CheckID,
						Rule:        RuleEffectNotAllowed,
						Severity:    domain.SeverityError,
						File:        in.Automation.Source,
						Message:     fmt.Sprintf("Capability %q lacks required allowedEffect %q for %s (allowed: %s).", in.PolicyCapability, reqEffect, reason, allowed),
						Remediation: fmt.Sprintf("Add %q to capabilities.%s.allowedEffects in automation.json, or choose a mode permitted by the repository.", reqEffect, in.PolicyCapability),
					})
				}
			}
		}
	}

	// 3. Validate workflow existence, dispatchability, and input schema.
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

	supportedKeys := make([]string, 0, len(in.WorkflowSchema.Inputs))
	for k := range in.WorkflowSchema.Inputs {
		supportedKeys = append(supportedKeys, k)
	}
	sort.Strings(supportedKeys)
	supportedSummary := "(none)"
	if len(supportedKeys) > 0 {
		supportedSummary = strings.Join(supportedKeys, ", ")
	}

	requestedKeys := make([]string, 0, len(in.RequestedInputs))
	for k := range in.RequestedInputs {
		requestedKeys = append(requestedKeys, k)
	}
	sort.Strings(requestedKeys)

	for _, key := range requestedKeys {
		val := in.RequestedInputs[key]
		spec, exists := in.WorkflowSchema.Inputs[key]
		if !exists {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleUnsupportedWorkflowInput,
				Severity:    domain.SeverityError,
				File:        in.WorkflowPath,
				Message:     fmt.Sprintf("Input %q is not supported by workflow %q (supported inputs: %s).", key, in.WorkflowPath, supportedSummary),
				Remediation: "Remove the unsupported flag/input or update dispatchBindings.inputMap to match the workflow schema.",
			})
			continue
		}

		if spec.Type == "choice" && len(spec.Options) > 0 && !containsOption(spec.Options, val) {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleInvalidInputChoice,
				Severity:    domain.SeverityError,
				File:        in.WorkflowPath,
				Message:     fmt.Sprintf("Input %q value %q is not allowed by workflow %q (options: %s).", key, val, in.WorkflowPath, strings.Join(spec.Options, ", ")),
				Remediation: fmt.Sprintf("Set %s to one of: %s.", key, strings.Join(spec.Options, ", ")),
			})
		}

		if spec.Type == "boolean" && val != "true" && val != "false" {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleInvalidInputBoolean,
				Severity:    domain.SeverityError,
				File:        in.WorkflowPath,
				Message:     fmt.Sprintf("Boolean input %q received %q (expected \"true\" or \"false\").", key, val),
				Remediation: fmt.Sprintf("Pass \"true\" or \"false\" for input %q.", key),
			})
		}
	}

	for _, key := range supportedKeys {
		spec := in.WorkflowSchema.Inputs[key]
		if spec.Required && !spec.HasDefault {
			if v, provided := in.RequestedInputs[key]; !provided || strings.TrimSpace(v) == "" {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleRequiredInputMissing,
					Severity:    domain.SeverityError,
					File:        in.WorkflowPath,
					Message:     fmt.Sprintf("Workflow %q requires input %q, which was not provided.", in.WorkflowPath, key),
					Remediation: fmt.Sprintf("Provide input %q via the corresponding flag or --input %s=<value>.", key, key),
				})
			}
		}
	}

	domain.SortDiagnostics(diags)
	return diags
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
