//go:build windows

package automation

import (
	"os/exec"
	"strings"
)

func configureSensorProcessGroup(_ *exec.Cmd) {}

// sensorScriptCommand monta executável + argumentos por tipo de script no Windows.
//
// Os "arguments" do OptionsJson são ANEXADOS ao comando: aqui o script chega ao
// shell como TEXTO (-Command, /C ou -c), então não existe argv separado para o
// conteúdo — anexar ao texto é a única forma de entregá-los:
//   - PowerShell: -Command "<content> <arg1> <arg2>" (arg escapado; sem
//     argumentos o texto é byte-a-byte o conteúdo, que é o caso comum);
//   - cmd (/C): "<content> <arg1> <arg2>" com quoting defensivo;
//   - Python: prefixo do interpretador RESOLVIDO + "-c <content>" + argv reais
//     (não há shell no meio: os argumentos vão como elementos de argv mesmo).
//
// O último retorno (resolvedInterpreter) só é significativo para Python: false
// significa que nenhum candidato passou na prova e o fallback "python" foi usado.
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
		// Reusa a resolução do executor (py -3, python3, caminhos comuns, stub da
		// Microsoft Store rejeitado). "python" fixo quebrava em máquina onde só
		// existe o launcher.
		interpreter, resolved := resolvePythonInterpreter()
		args := pythonCommandArgs(interpreter, content)
		args = append(args, arguments...)
		return interpreter.name, args, resolved, nil
	default:
		// Tipo desconhecido (servidor mais novo): cai em PowerShell, o shell
		// padrão dos scripts do produto.
		command := content
		if len(arguments) > 0 {
			command = content + " " + strings.Join(escapePowerShellArguments(arguments), " ")
		}
		return "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", command}, true, nil
	}
}

func sensorScriptCommandWithCleanup(scriptType AutomationScriptType, content string, arguments []string) (string, []string, bool, func(), error) {
	executable, args, resolved, err := sensorScriptCommand(scriptType, content, arguments)
	return executable, args, resolved, nil, err
}
