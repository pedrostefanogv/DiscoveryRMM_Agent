//go:build linux

package automation

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func executePowerShellScript(ctx context.Context, content string, timeout time.Duration, extraEnv []string) ExecutionResult {
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		return ExecutionResult{
			Success:      false,
			ExitCode:     127,
			ExitCodeSet:  true,
			ErrorMessage: "PowerShell (pwsh) não está instalado neste host Linux",
		}
	}
	return executeProcessWithEnv(ctx, pwsh, []string{"-NoProfile", "-NonInteractive", "-Command", content}, timeout, extraEnv)
}

func resolveLinuxShell(content string) string {
	firstLine := content
	if idx := strings.IndexByte(content, '\n'); idx >= 0 {
		firstLine = content[:idx]
	}
	firstLine = strings.TrimSpace(firstLine)
	if strings.HasPrefix(firstLine, "#!") {
		if strings.Contains(firstLine, "bash") {
			if p, err := exec.LookPath("bash"); err == nil {
				return p
			}
		}
		if strings.Contains(firstLine, "/sh") {
			return "/bin/sh"
		}
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "/bin/sh"
}

func executeShellOrBatchScript(ctx context.Context, scriptType AutomationScriptType, content string, timeout time.Duration, extraEnv []string) ExecutionResult {
	if scriptType == ScriptBatch {
		return ExecutionResult{
			Success:      false,
			ExitCode:     2,
			ExitCodeSet:  true,
			ErrorMessage: "scripts Batch (.cmd/.bat) não são suportados em Linux",
		}
	}

	shell := resolveLinuxShell(content)
	if strings.ContainsAny(content, "\r\n") {
		tmpFile, err := os.CreateTemp("", "discovery-script-*.sh")
		if err != nil {
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: fmt.Sprintf("falha ao criar script temporario: %v", err)}
		}
		tmpPath := tmpFile.Name()
		normalized := strings.ReplaceAll(content, "\r\n", "\n")
		_, writeErr := tmpFile.WriteString(normalized)
		closeErr := tmpFile.Close()
		defer os.Remove(tmpPath)
		if writeErr != nil || closeErr != nil {
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "falha ao gravar script temporario"}
		}
		_ = os.Chmod(tmpPath, 0o700)
		return executeProcessWithEnv(ctx, shell, []string{tmpPath}, timeout, extraEnv)
	}
	return executeProcessWithEnv(ctx, shell, []string{"-c", content}, timeout, extraEnv)
}
