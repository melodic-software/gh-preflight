package stdtools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

const (
	pssaCheckID              = "powershell-analyzer"
	pssaMissingModuleExit    = 3
	pssaSettingsFilename     = "PSScriptAnalyzerSettings.psd1"
	pssaRemediation          = "Install PowerShell (`pwsh`) and PSScriptAnalyzer (`Install-Module PSScriptAnalyzer -Scope CurrentUser`)."
	pssaInlineInvokerCommand = `
$ErrorActionPreference = 'Stop'
$payloadRaw = [Console]::In.ReadToEnd()
if ([string]::IsNullOrWhiteSpace($payloadRaw)) { '[]'; exit 0 }
$payload = ConvertFrom-Json -InputObject $payloadRaw
if (-not (Get-Module -ListAvailable -Name PSScriptAnalyzer)) { exit 3 }
Import-Module PSScriptAnalyzer -ErrorAction Stop
$results = @()
foreach ($path in @($payload.targetPaths)) {
    $params = @{ Path = [string]$path }
    if ($payload.settingsPath -and (Test-Path -LiteralPath ([string]$payload.settingsPath))) {
        $params['Settings'] = [string]$payload.settingsPath
    }
    $items = Invoke-ScriptAnalyzer @params
    foreach ($item in $items) {
        $results += [PSCustomObject]@{
            file = [string]$path
            line = [int]$item.Line
            rule = [string]$item.RuleName
            severity = [string]$item.Severity
            message = [string]$item.Message
        }
    }
}
if ($results.Count -eq 0) {
    '[]'
} else {
    ConvertTo-Json -InputObject @($results) -Depth 4 -Compress
}
`
)

var pssaGlobs = []string{
	"**/*.{ps1,psm1,psd1}",
}

// PowerShellAnalyzerProvider runs PSScriptAnalyzer via `pwsh` on PowerShell files.
type PowerShellAnalyzerProvider struct {
	Binary string
}

// NewPowerShellAnalyzerProvider returns a new PowerShellAnalyzerProvider.
func NewPowerShellAnalyzerProvider() *PowerShellAnalyzerProvider {
	return &PowerShellAnalyzerProvider{Binary: "pwsh"}
}

// Descriptor describes the PowerShell analyzer check (full profile to keep fast hooks within budget).
func (p *PowerShellAnalyzerProvider) Descriptor() domain.ProviderDescriptor {
	return domain.ProviderDescriptor{
		ID:        pssaCheckID,
		Summary:   "Analyzes PowerShell scripts using pwsh and PSScriptAnalyzer",
		Profiles:  []domain.Profile{domain.ProfileFull},
		Commands:  []string{"describe", "check"},
		Surfaces:  []string{"code"},
		FileGlobs: append([]string(nil), pssaGlobs...),
		External:  false,
		Trusted:   true,
		Source:    "built-in",
	}
}

// MatchFiles filters PowerShell script and module files.
func (p *PowerShellAnalyzerProvider) MatchFiles(files []string) []string {
	return domain.MatchGlobs(files, pssaGlobs)
}

// Probe checks whether `pwsh` is installed on PATH.
func (p *PowerShellAnalyzerProvider) Probe(_ context.Context, _ domain.RepoContext) domain.CapabilityProbe {
	if _, ok := lookupBinary(p.binaryName()); !ok {
		return capabilityUnavailable("pwsh", pssaRemediation)
	}
	return domain.CapabilityProbe{Available: true}
}

type pssaPayload struct {
	SettingsPath string   `json:"settingsPath"`
	TargetPaths  []string `json:"targetPaths"`
}

