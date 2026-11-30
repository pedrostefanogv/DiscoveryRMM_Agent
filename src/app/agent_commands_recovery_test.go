package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/database"
	"discovery/app/core/testutil"
	"discovery/app/logs"
)

// recoveryTestApp monta um App mínimo com o banco local e o buffer de logs,
// suficiente para exercitar o handler sem tocar em nada de produção.
func recoveryTestApp(t *testing.T, dataDir string) (*App, string) {
	t.Helper()

	// Isola o diretório de dados: SEM isto o handler leria (e apagaria!) o
	// %ProgramData%\Discovery REAL da máquina que roda a suíte.
	prevOverride := agentDataDirOverride
	agentDataDirOverride = dataDir
	t.Cleanup(func() { agentDataDirOverride = prevOverride })

	db, err := database.Open(dataDir)
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	a := &App{}
	a.Logs.Buffer = logs.New()
	a.CoreAgent.DB = db
	a.RuntimeFlags.ServiceMode = true
	return a, dataDir
}

// writeRecoveryConfig grava um config.json canônico (camelCase do instalador).
func writeRecoveryConfig(t *testing.T, dataDir, body string) string {
	t.Helper()
	path := filepath.Join(dataDir, "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
	return path
}

const recoveryValidConfig = `{
  "serverapi": "api.exemplo.local",
  "authToken": "mdz_token_de_teste",
  "agentId": "agente-1"
}`

// seedRecoveryArtifacts cria os arquivos/diretórios que o Recovery deve apagar.
func seedRecoveryArtifacts(t *testing.T, dataDir string) {
	t.Helper()

	// NÃO semear discovery.db/-wal aqui: database.Open cria o banco REAL e é
	// ele que o handler precisa conseguir fechar e remover. Um arquivo texto
	// chamado discovery.db quebraria a abertura do banco no teste.
	files := []string{
		"debug_config.json",
		"chat_config.json",
		"chat_logs.jsonl",
		"p2p_peer_cache.json",
	}
	for _, name := range files {
		path := filepath.Join(dataDir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}

	dirs := []string{"logs", "mtls", "p2p", "WebView2", "session-42", "TempP2P"}
	for _, name := range dirs {
		dir := filepath.Join(dataDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("seed dir %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "arquivo.bin"), []byte("x"), 0o600); err != nil {
			t.Fatalf("seed dir file %s: %v", name, err)
		}
	}
}

// resetRecoveryTestState isola as variáveis de pacote entre testes.
func resetRecoveryTestState(t *testing.T) {
	t.Helper()
	origElevated := agentRecoveryIsElevated
	origLaunch := agentRecoveryLaunchServiceRestart
	origDelay := agentRecoveryRestartDelay
	origHarden := agentRecoveryHardenSecretACL
	origHardenDir := agentRecoveryHardenDataDirACL

	agentRecoveryLaunching.Store(false)

	// HardenSecretFileACL deixa o arquivo acessível só para SYSTEM/Admins, o
	// que impede o usuário comum do `go test` de ler e até de apagar o
	// TempDir. O comportamento real da ACL tem teste próprio abaixo.
	agentRecoveryHardenSecretACL = func(string) error { return nil }
	agentRecoveryHardenDataDirACL = func(string) error { return nil }

	t.Cleanup(func() {
		agentRecoveryIsElevated = origElevated
		agentRecoveryLaunchServiceRestart = origLaunch
		agentRecoveryRestartDelay = origDelay
		agentRecoveryHardenSecretACL = origHarden
		agentRecoveryHardenDataDirACL = origHardenDir
		agentRecoveryLaunching.Store(false)
	})
}

func TestHandleAgentRecoveryCommand_RefusesWhenNotElevated(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return false }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, _, errText := a.handleAgentRecoveryCommand(nil, nil)

	if !handled || code != 1 || errText == "" {
		t.Fatalf("esperado recusa por falta de elevação: handled=%v code=%d err=%q", handled, code, errText)
	}
	// NADA pode ter sido removido.
	if _, err := os.Stat(filepath.Join(dataDir, "discovery.db")); err != nil {
		t.Fatalf("sem elevação o banco não pode ser removido: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); err != nil {
		t.Fatalf("sem elevação o debug_config.json não pode ser removido: %v", err)
	}
}

func TestHandleAgentRecoveryCommand_RefusesOutsideServiceMode(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	a.RuntimeFlags.ServiceMode = false // UI companion

	handled, code, _, errText := a.handleAgentRecoveryCommand(nil, nil)
	if !handled || code != 1 || errText == "" {
		t.Fatalf("esperado recusa fora do modo serviço: handled=%v code=%d err=%q", handled, code, errText)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); err != nil {
		t.Fatalf("fora do modo serviço nada pode ser removido: %v", err)
	}
}

func TestHandleAgentRecoveryCommand_AbortsWhenConfigMissing(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// SEM config.json.
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, _, errText := a.handleAgentRecoveryCommand(nil, nil)

	if !handled || code != 1 {
		t.Fatalf("config ausente deve abortar com code=1: handled=%v code=%d", handled, code)
	}
	if errText == "" {
		t.Fatal("config ausente deve trazer mensagem de erro")
	}
	// O ponto crítico: NADA é removido sem o snapshot do token.
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); err != nil {
		t.Fatalf("config ausente deve abortar SEM remover: %v", err)
	}
}

func TestHandleAgentRecoveryCommand_AbortsWhenTokenMissing(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, `{"serverapi":"api.exemplo.local"}`) // sem token
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, _, errText := a.handleAgentRecoveryCommand(nil, nil)

	if !handled || code != 1 || errText == "" {
		t.Fatalf("config sem token deve abortar: handled=%v code=%d err=%q", handled, code, errText)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); err != nil {
		t.Fatalf("config sem token deve abortar SEM remover: %v", err)
	}

	var raw map[string]any
	data, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err != nil || json.Unmarshal(data, &raw) != nil {
		t.Fatalf("config.json deveria permanecer intacto: %v", err)
	}
}

func TestHandleAgentRecoveryCommand_AbortsWhenServerMissing(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, `{"authToken":"mdz_token"}`) // sem servidor
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, _, errText := a.handleAgentRecoveryCommand(nil, nil)
	if !handled || code != 1 || errText == "" {
		t.Fatalf("config sem servidor deve abortar: handled=%v code=%d err=%q", handled, code, errText)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); err != nil {
		t.Fatalf("config sem servidor deve abortar SEM remover: %v", err)
	}
}

