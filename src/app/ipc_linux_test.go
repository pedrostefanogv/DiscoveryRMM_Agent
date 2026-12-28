//go:build linux

package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinuxIPCAllowlist(t *testing.T) {
	allowed := []struct {
		method  string
		payload map[string]any
	}{
		{"branding:get", nil},
		{"status:pending_counts", nil},
		{"notifications:list", nil},
		{"supportchat:send", map[string]any{"text": "olá"}},
		{"supportchat:active_session", nil},
		{"support:create", map[string]any{"subject": "teste"}},
		{"support:tickets", nil},
		{"support:comment_add", nil},
		{"store:catalog", map[string]any{"force": false}},
		{"inventory:snapshot", nil},
		{"knowledge:list", nil},
		{"knowledge:refresh", nil},
		{"supportcall:request", nil},
		{"portal:ssoStart", nil},
		{"portal:ssoExchange", nil},
		{"portal:ssoRefresh", nil},
		{"portal:ssoLogout", nil},
		{"portal:adAssert", nil},
		{"chat:send", nil},
		{"chat:stream", nil},
	}
	for _, tc := range allowed {
		if !isLinuxUserAllowedMethod(tc.method, tc.payload) {
			t.Errorf("esperava método %q permitido para UID != 0", tc.method)
		}
	}

	denied := []struct {
		method  string
		payload map[string]any
	}{
		{"config:set", map[string]any{"x": 1}},
		{"debug:set", nil},
		{"debug:test", nil},
		{"store:install", map[string]any{"id": "vlc"}},
		{"store:uninstall", map[string]any{"id": "vlc"}},
		{"store:upgrade_all", nil},
		{"store:catalog", map[string]any{"force": true}},
		{"sensors:run_now", nil},
		{"p2p:refresh_catalog", nil},
		{"updates:scan", nil},
		{"memory:delete", map[string]any{"id": 1}},
		{"support:ticket_attachment_save", map[string]any{"destPath": "/etc/cron.d/pwn"}},
		{"support:comment_attachment_save", map[string]any{"destPath": "/etc/cron.d/pwn"}},
		{"unknown:admin_op", nil},
	}
	for _, tc := range denied {
		if isLinuxUserAllowedMethod(tc.method, tc.payload) {
			t.Errorf("esperava método %q negado para UID != 0", tc.method)
		}
	}

	// Mensagens top-level não-root
	if isLinuxPeerAllowedMessage(1000, NewIPCMessage(IPCMsgRemoteSession, nil)) {
		t.Error("UID != 0 não pode enviar remote_session")
	}
	if !isLinuxPeerAllowedMessage(0, NewIPCMessage(IPCMsgRemoteSession, nil)) {
		t.Error("UID 0 deve poder enviar remote_session")
	}
	if !isLinuxPeerAllowedMessage(1000, NewIPCMessage(IPCMsgStatus, nil)) {
		t.Error("UID != 0 deve poder enviar status")
	}
}

func TestLinuxIPCUnixSocketRoundTripAndAuth(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "agent.sock")

	origValidator := ipcPeerCredValidator
	defer func() { ipcPeerCredValidator = origValidator }()
	ipcPeerCredValidator = func(net.Conn) (ipcAuthIdentity, error) {
		return ipcAuthIdentity{
			SID:       "uid:1000",
			PID:       uint32(os.Getpid()),
			SessionID: 1000,
			System:    false,
			Valid:     true,
			UIImage:   true,
		}, nil
	}

	var srv *IPCServer
	srv, err := startIPCServerAt(sockPath, func(conn net.Conn, msg IPCMessage) {
		if msg.Type == IPCMsgRequest {
			method, _ := msg.Payload["method"].(string)
			reply := NewIPCMessage(IPCMsgResponse, map[string]any{
				"ok":   true,
				"echo": method,
			})
			reply.CorrelationID = msg.CorrelationID
			srv.RespondTo(conn, reply)
		}
	})
	if err != nil {
		t.Fatalf("startIPCServerAt falhou: %v", err)
	}
	defer srv.Close()

	ack, ok := probeServiceHelloAt(sockPath, 2*time.Second)
	if !ok {
		t.Fatal("probeServiceHelloAt retornou false")
	}
	if ack.Protocol != IPCProtocolVersion {
		t.Fatalf("protocolo esperado %d, obtido %d", IPCProtocolVersion, ack.Protocol)
	}

	events := make(chan IPCMessage, 4)
	client := newIPCClientAt(sockPath, func(msg IPCMessage) {
		events <- msg
	}, nil)
	defer client.Close()

	if !client.Connect(2 * time.Second) {
		t.Fatal("client.Connect retornou false")
	}

	// Método permitido para UID 1000.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := client.Request(ctx, "branding:get", nil)
	if err != nil {
		t.Fatalf("branding:get falhou: %v", err)
	}
	if resp["echo"] != "branding:get" {
		t.Fatalf("resposta inesperada: %#v", resp)
	}

	// Método admin e escrita de anexos em destPath arbitrário negados para UID 1000.
	for _, deniedMethod := range []string{
		"config:set",
		"support:ticket_attachment_save",
		"support:comment_attachment_save",
	} {
		resp, err = client.Request(ctx, deniedMethod, map[string]any{"k": "v"})
		if err == nil {
			t.Fatalf("esperava erro unauthorized para %s, obteve %#v", deniedMethod, resp)
		}
		if code, _ := resp["code"].(string); code != "ipc_unauthorized" {
			t.Fatalf("esperava code ipc_unauthorized para %s, obtido %#v (err=%v)", deniedMethod, resp, err)
		}
		if !strings.Contains(err.Error(), "unauthorized") {
			t.Fatalf("esperava 'unauthorized' no erro para %s, obtido %v", deniedMethod, err)
		}
	}

	// Broadcast (push event) recebido pelo cliente.
	srv.Broadcast(NewIPCMessage(IPCMsgEvent, map[string]any{"name": "agent:connectivity", "connected": true}))
	select {
	case ev := <-events:
		if ev.Type != IPCMsgEvent || ev.Payload["name"] != "agent:connectivity" {
			t.Fatalf("evento inesperado: %#v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout aguardando broadcast")
	}
}
