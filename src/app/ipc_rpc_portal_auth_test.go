package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"discovery/app/core/platform"
	"discovery/app/debug"
	"discovery/app/logs"
)

const testMachineAuthToken = "mdz_machine_secret_token_do_not_leak"

func newPortalRPCTestApp(t *testing.T, apiHost string) *App {
	t.Helper()
	dbg := debug.NewService(debug.Options{
		ConfigPaths: func() []string { return nil },
	})
	dbg.AdoptExternalConfig(debug.Config{
		ApiScheme:   "http",
		ApiInsecure: true,
		ApiServer:   apiHost,
		AuthToken:   testMachineAuthToken,
		AgentID:     "11111111-1111-4111-8111-111111111111",
	})
	a := &App{
		ctx:      context.Background(),
		DebugSvc: dbg,
	}
	a.Logs.Buffer = logs.New()
	return a
}

func TestPortalIPCMutatingClassificationAndAdminGate(t *testing.T) {
	mutating := []string{
		"portal:ssoStart",
		"portal:ssoExchange",
		"portal:ssoRefresh",
		"portal:ssoLogout",
		"portal:adAssert",
		"supportchat:reset",
	}
	for _, method := range mutating {
		if !isIPCMutatingMethod(method) {
			t.Fatalf("%q must be classified as mutating", method)
		}
		if !ipcMethodRequiresAdmin(method) || !ipcRequestRequiresAdmin(method, nil) {
			t.Fatalf("%q must require admin pipe/auth", method)
		}
		// Dispatch without admin auth context must fail closed with ipc_unauthorized.
		a := &App{}
		resp := a.handleIPCRequest(context.Background(), map[string]any{"method": method})
		if resp["ok"] != false || resp["code"] != "ipc_unauthorized" {
			t.Fatalf("%s without ipcAuth context must fail with ipc_unauthorized, got %+v", method, resp)
		}
	}

	if isIPCMutatingMethod("portal:getPolicy") {
		t.Fatal("portal:getPolicy must be classified as read-only")
	}
	if ipcMethodRequiresAdmin("portal:getPolicy") || ipcRequestRequiresAdmin("portal:getPolicy", nil) {
		t.Fatal("portal:getPolicy must NOT require admin pipe")
	}
}

