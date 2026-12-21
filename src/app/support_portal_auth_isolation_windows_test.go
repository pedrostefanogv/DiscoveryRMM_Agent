//go:build windows

package app

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"discovery/app/supportchat"
)

func newCompanionPipeClientToService(t *testing.T, serviceApp *App) (*IPCClient, <-chan string) {
	t.Helper()

	readSrv, readCli := net.Pipe()
	adminSrv, adminCli := net.Pipe()

	client := &IPCClient{
		conn:            readCli,
		adminConn:       adminCli,
		adminRx:         bufio.NewReader(adminCli),
		adminToken:      "companion-admin-token",
		adminExpires:    time.Now().Add(time.Hour),
		pendingRequests: make(map[string]chan IPCMessage),
		downCh:          make(chan struct{}, 1),
		closedCh:        make(chan struct{}),
		adminHelloCh:    make(chan IPCServiceHelloAck, 1),
	}
	go client.readLoop(readCli, bufio.NewReader(readCli))
	go client.adminReadLoop(adminCli, client.adminRx, make(chan struct{}))

	methodsCh := make(chan string, 32)
	serveConn := func(conn net.Conn, isAdmin bool) {
		reader := bufio.NewReader(conn)
		for {
			msg, err := DecodeIPCMessage(reader)
			if err != nil {
				return
			}
			method, _ := msg.Payload["method"].(string)
			methodsCh <- method
			ctx := context.Background()
			if isAdmin {
				ctx = withIPCAuth(ctx, ipcRequestAuth{
					ConnKey:   "pipe-test",
					SID:       "S-1-5-21-1000-2000-3000-1001",
					PID:       1234,
					SessionID: 2,
					Admin:     true,
				})
			}
			resp := serviceApp.handleIPCRequest(ctx, msg.Payload)
			_, _ = conn.Write(EncodeIPCMessage(IPCMessage{
				Type:          IPCMsgResponse,
				CorrelationID: msg.CorrelationID,
				Payload:       resp,
			}))
		}
	}
	go serveConn(readSrv, false)
	go serveConn(adminSrv, true)

	t.Cleanup(func() {
		client.Close()
		_ = readSrv.Close()
		_ = adminSrv.Close()
	})
	return client, methodsCh
}

