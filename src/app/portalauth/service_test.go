package portalauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/platform"
)

type fakeBroker struct {
	mu           sync.Mutex
	policy       PortalPolicy
	policyErr    error
	startResp    StartSSOResponse
	startErr     error
	exchangeResp TokenResponse
	exchangeErr  error
	refreshResp  TokenResponse
	refreshErr   error
	logoutErr    error
	adAssertResp TokenResponse
	adAssertErr  error

	startCalls    []StartSSORequest
	exchangeCalls []struct{ code, verifier string }
	refreshCalls  []string
	logoutCalls   []struct{ access, refresh string }
	adAssertCalls int
	refreshHook   func(call int, rt string) (TokenResponse, error)
}

func (b *fakeBroker) GetPolicy(context.Context) (PortalPolicy, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.policy, b.policyErr
}

func (b *fakeBroker) StartSSO(_ context.Context, req StartSSORequest) (StartSSOResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.startCalls = append(b.startCalls, req)
	if b.startErr != nil {
		return StartSSOResponse{}, b.startErr
	}
	resp := b.startResp
	if resp.BrokerAuthorizeURL == "" {
		resp.BrokerAuthorizeURL = "https://api.example.test/api/v1/portal-auth/agent/authorize?tx=tx-1"
		resp.TxID = "tx-1"
	}
	return resp, nil
}

func (b *fakeBroker) ExchangeSSO(_ context.Context, code, codeVerifier string) (TokenResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.exchangeCalls = append(b.exchangeCalls, struct{ code, verifier string }{code, codeVerifier})
	if b.exchangeErr != nil {
		return TokenResponse{}, b.exchangeErr
	}
	return b.exchangeResp, nil
}

func (b *fakeBroker) RefreshSSO(_ context.Context, refreshToken string) (TokenResponse, error) {
	b.mu.Lock()
	b.refreshCalls = append(b.refreshCalls, refreshToken)
	callNum := len(b.refreshCalls)
	hook := b.refreshHook
	resp, err := b.refreshResp, b.refreshErr
	b.mu.Unlock()
	if hook != nil {
		return hook(callNum, refreshToken)
	}
	return resp, err
}

func (b *fakeBroker) LogoutSSO(_ context.Context, accessToken, refreshToken string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logoutCalls = append(b.logoutCalls, struct{ access, refresh string }{accessToken, refreshToken})
	return b.logoutErr
}

func (b *fakeBroker) AdAssert(context.Context) (TokenResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.adAssertCalls++
	return b.adAssertResp, b.adAssertErr
}

func testProtect(s string) (string, error) {
	return "dpapi-user:v1:" + base64.StdEncoding.EncodeToString([]byte("enc:"+s)), nil
}

func testUnprotect(s string) (string, error) {
	if !strings.HasPrefix(s, "dpapi-user:v1:") {
		return "", errors.New("missing dpapi-user:v1 prefix")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, "dpapi-user:v1:"))
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(string(raw), "enc:") {
		return "", errors.New("corrupted cipher")
	}
	return strings.TrimPrefix(string(raw), "enc:"), nil
}

func pkceChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func sendCallbackGET(t *testing.T, callbackURL string) (int, string) {
	t.Helper()
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(callbackURL)
	if err != nil {
		t.Fatalf("callback GET %s failed: %v", callbackURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestBrokerPKCELoopbackFlow_PersistAndReload(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), UserSessionFileName)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	broker := &fakeBroker{
		policy: PortalPolicy{
			ClientPortalEnabled: true,
			AgentUserAuthMode:   "required",
			Providers: []PolicyProvider{
				{ID: "prov-oidc", ProviderType: "oidc", DisplayName: "Entra ID", IsDefault: true},
			},
			JoinState:  platform.JoinStateAzureADJoined,
			WindowsUPN: "alice@corp.local",
		},
		exchangeResp: TokenResponse{
			AccessToken:  "eyJ.access.alice",
			RefreshToken: "rt_alice_initial",
			ExpiresAt:    now.Add(15 * time.Minute).Format(time.RFC3339),
			ClientUser: ClientUser{
				ID:         "cu-alice",
				ClientID:   "client-1",
				Email:      "alice@corp.local",
				FullName:   "Alice Silva",
				PortalRole: "member",
				AuthMethod: "oidc",
				AMR:        []string{"oidc"},
			},
		},
	}

	var capturedRedirectURI string
	var capturedAddr string
	var webViewClosed atomic.Bool

	svc := NewService(Options{
		Broker:             broker,
		SessionFilePath:    sessionPath,
		ProtectSecret:      testProtect,
		UnprotectSecret:    testUnprotect,
		Now:                func() time.Time { return now },
		InteractiveTimeout: 5 * time.Second,
		OpenVisibleWebView: func(_ context.Context, authorizeURL string) (func(), error) {
			broker.mu.Lock()
			req := broker.startCalls[len(broker.startCalls)-1]
			broker.mu.Unlock()
			capturedRedirectURI = req.RedirectURI

			u, err := url.Parse(req.RedirectURI)
			if err != nil {
				t.Fatalf("invalid redirectUri %q: %v", req.RedirectURI, err)
			}
			capturedAddr = u.Host
			if u.Hostname() != "127.0.0.1" || u.Path != "/callback" {
				t.Fatalf("expected 127.0.0.1:<port>/callback, got %q", req.RedirectURI)
			}
			if !strings.Contains(authorizeURL, "tx=tx-1") {
				t.Fatalf("unexpected authorizeURL: %q", authorizeURL)
			}
			go func() {
				cb := fmt.Sprintf("%s?code=%s&state=%s", req.RedirectURI, url.QueryEscape("broker_code_1"), url.QueryEscape(req.State))
				code, body := sendCallbackGET(t, cb)
				if code != http.StatusOK || !strings.Contains(body, "Login concluido") {
					t.Errorf("unexpected callback response status=%d body=%s", code, body)
				}
			}()
			return func() { webViewClosed.Store(true) }, nil
		},
	})

	state, err := svc.LoginInteractive(context.Background(), "")
	if err != nil {
		t.Fatalf("LoginInteractive: %v", err)
	}
	if state.Status != StatusAuthenticated || state.User == nil || state.User.ID != "cu-alice" {
		t.Fatalf("unexpected state after login: %+v", state)
	}
	if !webViewClosed.Load() {
		t.Fatal("expected WebView closer to run after callback")
	}

	// Loopback listener must be closed immediately after LoginInteractive completes.
	if conn, err := net.DialTimeout("tcp", capturedAddr, 300*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatalf("loopback listener on %s should be closed after callback (redirectUri=%s)", capturedAddr, capturedRedirectURI)
	}

	// Verify PKCE S256 contract sent to Broker StartSSO & ExchangeSSO.
	if len(broker.startCalls) != 1 || len(broker.exchangeCalls) != 1 {
		t.Fatalf("expected 1 start & 1 exchange call, got %d / %d", len(broker.startCalls), len(broker.exchangeCalls))
	}
	startReq := broker.startCalls[0]
	exchReq := broker.exchangeCalls[0]
	if startReq.CodeChallengeMethod != "S256" || startReq.LoginHint != "alice@corp.local" {
		t.Fatalf("unexpected StartSSORequest: %+v", startReq)
	}
	if gotChallenge := pkceChallengeS256(exchReq.verifier); gotChallenge != startReq.CodeChallenge {
		t.Fatalf("PKCE S256 mismatch: SHA256(verifier)=%q != challenge=%q", gotChallenge, startReq.CodeChallenge)
	}

	// Verify user_session.dat was persisted with DPAPI user-scoped ciphertext and NO accessToken.
	rawDisk, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatalf("expected user_session.dat on disk: %v", err)
	}
	if strings.Contains(string(rawDisk), "eyJ.access.alice") || strings.Contains(string(rawDisk), "rt_alice_initial") {
		t.Fatalf("user_session.dat leaked plaintext accessToken or refreshToken: %s", string(rawDisk))
	}
	var diskPayload persistedSession
	if err := json.Unmarshal(rawDisk, &diskPayload); err != nil {
		t.Fatalf("unmarshal user_session.dat: %v", err)
	}
	if !strings.HasPrefix(diskPayload.RefreshTokenEncrypted, "dpapi-user:v1:") || diskPayload.ClientUserID != "cu-alice" {
		t.Fatalf("unexpected persisted payload: %+v", diskPayload)
	}

	// Reload from disk in a fresh Service: starts StatusExpired (no accessToken on disk) and hydrates via RefreshSSO.
	broker.refreshResp = TokenResponse{
		AccessToken:  "eyJ.access.alice.refreshed",
		RefreshToken: "rt_alice_rotated",
		ExpiresAt:    now.Add(15 * time.Minute).Format(time.RFC3339),
		ClientUser:   broker.exchangeResp.ClientUser,
	}
	reloaded := NewService(Options{
		Broker:          broker,
		SessionFilePath: sessionPath,
		ProtectSecret:   testProtect,
		UnprotectSecret: testUnprotect,
		Now:             func() time.Time { return now },
	})
	if st := reloaded.State(); st.Status != StatusExpired || st.User == nil || st.User.ID != "cu-alice" {
		t.Fatalf("expected StatusExpired with user metadata after disk reload, got %+v", st)
	}
	tok, uid, ok := reloaded.ActiveToken(context.Background())
	if !ok || tok != "eyJ.access.alice.refreshed" || uid != "cu-alice" {
		t.Fatalf("expected ActiveToken to refresh persisted session, got ok=%v tok=%q uid=%q", ok, tok, uid)
	}
	if len(broker.refreshCalls) != 1 || broker.refreshCalls[0] != "rt_alice_initial" {
		t.Fatalf("unexpected refresh calls: %+v", broker.refreshCalls)
	}

	// Fail-closed DPAPI reload: another Windows user's session file cannot be decrypted.
	tampered := NewService(Options{
		Broker:          broker,
		SessionFilePath: sessionPath,
		UnprotectSecret: func(string) (string, error) { return "", errors.New("dpapi-user CryptUnprotectData failed") },
	})
	if st := tampered.State(); st.Status != StatusUnauthenticated || st.User != nil {
		t.Fatalf("expected fail-closed StatusUnauthenticated when DPAPI CurrentUser fails, got %+v", st)
	}
}

