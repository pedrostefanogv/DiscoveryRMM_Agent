package app

// Recuperação de fábrica do agente (comando "recovery").
//
// O agente apaga TODA a configuração local em %ProgramData%\Discovery
// (config de debug, banco SQLite, logs, caches, identidade mTLS, identidade
// libp2p, marcadores), limpa o cache de artefatos P2P em
// %WINDIR%\Temp\Discovery e reinicia o próprio serviço para o core recarregar
// tudo do zero — recriando o banco, refazendo o enrollment mTLS e rebuscando a
// configuração do servidor.
//
// PRESERVA EXATAMENTE DUAS COISAS: o token de comunicação com a API e o
// endereço do servidor, ambos contidos em <DataDir>/config.json.
//
// Fluxo:
//  1. gate de elevação — só o núcleo elevado (serviço SYSTEM) pode executar;
//  2. idempotência — CAS em memória + marcador no SQLite, porque o servidor
//     reentrega comandos não confirmados;
//  3. SNAPSHOT do config.json ANTES de qualquer remoção, com validação
//     fail-closed de servidor+token (perder o token é irreversível no cliente);
//  4. fechamento dos handles locais (discovery.db/logs.db estão abertos por
//     este processo e o Windows recusa RemoveAll em arquivo em uso);
//  5. limpeza dos artefatos, do cache P2P e regravação do config.json;
//  6. resposta no contrato do agentconn ANTES de reiniciar, para o resultado
//     sair no NATS;
//  7. reinício do serviço por processo destacado (o guard de sysctrl recusa
//     parar o próprio agente, e svc.Control(STOP) é síncrono neste processo).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"discovery/app/core/database"
	"discovery/app/core/platform"
	"discovery/app/debug"
	"discovery/app/decommission"
)

const (
	// agentRecoveryRequestCacheKey guarda o pedido em andamento no SQLite
	// local. O marcador só existe no caminho de FALHA: no caminho feliz ele é
	// removido junto com o banco. Ele serve para o processo morrer entre a
	// limpeza e o reinício do serviço.
	agentRecoveryRequestCacheKey = "agent_recovery_request"

	// agentRecoveryRequestTTL é o TTL do marcador. Sobrevive a reinícios do
	// serviço e a atualizações; é apagado junto com o %ProgramData% no
	// uninstall.
	agentRecoveryRequestTTL = 30 * 24 * time.Hour

	// recoveryWireType é o valor de wire do comando (espelhado em
	// app/core/agentconn como agentRecoveryWireType).
	recoveryWireType = "recovery"
)

// agentRecoveryRestartDelay dá tempo para o resultado do comando subir no NATS
// antes de o serviço parar. É variável para os testes zerarem o atraso.
var agentRecoveryRestartDelay = 5 * time.Second

// agentRecoveryIsElevated é injetável nos testes.
var agentRecoveryIsElevated = platform.IsElevated

// agentRecoveryLaunchServiceRestart é injetável nos testes (aponta para
// launchAgentServiceRestart por padrão).
var agentRecoveryLaunchServiceRestart = launchAgentServiceRestart

// agentRecoveryHardenSecretACL é injetável nos testes. HardenSecretFileACL
// aplica uma DACL PROTEGIDA (SYSTEM/Administrators apenas, sem herança), o que
// em produção é exatamente o desejado — mas deixa o arquivo inacessível para o
// usuário comum que roda `go test`, impedindo até a limpeza do TempDir. Os
// testes substituem por um no-op e cobrem a ACL em teste próprio.
var agentRecoveryHardenSecretACL = platform.HardenSecretFileACL

// agentRecoveryHardenDataDirACL é injetável nos testes, pelo mesmo motivo de
// agentRecoveryHardenSecretACL: a DACL restrita da raiz impede o usuário comum
// do `go test` de limpar o TempDir ao final.
var agentRecoveryHardenDataDirACL = platform.HardenDataDirACL

// agentRecoveryLaunching evita corrida entre reentregas do comando no mesmo
// processo (o marcador persistente cobre reinícios).
var agentRecoveryLaunching atomic.Bool

// agentRecoveryResetLaunching libera a trava (usado pelos testes e em falha de
// execução que permite nova tentativa).
func agentRecoveryResetLaunching() { agentRecoveryLaunching.Store(false) }

