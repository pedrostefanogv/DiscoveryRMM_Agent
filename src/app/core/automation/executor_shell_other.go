//go:build !windows && !linux

package automation

import (
	"context"
	"time"
)

func executePowerShellScript(_ context.Context, _ string, _ time.Duration, _ []string) ExecutionResult {
	return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "PowerShell não suportado nesta plataforma"}
}

func executeShellOrBatchScript(ctx context.Context, _ AutomationScriptType, content string, timeout time.Duration, extraEnv []string) ExecutionResult {
	return executeProcessWithEnv(ctx, "/bin/sh", []string{"-c", content}, timeout, extraEnv)
}
