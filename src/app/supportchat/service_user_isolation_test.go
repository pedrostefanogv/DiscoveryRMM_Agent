package supportchat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func makeTestJWT(sub string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"sub": sub})
	pay := base64.RawURLEncoding.EncodeToString(claims)
	return hdr + "." + pay + ".sig"
}

func TestRefresh_ClearsEndedTranscriptWhenUserChangesOrLogsOut(t *testing.T) {
	tokenUserA := makeTestJWT("user-a")
	tokenUserB := makeTestJWT("user-b")

	var mu sync.Mutex
	mode := "active_a"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cur := mode
		mu.Unlock()
		uTok := strings.TrimPrefix(r.Header.Get("X-Client-User-Token"), "Bearer ")

		switch {
		case strings.HasSuffix(r.URL.Path, "/active"):
			if cur == "require_auth_401" && uTok == "" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":    "end_user_auth_required",
					"message": "Autenticacao do usuario obrigatoria",
				})
				return
			}
			if cur == "active_a" && uTok == tokenUserA {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"hasSession": true,
					"session": map[string]any{
						"id":            "sess-a",
						"ticketId":      "ticket-a",
						"status":        "Active",
						"startedByName": "Tech Alice",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"hasSession": false})
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":             "msg-a1",
					"sequenceNumber": 1,
					"authorKind":     "Support",
					"body":           "Segredo da conversa de A",
					"createdAt":      "2026-12-21T10:00:00Z",
					"attachments":    []any{},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	svc := servicePointingAt(server.URL)
	ctxA := WithClientUserToken(context.Background(), tokenUserA)

	// 1. User A loads active session with messages & ticket metadata.
	st, err := svc.Refresh(ctxA)
	if err != nil {
		t.Fatalf("refresh user A: %v", err)
	}
	if st.Status != StatusActive || st.SessionID != "sess-a" || len(st.Messages) != 1 {
		t.Fatalf("expected active session for A, got %+v", st)
	}

	// 2. Session ends via NATS envelope and server now reports HasSession=false.
	endedEnv, _ := json.Marshal(Envelope{EventType: EventSessionEnded, SessionID: "sess-a", EndReason: "support_closed"})
	if err := svc.HandleEnvelope(endedEnv); err != nil {
		t.Fatalf("handle ended envelope: %v", err)
	}

	mu.Lock()
	mode = "no_session"
	mu.Unlock()

	// Same User A refreshing sees ended transcript preserved.
	stSame, err := svc.Refresh(ctxA)
	if err != nil {
		t.Fatalf("refresh same user A after end: %v", err)
	}
	if stSame.Status != StatusEnded || len(stSame.Messages) != 1 || stSame.TicketID != "ticket-a" {
		t.Fatalf("same user A should preserve ended transcript, got %+v", stSame)
	}

	// 3. User B logs in and refreshes (HasSession=false): MUST NOT see User A's ended transcript or metadata.
	ctxB := WithClientUserToken(context.Background(), tokenUserB)
	stB, err := svc.Refresh(ctxB)
	if err != nil {
		t.Fatalf("refresh user B: %v", err)
	}
	if stB.Status != StatusNone || stB.SessionID != "" || stB.TicketID != "" || stB.SupportName != "" || len(stB.Messages) != 0 {
		t.Fatalf("user B leaked user A ended transcript/metadata: %+v", stB)
	}

	// 4. Re-seed User A ended session, then simulate logout -> unauthenticated Refresh gets 401 end_user_auth_required.
	mu.Lock()
	mode = "active_a"
	mu.Unlock()
	if _, err := svc.Refresh(ctxA); err != nil {
		t.Fatalf("re-seed user A: %v", err)
	}
	if err := svc.HandleEnvelope(endedEnv); err != nil {
		t.Fatalf("re-end user A: %v", err)
	}
	mu.Lock()
	mode = "require_auth_401"
	mu.Unlock()

	stAnon, err := svc.Refresh(context.Background())
	if err == nil {
		t.Fatal("expected 401 error for unauthenticated refresh")
	}
	if stAnon.Status != StatusNone || stAnon.SessionID != "" || stAnon.TicketID != "" || stAnon.SupportName != "" || len(stAnon.Messages) != 0 {
		t.Fatalf("unauthenticated 401 refresh leaked User A ended transcript: %+v", stAnon)
	}
	if cur := svc.State(); cur.Status != StatusNone || len(cur.Messages) != 0 {
		t.Fatalf("service state must remain cleared after 401 logout: %+v", cur)
	}
}

func TestResetForAuthChange_ClearsEndedTranscriptAndEmitsNone(t *testing.T) {
	var emitted []State
	svc := New(Deps{
		Logf: func(string) {},
		GetDebugConfig: func() DebugConfig {
			return DebugConfig{AgentID: testAgentID}
		},
		Emit: func(name string, data ...any) {
			if name == "supportchat:state" && len(data) > 0 {
				if st, ok := data[0].(State); ok {
					emitted = append(emitted, st)
				}
			}
		},
	})

	svc.mu.Lock()
	svc.state = State{
		HasSession:  false,
		SessionID:   "sess-ended",
		TicketID:    "ticket-secret",
		TicketTitle: "Salario Confidencial",
		SupportName: "Atendente",
		Status:      StatusEnded,
		Messages:    []Message{{ID: "m1", Body: "mensagem confidencial"}},
	}
	svc.activeUserScope = "u:user-a"
	svc.mu.Unlock()

	svc.ResetForAuthChange()

	got := svc.State()
	if got.Status != StatusNone || got.HasSession || got.SessionID != "" || got.TicketID != "" || got.TicketTitle != "" || got.SupportName != "" || len(got.Messages) != 0 {
		t.Fatalf("ResetForAuthChange did not clear state completely: %+v", got)
	}
	if len(emitted) == 0 || emitted[len(emitted)-1].Status != StatusNone || len(emitted[len(emitted)-1].Messages) != 0 {
		t.Fatalf("ResetForAuthChange must emit StatusNone with empty messages, emitted=%+v", emitted)
	}
}

func TestRefresh_MachineBackgroundDoesNotWipeActiveUserSession(t *testing.T) {
	tokenUserA := makeTestJWT("user-a")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uTok := strings.TrimPrefix(r.Header.Get("X-Client-User-Token"), "Bearer ")
		switch {
		case strings.HasSuffix(r.URL.Path, "/active"):
			if uTok == "" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "end_user_auth_required"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"hasSession": true,
				"session": map[string]any{
					"id":       "sess-a",
					"ticketId": "ticket-a",
					"status":   "Active",
				},
			})
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "m1", "sequenceNumber": 1, "authorKind": "Support", "body": "oi"},
			})
		}
	}))
	defer server.Close()

	svc := servicePointingAt(server.URL)
	ctxA := WithClientUserToken(context.Background(), tokenUserA)
	if _, err := svc.Refresh(ctxA); err != nil {
		t.Fatalf("refresh user A: %v", err)
	}

	// Simulate service-side NATS reconnect reconcile without user token.
	bgCtx := WithMachineBackground(context.Background())
	st, err := svc.Refresh(bgCtx)
	if err == nil {
		t.Fatal("expected 401 when machine background lacks user token")
	}
	if st.Status != StatusActive || st.SessionID != "sess-a" || len(st.Messages) != 1 {
		t.Fatalf("machine background reconcile must not wipe active user session, got %+v", st)
	}
}