// agentRecoveryRequest é o marcador persistente do pedido.
type agentRecoveryRequest struct {
	RequestedAtUTC string `json:"requestedAtUtc"`
	// CleanupCompleted indica que a limpeza terminou e só faltou o reinício.
	CleanupCompleted bool `json:"cleanupCompleted"`
	// RestartLaunched é apenas diagnóstico (última tentativa que conseguiu
	// subir o reinício).
	RestartLaunched bool `json:"restartLaunched"`
	// Removed é o total de itens removidos (diagnóstico).
	Removed int `json:"removed"`
}

// agentRecoveryPayload é o payload do comando.
type agentRecoveryPayload struct {
	RequestedBy string
	Reason      string
	// IncludeTempCache limpa também o cache de artefatos P2P e o staging.
	IncludeTempCache bool
	// RestartService reinicia o serviço ao final para recarregar tudo.
	RestartService bool
}

// isAgentRecoveryCommandType aceita o valor wire e aliases defensivos.
func isAgentRecoveryCommandType(cmdType string) bool {
	switch strings.ToLower(strings.TrimSpace(cmdType)) {
	case "recovery", "agentrecovery", "factoryreset", "recoveragent":
		return true
	default:
		return false
	}
}

// handleAgentRecoveryCommand processa o comando de recuperação de fábrica.
// Retorna (handled, exitCode, output, errText) no contrato do agentconn.
//
// Códigos de saída (o classificador genérico da API mapeia 0→Completed e
// !=0→Failed):
//
//	0 limpeza aplicada e reinício agendado
//	1 falha de execução (não elevado; config ilegível/sem token; falha ao gravar)
//	2 payload inválido
func (a *App) handleAgentRecoveryCommand(_ context.Context, payload any) (bool, int, string, string) {
	// 1. Gate de elevação: a limpeza de %ProgramData%\Discovery exige SYSTEM.
	// Sem elevação NADA é removido.
	if a == nil || !agentRecoveryIsElevated() {
		return true, 1, "", "recovery requer núcleo elevado (serviço SYSTEM)"
	}

	// Sem o núcleo de serviço não há reinício possível e a limpeza deixaria o
	// agente em execução sem configuração. Recusa ANTES de tocar no disco.
	if !a.RuntimeFlags.ServiceMode {
		return true, 1, "", "recovery requer o núcleo elevado (serviço SYSTEM); a UI companion não executa recuperação"
	}

	// 2. Idempotência por processo.
	if !agentRecoveryLaunching.CompareAndSwap(false, true) {
		a.Logs.Append("[recovery] pedido duplicado ignorado (recuperação já em andamento)")
		return true, 0, "recuperação já em andamento", ""
	}

	// 3. Payload.
	p, err := parseAgentRecoveryPayload(payload)
	if err != nil {
		agentRecoveryLaunching.Store(false)
		return true, 2, "", err.Error()
	}

	dataDir := strings.TrimSpace(a.GetDataDir())
	if dataDir == "" {
		agentRecoveryLaunching.Store(false)
		return true, 1, "", "recovery: diretório de dados não resolvido"
	}

	// 4. SNAPSHOT do config.json + validação fail-closed. Este é o PRIMEIRO
	// portão da operação, não o último: sem o token o agente perde o canal com
	// a API de forma irreversível na máquina.
	snapshot, snapErr := captureRecoveryConfigSnapshot(dataDir)
	if snapErr != nil {
		agentRecoveryLaunching.Store(false)
		a.Logs.Append("[recovery] abortado: " + snapErr.Error())
		return true, 1, "", snapErr.Error()
	}

	a.Logs.Append(fmt.Sprintf(
		"[recovery] pedido recebido (requestedBy=%q reason=%q includeTempCache=%t restartService=%t) dataDir=%s",
		p.RequestedBy, p.Reason, p.IncludeTempCache, p.RestartService, dataDir))

	// 5. Marcador persistente (cobre morte do processo no meio da operação).
	a.markAgentRecoveryRequested()

	// 6. Fechar os handles locais ANTES de remover: no Windows, RemoveAll
	// sobre arquivo aberto falha com ERROR_SHARING_VIOLATION.
	//
	// Efeito colateral aceito e deliberado: a partir daqui a.outbox de
	// resultados de comando fica indisponível (deps.DB() == nil). Se a
	// publicação do resultado falhar por rede, ela NÃO é reenfileirada — e isso
	// é seguro porque Recovery é não-terminal no dedupe: o servidor reentrega e
	// o comando volta a executar (a limpeza é idempotente). A alternativa
	// (manter o banco aberto) impediria justamente a remoção do discovery.db.
	a.releaseLocalFileHandlesForRecovery()

	// 7. Limpeza.
	report := a.applyAgentRecoveryCleanup(dataDir, snapshot, p)

	// 8. Regravar a ACL da raiz (best-effort): garante que a raiz continue
	// confiável para o próximo boot validar os segredos.
	if err := agentRecoveryHardenDataDirACL(dataDir); err != nil {
		a.Logs.Append("[recovery] aviso: nao foi possivel endurecer a ACL do diretorio de dados: " + err.Error())
	}

	// 9. Se o config.json preservado não pôde ser regravado, o agente está
	// sem credenciais: reportar falha (sem reiniciar, para não perder o
	// marcador que permite diagnóstico).
	if report.ConfigRestoreErr != nil {
		agentRecoveryLaunching.Store(false)
		a.markAgentRecoveryCleanupCompleted(false, report.Removed)
		msg := fmt.Sprintf("recovery: falha ao restaurar o config.json preservado: %v", report.ConfigRestoreErr)
		a.Logs.Append("[recovery] " + msg)
		return true, 1, "", msg
	}

	out := report.summary(p)

	// 10. Sem reinício pedido: responde e deixa o operador reiniciar.
	if !p.RestartService {
		agentRecoveryLaunching.Store(false)
		a.markAgentRecoveryCleanupCompleted(true, report.Removed)
		a.Logs.Append("[recovery] limpeza concluida; reinicio do servico NAO solicitado")
		return true, 0, out, ""
	}

	a.markAgentRecoveryCleanupCompleted(true, report.Removed)

	// 11. Responde ANTES de reiniciar (o resultado precisa sair no NATS), e
	// agenda o reinício numa goroutine.
	a.Logs.Append(fmt.Sprintf(
		"[recovery] limpeza concluida (%d item(ns)); reinicio do servico agendado em %s",
		report.Removed, agentRecoveryRestartDelay))

	a.safeGo(func() {
		if agentRecoveryRestartDelay > 0 {
			time.Sleep(agentRecoveryRestartDelay)
		}
		if err := agentRecoveryLaunchServiceRestart(); err != nil {
			agentRecoveryLaunching.Store(false)
			a.Logs.Append("[recovery] falha ao reiniciar o servico: " + err.Error())
			return
		}
		a.markAgentRecoveryRestartLaunched()
	})

	return true, 0, out, ""
}

