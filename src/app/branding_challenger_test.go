package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/agentconfig"
	"discovery/app/core/remotesession"
	"discovery/app/core/tlsutil"
)

func TestBrandingCache_ChallengerRejectsUnsafeRedirectsFromHTTPS(t *testing.T) {
	prevInsecure := tlsutil.ConfigAllowInsecureTLS()
	tlsutil.SetConfigAllowInsecureTLS(true)
	t.Cleanup(func() {
		tlsutil.SetConfigAllowInsecureTLS(prevInsecure)
	})

	for _, target := range []string{
		"file:///C:/Windows/win.ini",
		"javascript:alert(1)",
	} {
		redirectTarget := target
		t.Run(redirectTarget, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", redirectTarget)
				w.WriteHeader(http.StatusFound)
			}))
			defer srv.Close()

			_, _, _, err := downloadBrandingAsset(context.Background(), srv.URL+"/logo.png")
			if err == nil {
				t.Fatalf("expected redirect to %q to be rejected, got nil error", redirectTarget)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "redirect") &&
				!strings.Contains(strings.ToLower(err.Error()), "scheme") {
				t.Fatalf("expected redirect/scheme rejection error, got: %v", err)
			}
		})
	}
}

func TestBrandingCache_ChallengerRejectsOversizedStreamingBodyWithoutReadingFullStream(t *testing.T) {
	const totalStreamBytes = 16 * 1024 * 1024 // 16 MiB
	const chunkSize = 64 * 1024
	var bytesWritten atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)

		chunk := make([]byte, chunkSize)
		copy(chunk, samplePNGBytes())
		for sent := 0; sent < totalStreamBytes; sent += chunkSize {
			n, err := w.Write(chunk)
			bytesWritten.Add(int64(n))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	_, _, _, err := downloadBrandingAsset(context.Background(), srv.URL+"/stream.png")
	if err == nil {
		t.Fatal("expected streaming >1 MiB body to be rejected")
	}
	if !strings.Contains(err.Error(), "excede limite") {
		t.Fatalf("expected size limit error, got: %v", err)
	}
	// Verify client aborted reading before consuming the full 16 MiB stream.
	if written := bytesWritten.Load(); written >= totalStreamBytes {
		t.Fatalf("expected bounded read below %d bytes, handler wrote %d bytes", totalStreamBytes, written)
	}
}

func TestBrandingCache_ChallengerNonServiceModeNeverCreatesCacheDirOnApply(t *testing.T) {
	var httpHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		_, _ = w.Write(samplePNGBytes())
	}))
	defer srv.Close()

	companion := newBrandingTestServiceApp(t, false)
	companion.applyBrandingFromAgentConfig(agentconfig.AgentBrandingConfig{
		ApplicationName: "CompanionBrand",
		PrimaryColor:    "#123456",
		LogoLightURL:    srv.URL + "/light.png",
		LogoDarkURL:     srv.URL + "/dark.png",
		LogoURL:         srv.URL + "/logo.png",
	})

	// Give any hypothetical stray goroutine a brief window, then assert neither dir nor HTTP hit occurred.
	time.Sleep(30 * time.Millisecond)

	if _, err := os.Stat(brandingCacheDir()); !os.IsNotExist(err) {
		t.Fatalf("non-ServiceMode must NEVER create branding-cache dir on disk, stat err=%v", err)
	}
	if hits := httpHits.Load(); hits != 0 {
		t.Fatalf("non-ServiceMode must NEVER perform HTTP downloads, got %d hits", hits)
	}
	got := companion.GetAgentBranding()
	if got.ApplicationName != "CompanionBrand" || got.PrimaryColor != "#123456" {
		t.Fatalf("expected in-memory branding updated without disk cache, got %+v", got)
	}
}

