package automation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"discovery/app/core/maintenance"
	"discovery/app/core/processutil"
	"discovery/app/core/winget"
)

const (
	defaultExecutionTimeout = 10 * time.Minute
	maxStoredOutputBytes    = 64 * 1024

	// errMsgScriptContentMissing: a policy referenciou o script (hash incluído)
	// mas o corpo não foi sincronizado. É falha de SINCRONIZAÇÃO, não defeito da
	// task — ver isScriptContentMissing (anti_loop.go), que impede o circuit
	// breaker de pausar a task por 24h nesse caso.
	errMsgScriptContentMissing = "conteudo do script nao disponivel; refaca o sync com IncludeScriptContent"
)

type PackageAuthorizationFunc func(ctx context.Context, installationType AppInstallationType, packageID, operation string) error

// MaintenanceWindowSource devolve a janela de manutencao efetiva do agent
// (cfg.MaintenanceWindow.Effective()). Nil = sem gate (tasks antigas e testes
// nao mudam de comportamento).
type MaintenanceWindowSource func() maintenance.Window

func executeTask(ctx context.Context, packages PackageManager, authorize PackageAuthorizationFunc, task AutomationTask, psadtPolicy PSADTPolicy, customFields map[string]any, maintenanceWindow MaintenanceWindowSource) ExecutionResult {
	// RequiresApproval significa "notificar o usuario antes de executar" (prompt
	// Welcome do PSADT), NAO bloqueio. A confirmacao/adiamento e tratada em
	// executeTaskAsync via dispatchExecutionNotification; aqui a tarefa executa.
	switch task.ActionType {
	case ActionInstallPackage:
		return executePackageAction(ctx, packages, authorize, task, "install", psadtPolicy, maintenanceWindow)
	case ActionUpdatePackage:
		return executePackageAction(ctx, packages, authorize, task, "upgrade", psadtPolicy, maintenanceWindow)
	case ActionRemovePackage:
		return executePackageAction(ctx, packages, authorize, task, "uninstall", psadtPolicy, maintenanceWindow)
	case ActionUpdateOrInstallPackage:
		upgradeResult := executePackageAction(ctx, packages, authorize, task, "upgrade", psadtPolicy, maintenanceWindow)
		// Skip do upgrade com exit 0 pode significar duas coisas:
		//   a) pacote ja atualizado  -> nada a fazer, sucesso real
		//   b) pacote NAO instalado  -> precisa cair para o install
		// Diferencia pela mensagem do skip: "nao encontrado" indica ausencia.
		if upgradeResult.Success && !strings.Contains(upgradeResult.Output, "nao encontrado") {
			return upgradeResult
		}
		installResult := executePackageAction(ctx, packages, authorize, task, "install", psadtPolicy, maintenanceWindow)
		if installResult.Success {
			return installResult
		}
		// Install tambem falhou/pulou: preserva skip benigno do upgrade, senao falha do install.
		if upgradeResult.Success {
			return upgradeResult
		}
		return installResult
	case ActionRunScript:
		return executeScript(ctx, task, customFields)
	case ActionCustomCommand:
		return executeCustomCommand(ctx, task, customFields)
	default:
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "actionType nao suportado"}
	}
}