func TestBrokerLoopback_RejectsMismatchedStateAndMalformedCallbacks(t *testing.T) {
	cases := []struct {
		name       string
		buildQuery func(state string) string
		wantStatus int
		wantErrSub string
	}{
		{
			name:       "mismatched_state",
			buildQuery: func(string) string { return "code=abc&state=forged-state" },
			wantStatus: http.StatusBadRequest,
			wantErrSub: "state",
		},
		{
			name:       "missing_code",
			buildQuery: func(state string) string { return "state=" + url.QueryEscape(state) },
			wantStatus: http.StatusBadRequest,
			wantErrSub: "ausente",
		},
		{
			name:       "idp_error_callback",
			buildQuery: func(state string) string { return "error=access_denied&error_description=user_cancelled&state=" + url.QueryEscape(state) },
			wantStatus: http.StatusBadRequest,
			wantErrSub: "access_denied",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			broker := &fakeBroker{
				policy: PortalPolicy{
					ClientPortalEnabled: true,
					Providers:           []PolicyProvider{{ID: "p1", ProviderType: "oidc", IsDefault: true}},
				},
			}
			svc := NewService(Options{
				Broker:             broker,
				SessionFilePath:    filepath.Join(t.TempDir(), UserSessionFileName),
				ProtectSecret:      testProtect,
				UnprotectSecret:    testUnprotect,
				InteractiveTimeout: 3 * time.Second,
				OpenVisibleWebView: func(context.Context, string) (func(), error) {
					broker.mu.Lock()
					req := broker.startCalls[len(broker.startCalls)-1]
					broker.mu.Unlock()
					go func() {
						status, _ := sendCallbackGET(t, req.RedirectURI+"?"+tc.buildQuery(req.State))
						if status != tc.wantStatus {
							t.Errorf("callback status = %d, want %d", status, tc.wantStatus)
						}
					}()
					return nil, nil
				},
			})

			st, err := svc.LoginInteractive(context.Background(), "")
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.wantErrSub) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErrSub, err)
			}
			if st.Status != StatusUnauthenticated || st.User != nil {
				t.Fatalf("expected unauthenticated state, got %+v", st)
			}
			if len(broker.exchangeCalls) != 0 {
				t.Fatalf("ExchangeSSO must NOT be called on invalid callback, got %d", len(broker.exchangeCalls))
			}
		})
	}
}