// recoveryCleanupReport agrega o resultado auditável da limpeza.
type recoveryCleanupReport struct {
	Removed          int
	Failures         []string
	TempCleared      bool
	ConfigRestoreErr error
}

// summary monta o output do comando (JSON auditável no contrato do agentconn).
func (r recoveryCleanupReport) summary(p agentRecoveryPayload) string {
	body := map[string]any{
		"status":          "ok",
		"removed":         r.Removed,
		"tempCleared":     r.TempCleared,
		"restartService":  p.RestartService,
		"configPreserved": true,
	}
	if len(r.Failures) > 0 {
		body["status"] = "partial"
		body["failures"] = r.Failures
	}
	if !p.RestartService {
		body["message"] = "configuracao local removida; reinicie o servico DiscoveryAgent manualmente"
	} else {
		body["message"] = "configuracao local removida; servico DiscoveryAgent sera reiniciado"
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Sprintf("recovery concluido: %d item(ns) removido(s)", r.Removed)
	}
	return string(raw)
}

// configRecoverySnapshot é o config.json preservado byte-a-byte.
type configRecoverySnapshot struct {
	Path string
	// Raw é o conteúdo EXATO do arquivo. Regravar byte-a-byte evita ter que
	// lidar com as duas variantes de schema (camelCase canônico do instalador
	// e snake_case do SharedConfig) e preserva authTokenDpapi cifrado.
	Raw []byte
	// HadToken / HadServer documentam a validação fail-closed aplicada.
	HadToken  bool
	HadServer bool
}

