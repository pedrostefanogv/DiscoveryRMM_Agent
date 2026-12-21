package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"discovery/app/core/platform"
	"discovery/app/debug"
	"discovery/app/logs"
	"discovery/app/portalauth"
	appsupport "discovery/app/support"
	"discovery/app/supportchat"
)

type testStaticPortalBroker struct {
	mu          sync.Mutex
	logoutCalls int
	token       portalauth.TokenResponse
}

func (b *testStaticPortalBroker) GetPolicy(context.Context) (portalauth.PortalPolicy, error) {
	return portalauth.PortalPolicy{
		ClientPortalEnabled:     true,
		AdAgentAssertionEnabled: true,
		JoinState:               platform.JoinStateDomainJoined,
	}, nil
}

func (b *testStaticPortalBroker) StartSSO(context.Context, portalauth.StartSSORequest) (portalauth.StartSSOResponse, error) {
	return portalauth.StartSSOResponse{}, nil
}

func (b *testStaticPortalBroker) ExchangeSSO(context.Context, string, string) (portalauth.TokenResponse, error) {
	return portalauth.TokenResponse{}, nil
}

func (b *testStaticPortalBroker) RefreshSSO(context.Context, string) (portalauth.TokenResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.token, nil
}

func (b *testStaticPortalBroker) LogoutSSO(context.Context, string, string) error {
	b.mu.Lock()
	b.logoutCalls++
	b.mu.Unlock()
	return nil
}

func (b *testStaticPortalBroker) AdAssert(context.Context) (portalauth.TokenResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.token, nil
}

func newTestPortalAuthService(t *testing.T, broker portalauth.BrokerClient, userID, accessToken string) *portalauth.Service {
	t.Helper()
	if broker == nil {
		broker = &testStaticPortalBroker{
			token: portalauth.TokenResponse{
				AccessToken:  accessToken,
				RefreshToken: "rt-" + userID,
				ExpiresAt:    time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				ClientUser: portalauth.ClientUser{
					ID:         userID,
					ClientID:   "client-1",
					Email:      userID + "@corp.local",
					FullName:   "User " + userID,
					AuthMethod: "ad_agent_asserted",
				},
			},
		}
	}
	svc := portalauth.NewService(portalauth.Options{
		Broker:          broker,
		SessionFilePath: filepath.Join(t.TempDir(), "user_session.dat"),
		ProtectSecret:   func(s string) (string, error) { return "dpapi-user:v1:" + s, nil },
		UnprotectSecret: func(s string) (string, error) { return strings.TrimPrefix(s, "dpapi-user:v1:"), nil },
		Logf:            func(string) {},
	})
	if _, err := svc.LoginInteractive(context.Background(), ""); err != nil {
		t.Fatalf("LoginInteractive failed: %v", err)
	}
	return svc
}

func newStandaloneSupportAndChatApp(t *testing.T, srvURL, userID, accessToken string) *App {
	t.Helper()
	apiHost := strings.TrimPrefix(strings.TrimPrefix(srvURL, "http://"), "https://")
	dbg := debug.NewService(debug.Options{ConfigPaths: func() []string { return nil }})
	dbg.AdoptExternalConfig(debug.Config{
		ApiScheme:   "http",
		ApiInsecure: true,
		ApiServer:   apiHost,
		AuthToken:   "mdz_machine",
		AgentID:     "11111111-1111-4111-8111-111111111111",
	})

	a := &App{
		ctx:      context.Background(),
		DebugSvc: dbg,
	}
	a.Logs.Buffer = logs.New()
	a.SupportSvc = appsupport.NewService(appsupport.Options{
		Ctx:         func() context.Context { return a.ctx },
		DebugConfig: a.getDebugConfigInternal,
		Logf:        a.Logs.Append,
	})
	a.supportChatSvc = supportchat.New(supportchat.Deps{
		Ctx:  func() context.Context { return a.ctx },
		Logf: a.Logs.Append,
		GetDebugConfig: func() supportchat.DebugConfig {
			c := a.getDebugConfigInternal()
			return supportchat.DebugConfig{
				AgentID:   c.AgentID,
				ApiScheme: c.ApiScheme,
				ApiServer: c.ApiServer,
				AuthToken: c.AuthToken,
			}
		},
		Emit: func(string, ...any) {},
	})
	if accessToken != "" {
		a.PortalAuthSvc = newTestPortalAuthService(t, nil, userID, accessToken)
	}
	return a
}

