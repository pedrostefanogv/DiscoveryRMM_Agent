//go:build !windows

package automation

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const utf8BOM = "\xef\xbb\xbf"

// configureSensorProcessGroup isola o script do sensor em seu próprio process
// group no Linux/POSIX e mata o grupo inteiro (-pid) no cancelamento/timeout,
// evitando processos filhos órfãos segurando stdout/stderr abertos.
func configureSensorProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 3 * time.Second
}

// resolveSensorShell escolhe o interpretador POSIX respeitando shebang (bash/sh),
// espelhando resolveLinuxShell de executor_shell_linux.go.
func resolveSensorShell(content string) string {
	content = strings.TrimPrefix(content, utf8BOM)
	firstLine := content
	if idx := strings.IndexByte(content, '\n'); idx >= 0 {
		firstLine = content[:idx]
	}
	firstLine = strings.TrimSpace(firstLine)
	if strings.HasPrefix(firstLine, "#!") {
		shebang := strings.TrimSpace(strings.TrimPrefix(firstLine, "#!"))
		if strings.Contains(shebang, "bash") {
			if p, err := exec.LookPath("bash"); err == nil {
				return p
			}
		}
		if strings.Contains(shebang, "/sh") {
			return "/bin/sh"
		}
		for _, tok := range strings.Fields(shebang) {
			if tok == "sh" {
				return "/bin/sh"
			}
		}
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "/bin/sh"
}

// sensorScriptCommandWithCleanup monta executável + argumentos em Linux/POSIX:
//   - ScriptBatch: erro explícito (não suportado no Linux);
//   - ScriptPowerShell: usa pwsh se disponível no PATH;
//   - ScriptPython: reutiliza resolvePythonInterpreter() (python3/python) com -c e argv reais;
//   - ScriptShell / ScriptCustom / default: grava arquivo temporário .sh com CRLF→LF e
//     permissão 0700, passando os argumentos diretamente em argv ("$@" / $1..$n).
func sensorScriptCommandWithCleanup(scriptType AutomationScriptType, content string, arguments []string) (string, []string, bool, func(), error) {
	switch scriptType {
	case ScriptBatch:
		return "", nil, false, nil, fmt.Errorf("scripts Batch (.bat/.cmd) nao sao suportados no Linux")
	case ScriptPowerShell:
		pwsh, err := exec.LookPath("pwsh")
		if err != nil {
			return "", nil, false, nil, fmt.Errorf("PowerShell (pwsh) nao esta instalado neste host Linux")
		}
		command := strings.TrimPrefix(content, utf8BOM)
		if len(arguments) > 0 {
			command = command + " " + strings.Join(escapePowerShellArguments(arguments), " ")
		}
		return pwsh, []string{"-NoProfile", "-NonInteractive", "-Command", command}, true, nil, nil
	case ScriptPython:
		normalized := strings.ReplaceAll(strings.TrimPrefix(content, utf8BOM), "\r\n", "\n")
		interpreter, resolved := resolvePythonInterpreter()
		args := pythonCommandArgs(interpreter, normalized)
		args = append(args, arguments...)
		return interpreter.name, args, resolved, nil, nil
	case ScriptShell, ScriptCustom:
		return buildLinuxShellSensorCommand(content, arguments)
	default:
		// Tipo desconhecido (servidor mais novo): cai em Shell no Linux.
		return buildLinuxShellSensorCommand(content, arguments)
	}
}

func buildLinuxShellSensorCommand(content string, arguments []string) (string, []string, bool, func(), error) {
	stripped := strings.TrimPrefix(content, utf8BOM)
	shell := resolveSensorShell(stripped)
	normalized := strings.ReplaceAll(stripped, "\r\n", "\n")

	tmpFile, err := os.CreateTemp("", "discovery-sensor-*.sh")
	if err != nil {
		return "", nil, false, nil, fmt.Errorf("falha ao criar script temporario do sensor: %w", err)
	}
	tmpPath := tmpFile.Name()
	_, writeErr := tmpFile.WriteString(normalized)
	closeErr := tmpFile.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", nil, false, nil, fmt.Errorf("falha ao gravar script temporario do sensor")
	}
	if err := os.Chmod(tmpPath, 0o700); err != nil {
		_ = os.Remove(tmpPath)
		return "", nil, false, nil, fmt.Errorf("falha ao ajustar permissao do script temporario: %w", err)
	}

	cleanup := func() { _ = os.Remove(tmpPath) }
	args := make([]string, 0, 1+len(arguments))
	args = append(args, tmpPath)
	args = append(args, arguments...)
	return shell, args, true, cleanup, nil
}