func TestHandleAgentRecoveryCommand_HappyPathPreservesConfigByteForByte(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }
	agentRecoveryRestartDelay = 0

	var launched atomic.Bool
	agentRecoveryLaunchServiceRestart = func() error {
		launched.Store(true)
		return nil
	}

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgPath := writeRecoveryConfig(t, dataDir, recoveryValidConfig)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ler config antes: %v", err)
	}
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, out, errText := a.handleAgentRecoveryCommand(nil, nil)

	if !handled || code != 0 {
		t.Fatalf("caminho feliz deve devolver code=0: handled=%v code=%d err=%q", handled, code, errText)
	}
	if errText != "" {
		t.Fatalf("caminho feliz não deve ter erro: %q", errText)
	}

	// 1. config.json preservado BYTE A BYTE.
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config.json deve existir após a limpeza: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("config.json mudou:\nantes: %q\ndepois: %q", string(before), string(after))
	}

	// 2. Os artefatos descartáveis sumiram — INCLUSIVE o banco real, que estava
	// aberto por este processo antes da limpeza (o handler precisa fechar os
	// handles para o Windows permitir RemoveAll).
	for _, name := range []string{
		"discovery.db", "discovery.db-wal", "discovery.db-shm",
		"debug_config.json", "chat_config.json", "chat_logs.jsonl", "p2p_peer_cache.json",
		"logs", "mtls", "p2p", "WebView2", "session-42", "TempP2P",
	} {
		if _, err := os.Stat(filepath.Join(dataDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s deveria ter sido removido (stat err=%v)", name, err)
		}
	}

	// 3. A raiz contém apenas o config.json.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "config.json" {
			t.Fatalf("raiz deveria conter apenas config.json, encontrado %q", entry.Name())
		}
	}

	// 3b. O handle do banco foi liberado (invariante do release de recursos).
	if a.CoreAgent.DB != nil {
		t.Fatal("o handle do banco deveria ter sido liberado durante a recuperação")
	}

	// 4. O output é JSON auditável.
	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("output deveria ser JSON: %v (%q)", err, out)
	}
	if body["configPreserved"] != true {
		t.Fatalf("output deveria declarar configPreserved=true: %v", body)
	}
	if body["tempCleared"] != true {
		t.Fatalf("output deveria declarar tempCleared=true: %v", body)
	}

	// 5. O reinício foi agendado (goroutine com delay 0).
	deadline := time.Now().Add(2 * time.Second)
	for !launched.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !launched.Load() {
		t.Fatal("o reinício do serviço deveria ter sido lançado")
	}
}