type pssaRecord struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// Run invokes PSScriptAnalyzer via `pwsh` on existing matched PowerShell files.
func (p *PowerShellAnalyzerProvider) Run(ctx context.Context, matchedFiles []string, repoCtx domain.RepoContext) ([]domain.Diagnostic, error) {
	bin, ok := lookupBinary(p.binaryName())
	if !ok {
		return nil, &domain.CapabilityUnavailableError{
			Reason:      domain.CapabilityReasonUnavailable + ": pwsh not found on PATH",
			Remediation: pssaRemediation,
		}
	}
	existing := filterExistingFiles(repoCtx.RepoRoot, matchedFiles)
	if len(existing) == 0 {
		return nil, nil
	}

	settingsPath := ""
	candidateSettings := filepath.Join(repoCtx.RepoRoot, pssaSettingsFilename)
	if _, err := os.Stat(candidateSettings); err == nil {
		settingsPath = candidateSettings
	}

	fileByAbs := make(map[string]string, len(existing))
	absFiles := make([]string, 0, len(existing))
	for _, rel := range existing {
		abs := filepath.Join(repoCtx.RepoRoot, filepath.FromSlash(rel))
		absFiles = append(absFiles, abs)
		fileByAbs[abs] = rel
	}

	var diags []domain.Diagnostic
	for start := 0; start < len(absFiles); start += commandBatchSize {
		end := start + commandBatchSize
		if end > len(absFiles) {
			end = len(absFiles)
		}
		stdinBytes, marshalErr := json.Marshal(pssaPayload{
			SettingsPath: settingsPath,
			TargetPaths:  absFiles[start:end],
		})
		if marshalErr != nil {
			return nil, fmt.Errorf("encode PSScriptAnalyzer payload: %w", marshalErr)
		}
		args := []string{
			"-NoProfile",
			"-NonInteractive",
			"-Command",
			pssaInlineInvokerCommand,
		}

		out, err := runCommandReq(ctx, commandRequest{
			WorkDir: repoCtx.RepoRoot,
			Env:     repoCtx.Env,
			Stdin:   stdinBytes,
			Bin:     bin,
			Args:    args,
		})
		if err != nil {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": pwsh could not be executed",
				Remediation: pssaRemediation,
			}
		}
		if out.ExitCode == pssaMissingModuleExit {
			return nil, &domain.CapabilityUnavailableError{
				Reason:      domain.CapabilityReasonUnavailable + ": PSScriptAnalyzer module is not installed",
				Remediation: pssaRemediation,
			}
		}
		if out.ExitCode != 0 {
			diags = append(diags, domain.Diagnostic{
				CheckID:     pssaCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("PSScriptAnalyzer execution failed (exit %d): %s", out.ExitCode, firstLine(out.Stderr, out.Stdout)),
				Remediation: pssaRemediation,
			})
			return diags, nil
		}
		parsed, parseErr := ParsePSSAJSON(out.Stdout, fileByAbs)
		if parseErr != nil {
			diags = append(diags, domain.Diagnostic{
				CheckID:     pssaCheckID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("PSScriptAnalyzer returned invalid JSON: %v", parseErr),
				Remediation: pssaRemediation,
			})
			return diags, nil
		}
		diags = append(diags, parsed...)
	}
	return diags, nil
}

// ParsePSSAJSON parses JSON output emitted by the inline PSScriptAnalyzer invoker.
func ParsePSSAJSON(stdout string, fileByAbs map[string]string) ([]domain.Diagnostic, error) {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" || trimmed == "[]" {
		return nil, nil
	}
	var records []pssaRecord
	if err := json.Unmarshal([]byte(trimmed), &records); err != nil {
		return nil, err
	}
	diags := make([]domain.Diagnostic, 0, len(records))
	for _, rec := range records {
		rel := rec.File
		if mapped, ok := fileByAbs[rec.File]; ok {
			rel = mapped
		}
		diags = append(diags, domain.Diagnostic{
			CheckID:     pssaCheckID,
			Rule:        rec.Rule,
			Severity:    mapPSSASeverity(rec.Severity),
			File:        filepath.ToSlash(rel),
			Line:        rec.Line,
			Message:     fmt.Sprintf("[%s] %s", rec.Rule, rec.Message),
			Remediation: "Fix the reported PSScriptAnalyzer finding.",
		})
	}
	return diags, nil
}

func mapPSSASeverity(raw string) domain.Severity {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "information":
		return domain.SeverityInfo
	case "warning":
		return domain.SeverityWarning
	default:
		return domain.SeverityError
	}
}

func (p *PowerShellAnalyzerProvider) binaryName() string {
	if p.Binary != "" {
		return p.Binary
	}
	return "pwsh"
}
