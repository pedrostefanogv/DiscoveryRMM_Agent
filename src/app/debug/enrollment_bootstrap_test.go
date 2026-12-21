package debug

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"discovery/app/core/envutil"
	"discovery/app/enrollment"
)

func setupEnrollmentBootstrapTest(t *testing.T) (dataDir string, svc *Service, logs *[]string) {
	t.Helper()
	oldHarden := hardenInstallerACL
	hardenInstallerACL = func(string) error { return nil }
	t.Cleanup(func() { hardenInstallerACL = oldHarden })

	programData := t.TempDir()
	t.Setenv("ProgramData", programData)
	envutil.Reset()
	t.Cleanup(envutil.Reset)

	dataDir = filepath.Join(programData, "Discovery")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	logs = new([]string)
	svc = NewService(Options{
		EnrollmentDir: dataDir,
		Logf: func(s string) {
			mu.Lock()
			defer mu.Unlock()
			*logs = append(*logs, s)
		},
	})
	return dataDir, svc, logs
}

func writeInstallerConfigFile(t *testing.T, dataDir string, raw map[string]any) {
	t.Helper()
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeLockFileForTest(t *testing.T, dataDir string) {
	t.Helper()
	store := &enrollment.LockStore{
		Path:      filepath.Join(dataDir, enrollment.LockFileName),
		Harden:    func(string) error { return nil },
		Protect:   func(s string) (string, error) { return s, nil },
		Unprotect: func(s string) (string, error) { return s, nil },
	}
	if err := store.Write(enrollment.LockRecord{AgentID: "agent-antigo", Source: "test"}); err != nil {
		t.Fatalf("gravar lock de teste: %v", err)
	}
}

func writePendingForTest(t *testing.T, dataDir, code, sourceFile string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dataDir, enrollment.PendingFileName), []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if sourceFile != "" {
		if err := os.WriteFile(enrollment.PendingSourcePath(filepath.Join(dataDir, enrollment.PendingFileName)), []byte(sourceFile), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBootstrapLockBlocksDeployTokenRegistrationBeforeNetwork(t *testing.T) {
	dataDir, svc, logs := setupEnrollmentBootstrapTest(t)
	var hits sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, true)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	writeInstallerConfigFile(t, dataDir, map[string]any{
		"serverUrl":   srv.URL,
		"deployToken": "deploy-token-que-nao-pode-ser-usado",
	})
	writeLockFileForTest(t, dataDir)

	svc.BootstrapAgentCredentialsFromInstallerConfig(context.Background())

	if _, ok := hits.Load("/api/v1/agent-register"); ok {
		t.Fatal("registro foi chamado apesar do lock persistente")
	}
	if _, ok := hits.Load("/api/v1/agent-auth/me/configuration"); ok {
		t.Fatal("nao deveria haver chamada de rede com lock e sem credenciais")
	}
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "vinculo persistente presente") {
		t.Fatalf("log nao evidencia bloqueio pelo lock: %s", joined)
	}
}

func TestRegisterAgentFromDeployTokenStrictKeepsInvitedScheme(t *testing.T) {
	var hits sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"token-x","agentId":"agent-x"}`))
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	svc := &Service{}

	// Convite HTTPS nunca pode cair para HTTP depois de uma falha de TLS.
	if _, _, _, _, _, err := svc.registerAgentFromDeployToken(context.Background(), "https", host, "deploy-token", true); err == nil {
		t.Fatal("registro strict com TLS invalido deveria falhar")
	}
	if _, ok := hits.Load("/api/v1/agent-register"); ok {
		t.Fatal("convite HTTPS fez fallback para HTTP e enviou o token em texto claro")
	}

	// O bootstrap legado conserva o fallback de esquema.
	token, agentID, _, _, _, err := svc.registerAgentFromDeployToken(context.Background(), "https", host, "deploy-token", false)
	if err != nil || token != "token-x" || agentID != "agent-x" {
		t.Fatalf("fallback legado deveria funcionar: token=%q agentID=%q err=%v", token, agentID, err)
	}
	if _, ok := hits.Load("/api/v1/agent-register"); !ok {
		t.Fatal("fallback legado nao atingiu o mock HTTP")
	}
}

func TestBootstrapAuthFailureDoesNotReregister(t *testing.T) {
	dataDir, svc, logs := setupEnrollmentBootstrapTest(t)
	var mu sync.Mutex
	paths := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"token invalido"}`))
	}))
	defer srv.Close()

	writeInstallerConfigFile(t, dataDir, map[string]any{
		"serverUrl":   srv.URL,
		"authToken":   "mdz_token_revogado",
		"agentId":     "8f6d6d72-4a8a-4c87-bffa-34ba29dc0bb7",
		"deployToken": "deploy-token-novo",
	})

	svc.BootstrapAgentCredentialsFromInstallerConfig(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if paths["/api/v1/agent-auth/me/configuration"] != 1 {
		t.Logf("logs: %v", *logs)
		t.Fatalf("esperava 1 chamada de validacao de auth, paths=%v", paths)
	}
	if paths["/api/v1/agent-register"] != 0 {
		t.Fatalf("falha de auth gerou re-registro automatico: paths=%v", paths)
	}
	if _, err := os.Stat(filepath.Join(dataDir, enrollment.LockFileName)); err != nil {
		t.Fatalf("lock legado deveria ter sido gravado: %v", err)
	}
}