func TestHandleAgentRecoveryCommand_IncludeTempCacheFalseSkipsTemp(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }
	agentRecoveryRestartDelay = 0
	agentRecoveryLaunchServiceRestart = func() error { return nil }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, out, errText := a.handleAgentRecoveryCommand(nil, map[string]any{"includeTempCache": false})
	if !handled || code != 0 {
		t.Fatalf("esperado code=0: handled=%v code=%d err=%q", handled, code, errText)
	}

	// O staging do DataDir ainda é removido; o que NÃO é tocado é o temp
	// compartilhado (%WINDIR%/Temp/Discovery), cujo caminho real não é
	// injetável no teste — validamos pelo relatório.
	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("output deveria ser JSON: %v", err)
	}
	if body["tempCleared"] != false {
		t.Fatalf("includeTempCache=false deveria reportar tempCleared=false: %v", body)
	}
}

func TestHandleAgentRecoveryCommand_RestartServiceFalseSkipsRestart(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }
	agentRecoveryRestartDelay = 0

	var launched atomic.Bool
	agentRecoveryLaunchServiceRestart = func() error {
		launched.Store(true)
		return nil
	}

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, out, errText := a.handleAgentRecoveryCommand(nil, map[string]any{"restartService": false})
	if !handled || code != 0 {
		t.Fatalf("esperado code=0: handled=%v code=%d err=%q", handled, code, errText)
	}

	// A limpeza aconteceu...
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); !os.IsNotExist(err) {
		t.Fatalf("a limpeza deveria ter ocorrido mesmo sem reinício: %v", err)
	}
	// ...mas o reinício NÃO.
	time.Sleep(150 * time.Millisecond)
	if launched.Load() {
		t.Fatal("restartService=false não pode lançar o reinício")
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("output deveria ser JSON: %v", err)
	}
	if body["restartService"] != false {
		t.Fatalf("output deveria reportar restartService=false: %v", body)
	}
}

func TestHandleAgentRecoveryCommand_InvalidPayloadTypeIsRejectedWithoutTouchingDisk(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)
	seedRecoveryArtifacts(t, dataDir)

	a, _ := recoveryTestApp(t, dataDir)
	handled, code, _, errText := a.handleAgentRecoveryCommand(nil, map[string]any{"includeTempCache": "talvez"})
	if !handled || code != 2 || errText == "" {
		t.Fatalf("payload inválido deve devolver code=2: handled=%v code=%d err=%q", handled, code, errText)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "debug_config.json")); err != nil {
		t.Fatalf("payload inválido não pode tocar no disco: %v", err)
	}
}

func TestHandleAgentRecoveryCommand_ConcurrentDeliveriesRunOnce(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }
	agentRecoveryRestartDelay = 0

	var launches atomic.Int32
	agentRecoveryLaunchServiceRestart = func() error {
		launches.Add(1)
		return nil
	}

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)

	a, _ := recoveryTestApp(t, dataDir)

	if _, code, _, _ := a.handleAgentRecoveryCommand(nil, nil); code != 0 {
		t.Fatalf("primeira entrega deveria ser aceita (code=0), got %d", code)
	}
	// Segunda entrega (reentrega do servidor) encontra o CAS tomado.
	_, code, out, _ := a.handleAgentRecoveryCommand(nil, nil)
	if code != 0 {
		t.Fatalf("entrega duplicada deveria ser ignorada com code=0, got %d", code)
	}
	if out == "" {
		t.Fatal("entrega duplicada deveria explicar que já está em andamento")
	}

	time.Sleep(150 * time.Millisecond)
	if got := launches.Load(); got != 1 {
		t.Fatalf("o reinício deveria ser lançado exatamente uma vez, got %d", got)
	}
}

func TestIsAgentRecoveryCommandType(t *testing.T) {
	for _, cmdType := range []string{"recovery", "Recovery", " RECOVERY ", "agentrecovery", "factoryreset", "recoveragent"} {
		if !isAgentRecoveryCommandType(cmdType) {
			t.Fatalf("%q deveria ser reconhecido como comando de recovery", cmdType)
		}
	}
	for _, cmdType := range []string{"", "decommissionagent", "restart", "poweraction", "recoveryx"} {
		if isAgentRecoveryCommandType(cmdType) {
			t.Fatalf("%q NÃO pode ser reconhecido como comando de recovery", cmdType)
		}
	}
}