func TestPortalADAssert_IgnoresSpoofedPayloadAndUsesSessionTokenOnly(t *testing.T) {
	origResolve := portalResolveSessionUserFn
	origJoin := portalGetDeviceJoinInfoFn
	t.Cleanup(func() {
		portalResolveSessionUserFn = origResolve
		portalGetDeviceJoinInfoFn = origJoin
	})

	var mu sync.Mutex
	var capturedBody map[string]any
	var sawMachineBearer bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agent-auth/me/portal-auth/ad-assert" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		sawMachineBearer = r.Header.Get("Authorization") == "Bearer "+testMachineAuthToken
		_ = json.Unmarshal(raw, &capturedBody)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"accessToken": "eyJ.ad.user",
			"refreshToken": "rt.ad.user",
			"expiresAt": "2026-12-22T00:00:00Z",
			"clientUser": {
				"id": "cu-real",
				"clientId": "client-1",
				"email": "real.user@corp.local",
				"fullName": "Real User",
				"authMethod": "ad_agent_asserted",
				"amr": ["ad_agent_asserted"]
			}
		}`))
	}))
	t.Cleanup(srv.Close)

	var queriedSessionID uint32
	portalResolveSessionUserFn = func(sessionID uint32) (platform.WindowsSessionIdentity, error) {
		queriedSessionID = sessionID
		return platform.WindowsSessionIdentity{
			SessionID:   sessionID,
			SID:         "S-1-5-21-1000-2000-3000-1001",
			Domain:      "CORP",
			SamAccount:  "ruser",
			UPN:         "real.user@corp.local",
			DisplayName: "Real User",
			IsSystem:    false,
			IsLocal:     false,
		}, nil
	}
	portalGetDeviceJoinInfoFn = func() platform.DeviceJoinInfo {
		return platform.DeviceJoinInfo{JoinState: platform.JoinStateDomainJoined, DomainName: "corp.local"}
	}

	app := newPortalRPCTestApp(t, strings.TrimPrefix(srv.URL, "http://"))
	ctx := withIPCAuth(context.Background(), ipcRequestAuth{
		ConnKey:   "conn-1",
		SID:       "S-1-5-21-1000-2000-3000-1001",
		PID:       4242,
		SessionID: 7,
		Admin:     true,
	})

	// Attacker tries every possible spoofing field name in the IPC payload.
	spoofPayload := map[string]any{
		"method":        "portal:adAssert",
		"sid":           "S-1-5-21-9999-9999-9999-500",
		"windowsSid":    "S-1-5-21-9999-9999-9999-500",
		"upn":           "ceo@corp.local",
		"windowsUpn":    "ceo@corp.local",
		"domain":        "EVIL",
		"windowsDomain": "EVIL",
		"samAccount":    "Administrator",
		"displayName":   "Spoofed Admin",
		"joinState":     "HybridJoined",
	}

	resp := app.handleIPCRequest(ctx, spoofPayload)
	if resp["ok"] != true {
		t.Fatalf("expected ok=true for valid session AD assert, got %+v", resp)
	}
	if queriedSessionID != 7 {
		t.Fatalf("expected WTSQueryUserToken resolver to receive SessionID=7, got %d", queriedSessionID)
	}

	mu.Lock()
	defer mu.Unlock()
	if !sawMachineBearer {
		t.Fatal("expected service-to-API request to carry machine authToken internally")
	}
	if capturedBody["windowsSid"] != "S-1-5-21-1000-2000-3000-1001" ||
		capturedBody["upn"] != "real.user@corp.local" ||
		capturedBody["domain"] != "CORP" ||
		capturedBody["samAccount"] != "ruser" ||
		capturedBody["displayName"] != "Real User" ||
		capturedBody["joinState"] != platform.JoinStateDomainJoined {
		t.Fatalf("AD assert body did not come exclusively from WTSQueryUserToken/DeviceJoin: %+v", capturedBody)
	}
	if _, hasOldDomain := capturedBody["windowsDomain"]; hasOldDomain {
		t.Fatalf("AD assert body must not send legacy windowsDomain key: %+v", capturedBody)
	}
	if _, hasOldUpn := capturedBody["windowsUpn"]; hasOldUpn {
		t.Fatalf("AD assert body must not send legacy windowsUpn key: %+v", capturedBody)
	}

	serialized, _ := json.Marshal(resp)
	if strings.Contains(string(serialized), testMachineAuthToken) {
		t.Fatalf("portal:adAssert leaked machine authToken in RPC response: %s", string(serialized))
	}
}

func TestPortalADAssert_SecurityGuards(t *testing.T) {
	origResolve := portalResolveSessionUserFn
	origJoin := portalGetDeviceJoinInfoFn
	t.Cleanup(func() {
		portalResolveSessionUserFn = origResolve
		portalGetDeviceJoinInfoFn = origJoin
	})

	cases := []struct {
		name     string
		auth     ipcRequestAuth
		resolve  platform.WindowsSessionIdentity
		join     platform.DeviceJoinInfo
		wantCode string
	}{
		{
			name:     "session_0_rejected",
			auth:     ipcRequestAuth{Admin: true, SessionID: 0, SID: "S-1-5-21-1-1001"},
			wantCode: "ad_invalid_session",
		},
		{
			name:     "system_sid_rejected",
			auth:     ipcRequestAuth{Admin: true, SessionID: 2, SID: "S-1-5-18"},
			resolve:  platform.WindowsSessionIdentity{SessionID: 2, SID: "S-1-5-18", IsSystem: true},
			join:     platform.DeviceJoinInfo{JoinState: platform.JoinStateDomainJoined},
			wantCode: "ad_system_sid_rejected",
		},
		{
			name:     "pipe_sid_mismatch_rejected",
			auth:     ipcRequestAuth{Admin: true, SessionID: 2, SID: "S-1-5-21-1-1001"},
			resolve:  platform.WindowsSessionIdentity{SessionID: 2, SID: "S-1-5-21-1-2002", Domain: "CORP", SamAccount: "other"},
			join:     platform.DeviceJoinInfo{JoinState: platform.JoinStateDomainJoined},
			wantCode: "ad_sid_mismatch",
		},
		{
			name:     "local_account_rejected",
			auth:     ipcRequestAuth{Admin: true, SessionID: 2, SID: "S-1-5-21-1-1001"},
			resolve:  platform.WindowsSessionIdentity{SessionID: 2, SID: "S-1-5-21-1-1001", Domain: "PC01", SamAccount: "localuser", IsLocal: true},
			join:     platform.DeviceJoinInfo{JoinState: platform.JoinStateDomainJoined},
			wantCode: "ad_local_account_rejected",
		},
		{
			name:     "workgroup_rejected",
			auth:     ipcRequestAuth{Admin: true, SessionID: 2, SID: "S-1-5-21-1-1001"},
			resolve:  platform.WindowsSessionIdentity{SessionID: 2, SID: "S-1-5-21-1-1001", Domain: "CORP", SamAccount: "u"},
			join:     platform.DeviceJoinInfo{JoinState: platform.JoinStateWorkgroup},
			wantCode: "ad_workgroup_rejected",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			portalResolveSessionUserFn = func(uint32) (platform.WindowsSessionIdentity, error) {
				return tc.resolve, nil
			}
			portalGetDeviceJoinInfoFn = func() platform.DeviceJoinInfo {
				return tc.join
			}
			a := &App{}
			ctx := withIPCAuth(context.Background(), tc.auth)
			resp := a.handleIPCRequest(ctx, map[string]any{"method": "portal:adAssert"})
			if resp["ok"] != false || resp["code"] != tc.wantCode {
				t.Fatalf("expected ok=false code=%q, got %+v", tc.wantCode, resp)
			}
		})
	}
}

func TestPortalRPCs_NeverExposeMachineAuthToken(t *testing.T) {
	origResolve := portalResolveSessionUserFn
	origCurrent := portalResolveCurrentUserFn
	origJoin := portalGetDeviceJoinInfoFn
	t.Cleanup(func() {
		portalResolveSessionUserFn = origResolve
		portalResolveCurrentUserFn = origCurrent
		portalGetDeviceJoinInfoFn = origJoin
	})

	portalResolveSessionUserFn = func(sessionID uint32) (platform.WindowsSessionIdentity, error) {
		return platform.WindowsSessionIdentity{
			SessionID:   sessionID,
			SID:         "S-1-5-21-1000-2000-3000-1001",
			Domain:      "CORP",
			SamAccount:  "alice",
			UPN:         "alice@corp.local",
			DisplayName: "Alice",
		}, nil
	}
	portalResolveCurrentUserFn = func() (platform.WindowsSessionIdentity, error) {
		return platform.WindowsSessionIdentity{}, nil
	}
	portalGetDeviceJoinInfoFn = func() platform.DeviceJoinInfo {
		return platform.DeviceJoinInfo{JoinState: platform.JoinStateHybridJoined}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testMachineAuthToken {
			http.Error(w, "missing machine token", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/agent-auth/me/portal-auth/policy":
			_, _ = w.Write([]byte(`{"clientPortalEnabled":true,"agentUserAuthMode":"optional","providers":[{"id":"p1","providerType":"oidc","displayName":"Entra","isDefault":true}]}`))
		case "/api/v1/agent-auth/me/portal-auth/start":
			_, _ = w.Write([]byte(`{"brokerAuthorizeUrl":"https://api.example.test/api/v1/portal-auth/agent/authorize?tx=tx-1","txId":"tx-1"}`))
		case "/api/v1/agent-auth/me/portal-auth/exchange", "/api/v1/agent-auth/me/portal-auth/refresh":
			_, _ = w.Write([]byte(`{"accessToken":"eyJ.u","refreshToken":"rt.u","expiresAt":"2026-12-22T00:00:00Z","clientUser":{"id":"cu-1","clientId":"c-1","email":"alice@corp.local","fullName":"Alice","authMethod":"oidc"}}`))
		case "/api/v1/agent-auth/me/portal-auth/logout":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	app := newPortalRPCTestApp(t, strings.TrimPrefix(srv.URL, "http://"))
	adminCtx := withIPCAuth(context.Background(), ipcRequestAuth{
		ConnKey:   "conn-1",
		SID:       "S-1-5-21-1000-2000-3000-1001",
		PID:       100,
		SessionID: 3,
		Admin:     true,
	})

	cases := []struct {
		name    string
		ctx     context.Context
		payload map[string]any
	}{
		{
			name:    "portal:getPolicy_readonly_pipe",
			ctx:     context.Background(), // read-only pipe works without admin context
			payload: map[string]any{"method": "portal:getPolicy"},
		},
		{
			name: "portal:ssoStart",
			ctx:  adminCtx,
			payload: map[string]any{
				"method":              "portal:ssoStart",
				"providerId":          "p1",
				"redirectUri":         "http://127.0.0.1:51234/callback",
				"codeChallenge":       "challenge123",
				"codeChallengeMethod": "S256",
				"state":               "st-1",
			},
		},
		{
			name: "portal:ssoExchange",
			ctx:  adminCtx,
			payload: map[string]any{
				"method":       "portal:ssoExchange",
				"code":         "broker-code",
				"codeVerifier": "verifier-123",
			},
		},
		{
			name: "portal:ssoRefresh",
			ctx:  adminCtx,
			payload: map[string]any{
				"method":       "portal:ssoRefresh",
				"refreshToken": "rt.u",
			},
		},
		{
			name: "portal:ssoLogout",
			ctx:  adminCtx,
			payload: map[string]any{
				"method":       "portal:ssoLogout",
				"accessToken":  "eyJ.u",
				"refreshToken": "rt.u",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := app.handleIPCRequest(tc.ctx, tc.payload)
			if resp["ok"] != true {
				t.Fatalf("%s failed: %+v", tc.name, resp)
			}
			raw, err := json.Marshal(resp)
			if err != nil {
				t.Fatalf("marshal response: %v", err)
			}
			if strings.Contains(string(raw), testMachineAuthToken) {
				t.Fatalf("%s exposed machine authToken in IPC response: %s", tc.name, string(raw))
			}
		})
	}
}
