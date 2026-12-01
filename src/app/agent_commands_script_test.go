package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseScriptCommandPayload_StructuredAndLegacy(t *testing.T) {
	legacy, ok := parseScriptCommandPayload("Write-Output 'ok'")
	if !ok {
		t.Fatal("expected legacy string payload to parse")
	}
	if legacy.Content != "Write-Output 'ok'" || legacy.ScriptType != "PowerShell" {
		t.Fatalf("unexpected legacy parse: %+v", legacy)
	}

	rawJSON := `{"scriptId":"s1","scriptType":"Batch","content":"echo hello","parameters":{"foo":"bar"},"dryRun":true,"structuredResult":true}`
	structured, ok := parseScriptCommandPayload(rawJSON)
	if !ok {
		t.Fatal("expected structured JSON string to parse")
	}
	if structured.ScriptID != "s1" || structured.ScriptType != "Batch" || !structured.DryRun || !structured.StructuredResult {
		t.Fatalf("unexpected structured parse: %+v", structured)
	}
	if structured.Parameters["foo"] != "bar" {
		t.Fatalf("unexpected parameter foo: %v", structured.Parameters["foo"])
	}
}

func TestHandleScriptCommand_DryRunStructuredResult(t *testing.T) {
	a := &App{}
	payload := map[string]any{
		"scriptId":         "00000000-0000-0000-0000-000000000001",
		"scriptName":       "test-batch",
		"scriptType":       "Batch",
		"content":          "@echo off\necho param=%MDZ_PARAM_GREETING%\necho MDZ_COLLECT: {\"name\":\"campo_teste\",\"value\":\"valor_simulado\"}",
		"parameters":       map[string]any{"greeting": "ola"},
		"dryRun":           true,
		"structuredResult": true,
		"timeoutSeconds":   30,
	}

	handled, exitCode, output, errText := a.handleScriptCommand(context.Background(), payload)
	if !handled {
		t.Fatal("expected cmdType=script to be handled")
	}
	if exitCode != 0 || errText != "" {
		t.Fatalf("expected success, got exitCode=%d err=%q output=%q", exitCode, errText, output)
	}

	var env structuredScriptResultEnvelope
	if err := json.Unmarshal([]byte(output), &env); err != nil {
		t.Fatalf("expected structured JSON output, got %q (err=%v)", output, err)
	}
	if !env.DryRun || env.Applied {
		t.Fatalf("expected dryRun=true applied=false, got dryRun=%v applied=%v", env.DryRun, env.Applied)
	}
	if !strings.Contains(env.Stdout, "param=ola") {
		t.Fatalf("expected stdout to contain param=ola, got %q", env.Stdout)
	}
	if strings.Contains(env.Stdout, "MDZ_COLLECT") {
		t.Fatalf("MDZ_COLLECT line should be stripped from stdout, got %q", env.Stdout)
	}
	if len(env.CollectedWrites) != 1 || env.CollectedWrites[0].Name != "campo_teste" || env.CollectedWrites[0].Value != "valor_simulado" {
		t.Fatalf("unexpected collectedWrites: %+v", env.CollectedWrites)
	}
}
