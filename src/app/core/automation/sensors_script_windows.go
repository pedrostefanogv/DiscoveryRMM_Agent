//go:build windows

package automation

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const windowsScriptUTF8BOM = "\xef\xbb\xbf"

func configureSensorProcessGroup(_ *exec.Cmd) {}

// buildWindowsPowerShellFileCommand grava o script em um arquivo .ps1 temporário
// e executa via -File, garantindo suporte real a param(...), exit codes ($LASTEXITCODE)
// e encoding UTF-8 limpo (espelhando o .sh temporário do Linux).
func buildWindowsPowerShellFileCommand(content string, arguments []string) (string, []string, bool, func(), error) {
	stripped := strings.TrimPrefix(content, windowsScriptUTF8BOM)
	// Garante saída UTF-8 sem poluir o stdout se o script já tiver param(...) no topo.
	tmpFile, err := os.CreateTemp("", "discovery-sensor-*.ps1")
	if err != nil {
		return "", nil, false, nil, fmt.Errorf("falha ao criar script PowerShell temporario do sensor: %w", err)
	}
	tmpPath := tmpFile.Name()
	_, writeErr := tmpFile.WriteString(stripped)
	closeErr := tmpFile.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", nil, false, nil, fmt.Errorf("falha ao gravar script PowerShell temporario do sensor")
	}

	cleanup := func() { _ = os.Remove(tmpPath) }
	args := make([]string, 0, 7+len(arguments))
	args = append(args, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", tmpPath)
	args = append(args, arguments...)
	return "powershell", args, true, cleanup, nil
}

// sensorScriptCommand monta executável + argumentos por tipo de script no Windows.
func sensorScriptCommand(scriptType AutomationScriptType, content string, arguments []string) (string, []string, bool, error) {
	switch scriptType {
	case ScriptPowerShell:
		command := content
		if len(arguments) > 0 {
			command = content + " " + strings.Join(escapePowerShellArguments(arguments), " ")
		}
		return "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", command}, true, nil
	case ScriptBatch, ScriptShell, ScriptCustom:
		command := content
		if len(arguments) > 0 {
			command = content + " " + strings.Join(escapeCommandLineArguments(arguments), " ")
		}
		return "cmd", []string{"/C", command}, true, nil
	case ScriptPython:
		interpreter, resolved := resolvePythonInterpreter()
		args := pythonCommandArgs(interpreter, content)
		args = append(args, arguments...)
		return interpreter.name, args, resolved, nil
	default:
		command := content
		if len(arguments) > 0 {
			command = content + " " + strings.Join(escapePowerShellArguments(arguments), " ")
		}
		return "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", command}, true, nil
	}
}

func sensorScriptCommandWithCleanup(scriptType AutomationScriptType, content string, arguments []string) (string, []string, bool, func(), error) {
	if scriptType == ScriptPowerShell || scriptType == "" {
		trimmed := strings.TrimSpace(strings.TrimPrefix(content, windowsScriptUTF8BOM))
		// Compatibilidade: scriptblocks inline no formato "& { param(...) ... }"
		// esperam argumentos anexados via -Command (no -File os args ficam em $args do arquivo).
		if strings.HasPrefix(trimmed, "& {") || strings.HasPrefix(trimmed, "&{") {
			executable, args, resolved, err := sensorScriptCommand(ScriptPowerShell, content, arguments)
			return executable, args, resolved, nil, err
		}
		return buildWindowsPowerShellFileCommand(content, arguments)
	}
	executable, args, resolved, err := sensorScriptCommand(scriptType, content, arguments)
	return executable, args, resolved, nil, err
}