// captureRecoveryConfigSnapshot lê e VALIDA o config.json antes da limpeza.
//
// Fail-closed deliberado: sem servidor OU sem token, aborta. O objetivo da
// recuperação é justamente preservar essas duas informações; apagá-las
// deixaria a máquina sem canal com a API e exigiria reinstalação manual.
func captureRecoveryConfigSnapshot(dataDir string) (configRecoverySnapshot, error) {
	path := filepath.Join(dataDir, "config.json")

	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return configRecoverySnapshot{}, fmt.Errorf(
				"config.json de produção ausente em %s — recovery abortado para não deixar o agente sem credenciais", path)
		}
		return configRecoverySnapshot{}, fmt.Errorf("config.json ilegível em %s: %w", path, err)
	}
	if len(raw) == 0 {
		return configRecoverySnapshot{}, fmt.Errorf("config.json vazio em %s — recovery abortado", path)
	}

	// O parser aceita camelCase e snake_case (UnmarshalJSON do debug.InstallerConfig),
	// então a validação cobre as duas variantes de schema.
	var inst debug.InstallerConfig
	if err := json.Unmarshal(raw, &inst); err != nil {
		return configRecoverySnapshot{}, fmt.Errorf("config.json inválido em %s: %w", path, err)
	}

	hadServer := strings.TrimSpace(inst.ApiServer) != "" || strings.TrimSpace(inst.ServerURL) != "" ||
		strings.TrimSpace(inst.ServerAPI) != "" || strings.TrimSpace(inst.NatsServer) != ""
	hadToken := strings.TrimSpace(inst.AuthToken) != "" || strings.TrimSpace(inst.AuthTokenDpapi) != ""
	if !hadToken {
		return configRecoverySnapshot{}, fmt.Errorf(
			"config.json sem token de comunicação em %s — recovery abortado (o token é preservado por contrato)", path)
	}
	if !hadServer {
		return configRecoverySnapshot{}, fmt.Errorf(
			"config.json sem endereço de servidor em %s — recovery abortado", path)
	}

	return configRecoverySnapshot{Path: path, Raw: raw, HadToken: hadToken, HadServer: hadServer}, nil
}

// recoveryPreservedRootFiles lista arquivos da RAIZ do DataDir que NÃO fazem
// parte da configuração descartável e por isso sobrevivem ao Recovery.
//
// Só o config.json é preservado (por snapshot). Qualquer outro arquivo na raiz
// é removido — a lista abaixo documenta o que sabemos existir hoje para o
// relatório de diagnóstico.
func recoveryPreservedRootFiles() []string {
	return []string{"config.json"}
}

// recoveryRemovableRootFiles são os arquivos conhecidos da raiz que devem ser
// removidos explicitamente (o banco e seus sidecars WAL/SHM).
func recoveryRemovableRootFiles() []string {
	return []string{
		"discovery.db",
		"discovery.db-wal",
		"discovery.db-shm",
		"debug_config.json",
		"chat_config.json",
		"chat_logs.jsonl",
		"p2p_peer_cache.json",
		"installer.json", // legado: o NSIS limpa, mas um install antigo pode ter deixado
	}
}

// recoveryRemovableRootDirs são os diretórios conhecidos da raiz.
func recoveryRemovableRootDirs() []string {
	return []string{"logs", "mtls", "p2p", "WebView2"}
}

