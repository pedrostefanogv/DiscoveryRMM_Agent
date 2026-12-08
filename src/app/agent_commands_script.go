package app

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"discovery/app/core/automation"
	"github.com/google/uuid"
)

type scriptCommandPayload struct {
	ScriptID             string         `json:"scriptId"`
	ScriptName           string         `json:"scriptName"`
	ScriptType           string         `json:"scriptType"`
	Content              string         `json:"content"`
	ContentHashSHA256    string         `json:"contentHashSha256"`
	Parameters           map[string]any `json:"parameters"`
	SecretParameterNames []string       `json:"secretParameterNames"`
	WriteOutputToNote    bool           `json:"writeOutputToNote"`
	LogOutputToAgent     bool           `json:"logOutputToAgent"`
	DryRun               bool           `json:"dryRun"`
	StructuredResult     bool           `json:"structuredResult"`
	TimeoutSeconds       int            `json:"timeoutSeconds"`
}

type structuredScriptWriteItem struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type structuredScriptResultEnvelope struct {
	Stdout           string                      `json:"stdout"`
	ExitCode         int                         `json:"exitCode"`
	DurationMs       int64                       `json:"durationMs"`
	ErrorMessage     string                      `json:"errorMessage,omitempty"`
	CustomFieldsRead map[string]any              `json:"customFieldsRead,omitempty"`
	CollectedWrites  []structuredScriptWriteItem `json:"collectedWrites,omitempty"`
	DryRun           bool                        `json:"dryRun"`
	Applied          bool                        `json:"applied"`
}

func isScriptCommandType(cmdType string) bool {
	return strings.EqualFold(strings.TrimSpace(cmdType), "script")
}

func parseScriptCommandPayload(raw any) (scriptCommandPayload, bool) {
	switch typed := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return scriptCommandPayload{}, false
		}
		if strings.HasPrefix(trimmed, "{") {
			var parsed scriptCommandPayload
			if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && strings.TrimSpace(parsed.Content) != "" {
				return parsed, true
			}
		}
		return scriptCommandPayload{
			ScriptType: string(automation.ScriptPowerShell),
			Content:    typed,
		}, true
	default:
		data, err := json.Marshal(typed)
		if err != nil {
			return scriptCommandPayload{}, false
		}
		var parsed scriptCommandPayload
		if err := json.Unmarshal(data, &parsed); err != nil || strings.TrimSpace(parsed.Content) == "" {
			return scriptCommandPayload{}, false
		}
		return parsed, true
	}
}

func normalizeScriptType(raw string) automation.AutomationScriptType {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "powershell", "0":
		return automation.ScriptPowerShell
	case "shell", "1":
		return automation.ScriptShell
	case "python", "2":
		return automation.ScriptPython
	case "batch", "3":
		return automation.ScriptBatch
	case "custom", "4":
		return automation.ScriptCustom
	default:
		return automation.ScriptPowerShell
	}
}

func (a *App) handleScriptCommand(parent context.Context, payload any) (bool, int, string, string) {
	req, ok := parseScriptCommandPayload(payload)
	if !ok {
		return true, 2, "", "payload de script invalido ou vazio"
	}

	if parent == nil {
		parent = context.Background()
	}

	timeout := 10 * time.Minute
	if req.TimeoutSeconds > 0 {
		sec := req.TimeoutSeconds
		if sec < 5 {
			sec = 5
		}
		if sec > 3600 {
			sec = 3600
		}
		timeout = time.Duration(sec) * time.Second
	}

	execCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	execID := uuid.NewString()
	var cfCtx *automation.ExecutionCustomFieldCtx
	var customFields map[string]any
	if a != nil && a.AutomationSvc != nil {
		cfCtx = a.AutomationSvc.LoadRuntimeCustomFieldsForScript(execCtx, execID, req.ScriptID)
		defer a.AutomationSvc.ClearCustomFieldCtx(execID)
		if cfCtx != nil {
			customFields = cfCtx.Fields
		}
	}

	started := time.Now()
	result := automation.ExecuteDirectScript(execCtx, automation.DirectScriptRequest{
		ScriptID:          req.ScriptID,
		Name:              req.ScriptName,
		ScriptType:        normalizeScriptType(req.ScriptType),
		Content:           req.Content,
		ContentHashSHA256: req.ContentHashSHA256,
		Parameters:        req.Parameters,
		TimeoutSeconds:    int(timeout.Seconds()),
	}, customFields)
	durationMs := time.Since(started).Milliseconds()

	collectedItems, cleanedOutput := automation.ParseCollectedValues(result.Output)
	result.Output = cleanedOutput

	if skipReason, cleanedBySkip := automation.ParseSkipSignal(result.Output); skipReason != "" {
		result.Output = cleanedBySkip
		if result.Success {
			result.NoOp = true
			result.NoOpReason = skipReason
		}
	}

	applied := false
	if !req.DryRun && a != nil && a.AutomationSvc != nil {
		if len(collectedItems) > 0 {
			submitReport := a.AutomationSvc.SubmitCollectedValuesWithReport(execCtx, execID, req.ScriptID, collectedItems, cfCtx, "")
			applied = submitReport.Accepted > 0
			if summary := automation.FormatCollectedIssuesSummary(submitReport.Issues); summary != "" {
				if strings.TrimSpace(result.Output) != "" {
					result.Output += "\n\n" + summary
				} else {
					result.Output = summary
				}
			}
		}
		if req.WriteOutputToNote {
			a.AutomationSvc.SubmitScriptNote(execCtx, req.ScriptName, result, "")
		}
	}

	if req.StructuredResult {
		writes := make([]structuredScriptWriteItem, 0, len(collectedItems))
		for _, item := range collectedItems {
			var decoded any
			if len(item.Value) > 0 {
				_ = json.Unmarshal(item.Value, &decoded)
			}
			name := ""
			if item.Name != nil {
				name = strings.TrimSpace(*item.Name)
			}
			writes = append(writes, structuredScriptWriteItem{
				Name:  name,
				Value: decoded,
			})
		}

		envelope := structuredScriptResultEnvelope{
			Stdout:           result.Output,
			ExitCode:         result.ExitCode,
			DurationMs:       durationMs,
			ErrorMessage:     result.ErrorMessage,
			CustomFieldsRead: customFields,
			CollectedWrites:  writes,
			DryRun:           req.DryRun,
			Applied:          applied,
		}
		encoded, err := json.Marshal(envelope)
		if err == nil {
			return true, result.ExitCode, string(encoded), result.ErrorMessage
		}
	}

	return true, result.ExitCode, result.Output, result.ErrorMessage
}
