package supportcall

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

const (
	testAgentID  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	testCallID   = "11111111-1111-4111-8111-111111111111"
	testSelfPID  = "33333333-3333-4333-8333-333333333333"
	testOtherPID = "22222222-2222-4222-8222-222222222222"
	testToken    = "mdz_test_token"
)

type testEvent struct {
	Name string
	Data []any
}

type testEnv struct {
	t      *testing.T
	svc    *Service
	api    *httptest.Server
	nats   *server.Server
	events chan testEvent
	logsMu sync.Mutex
	logs   []string
	connMu sync.Mutex
	conns  []*nats.Conn
}

func testNATSURL(t *testing.T) *server.Server {
	t.Helper()
	s, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, NoSigs: true, NoLog: true})
	if err != nil {
		t.Fatalf("nats server: %v", err)
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		t.Fatal("NATS embutido não ficou pronto")
	}
	t.Cleanup(s.Shutdown)
	return s
}

func newTestEnv(t *testing.T, handler http.Handler, heartbeat time.Duration, connect func(string, ...nats.Option) (*nats.Conn, error)) *testEnv {
	t.Helper()
	ns := testNATSURL(t)
	api := httptest.NewServer(handler)
	env := &testEnv{t: t, api: api, nats: ns, events: make(chan testEvent, 1024)}
	if connect == nil {
		connect = func(_ string, _ ...nats.Option) (*nats.Conn, error) {
			nc, err := nats.Connect(ns.ClientURL())
			if err == nil {
				env.connMu.Lock()
				env.conns = append(env.conns, nc)
				env.connMu.Unlock()
			}
			return nc, err
		}
	}
	host := strings.TrimPrefix(api.URL, "http://")
	env.svc = New(Deps{
		Config: func() Config {
			return Config{AgentID: testAgentID, APIScheme: "http", APIServer: host, AuthToken: testToken,
				NatsServer: ns.ClientURL(), NatsWsServer: ns.ClientURL()}
		},
		Emit: func(name string, data ...any) {
			select {
			case env.events <- testEvent{Name: name, Data: data}:
			default:
				t.Logf("evento descartado: %s", name)
			}
		},
		Logf:       func(line string) { env.logsMu.Lock(); env.logs = append(env.logs, line); env.logsMu.Unlock() },
		HTTPClient: api.Client(), ConnectNATS: connect, HeartbeatInterval: heartbeat,
	})
	t.Cleanup(func() { env.svc.Shutdown(); api.Close() })
	return env
}

func (e *testEnv) waitEvent(match func(testEvent) bool) testEvent {
	e.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-e.events:
			if match(ev) {
				return ev
			}
		case <-deadline:
			e.logsMu.Lock()
			logs := strings.Join(e.logs, " | ")
			e.logsMu.Unlock()
			e.t.Fatalf("timeout aguardando evento; logs=%s", logs)
		}
	}
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func callFixture(status string) Call {
	return Call{ID: testCallID, ChatSessionID: "44444444-4444-4444-8444-444444444444", AgentID: testAgentID,
		Status: status, Version: 3, CreatedAt: "2026-12-19T21:00:00Z", RingExpiresAt: "2026-12-19T21:01:00Z",
		Participants: []Participant{{ID: testSelfPID, Role: "EndUser", Status: "Active"}}}
}

func signalSubject(callID, participantID string) string {
	return "tenant.c1.site.s1.agent.a1.supportcall." + strings.ReplaceAll(callID, "-", "") + "." + participantID + ".out"
}

func joinFixture(callID string, generation int) Join {
	call := callFixture("Active")
	call.ID = callID
	out := signalSubject(callID, testSelfPID)
	in := "tenant.c1.site.s1.agent.a1.supportcall." + strings.ReplaceAll(callID, "-", "") + ".*.out"
	now := time.Now().UTC()
	return Join{CallID: callID, ParticipantID: testSelfPID, Role: "EndUser", Generation: generation,
		CallVersion: 3, LeaseExpiresAt: now.Add(2 * time.Minute).Format(time.RFC3339Nano),
		IceServers: []IceServer{{URLs: []string{"turn:turn.example:3478"}, Username: "u", Credential: "c"}},
		Signal: SignalCredentials{Jwt: "jwt-secret-value", NkeySeed: "seed-secret-value", PublicKey: "pub",
			ExpiresAtUtc: now.Add(10 * time.Minute).Format(time.RFC3339Nano), PublishSubjects: []string{out}, SubscribeSubjects: []string{in},
			OutboundSubject: out, InboundSubject: in}, Call: call}
}