// applyAgentRecoveryCleanup executa a limpeza e a restauração do config.
//
// Estratégia: a RAIZ é varrida e tudo que não está na allowlist de preservados
// é removido (cobre legados, temporários e artefatos que não conhecemos). As
// listas explícitas de arquivos/diretórios abaixo NÃO removem nada — servem
// para (a) diagnosticar o que se espera encontrar e (b) resolver o caso em que
// a varredura da raiz falha, quando ainda vale tentar pelos caminhos
// conhecidos em vez de desistir.
func (a *App) applyAgentRecoveryCleanup(
	dataDir string,
	snapshot configRecoverySnapshot,
	p agentRecoveryPayload,
) recoveryCleanupReport {
	var report recoveryCleanupReport

	preserved := make(map[string]struct{}, 1)
	for _, name := range recoveryPreservedRootFiles() {
		preserved[strings.ToLower(name)] = struct{}{}
	}

	// ── Varredura da raiz ──
	// O config.json é preservado por SNAPSHOT (já em memória), então removê-lo
	// aqui também seria seguro — mas ele é explicitamente pulado para que uma
	// falha na restauração não deixe o agente sem credenciais por um instante.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		report.Failures = append(report.Failures, fmt.Sprintf("listar %s: %v", dataDir, err))
		// Fallback: sem conseguir listar a raiz, remove pelos caminhos
		// conhecidos. Melhor uma limpeza parcial do que nenhuma.
		report.Removed += a.removeKnownRecoveryPaths(dataDir, &report)
	} else {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if _, keep := preserved[strings.ToLower(name)]; keep {
				continue
			}
			path := filepath.Join(dataDir, name)
			if err := os.RemoveAll(path); err != nil && !os.IsNotExist(err) {
				report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", name, err))
				continue
			}
			// Só conta o que EXISTIA: o relatório é auditável e não pode
			// inflar o número de itens removidos.
			if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
				report.Removed++
			}
		}
	}

	// ── Cache de artefatos P2P + staging temporário ──
	if p.IncludeTempCache {
		// Solta os caches em memória ANTES de apagar os arquivos, para o
		// gossip não republicar um artefato que acabou de sumir do disco.
		if a.P2PCoord != nil {
			a.P2PCoord.ResetSHA256Cache()
		}
		if err := decommission.CleanupPaths([]string{platform.P2PTempDir(), platform.TempDir()}); err != nil {
			report.Failures = append(report.Failures, err.Error())
		}
		report.TempCleared = true
	}

	// ── Restauração do config.json preservado (byte-a-byte) ──
	if err := restoreRecoveryConfigSnapshot(snapshot); err != nil {
		report.ConfigRestoreErr = err
	}

	return report
}

