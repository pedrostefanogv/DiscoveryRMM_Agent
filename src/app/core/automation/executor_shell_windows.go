//go:build windows

package automation

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

func executePowerShellScript(ctx context.Context, content string, timeout time.Duration, extraEnv []string) ExecutionResult {
	return executeProcessWithEnv(ctx, "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", content}, timeout, extraEnv)
}

func executeShellOrBatchScript(ctx context.Context, _ AutomationScriptType, content string, timeout time.Duration, extraEnv []string) ExecutionResult {
	if strings.ContainsAny(content, "\r\n") {
		tmpFile, err := os.CreateTemp("", "discovery-script-*.cmd")
		if err != nil {
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: fmt.Sprintf("falha ao criar script temporario: %v", err)}
		}
		tmpPath := tmpFile.Name()
		normalized := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\n", "\r\n")
		_, writeErr := tmpFile.WriteString(normalized)
		closeErr := tmpFile.Close()
		defer os.Remove(tmpPath)
		if writeErr != nil || closeErr != nil {
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "falha ao gravar script temporario"}
		}
		return executeProcessWithEnv(ctx, "cmd", []string{"/C", tmpPath}, timeout, extraEnv)
	}
	return executeProcessWithEnv(ctx, "cmd", []string{"/C", content}, timeout, extraEnv)
}