func executePackageAction(ctx context.Context, packages PackageManager, authorize PackageAuthorizationFunc, task AutomationTask, operation string, psadtPolicy PSADTPolicy, maintenanceWindow MaintenanceWindowSource) ExecutionResult {
	packageID := strings.TrimSpace(task.PackageID)
	if packageID == "" {
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "packageId obrigatorio para acao de pacote"}
	}

	// Janela de manutencao (opt-in por task): TaskRespectMaintenanceWindow=true
	// e janela ATIVA e agora FORA dela → adia a operacao de pacote (install,
	// upgrade E uninstall) sem falha: NoOp com exit 0 e metadata de skip
	// "outside_window" (mesmo motivo usado pelo planner de auto-update). Nao
	// conta como falha, portanto nao ativa o circuit breaker. Sem janela
	// (Enabled=false) ou sem fonte de janela (nil) o gate nao se aplica.
	if task.TaskRespectMaintenanceWindow && maintenanceWindow != nil {
		if win := maintenanceWindow(); win.Enabled && !win.Contains(time.Now()) {
			detail, _ := json.Marshal(map[string]any{
				"maintenanceWindow": map[string]any{
					"skip":   true,
					"reason": "outside_window",
				},
			})
			return ExecutionResult{
				Success:      true,
				ExitCode:     0,
				ExitCodeSet:  true,
				NoOp:         true,
				NoOpReason:   "fora da janela de manutenção (deferred_to_window)",
				Output:       "deferred_to_window (fora da janela de manutenção)",
				MetadataJSON: string(detail),
			}
		}
	}

	installationType := task.InstallationType
	if installationType == "" {
		installationType = InstallationWinget
	}

	if authorize != nil {
		if err := authorize(ctx, installationType, packageID, operation); err != nil {
			return ExecutionResult{Success: false, ExitCode: 13, ExitCodeSet: true, ErrorMessage: err.Error()}
		}
	}

	switch installationType {
	case InstallationWinget:
		if packages == nil {
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "gerenciador Winget indisponivel"}
		}
		// Decisão versionada: combina winget local (list/upgrade) com a versão
		// do artifact P2P quando disponível. Preserva as mensagens de skip
		// originais (consumidas pelo anti-loop / classifyPackageResult).
		decision := decideWingetAction(ctx, packages, operation, packageID)
		if decision.Skip {
			// NoOp: o check de "já instalado/atualizado" pulou a operação. O
			// resultado não mudou o host, então não deve notificar o usuário.
			result := ExecutionResult{Success: true, ExitCode: 0, ExitCodeSet: true, Output: decision.Reason, NoOp: true}
			// Telemetria: o servidor registra o motivo do skip e a fonte da decisão
			// (winget × cache do inventário) para medir decisões sem download.
			result.MetadataJSON = buildWingetDecisionMetadata(operation, decision)
			return result
		}
		var out string
		var err error
		switch operation {
		case "install":
			out, err = packages.Install(ctx, packageID)
		case "upgrade":
			out, err = packages.Upgrade(ctx, packageID)
		case "uninstall":
			out, err = packages.Uninstall(ctx, packageID)
		default:
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "operacao de pacote invalida"}
		}
		result := resultFromCommand(out, err)
		result.MetadataJSON = buildWingetDecisionMetadata(operation, decision)
		// Anexa as versões observadas na decisão — usado pelo metadata de
		// execução (visibilidade no servidor) e no versionamento do artifact.
		if decision.AvailableVersion != "" || decision.InstalledVersion != "" {
			info := fmt.Sprintf("[versions] installed=%s available=%s", decision.InstalledVersion, decision.AvailableVersion)
			result.Output = strings.TrimSpace(result.Output + "\n" + info)
		}
		return result
	case InstallationChocolatey:
		return executeChocolatey(ctx, packageID, operation)
	case InstallationPSAppDeployToolkit:
		return executePSAppDeployToolkitWithPolicy(ctx, packages, packageID, operation, psadtPolicy)
	default:
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "installationType nao suportado"}
	}
}

func executeChocolatey(ctx context.Context, packageID, operation string) ExecutionResult {
	if _, err := exec.LookPath("choco"); err != nil {
		return ExecutionResult{Success: false, ExitCode: 127, ExitCodeSet: true, ErrorMessage: "Chocolatey nao encontrado no host"}
	}

	args := []string{operation, packageID, "-y", "--no-progress"}
	if operation == "upgrade" {
		args = []string{"upgrade", packageID, "-y", "--no-progress"}
	}
	if operation == "install" {
		args = []string{"install", packageID, "-y", "--no-progress"}
	}
	if operation == "uninstall" {
		args = []string{"uninstall", packageID, "-y", "--no-progress"}
	}
	return executeProcess(ctx, "choco", args, defaultExecutionTimeout)
}