func TestParseAgentRecoveryPayload_DefaultsToSafePath(t *testing.T) {
	for _, payload := range []any{nil, "", map[string]any{}} {
		p, err := parseAgentRecoveryPayload(payload)
		if err != nil {
			t.Fatalf("payload %v não deveria falhar: %v", payload, err)
		}
		if !p.IncludeTempCache || !p.RestartService {
			t.Fatalf("os defaults precisam ser true (caminho seguro): %+v", p)
		}
	}
}

func TestParseAgentRecoveryPayload_ReadsAuditAndFlags(t *testing.T) {
	p, err := parseAgentRecoveryPayload(map[string]any{
		"requestedBy":      "operador@dominio",
		"reason":           "travado apos update",
		"includeTempCache": false,
		"restartService":   false,
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.RequestedBy != "operador@dominio" || p.Reason != "travado apos update" {
		t.Fatalf("auditoria não lida: %+v", p)
	}
	if p.IncludeTempCache || p.RestartService {
		t.Fatalf("flags false deveriam ser respeitados: %+v", p)
	}
}

func TestParseAgentRecoveryPayload_RejectsWrongType(t *testing.T) {
	for _, payload := range []any{
		map[string]any{"includeTempCache": 1},
		map[string]any{"restartService": "sim"},
		map[string]any{"includeTempCache": []string{"true"}},
	} {
		if _, err := parseAgentRecoveryPayload(payload); err == nil {
			t.Fatalf("payload %v deveria ser recusado por tipo errado", payload)
		}
	}
}

func TestParseAgentRecoveryPayload_TolerateDoubleEncodedString(t *testing.T) {
	p, err := parseAgentRecoveryPayload(`{"requestedBy":"ops","includeTempCache":false}`)
	if err != nil {
		t.Fatalf("parse de payload double-encoded: %v", err)
	}
	if p.RequestedBy != "ops" || p.IncludeTempCache {
		t.Fatalf("payload double-encoded não foi interpretado: %+v", p)
	}
}

func TestRestoreRecoveryConfigSnapshot_RoundTripsBytes(t *testing.T) {
	resetRecoveryTestState(t)

	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "config.json")
	// Conteúdo com uma variante snake_case (SharedConfig), para garantir que o
	// snapshot não depende do schema.
	original := []byte("{\n  \"server_api\": \"api.local\",\n  \"auth_token\": \"tok\"\n}\n")

	snap := configRecoverySnapshot{Path: path, Raw: original, HadToken: true, HadServer: true}
	if err := restoreRecoveryConfigSnapshot(snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("conteúdo restaurado difere:\nwant %q\ngot  %q", string(original), string(got))
	}

	// Não pode sobrar temporário na pasta.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "config.json" {
			t.Fatalf("temporário residual encontrado: %q", entry.Name())
		}
	}
}

func TestRestoreRecoveryConfigSnapshot_RejectsEmpty(t *testing.T) {
	resetRecoveryTestState(t)

	if err := restoreRecoveryConfigSnapshot(configRecoverySnapshot{}); err == nil {
		t.Fatal("snapshot vazio deveria ser recusado")
	}
	if err := restoreRecoveryConfigSnapshot(configRecoverySnapshot{Path: filepath.Join(testutil.TempDir(t), "c.json")}); err == nil {
		t.Fatal("snapshot sem conteúdo deveria ser recusado")
	}
}

// TestRestoreRecoveryConfigSnapshot_HardensFinalFileOnly é o teste de regressão
// do bug encontrado na primeira execução: endurecer a ACL do arquivo
// TEMPORÁRIO antes do rename faz o os.Rename falhar com "Access is denied",
// porque HardenSecretFileACL aplica uma DACL protegida sem herança. A ordem
// correta é: publicar (rename) e SÓ DEPOIS endurecer o arquivo final.
func TestRestoreRecoveryConfigSnapshot_HardensFinalFileOnly(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "config.json")
	original := []byte(`{"authToken":"tok"}`)

	var hardened []string
	origHarden := agentRecoveryHardenSecretACL
	t.Cleanup(func() { agentRecoveryHardenSecretACL = origHarden })
	agentRecoveryHardenSecretACL = func(p string) error {
		hardened = append(hardened, p)
		return nil
	}

	if err := restoreRecoveryConfigSnapshot(configRecoverySnapshot{Path: path, Raw: original}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if len(hardened) != 1 {
		t.Fatalf("a ACL deveria ser aplicada exatamente 1x (no arquivo final), got %d: %v", len(hardened), hardened)
	}
	if !strings.EqualFold(hardened[0], path) {
		t.Fatalf("a ACL deveria ser aplicada no arquivo FINAL %q, mas foi em %q", path, hardened[0])
	}
	if strings.Contains(strings.ToLower(filepath.Base(hardened[0])), ".tmp") {
		t.Fatalf("a ACL NUNCA pode ser aplicada no temporário: %q", hardened[0])
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("conteúdo restaurado difere: want %q got %q", string(original), string(got))
	}
}