func TestCompanionIPC_RespondInviteAndChatAttachmentDownloadForwardUserToken(t *testing.T) {
	const userToken = "eyJhbGciOiJub25lIn0.eyJzdWIiOiJjdS1jb21wYW5pb24ifQ.sig"

	var mu sync.Mutex
	var apiHits []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Client-User-Token"); got != "Bearer "+userToken {
			http.Error(w, `{"code":"end_user_auth_required"}`, http.StatusUnauthorized)
			return
		}
		mu.Lock()
		apiHits = append(apiHits, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/invite-response"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/active"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"hasSession":true,"session":{"id":"sess-ipc","ticketId":"t-ipc","status":"Active","startedByName":"Ana"}}`))
		case strings.HasSuffix(r.URL.Path, "/messages"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/attachments/"):
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("payload-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dlDir := t.TempDir()
	t.Setenv(attachmentDownloadDirOverrideEnv, dlDir)

	serviceApp := newStandaloneSupportAndChatApp(t, srv.URL, "", "")
	serviceApp.RuntimeFlags.ServiceMode = true
	serviceApp.supportChatService().PrepareInvite(supportchat.Invite{
		SessionID:   "sess-ipc",
		TicketID:    "t-ipc",
		TicketTitle: "Chamado IPC",
		SupportName: "Ana",
	})

	uiApp := newStandaloneSupportAndChatApp(t, "http://127.0.0.1:1", "cu-companion", userToken)
	client, methodsCh := newCompanionPipeClientToService(t, serviceApp)
	uiApp.ipcClient = client
	uiApp.supportChatService().PrepareInvite(supportchat.Invite{
		SessionID:   "sess-ipc",
		TicketID:    "t-ipc",
		TicketTitle: "Chamado IPC",
		SupportName: "Ana",
	})

	if err := uiApp.SupportChatRespondInvite(true, ""); err != nil {
		t.Fatalf("SupportChatRespondInvite via companion IPC failed: %v", err)
	}
	if p, err := uiApp.SupportChatSaveAttachment("att-1", "chat.txt"); err != nil || p == "" {
		t.Fatalf("SupportChatSaveAttachment via companion IPC failed: p=%q err=%v", p, err)
	}
	if p, err := uiApp.SupportChatSaveAttachmentAs("att-1", "chat.txt", filepath.Join(dlDir, "chat-as.txt")); err != nil || p == "" {
		t.Fatalf("SupportChatSaveAttachmentAs via companion IPC failed: p=%q err=%v", p, err)
	}

	var methods []string
	drain := true
	for drain {
		select {
		case m := <-methodsCh:
			methods = append(methods, m)
		default:
			drain = false
		}
	}
	joined := strings.Join(methods, ",")
	if !strings.Contains(joined, "supportchat:respond_invite") {
		t.Fatalf("expected supportchat:respond_invite over IPC, got %v", methods)
	}
	if !strings.Contains(joined, "supportchat:refresh") {
		t.Fatalf("expected supportchat:refresh over IPC, got %v", methods)
	}
	if !strings.Contains(joined, "supportchat:download") {
		t.Fatalf("expected supportchat:download over IPC, got %v", methods)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(apiHits) < 4 {
		t.Fatalf("expected authenticated API calls from service app, got %+v", apiHits)
	}
}

func TestCompanionIPC_LogoutAndSwitchUserResetServiceEndedSupportChat(t *testing.T) {
	serviceApp := newStandaloneSupportAndChatApp(t, "http://127.0.0.1:1", "", "")
	serviceApp.RuntimeFlags.ServiceMode = true

	uiApp := newStandaloneSupportAndChatApp(t, "http://127.0.0.1:1", "cu-a", "eyJ.a.sig")
	client, methodsCh := newCompanionPipeClientToService(t, serviceApp)
	uiApp.ipcClient = client

	endedSnapshot := supportchat.State{
		Status:      supportchat.StatusEnded,
		SessionID:   "sess-a",
		TicketID:    "ticket-a",
		TicketTitle: "Assunto Confidencial A",
		SupportName: "Tecnico A",
		Messages:    []supportchat.Message{{ID: "m1", Body: "Mensagem privada de A"}},
	}
	serviceApp.supportChatService().AdoptSnapshot(endedSnapshot)
	uiApp.supportChatService().AdoptSnapshot(endedSnapshot)

	if _, err := uiApp.LogoutPortalUser(); err != nil {
		t.Fatalf("LogoutPortalUser via companion IPC: %v", err)
	}

	if st := serviceApp.supportChatService().State(); st.Status != supportchat.StatusNone || st.SessionID != "" || st.TicketTitle != "" || len(st.Messages) != 0 {
		t.Fatalf("service app leaked ended chat after companion LogoutPortalUser: %+v", st)
	}
	if st := uiApp.supportChatService().State(); st.Status != supportchat.StatusNone || st.SessionID != "" || st.TicketTitle != "" || len(st.Messages) != 0 {
		t.Fatalf("ui app leaked ended chat after companion LogoutPortalUser: %+v", st)
	}

	var sawReset bool
	for {
		select {
		case m := <-methodsCh:
			if m == "supportchat:reset" {
				sawReset = true
			}
		default:
			goto doneDrain
		}
	}
doneDrain:
	if !sawReset {
		t.Fatal("expected supportchat:reset IPC call during LogoutPortalUser")
	}

	// Re-seed and test SwitchPortalUser.
	serviceApp.supportChatService().AdoptSnapshot(endedSnapshot)
	uiApp.supportChatService().AdoptSnapshot(endedSnapshot)
	_, _ = uiApp.SwitchPortalUser("")
	if st := serviceApp.supportChatService().State(); st.Status != supportchat.StatusNone || st.SessionID != "" || st.TicketTitle != "" || len(st.Messages) != 0 {
		t.Fatalf("service app leaked ended chat after companion SwitchPortalUser: %+v", st)
	}
}
