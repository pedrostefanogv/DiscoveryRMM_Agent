package e2e_test

import (
	"path/filepath"
	"strings"
	"testing"
)

// F20 (Tier 1) — contrato estático da ação Recovery.
//
// O comando de recuperação de fábrica é destrutivo no cliente: se o roteamento
// ou a preservação do token regredirem, o agente pode ficar inalcançável. Estes
// testes travam o CONTRATO no código-fonte (mesma abordagem do F11/F13).

// O comando precisa ser roteado ANTES do guard de RemoteDebug — caso contrário
// cai no fallback de "tipo desconhecido" e nunca executa.
func TestF20_T1_RecoveryRoteadoAntesDoRemoteDebug(t *testing.T) {
	router := readSrcFile(t, filepath.Join("app", "remote_debug_commands.go"))

	idxRecovery := strings.Index(router, "isAgentRecoveryCommandType(cmdType)")
	if idxRecovery < 0 {
		t.Fatal("F20 violacao: remote_debug_commands.go nao roteia isAgentRecoveryCommandType")
	}

	// O guard de RemoteDebug é o ponto em que comandos não tratados são
	// despachados para o console de debug. O roteamento precisa vir antes.
	idxGuard := strings.Index(router, "if a == nil || a.RemoteDebug == nil {")
	if idxGuard < 0 {
		t.Fatal("precondicao inesperada: guard de RemoteDebug nao encontrado no router")
	}
	if idxRecovery > idxGuard {
		t.Fatal("F20 violacao: o roteamento do recovery deve ocorrer ANTES do guard de RemoteDebug")
	}

	// O roteamento do descomissionamento continua existindo (nao foi substituido).
	if !strings.Contains(router, "isAgentDecommissionCommandType(cmdType)") {
		t.Fatal("F20 violacao: o roteamento do descomissionamento foi perdido")
	}
}

// O wire value precisa casar entre a camada app e o pacote core/agentconn, que
// duplica a lista de propósito. Um typo deixaria o dedupe e o roteamento
// divergentes.
func TestF20_T1_RecoveryWireTypeConsistente(t *testing.T) {
	appFile := readSrcFile(t, filepath.Join("app", "agent_commands_recovery.go"))
	coreFile := readSrcFile(t, filepath.Join("app", "core", "agentconn", "runtime_nats.go"))

	if !strings.Contains(appFile, `recoveryWireType = "recovery"`) {
		t.Fatal("F20 violacao: app/agent_commands_recovery.go nao define recoveryWireType = recovery")
	}
	if !strings.Contains(coreFile, `agentRecoveryWireType = "recovery"`) {
		t.Fatal("F20 violacao: agentconn/runtime_nats.go nao define agentRecoveryWireType = recovery")
	}

	// Recovery NUNCA pode entrar na lista de comandos de energia.
	protocol := readSrcFile(t, filepath.Join("app", "core", "agentconn", "runtime_protocol.go"))
	idx := strings.Index(protocol, "func isPowerActionWireType")
	if idx < 0 {
		t.Fatal("precondicao inesperada: isPowerActionWireType nao encontrado")
	}
	end := strings.Index(protocol[idx:], "}")
	body := protocol[idx : idx+end]
	if strings.Contains(body, "recovery") {
		t.Fatal("F20 violacao: recovery nao pode ser tratado como comando de energia")
	}
}

// O handler precisa de gate de elevação e de recusa fora do modo serviço: sem
// isso um processo não-SYSTEM apagaria a configuração e ficaria sem canal.
func TestF20_T1_RecoveryExigeElevacaoEDriverDeServico(t *testing.T) {
	handler := readSrcFile(t, filepath.Join("app", "agent_commands_recovery.go"))

	if !strings.Contains(handler, "agentRecoveryIsElevated()") {
		t.Fatal("F20 violacao: o handler nao verifica elevacao")
	}
	if !strings.Contains(handler, "a.RuntimeFlags.ServiceMode") {
		t.Fatal("F20 violacao: o handler nao exige o modo servico")
	}
}