// removeKnownRecoveryPaths é o caminho de fallback usado quando a raiz não pode
// ser listada: remove pelos caminhos conhecidos e devolve quantos itens EXISTIAM.
func (a *App) removeKnownRecoveryPaths(dataDir string, report *recoveryCleanupReport) int {
	removed := 0

	for _, name := range recoveryRemovableRootDirs() {
		path := filepath.Join(dataDir, name)
		if _, statErr := os.Lstat(path); statErr != nil {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		removed++
	}

	for _, name := range recoveryRemovableRootFiles() {
		path := filepath.Join(dataDir, name)
		if _, statErr := os.Lstat(path); statErr != nil {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			report.Failures = append(report.Failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		removed++
	}

	return removed
}

// restoreRecoveryConfigSnapshot regrava o config.json byte-a-byte, com escrita
// atômica e ACL restrita.
//
// ORDEM IMPORTA (bug real encontrado em teste): NÃO endurecer a ACL do
// arquivo TEMPORÁRIO antes do rename. HardenSecretFileACL aplica uma DACL
// PROTEGIDA (sem herança) com Full apenas para SYSTEM/Administrators e
// RemoveChild/WriteAttributes ficam de fora do proprietário não-SYSTEM — o
// os.Rename então falha com "Access is denied" ao substituir o destino. O
// endurecimento é aplicado ao arquivo FINAL, depois de publicado.
func restoreRecoveryConfigSnapshot(snapshot configRecoverySnapshot) error {
	if strings.TrimSpace(snapshot.Path) == "" || len(snapshot.Raw) == 0 {
		return fmt.Errorf("snapshot do config.json vazio")
	}

	dir := filepath.Dir(snapshot.Path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("recriar %s: %w", dir, err)
	}

	// Escrita atômica: um crash no meio do write não deixa o config.json
	// truncado (o agente ficaria sem token sem chance de retry).
	tmp, err := os.CreateTemp(dir, ".config-recovery-*.tmp")
	if err != nil {
		return fmt.Errorf("criar temporário do config.json: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := func() { _ = os.Remove(tmpPath) }

	if _, err := tmp.Write(snapshot.Raw); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("gravar config.json: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("sincronizar config.json: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanupTmp()
		return fmt.Errorf("fechar config.json: %w", err)
	}

	// Publica o conteúdo. O destino pode já existir (caminho de falha
	// parcial): no Windows os.Rename substitui atomicamente.
	if err := os.Rename(tmpPath, snapshot.Path); err != nil {
		cleanupTmp()
		return fmt.Errorf("publicar config.json: %w", err)
	}

	// Endurece a ACL SÓ DEPOIS de publicado — quando o arquivo já está no
	// lugar final com o conteúdo correto. Falha aqui é reportada mas NÃO
	// desfaz a restauração: 1) o conteúdo (o que preserva o token) já está
	// gravado; 2) o boot reaplica a ACL do diretório via HardenDataDirACL.
	if err := agentRecoveryHardenSecretACL(snapshot.Path); err != nil {
		return fmt.Errorf("endurecer ACL do config.json restaurado: %w", err)
	}
	return nil
}

// releaseLocalFileHandlesForRecovery fecha os recursos locais que mantêm
// arquivos de <DataDir> abertos, para que a remoção não falhe no Windows com
// ERROR_SHARING_VIOLATION.
//
// Ordem inversa do startup: os caches que escrevem no banco saem primeiro, o
// banco por último. A UI companion continuaria com o banco, mas o handler já
// recusou a variante não-serviço.
func (a *App) releaseLocalFileHandlesForRecovery() {
	if a == nil {
		return
	}

	// 1. Persistência de logs (logs.db + arquivo texto fallback).
	a.Logs.CloseFile()
	closeProcessLogStore()
	a.logStore = nil

	// 2. Banco principal (discovery.db). O pool é fechado para o Windows
	// liberar o handle antes do RemoveAll.
	if a.CoreAgent.DB != nil {
		if err := a.CoreAgent.DB.Close(); err != nil {
			a.Logs.Append("[recovery] aviso: falha ao fechar discovery.db: " + err.Error())
		}
		a.CoreAgent.DB = nil
	}
}

// markAgentRecoveryRequested grava o marcador do pedido em andamento.
func (a *App) markAgentRecoveryRequested() {
	db := a.recoveryDB()
	if db == nil {
		return
	}
	entry := agentRecoveryRequest{RequestedAtUTC: time.Now().UTC().Format(time.RFC3339)}
	if err := db.CacheSetJSON(agentRecoveryRequestCacheKey, entry, agentRecoveryRequestTTL); err != nil {
		a.Logs.Append("[recovery] falha ao gravar marcador local: " + err.Error())
	}
}

// markAgentRecoveryCleanupCompleted atualiza o marcador depois da limpeza.
//
// ATENÇÃO: no caminho feliz o marcador ACABOU de ser apagado junto com o banco
// (a limpeza remove discovery.db). Esta chamada só tem efeito quando o banco
// sobreviveu — o que é justamente o caso de falha parcial. Por isso ela é
// best-effort e nunca bloqueia o fluxo.
func (a *App) markAgentRecoveryCleanupCompleted(completed bool, removed int) {
	db := a.recoveryDB()
	if db == nil {
		return
	}
	var entry agentRecoveryRequest
	if ok, err := db.CacheGetJSON(agentRecoveryRequestCacheKey, &entry); err != nil || !ok {
		return
	}
	entry.CleanupCompleted = completed
	entry.Removed = removed
	if err := db.CacheSetJSON(agentRecoveryRequestCacheKey, entry, agentRecoveryRequestTTL); err != nil {
		a.Logs.Append("[recovery] falha ao atualizar marcador local: " + err.Error())
	}
}

// markAgentRecoveryRestartLaunched marca o reinício disparado (diagnóstico).
func (a *App) markAgentRecoveryRestartLaunched() {
	db := a.recoveryDB()
	if db == nil {
		return
	}
	var entry agentRecoveryRequest
	if ok, err := db.CacheGetJSON(agentRecoveryRequestCacheKey, &entry); err != nil || !ok {
		return
	}
	entry.RestartLaunched = true
	if err := db.CacheSetJSON(agentRecoveryRequestCacheKey, entry, agentRecoveryRequestTTL); err != nil {
		a.Logs.Append("[recovery] falha ao atualizar marcador local: " + err.Error())
	}
}

// recoveryDB devolve o banco local, se disponível. Após a limpeza ele é nil —
// por isso todo uso do marcador é best-effort.
func (a *App) recoveryDB() *database.DB {
	if a == nil || a.CoreAgent.DB == nil {
		return nil
	}
	return a.CoreAgent.DB
}

// resumeAgentRecoveryIfPending retoma um pedido gravado em disco que não
// chegou a reiniciar o serviço.
//
// Regra de segurança: NÃO re-apaga o DataDir. No caminho feliz o marcador é
// apagado junto com o banco; se ele ainda existe com CleanupCompleted=true, a
// limpeza JÁ terminou e só faltou o reinício. Re-apagar seria redundante e, no
// caso CleanupCompleted=false, perigoso — o config.json já foi restaurado e
// uma nova captura de snapshot poderia divergir do estado real.
func (a *App) resumeAgentRecoveryIfPending() {
	if a == nil {
		return
	}

	db := a.recoveryDB()
	if db == nil {
		return
	}

	var req agentRecoveryRequest
	ok, err := db.CacheGetJSON(agentRecoveryRequestCacheKey, &req)
	if err != nil || !ok {
		return
	}

	// Pedido em aberto: a limpeza pode ter terminado ou não. Só reinicia —
	// repetir a remoção exigiria revalidar o token e não agrega nada (a
	// limpeza é idempotente e já rodou neste boot ou no anterior).
	if !agentRecoveryLaunching.CompareAndSwap(false, true) {
		return
	}

	a.Logs.Append(fmt.Sprintf(
		"[recovery] retomando recuperação pendente (cleanupCompleted=%t removed=%d desde %s)",
		req.CleanupCompleted, req.Removed, strings.TrimSpace(req.RequestedAtUTC)))

	a.safeGo(func() {
		if err := agentRecoveryLaunchServiceRestart(); err != nil {
			agentRecoveryLaunching.Store(false)
			a.Logs.Append("[recovery] falha ao retomar o reinício do serviço: " + err.Error())
			return
		}
		a.markAgentRecoveryRestartLaunched()
	})
}

// describeAgentRecovery devolve um resumo do pedido para o log de diagnóstico
// do watchdog. String vazia = nada pendente.
func (a *App) describeAgentRecovery() string {
	db := a.recoveryDB()
	if db == nil {
		return ""
	}

	var req agentRecoveryRequest
	ok, err := db.CacheGetJSON(agentRecoveryRequestCacheKey, &req)
	if err != nil || !ok {
		return ""
	}

	state := "recuperacao pendente de reinicio"
	if req.RestartLaunched {
		state = "reinicio ja solicitado; servico continua ativo (reinicio nao concluiu)"
	}
	return fmt.Sprintf("%s desde %s; limpeza concluida=%t itens=%d",
		state, strings.TrimSpace(req.RequestedAtUTC), req.CleanupCompleted, req.Removed)
}

// parseAgentRecoveryPayload lê os campos de auditoria e os dois flags de escopo.
//
// Defaults: ambos true (caminho mais seguro — limpar tudo e reiniciar). Campo
// presente com tipo errado é ERRO (código 2), nunca um default silencioso: o
// operador precisa saber que o pedido não foi aplicado como pediu.
func parseAgentRecoveryPayload(payload any) (agentRecoveryPayload, error) {
	out := agentRecoveryPayload{IncludeTempCache: true, RestartService: true}

	raw := decodeRecoveryPayloadMap(payload)
	if raw == nil {
		// Payload ausente/vazio: defaults. O agente aceita o comando sem corpo
		// (a API pode não enviar override algum).
		return out, nil
	}

	str := func(key string) string {
		if value, ok := raw[key].(string); ok {
			return strings.TrimSpace(value)
		}
		return ""
	}
	out.RequestedBy = str("requestedBy")
	out.Reason = str("reason")

	for _, field := range []struct {
		name string
		dst  *bool
	}{
		{"includeTempCache", &out.IncludeTempCache},
		{"restartService", &out.RestartService},
	} {
		value, present := raw[field.name]
		if !present || value == nil {
			continue
		}
		parsed, ok := coerceRecoveryBool(value)
		if !ok {
			return agentRecoveryPayload{}, fmt.Errorf("campo %q deve ser booleano", field.name)
		}
		*field.dst = parsed
	}

	return out, nil
}

// decodeRecoveryPayloadMap normaliza o payload em map[string]any, tolerando o
// duplo-encoding que o transporte às vezes entrega.
func decodeRecoveryPayloadMap(payload any) map[string]any {
	switch typed := payload.(type) {
	case nil:
		return nil
	case map[string]any:
		return typed
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return nil
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
			return nil
		}
		return decoded
	default:
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil
		}
		var decoded map[string]any
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			return nil
		}
		return decoded
	}
}

// coerceRecoveryBool aceita apenas bool real (o JSON do servidor chega como
// bool). Strings "true"/"false" são toleradas por retrocompatibilidade de
// transporte; qualquer outro tipo é recusado.
func coerceRecoveryBool(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "1":
			return true, true
		case "false", "0":
			return false, true
		}
	}
	return false, false
}