func executeScript(ctx context.Context, task AutomationTask, customFields map[string]any) ExecutionResult {
	if task.Script == nil {
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "script nao resolvido para a tarefa"}
	}
	content := strings.TrimSpace(task.Script.Content)
	if content == "" {
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: errMsgScriptContentMissing}
	}

	// SEGURANÇA (F13): custom fields NÃO são mais interpolados no texto do
	// script — valores (inclusive segredos) ficavam visíveis na command line
	// do powershell.exe (Win32_Process/EDR/logs) e permitiam injeção de
	// comandos via valor do campo. A entrega é EXCLUSIVAMENTE via variável de
	// ambiente MDZ_CUSTOM_FIELDS (buildCustomFieldsEnv), já sem campos secretos.
	// O hash de integridade continua validando o conteúdo original do servidor.

	// M30: verificação de integridade — o ContentHashSHA256 declarado pelo
	// servidor era ignorado; um payload corrompido/adulterado executava igual.
	// Algoritmo espelha o servidor (SHA256 do UTF8 do content cru, hex lower).
	// Sem hash declarado (legado), executa e registra aviso via exit text.
	if expected := strings.ToLower(strings.TrimSpace(task.Script.ContentHashSHA256)); expected != "" {
		sum := sha256.Sum256([]byte(task.Script.Content))
		actual := hex.EncodeToString(sum[:])
		if !strings.EqualFold(actual, expected) {
			return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true,
				ErrorMessage: fmt.Sprintf("integridade do script falhou (sha256 divergente): esperado=%s... obtido=%s...", truncateHash(actual), truncateHash(expected))}
		}
	}

	extraEnv := append([]string{}, buildCustomFieldsEnv(customFields)...)
	if paramEnv := buildScriptParamsEnv(task.Script.Parameters); len(paramEnv) > 0 {
		extraEnv = append(extraEnv, paramEnv...)
	}
	timeout := defaultExecutionTimeout
	if task.PromptTimeoutSeconds > 0 && task.ActionType == ActionRunScript && task.TaskID == "" {
		// Execução direta de script (cmdType=script) pode informar timeout dedicado.
		timeout = time.Duration(task.PromptTimeoutSeconds) * time.Second
	}
	switch task.Script.ScriptType {
	case ScriptPowerShell:
		return executeProcessWithEnv(ctx, "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", content}, timeout, extraEnv)
	case ScriptShell, ScriptBatch, ScriptCustom:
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
	case ScriptPython:
		// "python" fixo quebrava em máquinas onde só existe o stub da Microsoft
		// Store ou o launcher "py". resolvePythonInterpreter() prova os candidatos
		// (python, python3, py -3, caminhos comuns) e devolve o primeiro que
		// executa Python 3.
		interpreter, resolved := resolvePythonInterpreter()
		result := executeProcessWithEnv(ctx, interpreter.name, pythonCommandArgs(interpreter, content), timeout, extraEnv)
		if !resolved && !result.Success && !strings.Contains(result.ErrorMessage, pythonMissingInterpreterHint) {
			result.ErrorMessage = pythonMissingInterpreterHint + ": " + result.ErrorMessage
		}
		return result
	default:
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "scriptType nao suportado"}
	}
}

func executeCustomCommand(ctx context.Context, task AutomationTask, customFields map[string]any) ExecutionResult {
	commandType, command, args, timeout, err := parseCommandPayload(task.CommandPayload)
	if err != nil {
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: err.Error()}
	}

	// SEGURANÇA (F13): sem interpolação [[campo:chave]] em comando/argumentos —
	// o valor do campo ficava na command line do processo (vazamento de
	// segredos + injeção). Entrega apenas via MDZ_CUSTOM_FIELDS.

	extraEnv := buildCustomFieldsEnv(customFields)
	switch commandType {
	case "powershell", "ps":
		return executeProcessWithEnv(ctx, "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", command}, timeout, extraEnv)
	case "cmd", "shell":
		return executeProcessWithEnv(ctx, "cmd", []string{"/C", command}, timeout, extraEnv)
	case "exec", "process", "winget":
		return executeProcessWithEnv(ctx, command, args, timeout, extraEnv)
	default:
		return executeProcessWithEnv(ctx, "cmd", []string{"/C", command}, timeout, extraEnv)
	}
}

func parseCommandPayload(payload string) (string, string, []string, time.Duration, error) {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return "", "", nil, 0, fmt.Errorf("commandPayload obrigatorio para CustomCommand")
	}

	var asString string
	if err := json.Unmarshal([]byte(trimmed), &asString); err == nil {
		trimmed = strings.TrimSpace(asString)
	}

	var raw map[string]any
	if err := json.Unmarshal([]byte(trimmed), &raw); err == nil {
		cmdType := strings.ToLower(strings.TrimSpace(anyString(raw["cmdType"], raw["type"])))
		command := strings.TrimSpace(anyString(raw["command"], raw["script"], raw["file"]))
		if command == "" {
			return "", "", nil, 0, fmt.Errorf("commandPayload sem comando")
		}
		args := anyStringSlice(raw["args"])
		timeout := parseTimeout(raw["timeoutSec"], raw["timeoutSeconds"])
		if timeout <= 0 {
			timeout = defaultExecutionTimeout
		}
		if cmdType == "" {
			cmdType = inferCommandType(command)
		}
		return cmdType, command, args, timeout, nil
	}

	return "cmd", trimmed, nil, defaultExecutionTimeout, nil
}