func TestTrayTooltip_ChallengerSessionPluralizationAndOffline(t *testing.T) {
	tray := &stubSystemTray{}
	a := &App{
		ipcClient:  &IPCClient{},
		systemTray: tray,
	}
	a.AgentConfig.BrandingSettings = agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme RMM",
	}
	a.trayReady.Store(true)

	// Offline
	a.activeRemoteSessions.Store(0)
	a.updateTrayTooltip()
	if tray.tooltip != "Acme RMM - Offline" {
		t.Fatalf("offline tooltip = %q, want %q", tray.tooltip, "Acme RMM - Offline")
	}

	// 1 active remote session
	a.activeRemoteSessions.Store(1)
	a.updateTrayTooltip()
	if tray.tooltip != "Acme RMM - 1 sessão remota ativa" {
		t.Fatalf("1-session tooltip = %q, want %q", tray.tooltip, "Acme RMM - 1 sessão remota ativa")
	}

	// 3 active remote sessions
	a.activeRemoteSessions.Store(3)
	a.updateTrayTooltip()
	if tray.tooltip != "Acme RMM - 3 sessões remotas ativas" {
		t.Fatalf("3-session tooltip = %q, want %q", tray.tooltip, "Acme RMM - 3 sessões remotas ativas")
	}
}

func TestRemoteSession_ChallengerParseConsentConfigBrandNameAndWorkerHints(t *testing.T) {
	// 1. Nested consent.brandName takes precedence and trims whitespace.
	cfgNested := remotesession.ParseConsentConfig(map[string]any{
		"brandName": "TopLevelBrand",
		"consent": map[string]any{
			"required":  true,
			"mode":      "prompt",
			"brandName": "  Nested Brand Corp  ",
			"operator":  "Ana",
		},
	})
	if cfgNested == nil {
		t.Fatal("expected non-nil ConsentConfig")
	}
	if cfgNested.BrandName != "Nested Brand Corp" {
		t.Fatalf("ConsentConfig.BrandName = %q, want %q", cfgNested.BrandName, "Nested Brand Corp")
	}
	if req := cfgNested.PromptRequest("sess-1"); req.BrandName != "Nested Brand Corp" {
		t.Fatalf("PromptRequest.BrandName = %q, want %q", req.BrandName, "Nested Brand Corp")
	}

	// 2. Fallback to top-level payload["brandName"] when consent.brandName is absent/empty.
	cfgFallback := remotesession.ParseConsentConfig(map[string]any{
		"brandName": "  Worker Injected Brand  ",
		"consent": map[string]any{
			"required":  true,
			"brandName": "   ",
		},
	})
	if cfgFallback == nil {
		t.Fatal("expected non-nil ConsentConfig on fallback")
	}
	if cfgFallback.BrandName != "Worker Injected Brand" {
		t.Fatalf("fallback ConsentConfig.BrandName = %q, want %q", cfgFallback.BrandName, "Worker Injected Brand")
	}

	// 3. injectWorkerRuntimeHints injects brandName and mergeWorkerAgentConfigFromPayload applies it.
	svcApp := newBrandingTestServiceApp(t, true)
	svcApp.AgentConfig.BrandingSettings = agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme RMM",
		CompanyName:     "Acme Managed IT",
	}
	payload := map[string]any{"sessionId": "sess-2"}
	injectWorkerRuntimeHints(svcApp, payload)
	if got, _ := payload["brandName"].(string); got != "Acme Managed IT" {
		t.Fatalf("injected payload[brandName] = %q, want %q", got, "Acme Managed IT")
	}

	prevBrand := effectiveRemoteConsentBrand()
	t.Cleanup(func() { configureRemoteConsentBrand(prevBrand) })

	_ = mergeWorkerAgentConfigFromPayload(WorkerAgentConfig{}, payload)
	if got := effectiveRemoteConsentBrand(); got != "Acme Managed IT" {
		t.Fatalf("effectiveRemoteConsentBrand = %q, want %q", got, "Acme Managed IT")
	}
}