func TestBootstrapPendingInviteRegistersEnrollsAndLocks(t *testing.T) {
	dataDir, svc, logs := setupEnrollmentBootstrapTest(t)
	var mu sync.Mutex
	var authHeaders []string
	var registerBodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/agent-register" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			authHeaders = append(authHeaders, r.Header.Get("Authorization"))
			registerBodies = append(registerBodies, body)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"token-novo","agentId":"8f6d6d72-4a8a-4c87-bffa-34ba29dc0bb7","clientId":"client-1","siteId":"site-1"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	inv, err := enrollment.ParseInviteCode("deploy-token-x@" + srv.URL + "/api/")
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), enrollment.InviteFileName)
	if err := os.WriteFile(source, []byte(inv.Code()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writePendingForTest(t, dataDir, inv.Code(), source)

	svc.BootstrapAgentCredentialsFromInstallerConfig(context.Background())

	mu.Lock()
	if len(authHeaders) != 1 || authHeaders[0] != "Bearer deploy-token-x" {
		mu.Unlock()
		t.Fatalf("Authorization no registro = %v", authHeaders)
	}
	if len(registerBodies) != 1 {
		mu.Unlock()
		t.Fatalf("esperava 1 POST /agent-register, veio %d", len(registerBodies))
	}
	mu.Unlock()

	// Config persistido + lock + limpeza do arquivo de origem só após sucesso.
	cfg, _, err := svc.loadInstallerConfig()
	if err != nil {
		t.Fatalf("loadInstallerConfig: %v", err)
	}
	if cfg.AuthToken != "token-novo" || cfg.AgentID != "8f6d6d72-4a8a-4c87-bffa-34ba29dc0bb7" {
		t.Fatalf("config apos convite: %+v", cfg)
	}
	if strings.TrimSpace(cfg.APIKey) != "" {
		t.Fatal("deploy token deveria ter sido limpo do config")
	}
	if _, err := os.Stat(filepath.Join(dataDir, enrollment.LockFileName)); err != nil {
		t.Fatalf("lock persistente ausente: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf(".dagent deveria ter sido apagado apos sucesso: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, enrollment.PendingFileName)); !os.IsNotExist(err) {
		t.Fatalf("convite pendente deveria ter sido limpo: %v", err)
	}

	// Novo convite depois do lock: recusado antes da rede e .dagent apagado ao abrir.
	inv2, _ := enrollment.ParseInviteCode("outro-token@" + srv.URL)
	source2 := filepath.Join(t.TempDir(), enrollment.InviteFileName)
	if err := os.WriteFile(source2, []byte(inv2.Code()), 0o600); err != nil {
		t.Fatal(err)
	}
	writePendingForTest(t, dataDir, inv2.Code(), source2)
	svc.BootstrapAgentCredentialsFromInstallerConfig(context.Background())

	mu.Lock()
	gotRegisters := len(authHeaders)
	mu.Unlock()
	if gotRegisters != 1 {
		t.Fatalf("novo convite com lock nao podia chamar a rede; registros=%d", gotRegisters)
	}
	if _, err := os.Stat(source2); !os.IsNotExist(err) {
		t.Fatalf("convite bloqueado tambem deveria ser apagado apos leitura: %v", err)
	}
	joined := strings.Join(*logs, "\n")
	if !strings.Contains(joined, "vinculo persistente presente") {
		t.Fatalf("log sem bloqueio por lock: %s", joined)
	}
}