func inferCommandType(command string) string {
	trimmed := strings.TrimSpace(strings.ToLower(command))
	if strings.HasSuffix(trimmed, ".exe") {
		return "exec"
	}
	if strings.HasPrefix(trimmed, "winget ") {
		return "cmd"
	}
	return "cmd"
}

func executeProcess(parent context.Context, executable string, args []string, timeout time.Duration) ExecutionResult {
	return executeProcessWithEnv(parent, executable, args, timeout, nil)
}

// executeProcessWithEnv executa um processo adicionando extraEnv ao ambiente herdado do processo pai.
func executeProcessWithEnv(parent context.Context, executable string, args []string, timeout time.Duration, extraEnv []string) ExecutionResult {
	if strings.TrimSpace(executable) == "" {
		return ExecutionResult{Success: false, ExitCode: 2, ExitCodeSet: true, ErrorMessage: "executavel obrigatorio"}
	}
	if timeout <= 0 {
		timeout = defaultExecutionTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, executable, args...)
	processutil.HideWindow(cmd)
	processutil.ApplyUserContext(ctx, cmd)
	baseEnv := winget.EnvWithWingetPath(os.Environ())
	if len(extraEnv) > 0 {
		cmd.Env = append(baseEnv, extraEnv...)
	} else {
		cmd.Env = baseEnv
	}
	output, err := cmd.CombinedOutput()
	text := truncateOutput(string(output))
	if err == nil {
		return ExecutionResult{Success: true, ExitCode: 0, ExitCodeSet: true, Output: text}
	}

	exitCode := 1
	if exitErr, ok := err.(*exec.ExitError); ok {
		exitCode = exitErr.ExitCode()
	}
	errText := err.Error()
	if ctx.Err() == context.DeadlineExceeded {
		errText = "timeout excedido"
	}
	return ExecutionResult{Success: false, ExitCode: exitCode, ExitCodeSet: true, Output: text, ErrorMessage: errText}
}

func resultFromCommand(output string, err error) ExecutionResult {
	text := truncateOutput(output)
	if err == nil {
		return ExecutionResult{Success: true, ExitCode: 0, ExitCodeSet: true, Output: text}
	}
	return ExecutionResult{Success: false, ExitCode: 1, ExitCodeSet: true, Output: text, ErrorMessage: err.Error()}
}

func truncateOutput(output string) string {
	if len(output) <= maxStoredOutputBytes {
		return strings.TrimSpace(output)
	}
	return strings.TrimSpace(output[:maxStoredOutputBytes]) + "\n... output truncado ..."
}

// buildWingetDecisionMetadata serializa a decisão winget em JSON para o
// metadata de execução enviado ao servidor (result_metadata_json). Permite medir
// quantas execuções foram puladas sem download e por qual fonte
// ("winget" × "inventory-cache").
func buildWingetDecisionMetadata(operation string, decision wingetActionDecision) string {
	detail := map[string]any{
		"operation": operation,
		"skip":      decision.Skip,
		"benign":    decision.Benign,
		"decidedBy": decision.DecidedBy,
		"reason":    decision.Reason,
	}
	if strings.TrimSpace(decision.InstalledVersion) != "" {
		detail["installedVersion"] = decision.InstalledVersion
	}
	if strings.TrimSpace(decision.AvailableVersion) != "" {
		detail["availableVersion"] = decision.AvailableVersion
	}
	raw, err := json.Marshal(map[string]any{"wingetDecision": detail})
	if err != nil {
		return ""
	}
	return string(raw)
}

// IsPackageInOutput é a versão exportada de isPackageInOutput, usada pelo App
// para confirmar o estado instalado após executar um instalador local (cache P2P).
func IsPackageInOutput(output, packageID string) bool {
	return isPackageInOutput(output, packageID)
}

