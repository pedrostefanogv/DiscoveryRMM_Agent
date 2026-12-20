//go:build windows

package app

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"discovery/app/supportcall"
)

// TestCompanionSupportCallUsesIPCProxyWithServiceToken exercita o caminho real
// de transporte: App da UI (sem token) → IPCClient.Request admin → handler do
// serviço (DebugSvc com token) → HTTP upstream. Funciona mesmo com o DebugSvc
// da UI ausente/vazio — se o doJSON tentasse HTTP direto, daria config_unavailable.
func TestCompanionSupportCallUsesIPCProxyWithServiceToken(t *testing.T) {
	const agentID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const serviceToken = "mdz_service_only_e2e_token"
	type upstreamReq struct{ method, path, auth, agent string }
	upstreamHits := make(chan upstreamReq, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits <- upstreamReq{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), agent: r.Header.Get("X-Agent-ID")}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case supportcall.APIPrefix + "/current":
			_, _ = w.Write([]byte(`{"hasCall":true,"call":{"id":"call-e2e","status":"Ringing"}}`))
		case supportcall.APIPrefix + "/" + supportCallProxyTestID + "/accept":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"stale_generation","error":"Geração substituída no servidor."}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	serviceApp := newSupportCallProxyServiceApp(t, DebugConfig{
		ApiInsecure: true, ApiServer: strings.TrimPrefix(srv.URL, "http://"),
		AuthToken: serviceToken, AgentID: agentID,
	})

	serverEnd, clientEnd := net.Pipe()
	client := &IPCClient{
		adminConn:       clientEnd,
		adminRx:         bufio.NewReader(clientEnd),
		adminToken:      "admin-test-token",
		adminExpires:    time.Now().Add(time.Hour),
		pendingRequests: make(map[string]chan IPCMessage),
		closedCh:        make(chan struct{}),
		adminHelloCh:    make(chan IPCServiceHelloAck, 1),
	}
	go client.adminReadLoop(clientEnd, client.adminRx, make(chan struct{}))
	t.Cleanup(func() { client.Close(); _ = serverEnd.Close() })
	type ipcReq struct{ method, token string }
	ipcSeen := make(chan ipcReq, 8)
	go func() {
		reader := bufio.NewReader(serverEnd)
		for {
			msg, err := DecodeIPCMessage(reader)
			if err != nil {
				return
			}
			method, _ := msg.Payload["method"].(string)
			token, _ := msg.Payload["token"].(string)
			ipcSeen <- ipcReq{method: method, token: token}
			resp := serviceApp.handleIPCRequest(withIPCAuth(context.Background(), ipcRequestAuth{Admin: true, ConnKey: "pipe-test", SID: "S-1-test", PID: 1, SessionID: 1}), msg.Payload)
			reply := NewIPCMessage(IPCMsgResponse, resp)
			reply.CorrelationID = msg.CorrelationID
			if _, err := serverEnd.Write(EncodeIPCMessage(reply)); err != nil {
				return
			}
		}
	}()

	uiApp := &App{ipcClient: client, ctx: context.Background()}
	state, err := uiApp.SupportCallCurrent()
	if err != nil {
		t.Fatalf("Current no companion (proxy IPC) falhou: %v", err)
	}
	if !state.HasCall || state.Call == nil || state.Call.ID != "call-e2e" {
		t.Fatalf("estado do Current pelo proxy inesperado: %+v", state)
	}
	select {
	case got := <-ipcSeen:
		if got.method != "supportcall:request" || got.token != "admin-test-token" {
			t.Fatalf("RPC IPC = %+v (deve usar supportcall:request no canal admin)", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nenhum request IPC chegou ao serviço")
	}
	select {
	case got := <-upstreamHits:
		if got.method != http.MethodGet || got.path != supportcall.APIPrefix+"/current" || got.auth != "Bearer "+serviceToken || got.agent != agentID {
			t.Fatalf("upstream do serviço errado: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serviço não chamou o upstream")
	}

	_, err = uiApp.SupportCallAccept(supportCallProxyTestID)
	if supportcall.ErrorCode(err) != "stale_generation" {
		t.Fatalf("erro HTTP do upstream pelo proxy deveria preservar stale_generation: %q %v", supportcall.ErrorCode(err), err)
	}
	<-ipcSeen // segundo RPC do Accept
	select {
	case got := <-upstreamHits:
		if got.method != http.MethodPost || got.path != supportcall.APIPrefix+"/"+supportCallProxyTestID+"/accept" {
			t.Fatalf("POST do proxy errado: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serviço não chamou o POST /accept no upstream")
	}
	// A UI nunca adquiriu o token do serviço.
	if cfg := uiApp.getDebugConfigInternal(); cfg.AuthToken != "" {
		t.Fatalf("UI não deveria ganhar o token do serviço: %q", cfg.AuthToken)
	}
}

func TestStandaloneSupportCallUsesDirectHTTP(t *testing.T) {
	const agentID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const token = "mdz_standalone_direct_token"
	authSeen := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authSeen <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hasCall":true,"call":{"id":"call-direct","status":"Ringing"}}`))
	}))
	defer srv.Close()
	a := newSupportCallProxyServiceApp(t, DebugConfig{ApiInsecure: true, ApiServer: strings.TrimPrefix(srv.URL, "http://"), AuthToken: token, AgentID: agentID})
	state, err := a.SupportCallCurrent()
	if err != nil {
		t.Fatalf("standalone deveria usar HTTP direto: %v", err)
	}
	if state.Call == nil || state.Call.ID != "call-direct" {
		t.Fatalf("Current direto inesperado: %+v", state)
	}
	if got := <-authSeen; got != "Bearer "+token {
		t.Fatalf("auth direto errado: %q", got)
	}
}