func TestCurrentAuthenticatesAndReadsState(t *testing.T) {
	var gotPath, gotAuth, gotAgent string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotAgent = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Agent-ID")
		jsonResponse(w, 200, apiCurrent{HasCall: true, Call: ptrCall(callFixture("Ringing"))})
	})
	env := newTestEnv(t, h, -1, nil)
	state, err := env.svc.Current(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != apiPrefix+"/current" {
		t.Fatalf("path errado: %s", gotPath)
	}
	if gotAuth != "Bearer "+testToken {
		t.Fatalf("Authorization errado: %q", gotAuth)
	}
	if gotAgent != testAgentID {
		t.Fatalf("X-Agent-ID errado: %q", gotAgent)
	}
	if !state.HasCall || state.Call == nil || state.Call.ID != testCallID || state.Joined {
		t.Fatalf("estado inesperado: %+v", state)
	}
}

func ptrCall(c Call) *Call { return &c }

func TestActionErrorsKeepStableCode(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, http.StatusConflict, map[string]any{"code": "call_ringing", "error": "A chamada não está mais tocando."})
	})
	env := newTestEnv(t, h, -1, nil)
	_, err := env.svc.Accept(context.Background(), testCallID)
	if ErrorCode(err) != "call_ringing" {
		t.Fatalf("código = %q, err=%v", ErrorCode(err), err)
	}
	if !strings.Contains(err.Error(), "[call_ringing]") {
		t.Fatalf("prefixo ausente: %v", err)
	}
}