// Regressão de AUDITORIA: o relatório contava itens que NUNCA existiram (somava
// o tamanho das listas de caminhos conhecidos e incrementava em os.IsNotExist).
// O output é o que o operador lê para decidir se a recuperação funcionou — um
// número inflado é uma mentira silenciosa.
func TestHandleAgentRecoveryCommand_ReportsOnlyItemsThatExisted(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }
	agentRecoveryRestartDelay = 0
	agentRecoveryLaunchServiceRestart = func() error { return nil }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	mkdirAll(t, dataDir)
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)

	// Apenas TRÊS itens descartáveis existem (fora o config.json preservado).
	if err := os.WriteFile(filepath.Join(dataDir, "debug_config.json"), []byte("x"), 0o600); err != nil {
		t.Fatalf("seed arquivo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "p2p_peer_cache.json"), []byte("x"), 0o600); err != nil {
		t.Fatalf("seed arquivo: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755); err != nil {
		t.Fatalf("seed dir: %v", err)
	}

	a, _ := recoveryTestApp(t, dataDir)
	// O database.Open criou discovery.db (itens removidos = 4).
	handled, code, out, errText := a.handleAgentRecoveryCommand(nil, map[string]any{"includeTempCache": false})
	if !handled || code != 0 {
		t.Fatalf("esperado code=0: handled=%v code=%d err=%q", handled, code, errText)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("output deveria ser JSON: %v (%q)", err, out)
	}

	removed, ok := body["removed"].(float64)
	if !ok {
		t.Fatalf("output sem campo removed: %v", body)
	}
	// Exatamente: discovery.db (+ -wal/-shm se o WAL existir), logs/ e os dois
	// arquivos semeados. O teto é 6 e o piso 4; o que NÃO pode acontecer é o
	// relatório somar os ~12 caminhos das listas estáticas.
	if removed < 4 || removed > 6 {
		t.Fatalf("removed=%v deveria refletir só o que existia (entre 4 e 6), output=%s", removed, out)
	}

	// E a raiz precisa terminar com apenas o config.json.
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "config.json" {
			t.Fatalf("raiz deveria conter apenas config.json, encontrado %q", entry.Name())
		}
	}
}

// Numa segunda execução (nada a limpar) o relatório precisa dizer 0 — e não
// repetir a contagem das listas estáticas.
func TestHandleAgentRecoveryCommand_SecondRunReportsZeroRemoved(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryIsElevated = func() bool { return true }
	agentRecoveryRestartDelay = 0
	agentRecoveryLaunchServiceRestart = func() error { return nil }

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	mkdirAll(t, dataDir)
	writeRecoveryConfig(t, dataDir, recoveryValidConfig)

	a, _ := recoveryTestApp(t, dataDir)

	// Primeira execução: limpa o que existe.
	if _, code, _, _ := a.handleAgentRecoveryCommand(nil, map[string]any{"includeTempCache": false, "restartService": false}); code != 0 {
		t.Fatalf("primeira execucao deveria devolver code=0, got %d", code)
	}

	// O banco foi liberado; reabre para a segunda execução ter o marcador.
	db, err := database.Open(dataDir)
	if err != nil {
		t.Fatalf("reabrir db: %v", err)
	}
	defer func() { _ = db.Close() }()
	a.CoreAgent.DB = db
	agentRecoveryLaunching.Store(false)

	handled, code, out, errText := a.handleAgentRecoveryCommand(nil, map[string]any{"includeTempCache": false, "restartService": false})
	if !handled || code != 0 {
		t.Fatalf("segunda execucao deveria devolver code=0: handled=%v code=%d err=%q", handled, code, errText)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(out), &body); err != nil {
		t.Fatalf("output deveria ser JSON: %v", err)
	}
	if removed, _ := body["removed"].(float64); removed > 3 {
		// discovery.db recriado + logs ausente: no máximo o banco e seus sidecars.
		t.Fatalf("segunda execucao nao pode reportar %v itens removidos; output=%s", removed, out)
	}
}
