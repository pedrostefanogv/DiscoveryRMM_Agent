package automation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildScriptParamsEnv_Empty(t *testing.T) {
	if env := buildScriptParamsEnv(nil); len(env) != 0 {
		t.Fatalf("expected nil/empty env, got %v", env)
	}
	if env := buildScriptParamsEnv(map[string]any{}); len(env) != 0 {
		t.Fatalf("expected nil/empty env, got %v", env)
	}
}

func TestBuildScriptParamsEnv_SerializesJsonAndIndividualVars(t *testing.T) {
	env := buildScriptParamsEnv(map[string]any{
		"target_path": `C:\Temp\logs`,
		"maxRetries":  3,
		"dry_flag":    true,
		"invalid-key": "ignored",
	})

	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			t.Fatalf("invalid env entry %q", entry)
		}
		envMap[entry[:idx]] = entry[idx+1:]
	}

	rawJSON, ok := envMap["MDZ_PARAMS"]
	if !ok {
		t.Fatal("missing MDZ_PARAMS")
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &decoded); err != nil {
		t.Fatalf("invalid MDZ_PARAMS json: %v", err)
	}
	if decoded["target_path"] != `C:\Temp\logs` {
		t.Fatalf("unexpected target_path in MDZ_PARAMS: %v", decoded["target_path"])
	}

	if envMap["MDZ_PARAM_TARGET_PATH"] != `C:\Temp\logs` {
		t.Fatalf("MDZ_PARAM_TARGET_PATH = %q", envMap["MDZ_PARAM_TARGET_PATH"])
	}
	if envMap["MDZ_PARAM_MAXRETRIES"] != "3" {
		t.Fatalf("MDZ_PARAM_MAXRETRIES = %q", envMap["MDZ_PARAM_MAXRETRIES"])
	}
	if envMap["MDZ_PARAM_DRY_FLAG"] != "true" {
		t.Fatalf("MDZ_PARAM_DRY_FLAG = %q", envMap["MDZ_PARAM_DRY_FLAG"])
	}
	if _, exists := envMap["MDZ_PARAM_INVALID-KEY"]; exists {
		t.Fatal("invalid key should not produce MDZ_PARAM_* var")
	}
}