func TestSupportChatRespondInvite_StandaloneAttachesClientUserToken(t *testing.T) {
	const userToken = "eyJhbGciOiJub25lIn0.eyJzdWIiOiJjdS0xIn0.sig"
	var mu sync.Mutex
	var gotTokens []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotTokens = append(gotTokens, r.Method+" "+r.URL.Path+"="+r.Header.Get("X-Client-User-Token"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/invite-response"):
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/active"):
			_, _ = w.Write([]byte(`{"hasSession":true,"session":{"id":"sess-1","ticketId":"t-1","status":"Active","startedByName":"Tech"}}`))
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := newStandaloneSupportAndChatApp(t, srv.URL, "cu-1", userToken)
	a.supportChatService().PrepareInvite(supportchat.Invite{
		SessionID:   "sess-1",
		TicketID:    "t-1",
		TicketTitle: "Chamado 1",
		SupportName: "Tech",
	})

	if err := a.SupportChatRespondInvite(true, ""); err != nil {
		t.Fatalf("SupportChatRespondInvite failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotTokens) < 2 {
		t.Fatalf("expected invite-response and active calls, got %+v", gotTokens)
	}
	for _, entry := range gotTokens {
		if !strings.HasSuffix(entry, "=Bearer "+userToken) {
			t.Fatalf("expected X-Client-User-Token on all standalone calls, got %q", entry)
		}
	}
}

func TestSupportAttachmentDownload_StandaloneForwardsClientUserToken(t *testing.T) {
	const userToken = "eyJhbGciOiJub25lIn0.eyJzdWIiOiJjdS0yIn0.sig"
	const ticketID = "11111111-1111-4111-8111-111111111111"
	const commentID = "22222222-2222-4222-8222-222222222222"
	const attID = "33333333-3333-4333-8333-333333333333"

	var mu sync.Mutex
	var gotPaths []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Client-User-Token"); got != "Bearer "+userToken {
			http.Error(w, `{"code":"end_user_auth_required"}`, http.StatusUnauthorized)
			return
		}
		mu.Lock()
		gotPaths = append(gotPaths, r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/attachments/all"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"id":"` + attID + `","fileName":"doc.txt","contentType":"text/plain","sizeBytes":5}]}`))
		case strings.Contains(r.URL.Path, "/attachments/"):
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("hello"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dlDir := t.TempDir()
	t.Setenv(attachmentDownloadDirOverrideEnv, dlDir)

	a := newStandaloneSupportAndChatApp(t, srv.URL, "cu-2", userToken)
	a.supportChatService().AdoptSnapshot(supportchat.State{Status: supportchat.StatusActive, SessionID: "sess-dl"})

	items, err := a.GetTicketAttachments(ticketID)
	if err != nil || len(items) != 1 {
		t.Fatalf("GetTicketAttachments failed: items=%+v err=%v", items, err)
	}
	if p, err := a.SaveTicketAttachment(ticketID, attID, "repo.txt"); err != nil || p == "" {
		t.Fatalf("SaveTicketAttachment failed: p=%q err=%v", p, err)
	}
	if p, err := a.SaveTicketAttachmentAs(ticketID, attID, "repo.txt", filepath.Join(dlDir, "repo-as.txt")); err != nil || p == "" {
		t.Fatalf("SaveTicketAttachmentAs failed: p=%q err=%v", p, err)
	}
	if p, err := a.SaveTicketCommentAttachment(ticketID, commentID, attID, "comment.txt"); err != nil || p == "" {
		t.Fatalf("SaveTicketCommentAttachment failed: p=%q err=%v", p, err)
	}
	if p, err := a.SaveTicketCommentAttachmentAs(ticketID, commentID, attID, "comment.txt", filepath.Join(dlDir, "comment-as.txt")); err != nil || p == "" {
		t.Fatalf("SaveTicketCommentAttachmentAs failed: p=%q err=%v", p, err)
	}
	if p, err := a.SupportChatSaveAttachment(attID, "chat.txt"); err != nil || p == "" {
		t.Fatalf("SupportChatSaveAttachment failed: p=%q err=%v", p, err)
	}
	if p, err := a.SupportChatSaveAttachmentAs(attID, "chat.txt", filepath.Join(dlDir, "chat-as.txt")); err != nil || p == "" {
		t.Fatalf("SupportChatSaveAttachmentAs failed: p=%q err=%v", p, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotPaths) != 7 {
		t.Fatalf("expected 7 authenticated attachment calls, got %d (%+v)", len(gotPaths), gotPaths)
	}
}

func TestPortalLogoutAndResetIPC_ClearEndedSupportChat(t *testing.T) {
	a := newStandaloneSupportAndChatApp(t, "http://127.0.0.1:1", "cu-1", "eyJ.a.sig")
	a.supportChatService().AdoptSnapshot(supportchat.State{
		Status:      supportchat.StatusEnded,
		SessionID:   "sess-ended",
		TicketID:    "ticket-ended",
		TicketTitle: "Salario Confidencial",
		SupportName: "Ana",
	})

	if _, err := a.LogoutPortalUser(); err != nil {
		t.Fatalf("LogoutPortalUser: %v", err)
	}
	st := a.supportChatService().State()
	if st.Status != supportchat.StatusNone || st.SessionID != "" || st.TicketID != "" || st.TicketTitle != "" || st.SupportName != "" || len(st.Messages) != 0 {
		t.Fatalf("LogoutPortalUser must clear ended support chat state, got %+v", st)
	}

	// Verify supportchat:reset RPC on service app clears ended state.
	a.supportChatService().AdoptSnapshot(supportchat.State{
		Status:      supportchat.StatusEnded,
		SessionID:   "sess-ended-2",
		TicketID:    "ticket-ended-2",
		TicketTitle: "Confidencial 2",
		SupportName: "Bia",
	})
	authCtx := withIPCAuth(context.Background(), ipcRequestAuth{ConnKey: "k", SID: "S-1-5-21-1-1001", PID: 1, SessionID: 2, Admin: true})
	resp := a.handleIPCRequest(authCtx, map[string]any{"method": "supportchat:reset"})
	if resp["ok"] != true {
		t.Fatalf("supportchat:reset failed: %+v", resp)
	}
	if st2 := a.supportChatService().State(); st2.Status != supportchat.StatusNone || st2.SessionID != "" || st2.TicketTitle != "" {
		t.Fatalf("supportchat:reset must clear ended state, got %+v", st2)
	}

	// Verify portal:ssoLogout RPC clears ended state even when remote logout fails.
	a.supportChatService().AdoptSnapshot(supportchat.State{
		Status:      supportchat.StatusEnded,
		SessionID:   "sess-ended-3",
		TicketID:    "ticket-ended-3",
		TicketTitle: "Confidencial 3",
		SupportName: "Cris",
	})
	_ = a.handleIPCRequest(authCtx, map[string]any{"method": "portal:ssoLogout", "accessToken": "tok"})
	if st3 := a.supportChatService().State(); st3.Status != supportchat.StatusNone || st3.SessionID != "" || st3.TicketTitle != "" {
		t.Fatalf("portal:ssoLogout must clear ended state, got %+v", st3)
	}
}

func TestSupportChatFrontendJS_ClearsEndedTranscriptOnNoneAndAuthChanged(t *testing.T) {
	jsPath := filepath.Join("..", "frontend", "js", "app-support-chat.js")
	raw, err := os.ReadFile(jsPath)
	if err != nil {
		t.Fatalf("read %s: %v", jsPath, err)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")

	for _, needle := range []string{
		"function resetChatTranscript()",
		"function clearThumbnailCache()",
		"if (nextStatus === \"none\" && !nextSession && !next.hasSession)",
		"window.wails.on(\"portal:auth_changed\", function (payload)",
		"state.messages = [];",
		"state.ticketId = \"\";",
		"state.ticketTitle = \"\";",
		"state.supportName = \"\";",
		"state.comments = [];",
		"thumbnailUrls = {};",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("app-support-chat.js missing %q for Shared-PC ended-transcript cleanup", needle)
		}
	}

	noneIdx := strings.Index(text, "if (nextStatus === \"none\" && !nextSession && !next.hasSession)")
	endedGuardIdx := strings.Index(text, "if (state.status === \"ended\" && nextStatus !== \"ended\"")
	if noneIdx < 0 || endedGuardIdx < 0 || noneIdx > endedGuardIdx {
		t.Fatalf("none+empty reset branch (%d) must execute BEFORE ended-state early return (%d)", noneIdx, endedGuardIdx)
	}
}
