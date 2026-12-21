package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	debug "discovery/app/debug"
	"discovery/app/supportcall"
)

const supportCallProxyTestID = "11111111-1111-4111-8111-111111111111"

func newSupportCallProxyServiceApp(t *testing.T, cfg DebugConfig) *App {
	t.Helper()
	path := filepath.Join(t.TempDir(), "debug_config.json")
	svc := debug.NewService(debug.Options{
		ConfigPaths:     func() []string { return []string{path} },
		WatcherInterval: time.Hour,
		HardenFileACL:   func(string) error { return nil },
	})
	if err := svc.SetConfig(cfg); err != nil {
		t.Fatalf("config do serviço: %v", err)
	}
	a := &App{}
	a.DebugSvc = svc
	return a
}

func supportCallProxyAuthedContext() context.Context {
	return withIPCAuth(context.Background(), ipcRequestAuth{Admin: true, ConnKey: "test", SID: "S-1-test", PID: 1, SessionID: 1})
}

func supportCallProxyIntField(t *testing.T, m map[string]any, key string) int {
	t.Helper()
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		t.Fatalf("campo %q não é inteiro: %T (%v)", key, m[key], m[key])
		return 0
	}
}

func TestSupportCallProxyTargetAllowlist(t *testing.T) {
	valid := []struct{ method, path, wantPath string }{
		{http.MethodGet, "/current", "/current"},
		{http.MethodPost, "/start", "/start"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/accept", "/" + supportCallProxyTestID + "/accept"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/decline", "/" + supportCallProxyTestID + "/decline"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/join", "/" + supportCallProxyTestID + "/join"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/heartbeat", "/" + supportCallProxyTestID + "/heartbeat"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/leave", "/" + supportCallProxyTestID + "/leave"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/end", "/" + supportCallProxyTestID + "/end"},
	}
	for _, tc := range valid {
		target, ok := supportCallProxyTargetFor(tc.method, tc.path)
		if !ok || target.Method != tc.method || target.Path != tc.wantPath {
			t.Fatalf("contrato válido rejeitado: %s %s -> %+v ok=%v", tc.method, tc.path, target, ok)
		}
	}
	invalid := []struct{ method, path string }{
		{http.MethodPost, "/current"},
		{http.MethodGet, "/start"},
		{http.MethodPost, "/start/extra"},
		{http.MethodGet, "/" + supportCallProxyTestID + "/accept"},
		{http.MethodDelete, "/current"},
		{http.MethodPut, "/" + supportCallProxyTestID + "/join"},
		{http.MethodPost, "/not-a-uuid/accept"},
		{http.MethodPost, "/" + uuid.Nil.String() + "/accept"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/invite"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/accept/extra"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/accept?x=1"},
		{http.MethodGet, "/../" + supportCallProxyTestID + "/join"},
		{http.MethodGet, "/current?x=1"},
		{http.MethodPost, "//" + supportCallProxyTestID + "/accept"},
		{http.MethodPost, "/" + supportCallProxyTestID + "/ACCEPT"},
		{http.MethodPost, "/" + supportCallProxyTestID},
		{http.MethodPost, "/" + supportCallProxyTestID + "/accept/"},
	}
	for _, tc := range invalid {
		if target, ok := supportCallProxyTargetFor(tc.method, tc.path); ok {
			t.Fatalf("método/path fora do contrato foi aceito: %s %s -> %+v", tc.method, tc.path, target)
		}
	}
}

func TestIPCRPCSupportCallRequestRejectsInvalidContractAndAuth(t *testing.T) {
	a := &App{}
	// Mutante/administrativo: sem o contexto de auth do dispatch, recusa antes de tudo.
	resp := a.handleIPCRequest(context.Background(), map[string]any{
		"method": "supportcall:request", "httpMethod": http.MethodGet, "path": "/current",
	})
	if ok, _ := resp["ok"].(bool); ok || resp["code"] != "ipc_unauthorized" {
		t.Fatalf("supportcall:request sem auth deveria ser ipc_unauthorized: %+v", resp)
	}
	if !ipcRequestRequiresAdmin("supportcall:request", nil) {
		t.Fatal("supportcall:request deve ser classificado como mutante/admin")
	}

	invalid := []map[string]any{
		{"httpMethod": http.MethodPost, "path": "/current"},
		{"httpMethod": http.MethodGet, "path": "/evil"},
		{"httpMethod": http.MethodGet, "path": "/" + supportCallProxyTestID + "/join"},
		{"httpMethod": http.MethodDelete, "path": "/current"},
		{"httpMethod": http.MethodGet, "path": "/current", "bodyJSON": 42},
		{"httpMethod": http.MethodGet, "path": "/current", "bodyJSON": strings.Repeat("x", maxSupportCallProxyBody+1)},
	}
	for _, payload := range invalid {
		resp := a.ipcRPCSupportCallRequest(context.Background(), payload)
		if ok, _ := resp["ok"].(bool); ok || resp["code"] != "invalid_request" {
			t.Fatalf("payload fora do contrato deveria ser invalid_request: %+v -> %+v", payload, resp)
		}
	}
}

func TestIPCRPCSupportCallRequestUsesServiceTokenAndAllowlistedPath(t *testing.T) {
	type seenReq struct {
		method, path, auth, agent, body, contentType string
	}
	seen := make(chan seenReq, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen <- seenReq{method: r.Method, path: r.URL.RequestURI(), auth: r.Header.Get("Authorization"), agent: r.Header.Get("X-Agent-ID"), body: string(b), contentType: r.Header.Get("Content-Type")}
		switch r.URL.Path {
		case supportcall.APIPrefix + "/current":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"hasCall":true,"call":{"id":"call-1","status":"Ringing"}}`))
		case supportcall.APIPrefix + "/start":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"id":"call-1","status":"Active"}`))
				return
			}
			fallthrough
		case supportcall.APIPrefix + "/" + supportCallProxyTestID + "/heartbeat":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"callId":"call-1","generation":7}`))
				return
			}
			fallthrough
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	const serviceAgentID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	cfg := DebugConfig{ApiInsecure: true, ApiServer: strings.TrimPrefix(srv.URL, "http://"), AuthToken: "mdz_service_only_token", AgentID: serviceAgentID}
	a := newSupportCallProxyServiceApp(t, cfg)
	authCtx := supportCallProxyAuthedContext()

	resp := a.handleIPCRequest(authCtx, map[string]any{"method": "supportcall:request", "httpMethod": http.MethodGet, "path": "/current"})
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("GET /current via RPC falhou: %+v", resp)
	}
	data, _ := resp["data"].(map[string]any)
	if supportCallProxyIntField(t, data, "status") != http.StatusOK {
		t.Fatalf("status inesperado: %+v", data)
	}
	body, _ := data["body"].(string)
	var current map[string]any
	if err := json.Unmarshal([]byte(body), &current); err != nil || current["hasCall"] != true {
		t.Fatalf("body do upstream perdido: %q err=%v", body, err)
	}
	got := <-seen
	if got.method != http.MethodGet || got.path != supportcall.APIPrefix+"/current" {
		t.Fatalf("upstream method/path = %q %q", got.method, got.path)
	}
	if got.auth != "Bearer mdz_service_only_token" || got.agent != serviceAgentID {
		t.Fatalf("auth do serviço não aplicada: %q %q", got.auth, got.agent)
	}

	heartbeat := map[string]any{"method": "supportcall:request", "httpMethod": http.MethodPost, "path": "/" + supportCallProxyTestID + "/heartbeat", "bodyJSON": `{"generation":7}`}
	resp = a.handleIPCRequest(authCtx, heartbeat)
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("POST heartbeat via RPC falhou: %+v", resp)
	}
	got = <-seen
	if got.method != http.MethodPost || got.path != supportcall.APIPrefix+"/"+supportCallProxyTestID+"/heartbeat" || got.body != `{"generation":7}` {
		t.Fatalf("POST upstream errado: %+v", got)
	}
	if got.contentType != "application/json" || got.auth != "Bearer mdz_service_only_token" {
		t.Fatalf("headers do POST errados: %+v", got)
	}

	// O novo fluxo Agent inicia: POST /start também passa pelo proxy, com token do serviço.
	resp = a.handleIPCRequest(authCtx, map[string]any{"method": "supportcall:request", "httpMethod": http.MethodPost, "path": "/start"})
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("POST /start via RPC falhou: %+v", resp)
	}
	got = <-seen
	if got.method != http.MethodPost || got.path != supportcall.APIPrefix+"/start" || got.auth != "Bearer mdz_service_only_token" || got.agent != serviceAgentID {
		t.Fatalf("POST /start do proxy errado: %+v", got)
	}
}

func TestDecodeSupportCallProxyResponseKeepsRPCErrorCodeAndStatusBody(t *testing.T) {
	_, _, err := decodeSupportCallProxyResponse(map[string]any{"ok": false, "code": "config_unavailable", "error": "config do serviço ausente"})
	if supportcall.ErrorCode(err) != "config_unavailable" {
		t.Fatalf("ok:false do RPC deveria virar CodedError config_unavailable: %q %v", supportcall.ErrorCode(err), err)
	}
	status, body, err := decodeSupportCallProxyResponse(map[string]any{"ok": true, "data": map[string]any{"status": float64(http.StatusConflict), "body": `{"code":"stale_generation"}`}})
	if err != nil || status != http.StatusConflict || string(body) != `{"code":"stale_generation"}` {
		t.Fatalf("status/body do RPC inválido: status=%d body=%q err=%v", status, body, err)
	}
}

func TestIPCRPCSupportCallRequestConfigUnavailable(t *testing.T) {
	a := &App{}
	resp := a.ipcRPCSupportCallRequest(context.Background(), map[string]any{"httpMethod": http.MethodGet, "path": "/current"})
	if ok, _ := resp["ok"].(bool); ok || resp["code"] != "config_unavailable" {
		t.Fatalf("config vazia deveria continuar config_unavailable: %+v", resp)
	}
}