func TestJoinUsesScopedCoreNATSForwardsSignalsAndPublishesOutbound(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/join") {
			jsonResponse(w, 200, joinFixture(testCallID, 1))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/leave") {
			c := callFixture("Active")
			jsonResponse(w, 200, c)
			return
		}
		http.NotFound(w, r)
	})
	env := newTestEnv(t, h, -1, nil)
	join, err := env.svc.Join(context.Background(), testCallID)
	if err != nil {
		t.Fatal(err)
	}
	if join.Generation != 1 || join.Signal.NkeySeed != "seed-secret-value" {
		t.Fatalf("join inesperado")
	}
	st := env.svc.State()
	if !st.Joined || !st.SignalConnected || st.Generation != 1 || st.SignalState != SignalSubscribed {
		t.Fatalf("estado local: %+v", st)
	}
	env.waitEvent(func(ev testEvent) bool {
		if ev.Name != EventState || len(ev.Data) != 1 {
			return false
		}
		snap := ev.Data[0].(State)
		return snap.Joined && snap.SignalConnected
	})

	other, err := nats.Connect(env.nats.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.Publish(signalSubject(testCallID, testOtherPID), []byte(`{"kind":"candidate","generation":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := other.Flush(); err != nil {
		t.Fatal(err)
	}
	ev := env.waitEvent(func(ev testEvent) bool { return ev.Name == EventSignal })
	sig := ev.Data[0].(SignalEvent)
	if sig.FromParticipantID != testOtherPID || sig.CallID != testCallID || sig.Generation != 1 {
		t.Fatalf("signal: %+v", sig)
	}
	if sig.PayloadJSON != `{"kind":"candidate","generation":1}` {
		t.Fatalf("payload: %q", sig.PayloadJSON)
	}

	// O wildcard também recebe o próprio .out; isso não pode voltar ao WebView.
	if err := other.Publish(signalSubject(testCallID, testSelfPID), []byte(`{"kind":"offer","generation":1}`)); err != nil {
		t.Fatal(err)
	}
	other.Flush()
	select {
	case got := <-env.events:
		if got.Name == EventSignal {
			t.Fatalf("mensagem própria encaminhada: %+v", got)
		}
	case <-time.After(100 * time.Millisecond):
	}

	ch := make(chan string, 1)
	sub, err := other.Subscribe(join.Signal.OutboundSubject, func(msg *nats.Msg) {
		select {
		case ch <- string(msg.Data):
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	other.Flush()
	payload := `{"toParticipantId":"` + testOtherPID + `","signal":{"kind":"offer","generation":1}}`
	if err := env.svc.PublishSignal(testCallID, 1, payload); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ch:
		if got != payload {
			t.Fatalf("payload publicado difere: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("outbound não chegou")
	}
	if err := env.svc.PublishSignal(testCallID, 99, payload); ErrorCode(err) != "stale_generation" {
		t.Fatalf("geração antiga deveria falhar: %v", err)
	}

	allLogs := strings.Join(env.logs, "\n")
	if strings.Contains(allLogs, "seed-secret-value") || strings.Contains(allLogs, "jwt-secret-value") {
		t.Fatal("segredo vazou para log")
	}
	encoded, _ := json.Marshal(st)
	if strings.Contains(string(encoded), "seed-secret-value") || strings.Contains(string(encoded), "jwt-secret-value") {
		t.Fatal("segredo vazou no State")
	}
}

func TestJoinGenerationChangeClosesPreviousConnection(t *testing.T) {
	joins := 0
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/join") {
			joins++
			jsonResponse(w, 200, joinFixture(testCallID, joins))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/leave") {
			jsonResponse(w, 200, callFixture("Active"))
			return
		}
		http.NotFound(w, r)
	})
	env := newTestEnv(t, h, -1, nil)
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	old := env.conns[0]
	env.connMu.Unlock()
	join, err := env.svc.Join(context.Background(), testCallID)
	if err != nil {
		t.Fatal(err)
	}
	if join.Generation != 2 {
		t.Fatalf("generation=%d", join.Generation)
	}
	if !old.IsClosed() {
		t.Fatal("conexão NATS da geração anterior continua aberta")
	}
	if st := env.svc.State(); !st.Joined || st.Generation != 2 {
		t.Fatalf("estado: %+v", st)
	}
}

func TestJoinNATSFailureCleansLocalStateAndLeavesServer(t *testing.T) {
	leave := 0
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/join") {
			jsonResponse(w, 200, joinFixture(testCallID, 1))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/leave") {
			leave++
			jsonResponse(w, 200, callFixture("Active"))
			return
		}
		http.NotFound(w, r)
	})
	connect := func(string, ...nats.Option) (*nats.Conn, error) { return nil, errors.New("dial refused") }
	env := newTestEnv(t, h, -1, connect)
	_, err := env.svc.Join(context.Background(), testCallID)
	if ErrorCode(err) != "signaling_connect_failed" {
		t.Fatalf("err=%v code=%q", err, ErrorCode(err))
	}
	if leave != 1 {
		t.Fatalf("leave best-effort = %d, quer 1", leave)
	}
	st := env.svc.State()
	if st.Joined || st.SignalConnected {
		t.Fatalf("estado local deveria estar limpo: %+v", st)
	}
	if st.LastErrorCode != "signaling_connect_failed" {
		t.Fatalf("último erro: %+v", st)
	}
}

func TestHeartbeatRenewsAndTerminalErrorClosesSignal(t *testing.T) {
	terminal := false
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/heartbeat"):
			if terminal {
				jsonResponse(w, http.StatusConflict, map[string]any{"code": "stale_generation", "error": "substituída"})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if int(body["generation"].(float64)) != 1 {
				t.Errorf("generation no heartbeat: %v", body)
			}
			jsonResponse(w, 200, Lease{CallID: testCallID, ParticipantID: testSelfPID, Generation: 1, CallVersion: 4, LeaseExpiresAt: "2026-12-19T21:06:00Z"})
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	conn := env.conns[0]
	env.connMu.Unlock()
	if _, err := env.svc.Heartbeat(context.Background(), testCallID, 1); err != nil {
		t.Fatal(err)
	}
	st := env.svc.State()
	if st.LeaseExpiresAt != "2026-12-19T21:06:00Z" || st.CallVersion != 4 {
		t.Fatalf("lease não atualizou: %+v", st)
	}
	terminal = true
	if _, err := env.svc.Heartbeat(context.Background(), testCallID, 1); ErrorCode(err) != "stale_generation" {
		t.Fatalf("err=%v", err)
	}
	st = env.svc.State()
	if st.Joined || st.SignalConnected || st.Generation != 0 || !conn.IsClosed() {
		t.Fatalf("sinalização deveria fechar: %+v closed=%v", st, conn.IsClosed())
	}
	if st.LastErrorCode != "stale_generation" {
		t.Fatalf("último erro: %+v", st)
	}
}

func TestAutoHeartbeatRunsAndStopsOnTerminalError(t *testing.T) {
	var count int
	var mu sync.Mutex
	terminated := make(chan struct{}, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/heartbeat"):
			mu.Lock()
			count++
			n := count
			mu.Unlock()
			if n >= 2 {
				jsonResponse(w, 409, map[string]any{"code": "lease_expired", "error": "expirado"})
				select {
				case terminated <- struct{}{}:
				default:
				}
				return
			}
			jsonResponse(w, 200, Lease{CallID: testCallID, Generation: 1, LeaseExpiresAt: "2026-12-19T21:06:00Z"})
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, 30*time.Millisecond, nil)
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-terminated:
	case <-time.After(3 * time.Second):
		t.Fatal("heartbeat automático não rodou")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := env.svc.State(); !st.Joined && st.LastErrorCode == "lease_expired" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("lease expirado não derrubou a sinalização: %+v", env.svc.State())
}

func TestCurrentWithoutCallClosesJoinedSignal(t *testing.T) {
	var current apiCurrent
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/current"):
			jsonResponse(w, 200, current)
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	current = apiCurrent{HasCall: false}
	st, err := env.svc.Current(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Joined || st.Call != nil || st.SignalConnected {
		t.Fatalf("current sem chamada não limpou: %+v", st)
	}
}

func TestLeaveHTTPErrorStillClosesLocalSignal(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 500, map[string]any{"code": "internal", "error": "falha"})
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	conn := env.conns[0]
	env.connMu.Unlock()
	_, err := env.svc.Leave(context.Background(), testCallID)
	if err == nil {
		t.Fatal("erro HTTP do leave deveria ser propagado")
	}
	if st := env.svc.State(); st.Joined || !conn.IsClosed() {
		t.Fatalf("saída explícita não limpou: %+v closed=%v", st, conn.IsClosed())
	}
}

func TestValidateSignalPayloadAndSenderSubject(t *testing.T) {
	if err := validateSignalPayload([]byte(`{"kind":"offer"}`)); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"", "null", "[]", `{"x":}`, strings.Repeat("x", MaxSignalPayloadBytes+1)} {
		if err := validateSignalPayload([]byte(raw)); err == nil {
			t.Fatalf("payload deveria ser recusado: %.20q", raw)
		}
	}
	prefix := signalInboundPrefix("tenant.c.site.s.agent.a.supportcall.111.*.out")
	if prefix != "tenant.c.site.s.agent.a.supportcall.111." {
		t.Fatalf("prefixo do wildcard: %q", prefix)
	}
	if id, ok := participantFromSignalSubject(prefix+"222.out", prefix); !ok || id != "222" {
		t.Fatalf("sender: %s %v", id, ok)
	}
	if _, ok := participantFromSignalSubject(prefix+"222.in", prefix); ok {
		t.Fatal("subject que não é .out foi aceito")
	}
	if _, ok := participantFromSignalSubject("outro."+prefix+"222.out", prefix); ok {
		t.Fatal("subject de outro prefixo foi aceito")
	}
}

func TestSignalEndpointsOrderDedupeAndNormalize(t *testing.T) {
	eps := signalEndpoints(Config{NatsWsServer: "wss://nats.example/nats/", NatsServer: "nats://10.0.0.2", APIServer: "https://api.example"})
	if len(eps) < 3 {
		t.Fatalf("endpoints esperados >=3, veio %+v", eps)
	}
	if eps[0].URL != "wss://nats.example:443/nats/" || eps[0].ProxyPath == "" {
		t.Fatalf("primeiro endpoint: %+v", eps[0])
	}
	foundNATS := false
	for _, ep := range eps {
		if ep.URL == "nats://10.0.0.2:4222" {
			foundNATS = true
		}
	}
	if !foundNATS {
		t.Fatalf("endpoint NATS nativo não apareceu: %+v", eps)
	}
}

func TestSignalOptionsUseAuthTokenLikeConsole(t *testing.T) {
	join := joinFixture(testCallID, 1)
	join.Signal.Jwt = "jwt-escopado"
	join.Signal.NkeySeed = "seed-nao-deve-ser-usado"
	token := &signalToken{CallID: join.CallID, ParticipantID: join.ParticipantID, Generation: join.Generation,
		OutboundSubject: join.Signal.OutboundSubject, InboundSubject: join.Signal.InboundSubject}
	optList := New(Deps{}).signalOptions(context.Background(), join, token, signalEndpoint{URL: "nats://127.0.0.1:4222", Timeout: time.Second})
	var opts nats.Options
	for _, opt := range optList {
		if err := opt(&opts); err != nil {
			t.Fatal(err)
		}
	}
	if opts.Token != "jwt-escopado" {
		t.Fatalf("o JWT escopado precisa ir como auth_token (Token=%q)", opts.Token)
	}
	if opts.UserJWT != nil || opts.SignatureCB != nil {
		t.Fatal("credencial NKey/JWT foi usada; o auth_callout descarta CONNECT.jwt")
	}
	if !opts.NoEcho || opts.ReconnectBufSize != -1 {
		t.Fatalf("opções de transporte inesperadas: noEcho=%v reconnectBuf=%d", opts.NoEcho, opts.ReconnectBufSize)
	}
}

func TestCredentialRefreshDelayPolicy(t *testing.T) {
	now := time.Date(2026, 12, 19, 22, 0, 0, 0, time.UTC)
	ten := now.Add(10 * time.Minute).Format(time.RFC3339Nano)
	if got := credentialRefreshDelay(now, ten, 2*time.Minute); got != 8*time.Minute {
		t.Fatalf("TTL de 10min com margem 2min: %v", got)
	}
	short := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	if got := credentialRefreshDelay(now, short, 2*time.Minute); got != 22500*time.Millisecond {
		t.Fatalf("TTL curto deveria renovar a 75%%: %v", got)
	}
	if got := credentialRefreshDelay(now, now.Add(-time.Second).Format(time.RFC3339Nano), 2*time.Minute); got != 0 {
		t.Fatalf("TTL vencido deveria agendar imediatamente: %v", got)
	}
	if got := credentialRefreshDelay(now, ten, -1); got != -1 {
		t.Fatalf("margem negativa deveria desligar: %v", got)
	}
}

func TestCredentialRefreshRejoinsBeforeJWTExpires(t *testing.T) {
	const ttl = 600 * time.Millisecond
	var mu sync.Mutex
	var joins int
	var firstExpiry time.Time
	var secondBeforeExpiry bool
	joinedTwice := make(chan struct{}, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			mu.Lock()
			joins++
			n := joins
			exp := time.Now().Add(ttl)
			if n == 1 {
				firstExpiry = exp
			}
			if n == 2 {
				secondBeforeExpiry = time.Now().Before(firstExpiry)
			}
			mu.Unlock()
			j := joinFixture(testCallID, n)
			j.LeaseExpiresAt = time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339Nano)
			j.Signal.ExpiresAtUtc = exp.UTC().Format(time.RFC3339Nano)
			jsonResponse(w, 200, j)
			if n == 2 {
				select {
				case joinedTwice <- struct{}{}:
				default:
				}
			}
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	env.svc.refreshMargin = 200 * time.Millisecond
	env.svc.refreshMinDelay = 10 * time.Millisecond
	env.svc.refreshRetry = 50 * time.Millisecond
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-joinedTwice:
	case <-time.After(3 * time.Second):
		t.Fatal("rejoin proativo não aconteceu")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := env.svc.State()
		if st.Joined && st.Generation == 2 && st.SignalConnected {
			mu.Lock()
			before := secondBeforeExpiry
			count := joins
			mu.Unlock()
			if !before {
				t.Fatal("rejoin ocorreu depois do vencimento do JWT")
			}
			if count < 2 {
				t.Fatalf("joins=%d", count)
			}
			env.connMu.Lock()
			old, fresh := env.conns[0], env.conns[len(env.conns)-1]
			env.connMu.Unlock()
			if !old.IsClosed() {
				t.Fatal("conexão antiga continuou aberta após o rejoin")
			}
			if fresh.IsClosed() {
				t.Fatal("conexão nova já nasceu fechada")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("estado não convergiu para geração 2: %+v", env.svc.State())
}

func TestCredentialRefreshRetryKeepsOldConnectionUntilSuccess(t *testing.T) {
	var joins int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			n := atomic.AddInt32(&joins, 1)
			if n == 2 {
				jsonResponse(w, 500, map[string]any{"code": "temporary_error", "error": "tente de novo"})
				return
			}
			gen := int(n)
			if n >= 3 {
				gen = 2
			}
			j := joinFixture(testCallID, gen)
			j.Signal.ExpiresAtUtc = time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339Nano)
			jsonResponse(w, 200, j)
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	env.svc.refreshMargin = -1 // desliga o timer; exercita o loop manualmente
	env.svc.refreshRetry = 200 * time.Millisecond
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	old := env.conns[0]
	env.connMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go env.svc.credentialRefreshLoop(ctx, testCallID, 1, 10*time.Millisecond)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt32(&joins) >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&joins) < 2 {
		t.Fatal("primeiro rejoin não aconteceu")
	}
	if st := env.svc.State(); !st.Joined || st.Generation != 1 {
		t.Fatalf("falha transitória não deveria derrubar a geração atual: %+v", st)
	}
	if old.IsClosed() {
		t.Fatal("conexão antiga fechou numa falha transitória")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := env.svc.State()
		if st.Joined && st.Generation == 2 && st.SignalConnected {
			if !old.IsClosed() {
				t.Fatal("conexão antiga deveria fechar após o retry vitorioso")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("retry não concluiu; joins=%d estado=%+v", atomic.LoadInt32(&joins), env.svc.State())
}

func TestCredentialRefreshTerminalCallEndedClosesSignal(t *testing.T) {
	var joins int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			n := atomic.AddInt32(&joins, 1)
			if n >= 2 {
				jsonResponse(w, 409, map[string]any{"code": "call_ended", "error": "A chamada já terminou."})
				return
			}
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	env.svc.refreshMargin = -1
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	conn := env.conns[0]
	env.connMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go env.svc.credentialRefreshLoop(ctx, testCallID, 1, 10*time.Millisecond)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := env.svc.State()
		if !st.Joined && st.LastErrorCode == "call_ended" {
			if !conn.IsClosed() {
				t.Fatal("conexão NATS deveria fechar quando a chamada termina")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("call_ended não encerrou a sinalização: %+v", env.svc.State())
}

func TestShutdownClosesNATSAndLeavesCurrentCall(t *testing.T) {
	var leaves int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/leave"):
			atomic.AddInt32(&leaves, 1)
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	conn := env.conns[0]
	env.connMu.Unlock()
	env.svc.Shutdown()
	if atomic.LoadInt32(&leaves) != 1 {
		t.Fatalf("leaves=%d", leaves)
	}
	if !conn.IsClosed() {
		t.Fatal("NATS continuou aberto após Shutdown")
	}
	st := env.svc.State()
	if st.Joined || st.SignalConnected {
		t.Fatalf("estado após shutdown: %+v", st)
	}
	if _, err := env.svc.Current(context.Background()); ErrorCode(err) != "closed" {
		t.Fatalf("serviço deveria estar fechado: %v", err)
	}
	env.svc.Shutdown() // idempotente
}

func TestSignalEndpointsUsesWSForHTTPAPIScheme(t *testing.T) {
	eps := signalEndpoints(Config{APIScheme: "http", APIServer: "10.0.0.5:8080"})
	foundWS := false
	for _, ep := range eps {
		if strings.HasPrefix(ep.URL, "ws://") {
			foundWS = true
		}
	}
	if !foundWS {
		t.Fatalf("esperava endpoint ws:// para APIScheme=http, obteve %+v", eps)
	}
}

func TestCredentialRefreshSignalOpenFailureKeepsOldSignalAndSkipsLeave(t *testing.T) {
	var joins int32
	var leaves int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			n := atomic.AddInt32(&joins, 1)
			j := joinFixture(testCallID, int(n))
			j.Signal.ExpiresAtUtc = time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339Nano)
			jsonResponse(w, 200, j)
		case strings.HasSuffix(r.URL.Path, "/leave"):
			atomic.AddInt32(&leaves, 1)
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	env.svc.refreshMargin = -1
	if _, err := env.svc.Join(context.Background(), testCallID); err != nil {
		t.Fatal(err)
	}
	env.connMu.Lock()
	oldConn := env.conns[0]
	env.connMu.Unlock()

	origConnect := env.svc.connectNATS
	env.svc.connectNATS = func(url string, opts ...nats.Option) (*nats.Conn, error) {
		return nil, errors.New("falha transitoria no NATS")
	}
	defer func() { env.svc.connectNATS = origConnect }()

	if _, err := env.svc.joinInternal(context.Background(), testCallID, true); err == nil {
		t.Fatal("esperava erro ao falhar openSignal no refresh")
	}
	if oldConn.IsClosed() {
		t.Fatal("conexão NATS antiga não deveria fechar quando openSignal falha no refresh")
	}
	if atomic.LoadInt32(&leaves) != 0 {
		t.Fatalf("não deveria enviar /leave quando refresh falha: leaves=%d", atomic.LoadInt32(&leaves))
	}
	st := env.svc.State()
	if !st.Joined || st.Generation != 1 || !st.SignalConnected {
		t.Fatalf("estado deveria preservar geração 1 conectada, obteve %+v", st)
	}
}

func TestPublishSignalDoesNotBlockDuringSlowHTTP(t *testing.T) {
	httpStarted := make(chan struct{})
	releaseHTTP := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/join"):
			jsonResponse(w, 200, joinFixture(testCallID, 1))
		case strings.HasSuffix(r.URL.Path, "/current"):
			close(httpStarted)
			<-releaseHTTP
			jsonResponse(w, 200, apiCurrent{HasCall: true, Call: ptrCall(callFixture("Active"))})
		case strings.HasSuffix(r.URL.Path, "/leave"):
			jsonResponse(w, 200, callFixture("Active"))
		default:
			http.NotFound(w, r)
		}
	})
	env := newTestEnv(t, h, -1, nil)
	join, err := env.svc.Join(context.Background(), testCallID)
	if err != nil {
		t.Fatal(err)
	}

	other, err := nats.Connect(env.nats.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	gotCh := make(chan string, 1)
	sub, err := other.Subscribe(join.Signal.OutboundSubject, func(msg *nats.Msg) {
		select {
		case gotCh <- string(msg.Data):
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	if err := other.Flush(); err != nil {
		t.Fatal(err)
	}

	currentDone := make(chan error, 1)
	go func() {
		_, err := env.svc.Current(context.Background())
		currentDone <- err
	}()

	select {
	case <-httpStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("Current não iniciou a requisição HTTP")
	}

	payload := `{"v":1,"type":"signal","to":"` + testOtherPID + `","signal":{"kind":"candidate","generation":1}}`
	pubDone := make(chan error, 1)
	go func() {
		pubDone <- env.svc.PublishSignal(testCallID, 1, payload)
	}()

	select {
	case err := <-pubDone:
		if err != nil {
			t.Fatalf("PublishSignal falhou durante HTTP lento: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		close(releaseHTTP)
		t.Fatal("PublishSignal ficou bloqueada enquanto Current segurava opMu")
	}

	select {
	case got := <-gotCh:
		if got != payload {
			t.Fatalf("payload publicado difere: %s", got)
		}
	case <-time.After(1 * time.Second):
		close(releaseHTTP)
		t.Fatal("mensagem NATS não chegou enquanto Current ainda estava em voo")
	}

	close(releaseHTTP)
	if err := <-currentDone; err != nil {
		t.Fatalf("Current retornou erro: %v", err)
	}
}