func TestTryTransparentLogin_PrecedenceOrder(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	t.Run("1_entra_silent_sso_succeeds_before_ad_assert", func(t *testing.T) {
		broker := &fakeBroker{
			policy: PortalPolicy{
				ClientPortalEnabled:     true,
				AgentSilentSsoEnabled:   true,
				AdAgentAssertionEnabled: true,
				JoinState:               platform.JoinStateHybridJoined,
				WindowsUPN:              "user@corp.local",
				Providers: []PolicyProvider{
					{ID: "entra", ProviderType: "oidc", DisplayName: "Entra ID", IsDefault: true},
				},
			},
			exchangeResp: TokenResponse{
				AccessToken:  "eyJ.silent",
				RefreshToken: "rt.silent",
				ExpiresAt:    now.Add(15 * time.Minute).Format(time.RFC3339),
				ClientUser:   ClientUser{ID: "cu-silent", ClientID: "c1", AuthMethod: "oidc"},
			},
		}

		var gotPromptNone bool
		svc := NewService(Options{
			Broker:          broker,
			SessionFilePath: filepath.Join(t.TempDir(), UserSessionFileName),
			ProtectSecret:   testProtect,
			UnprotectSecret: testUnprotect,
			Now:             func() time.Time { return now },
			SilentTimeout:   3 * time.Second,
			OpenSilentWebView: func(_ context.Context, authorizeURL string) (func(), error) {
				u, _ := url.Parse(authorizeURL)
				gotPromptNone = u.Query().Get("prompt") == "none"
				broker.mu.Lock()
				req := broker.startCalls[len(broker.startCalls)-1]
				broker.mu.Unlock()
				go func() {
					_, _ = sendCallbackGET(t, fmt.Sprintf("%s?code=silent_code&state=%s", req.RedirectURI, url.QueryEscape(req.State)))
				}()
				return nil, nil
			},
		})

		st, err := svc.TryTransparentLogin(context.Background())
		if err != nil {
			t.Fatalf("TryTransparentLogin: %v", err)
		}
		if !gotPromptNone {
			t.Fatal("expected prompt=none on silent WebView2 URL")
		}
		if st.Status != StatusAuthenticated || st.User == nil || st.User.ID != "cu-silent" {
			t.Fatalf("expected silent SSO authenticated state, got %+v", st)
		}
		if broker.adAssertCalls != 0 {
			t.Fatalf("ad_agent_asserted must NOT be called when OIDC succeeds, got %d", broker.adAssertCalls)
		}
	})

	t.Run("2_federated_idp_configured_never_falls_back_to_ad_assert", func(t *testing.T) {
		broker := &fakeBroker{
			policy: PortalPolicy{
				ClientPortalEnabled:     true,
				AgentSilentSsoEnabled:   true,
				AdAgentAssertionEnabled: true, // enabled in policy, MUST be ignored when IdP exists!
				JoinState:               platform.JoinStateDomainJoined,
				Providers: []PolicyProvider{
					{ID: "keycloak", ProviderType: "oidc", DisplayName: "Keycloak", IsDefault: true},
				},
			},
		}

		svc := NewService(Options{
			Broker:          broker,
			SessionFilePath: filepath.Join(t.TempDir(), UserSessionFileName),
			ProtectSecret:   testProtect,
			UnprotectSecret: testUnprotect,
			SilentTimeout:   500 * time.Millisecond,
			OpenSilentWebView: func(context.Context, string) (func(), error) {
				return nil, ErrSilentSSOInternal
			},
		})

		st, err := svc.TryTransparentLogin(context.Background())
		if err != nil {
			t.Fatalf("expected nil error on silent fallback to manual login, got %v", err)
		}
		if st.Status != StatusUnauthenticated || st.User != nil {
			t.Fatalf("expected StatusUnauthenticated, got %+v", st)
		}
		if st.CanAdAssert {
			t.Fatal("CanAdAssert must be false when cryptographic IdP providers are configured")
		}
		if broker.adAssertCalls != 0 {
			t.Fatalf("Guard 2 violated: ad_agent_asserted called (%d) even though federated IdP is configured", broker.adAssertCalls)
		}
	})

	t.Run("3_ad_agent_asserted_used_only_when_no_idp_providers", func(t *testing.T) {
		broker := &fakeBroker{
			policy: PortalPolicy{
				ClientPortalEnabled:     true,
				AdAgentAssertionEnabled: true,
				JoinState:               platform.JoinStateDomainJoined,
				Providers:               []PolicyProvider{},
			},
			adAssertResp: TokenResponse{
				AccessToken:  "eyJ.ad",
				RefreshToken: "rt.ad",
				ExpiresAt:    now.Add(12 * time.Hour).Format(time.RFC3339),
				ClientUser:   ClientUser{ID: "cu-ad", ClientID: "c1", AuthMethod: "ad_agent_asserted", AMR: []string{"ad_agent_asserted"}},
			},
		}
		svc := NewService(Options{
			Broker:          broker,
			SessionFilePath: filepath.Join(t.TempDir(), UserSessionFileName),
			ProtectSecret:   testProtect,
			UnprotectSecret: testUnprotect,
			Now:             func() time.Time { return now },
		})

		st, err := svc.TryTransparentLogin(context.Background())
		if err != nil {
			t.Fatalf("TryTransparentLogin: %v", err)
		}
		if st.Status != StatusAuthenticated || st.User == nil || st.User.AuthMethod != "ad_agent_asserted" {
			t.Fatalf("expected ad_agent_asserted session, got %+v", st)
		}
		if broker.adAssertCalls != 1 {
			t.Fatalf("expected 1 AdAssert call, got %d", broker.adAssertCalls)
		}
	})

	t.Run("4_machine_fallback_when_workgroup_or_no_sso", func(t *testing.T) {
		broker := &fakeBroker{
			policy: PortalPolicy{
				ClientPortalEnabled:     true,
				AdAgentAssertionEnabled: true,
				JoinState:               platform.JoinStateWorkgroup,
				Providers:               []PolicyProvider{},
			},
		}
		svc := NewService(Options{
			Broker:          broker,
			SessionFilePath: filepath.Join(t.TempDir(), UserSessionFileName),
		})
		st, err := svc.TryTransparentLogin(context.Background())
		if err != nil {
			t.Fatalf("TryTransparentLogin: %v", err)
		}
		if st.Status != StatusUnauthenticated || st.User != nil {
			t.Fatalf("expected machine fallback (StatusUnauthenticated), got %+v", st)
		}
		if broker.adAssertCalls != 0 {
			t.Fatalf("AdAssert must not run on Workgroup, got %d", broker.adAssertCalls)
		}
	})
}