// isPackageInOutput verifica se o packageID aparece na saída do winget list/upgrade.
// A comparação é case-insensitive e trata o ID como um token delimitado por
// whitespace/início/fim de linha. Isso evita falsos positivos como "Foxit"
// batendo em "Foxit.FoxitReader" — o ponto não é whitespace, então não há match.
//
// Nota: o winget lista IDs em coluna dedicada (ex: "Foxit.FoxitReader"), então
// a busca por token whitespace é mais robusta que \b (que trata "." como boundary).
func isPackageInOutput(output, packageID string) bool {
	normalized := strings.TrimSpace(output)
	target := strings.TrimSpace(packageID)
	if normalized == "" || target == "" {
		return false
	}
	// Formato JSON ("list --output json"): comparar o Id exato, sem depender das
	// colunas da tabela (que truncam identificadores longos com "...").
	if entries, ok := winget.ParseListJSON(normalized); ok {
		for _, entry := range entries {
			if strings.EqualFold(strings.TrimSpace(entry.ID), target) {
				return true
			}
		}
		return false
	}
	// Match case-insensitive do ID como token delimitado por whitespace ou início/fim.
	// Ex: "Foxit" NÃO match em "Foxit.FoxitReader" (seguido de ".", não whitespace).
	//     "Foxit.FoxitReader" SIM match na coluna de ID.
	pattern := `(?i)(?:^|\s)` + regexp.QuoteMeta(target) + `(?:\s|$)`
	matched, err := regexp.MatchString(pattern, normalized)
	if err != nil {
		// Fallback para o comportamento antigo em caso de erro de regex.
		return strings.Contains(strings.ToLower(normalized), strings.ToLower(target))
	}
	return matched
}

// buildCustomFieldsEnv serializa o mapa de custom fields como variável de ambiente MDZ_CUSTOM_FIELDS.
// Retorna nil quando o mapa estiver vazio para não poluir o ambiente do processo.
func buildCustomFieldsEnv(customFields map[string]any) []string {
	if len(customFields) == 0 {
		return nil
	}
	data, err := json.Marshal(customFields)
	if err != nil {
		return nil
	}
	return []string{"MDZ_CUSTOM_FIELDS=" + string(data)}
}

var scriptParamNameRegex = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// buildScriptParamsEnv serializa os parâmetros do script como MDZ_PARAMS (JSON) e MDZ_PARAM_<NOME>.
func buildScriptParamsEnv(params map[string]any) []string {
	if len(params) == 0 {
		return nil
	}
	data, err := json.Marshal(params)
	if err != nil {
		return nil
	}
	env := []string{"MDZ_PARAMS=" + string(data)}
	for key, val := range params {
		trimmed := strings.TrimSpace(key)
		if !scriptParamNameRegex.MatchString(trimmed) {
			continue
		}
		var strVal string
		if val != nil {
			strVal = fmt.Sprintf("%v", val)
		}
		env = append(env, "MDZ_PARAM_"+strings.ToUpper(trimmed)+"="+strVal)
	}
	return env
}

// DirectScriptRequest representa uma execução direta de script (cmdType=script).
type DirectScriptRequest struct {
	ScriptID          string
	Name              string
	ScriptType        AutomationScriptType
	Content           string
	ContentHashSHA256 string
	Parameters        map[string]any
	TimeoutSeconds    int
}

// ExecuteDirectScript executa um script fora de policy-sync usando o mesmo executor e validações (SHA-256, Python, etc.).
func ExecuteDirectScript(ctx context.Context, req DirectScriptRequest, customFields map[string]any) ExecutionResult {
	st := req.ScriptType
	if st == "" {
		st = ScriptPowerShell
	}
	task := AutomationTask{
		ActionType:           ActionRunScript,
		PromptTimeoutSeconds: req.TimeoutSeconds,
		Script: &AutomationScript{
			ScriptID:          req.ScriptID,
			Name:              req.Name,
			ScriptType:        st,
			Content:           req.Content,
			ContentHashSHA256: req.ContentHashSHA256,
			Parameters:        req.Parameters,
		},
	}
	return executeScript(ctx, task, customFields)
}

func anyString(values ...any) string {
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return typed
			}
		case fmt.Stringer:
			if strings.TrimSpace(typed.String()) != "" {
				return typed.String()
			}
		}
	}
	return ""
}

func anyStringSlice(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text := strings.TrimSpace(anyString(item))
		if text != "" {
			out = append(out, text)
		}
	}
	return out
}

func parseTimeout(values ...any) time.Duration {
	for _, value := range values {
		switch typed := value.(type) {
		case float64:
			if typed > 0 {
				return time.Duration(int(typed)) * time.Second
			}
		case int:
			if typed > 0 {
				return time.Duration(typed) * time.Second
			}
		case string:
			var seconds int
			if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &seconds); err == nil && seconds > 0 {
				return time.Duration(seconds) * time.Second
			}
		}
	}
	return 0
}

// truncateHash exibe os primeiros 12 chars de um hash em mensagens de erro
// (helper do M30 — evita mensagem gigante e vazio/curto sem panic).
func truncateHash(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}