// A garantia central da feature: o config.json (token + endereco) e capturado
// ANTES da limpeza e restaurado byte-a-byte. Um snapshot capturado depois da
// remocao nao teria o que preservar.
func TestF20_T1_RecoveryPreservaConfigAntesDeLimpar(t *testing.T) {
	handler := readSrcFile(t, filepath.Join("app", "agent_commands_recovery.go"))

	idxSnapshot := strings.Index(handler, "captureRecoveryConfigSnapshot(dataDir)")
	idxCleanup := strings.Index(handler, "applyAgentRecoveryCleanup(dataDir, snapshot, p)")
	idxRestore := strings.Index(handler, "restoreRecoveryConfigSnapshot(snapshot)")

	if idxSnapshot < 0 || idxCleanup < 0 || idxRestore < 0 {
		t.Fatalf("F20 violacao: sequencia do handler incompleta (snapshot=%d cleanup=%d restore=%d)",
			idxSnapshot, idxCleanup, idxRestore)
	}
	if !(idxSnapshot < idxCleanup) {
		t.Fatal("F20 violacao: o snapshot do config.json PRECISA preceder a limpeza")
	}
	if !(idxCleanup < idxRestore) {
		t.Fatal("F20 violacao: o config.json precisa ser restaurado DEPOIS da limpeza")
	}

	// Fail-closed: sem token/servidor o handler aborta.
	for _, want := range []string{"sem token de comunicação", "sem endereço de servidor"} {
		if !strings.Contains(handler, want) {
			t.Fatalf("F20 violacao: o handler nao aborta com %q", want)
		}
	}
}

// A ordem de fechamento de handles e o que permite remover discovery.db/logs no
// Windows (RemoveAll em arquivo aberto falha com sharing violation).
func TestF20_T1_RecoveryFechaHandlesAntesDeRemover(t *testing.T) {
	handler := readSrcFile(t, filepath.Join("app", "agent_commands_recovery.go"))

	idxRelease := strings.Index(handler, "a.releaseLocalFileHandlesForRecovery()")
	idxCleanup := strings.Index(handler, "a.applyAgentRecoveryCleanup(dataDir, snapshot, p)")
	if idxRelease < 0 || idxCleanup < 0 {
		t.Fatalf("F20 violacao: release/cleanup ausentes (release=%d cleanup=%d)", idxRelease, idxCleanup)
	}
	if idxRelease > idxCleanup {
		t.Fatal("F20 violacao: os handles locais PRECISAM ser liberados ANTES da limpeza")
	}
}

// O reinicio do servico NAO pode usar sysctrl: o guard recusa parar o proprio
// agente de proposito, e svc.Control(STOP) e sincrono dentro do processo.
func TestF20_T1_RecoveryReiniciaPorProcessoDestacado(t *testing.T) {
	launcher := readSrcFile(t, filepath.Join("app", "agent_commands_recovery_windows.go"))

	// Checa CHAMADAS, não o texto do comentário que explica justamente por que
	// sysctrl não é usado aqui.
	for _, line := range strings.Split(strings.ReplaceAll(launcher, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.Contains(trimmed, "sysctrl.") {
			t.Fatalf("F20 violacao: o reinicio nao pode usar sysctrl (o guard recusa o proprio agente): %q", trimmed)
		}
	}
	if !strings.Contains(launcher, "LaunchDetachedCreateProcess") {
		t.Fatal("F20 violacao: o reinicio precisa lancar um processo destacado")
	}
	for _, want := range []string{"sc.exe stop %SVC%", "sc.exe start %SVC%"} {
		if !strings.Contains(launcher, want) {
			t.Fatalf("F20 violacao: o script de reinicio nao contem %q", want)
		}
	}
}

// O resume no startup existe para o caso de o servico cair entre a limpeza e o
// reinicio; e NAO pode re-apagar (o config.json ja foi restaurado).
func TestF20_T1_RecoveryResumeNoStartup(t *testing.T) {
	lifecycle := readSrcFile(t, filepath.Join("app", "app_lifecycle.go"))
	if !strings.Contains(lifecycle, "a.resumeAgentRecoveryIfPending()") {
		t.Fatal("F20 violacao: runCoreStartup nao retoma um recovery pendente")
	}

	handler := readSrcFile(t, filepath.Join("app", "agent_commands_recovery.go"))
	idxResume := strings.Index(handler, "func (a *App) resumeAgentRecoveryIfPending()")
	if idxResume < 0 {
		t.Fatal("F20 violacao: resumeAgentRecoveryIfPending nao definido")
	}
	body := handler[idxResume:]
	if strings.Contains(body, "applyAgentRecoveryCleanup") {
		t.Fatal("F20 violacao: o resume nao pode repetir a limpeza (o config.json ja foi restaurado)")
	}
}