func TestAutoRefresh_SwitchUser_And_Logout(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), UserSessionFileName)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	curNow := now
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return curNow
	}

	userA := ClientUser{ID: "cu-a", ClientID: "c1", Email: "a@corp.local", FullName: "User A", AuthMethod: "oidc"}
	userB := ClientUser{ID: "cu-b", ClientID: "c1", Email: "b@corp.local", FullName: "User B", AuthMethod: "oidc"}

	broker := &fakeBroker{
		policy: PortalPolicy{
			ClientPortalEnabled: true,
			Providers:           []PolicyProvider{{ID: "p1", ProviderType: "oidc", IsDefault: true}},
		},
	}
	var refreshCount atomic.Int32
	broker.refreshHook = func(_ int, rt string) (TokenResponse, error) {
		n := refreshCount.Add(1)
		return TokenResponse{
			AccessToken:  fmt.Sprintf("eyJ.a.refreshed.%d", n),
			RefreshToken: fmt.Sprintf("rt.a.%d", n),
			ExpiresAt:    nowFn().Add(15 * time.Minute).Format(time.RFC3339),
			ClientUser:   userA,
		}, nil
	}

	var sawSelectAccount atomic.Bool
	svc := NewService(Options{
		Broker:             broker,
		SessionFilePath:    sessionPath,
		ProtectSecret:      testProtect,
		UnprotectSecret:    testUnprotect,
		Now:                nowFn,
		RefreshLeeway:      2 * time.Minute,
		InteractiveTimeout: 3 * time.Second,
		OpenBrowser: func(authorizeURL string) error {
			u, _ := url.Parse(authorizeURL)
			if u.Query().Get("prompt") == "select_account" {
				sawSelectAccount.Store(true)
			}
			broker.mu.Lock()
			req := broker.startCalls[len(broker.startCalls)-1]
			broker.mu.Unlock()
			go func() {
				_, _ = sendCallbackGET(t, fmt.Sprintf("%s?code=switch_code&state=%s", req.RedirectURI, url.QueryEscape(req.State)))
			}()
			return nil
		},
	})

	// Seed User A expiring inside refreshLeeway (60s left < 2m leeway).
	if _, err := svc.applyTokenResponse(TokenResponse{
		AccessToken:  "eyJ.a.initial",
		RefreshToken: "rt.a.0",
		ExpiresAt:    now.Add(60 * time.Second).Format(time.RFC3339),
		ClientUser:   userA,
	}); err != nil {
		t.Fatalf("applyTokenResponse: %v", err)
	}

	// Concurrent ActiveToken calls must serialize through refreshMu (single rotation).
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, uid, ok := svc.ActiveToken(context.Background())
			if !ok || uid != "cu-a" || !strings.HasPrefix(tok, "eyJ.a.refreshed.") {
				t.Errorf("unexpected ActiveToken result: ok=%v uid=%q tok=%q", ok, uid, tok)
			}
		}()
	}
	wg.Wait()
	if got := refreshCount.Load(); got != 1 {
		t.Fatalf("expected singleflight RefreshNow to invoke broker once, got %d", got)
	}

	// SwitchUser logs out User A and logs in User B with prompt=select_account.
	broker.exchangeResp = TokenResponse{
		AccessToken:  "eyJ.b.access",
		RefreshToken: "rt.b.0",
		ExpiresAt:    now.Add(15 * time.Minute).Format(time.RFC3339),
		ClientUser:   userB,
	}
	st, err := svc.SwitchUser(context.Background(), "")
	if err != nil {
		t.Fatalf("SwitchUser: %v", err)
	}
	if !sawSelectAccount.Load() {
		t.Fatal("expected SwitchUser to append prompt=select_account")
	}
	if st.Status != StatusAuthenticated || st.User == nil || st.User.ID != "cu-b" {
		t.Fatalf("expected User B after SwitchUser, got %+v", st)
	}
	if len(broker.logoutCalls) != 1 || broker.logoutCalls[0].refresh != "rt.a.1" {
		t.Fatalf("expected SwitchUser to revoke User A session, got %+v", broker.logoutCalls)
	}

	// Logout clears memory & removes user_session.dat.
	if err := svc.Logout(context.Background()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if st := svc.State(); st.Status != StatusUnauthenticated || st.User != nil {
		t.Fatalf("expected StatusUnauthenticated after Logout, got %+v", st)
	}
	if _, _, ok := svc.ActiveToken(context.Background()); ok {
		t.Fatal("ActiveToken must return ok=false after Logout")
	}
	if _, err := os.Stat(sessionPath); !os.IsNotExist(err) {
		t.Fatalf("user_session.dat must be deleted on Logout, stat err=%v", err)
	}
	if len(broker.logoutCalls) != 2 || broker.logoutCalls[1].refresh != "rt.b.0" {
		t.Fatalf("expected second LogoutSSO call for User B, got %+v", broker.logoutCalls)
	}

	// StartAutoRefresh respects context cancellation cleanly without race.
	autoCtx, cancelAuto := context.WithCancel(context.Background())
	svc.StartAutoRefresh(autoCtx)
	cancelAuto()
}
