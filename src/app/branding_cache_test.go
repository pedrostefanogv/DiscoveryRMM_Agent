package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/agentconfig"
	"discovery/app/coreagent"
	"discovery/app/logs"
)

func newBrandingTestServiceApp(t *testing.T, serviceMode bool) *App {
	t.Helper()
	tmpDir := t.TempDir()
	prevOverride := agentDataDirOverride
	agentDataDirOverride = tmpDir
	t.Cleanup(func() {
		agentDataDirOverride = prevOverride
	})

	a := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{
				ServiceMode: serviceMode,
			},
		},
	}
	a.Logs.Buffer = logs.New()
	if !serviceMode {
		a.ipcClient = &IPCClient{}
	}
	return a
}

func samplePNGBytes() []byte {
	// 8-byte PNG signature + minimal IHDR-like chunk bytes
	return append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, []byte("mockpngpayload")...)
}

func sampleJPEGBytes() []byte {
	return []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
}

func sampleWebPBytes() []byte {
	return []byte{'R', 'I', 'F', 'F', 0x18, 0x00, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
}

func TestBrandingSyncAssets_DownloadsAndRestoresOfflineCache(t *testing.T) {
	pngData := samplePNGBytes()
	jpgData := sampleJPEGBytes()
	webpData := sampleWebPBytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/light":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(pngData)
		case "/dark":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(jpgData)
		case "/main":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(webpData)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svcApp := newBrandingTestServiceApp(t, true)
	cfg := agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme RMM",
		PrimaryColor:    "#123456",
		SecondaryColor:  "#abcdef",
		CompanyName:     "Acme Corp",
		CompanyWebsite:  "https://acme.example.com",
		SupportEmail:    "suporte@acme.example.com",
		LogoLightURL:    srv.URL + "/light",
		LogoDarkURL:     srv.URL + "/dark",
		LogoURL:         srv.URL + "/main",
	}

	svcApp.syncBrandingAssets(context.Background(), cfg)

	payload := svcApp.GetAgentBranding()
	if payload.ApplicationName != "Acme RMM" {
		t.Fatalf("ApplicationName = %q, want %q", payload.ApplicationName, "Acme RMM")
	}
	if !strings.HasPrefix(payload.LogoLightDataURL, "data:image/png;base64,") {
		t.Fatalf("LogoLightDataURL = %q, want png data URI", payload.LogoLightDataURL)
	}
	if !strings.HasPrefix(payload.LogoDarkDataURL, "data:image/jpeg;base64,") {
		t.Fatalf("LogoDarkDataURL = %q, want jpeg data URI", payload.LogoDarkDataURL)
	}
	if !strings.HasPrefix(payload.LogoDataURL, "data:image/webp;base64,") {
		t.Fatalf("LogoDataURL = %q, want webp data URI", payload.LogoDataURL)
	}

	cacheDir := brandingCacheDir()
	for _, fname := range []string{"manifest.json", "logo-light.png", "logo-dark.jpg", "logo.webp"} {
		if _, err := os.Stat(filepath.Join(cacheDir, fname)); err != nil {
			t.Fatalf("expected cached file %s: %v", fname, err)
		}
	}

	// Simulate fresh service startup reading manifest.json + assets from disk without HTTP.
	srv.Close()
	restarted := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{
				ServiceMode: true,
			},
		},
	}
	restarted.Logs.Buffer = logs.New()
	offlinePayload := restarted.GetAgentBranding()
	if offlinePayload.ApplicationName != "Acme RMM" ||
		offlinePayload.LogoLightDataURL != payload.LogoLightDataURL ||
		offlinePayload.LogoDarkDataURL != payload.LogoDarkDataURL ||
		offlinePayload.LogoDataURL != payload.LogoDataURL {
		t.Fatalf("offline disk reload mismatch: got %+v, want %+v", offlinePayload, payload)
	}
}

func TestBrandingSyncAssets_RejectsSVGHTMLAndOversized(t *testing.T) {
	oversized := append(samplePNGBytes(), bytes.Repeat([]byte{'A'}, maxBrandingAssetBytes+128)...)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>not an image</body></html>`))
		case "/big":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(oversized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svcApp := newBrandingTestServiceApp(t, true)
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme RMM",
		LogoLightURL:    srv.URL + "/svg",
		LogoDarkURL:     srv.URL + "/html",
		LogoURL:         srv.URL + "/big",
	})

	payload := svcApp.GetAgentBranding()
	if payload.LogoLightDataURL != "" || payload.LogoDarkDataURL != "" || payload.LogoDataURL != "" {
		t.Fatalf("expected all unsafe/oversized assets to be rejected, got %+v", payload)
	}

	entries, err := os.ReadDir(brandingCacheDir())
	if err != nil {
		t.Fatalf("ReadDir cache: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != brandingManifestFileName {
			t.Fatalf("unexpected cached image file %q after rejected downloads", entry.Name())
		}
	}
}

func TestBrandingSyncAssets_CleansStaleFilesOnFormatChangeAndClear(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/logo.png":
			_, _ = w.Write(samplePNGBytes())
		case "/logo.webp":
			_, _ = w.Write(sampleWebPBytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svcApp := newBrandingTestServiceApp(t, true)
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme",
		LogoLightURL:    srv.URL + "/logo.png",
	})
	cacheDir := brandingCacheDir()
	if _, err := os.Stat(filepath.Join(cacheDir, "logo-light.png")); err != nil {
		t.Fatalf("expected logo-light.png: %v", err)
	}

	// Update slot to WebP -> old .png must be removed.
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme",
		LogoLightURL:    srv.URL + "/logo.webp",
	})
	if _, err := os.Stat(filepath.Join(cacheDir, "logo-light.webp")); err != nil {
		t.Fatalf("expected logo-light.webp: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "logo-light.png")); !os.IsNotExist(err) {
		t.Fatalf("expected stale logo-light.png to be deleted, err=%v", err)
	}

	// Clear slot -> .webp must be removed and DataURL cleared.
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme",
		LogoLightURL:    "",
	})
	if _, err := os.Stat(filepath.Join(cacheDir, "logo-light.webp")); !os.IsNotExist(err) {
		t.Fatalf("expected cleared logo-light.webp to be deleted, err=%v", err)
	}
	if got := svcApp.GetAgentBranding().LogoLightDataURL; got != "" {
		t.Fatalf("expected empty LogoLightDataURL after clear, got %q", got)
	}
}

func TestBrandingResolveAssetURL(t *testing.T) {
	base := resolveBrandingAPIBase("https", "rmm.example.com")
	if base != "https://rmm.example.com" {
		t.Fatalf("resolveBrandingAPIBase = %q", base)
	}

	got, err := resolveBrandingAssetURL(base, "/api/v1/public/branding/assets/logo-light?v=abc123")
	if err != nil {
		t.Fatalf("unexpected error for relative branding asset: %v", err)
	}
	if got != "https://rmm.example.com/api/v1/public/branding/assets/logo-light?v=abc123" {
		t.Fatalf("resolved URL = %q", got)
	}

	for _, unsafe := range []string{
		"javascript:alert(1)",
		"file:///C:/Windows/win.ini",
		"//evil.com/logo.png",
		`\\evil\share\logo.png`,
		"/api/v1/public/branding/assets/../../etc",
		"/api/v1/public/branding/assets/logo-light/../secret",
		"/api/v1/public/branding/assets/org-1/arbitrary.png",
		"/api/v1/public/branding/assets/favicon?v=1&extra=2",
	} {
		if _, err := resolveBrandingAssetURL(base, unsafe); err == nil {
			t.Fatalf("expected error for unsafe URL %q", unsafe)
		}
	}
}

func TestBrandingPrivilegeBoundary_NonServiceModeNeverReadsDiskOrDownloadsHTTP(t *testing.T) {
	var httpHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		_, _ = w.Write(samplePNGBytes())
	}))
	defer srv.Close()

	// Pre-populate branding-cache on disk as if ServiceMode had written it.
	svcApp := newBrandingTestServiceApp(t, true)
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "ServiceBrand",
		PrimaryColor:    "#112233",
		LogoLightURL:    srv.URL + "/logo",
	})
	hitsBefore := httpHits.Load()
	if hitsBefore != 1 {
		t.Fatalf("expected 1 HTTP hit during service setup, got %d", hitsBefore)
	}

	// Companion UI sharing same GetDataDir() must NEVER read branding-cache from disk or call HTTP.
	companion := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{
				ServiceMode: false,
			},
		},
		ipcClient: &IPCClient{},
	}
	companion.Logs.Buffer = logs.New()

	got := companion.GetAgentBranding()
	if got.ApplicationName != defaultBrandAppName || got.LogoLightDataURL != "" {
		t.Fatalf("companion UI unexpectedly read disk branding cache: %+v", got)
	}

	companion.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "ShouldNotDownload",
		LogoLightURL:    srv.URL + "/should-not-fetch",
	})
	companion.loadBrandingCacheFromDisk()

	if httpHits.Load() != hitsBefore {
		t.Fatalf("companion UI performed %d unexpected HTTP downloads", httpHits.Load()-hitsBefore)
	}
	if gotAfter := companion.GetAgentBranding(); gotAfter.LogoLightDataURL != "" {
		t.Fatalf("companion UI loaded disk logo: %q", gotAfter.LogoLightDataURL)
	}
}

func TestBrandingIPC_GetAndCompanionHydration(t *testing.T) {
	svcApp := newBrandingTestServiceApp(t, true)
	svcApp.brandingMu.Lock()
	svcApp.brandingPayload = normalizeAgentBrandingPayload(AgentBrandingPayload{
		ApplicationName:  "Partner RMM",
		PrimaryColor:     "#2563eb",
		SecondaryColor:   "#f97316",
		CompanyName:      "Partner MSP",
		CompanyWebsite:   "https://partner.example.com",
		SupportEmail:     "help@partner.example.com",
		LogoLightDataURL: encodeBrandingDataURI("image/png", samplePNGBytes()),
	})
	svcApp.brandingReady = true
	svcApp.brandingDiskLoaded = true
	svcApp.brandingMu.Unlock()

	rawResp := svcApp.handleIPCRequest(context.Background(), map[string]any{
		"method": "branding:get",
	})
	if ok, _ := rawResp["ok"].(bool); !ok {
		t.Fatalf("handleIPCRequest(branding:get) not ok: %+v", rawResp)
	}
	dataMap, ok := rawResp["data"].(map[string]any)
	if !ok {
		t.Fatalf("expected data map, got %T", rawResp["data"])
	}
	rawBytes, err := json.Marshal(dataMap["branding"])
	if err != nil {
		t.Fatalf("json.Marshal response branding: %v", err)
	}

	var eventPayload map[string]any
	if err := json.Unmarshal(rawBytes, &eventPayload); err != nil {
		t.Fatalf("json.Unmarshal event payload: %v", err)
	}

	companion := newBrandingTestServiceApp(t, false)
	companion.handleCompanionBrandingEvent(eventPayload)

	got := companion.GetAgentBranding()
	if got.ApplicationName != "Partner RMM" || got.CompanyName != "Partner MSP" || got.PrimaryColor != "#2563eb" {
		t.Fatalf("companion hydrated branding mismatch: %+v", got)
	}
	if !strings.HasPrefix(got.LogoLightDataURL, "data:image/png;base64,") {
		t.Fatalf("companion hydrated LogoLightDataURL missing: %q", got.LogoLightDataURL)
	}
	if companion.effectiveBrandName() != "Partner RMM" {
		t.Fatalf("effectiveBrandName = %q, want Partner RMM", companion.effectiveBrandName())
	}
	if companion.effectiveBrandDisplayName() != "Partner MSP" {
		t.Fatalf("effectiveBrandDisplayName = %q, want Partner MSP", companion.effectiveBrandDisplayName())
	}
}

func TestBrandingSyncAssets_LegacyLogoURLPopulatesLogoDataURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/legacy.png" {
			_, _ = w.Write(samplePNGBytes())
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	svcApp := newBrandingTestServiceApp(t, true)
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "LegacyBrand",
		LogoURL:         srv.URL + "/legacy.png",
	})

	payload := svcApp.GetAgentBranding()
	if !strings.HasPrefix(payload.LogoDataURL, "data:image/png;base64,") {
		t.Fatalf("expected legacy LogoDataURL to be populated, got %q", payload.LogoDataURL)
	}
	if payload.LogoLightDataURL != "" || payload.LogoDarkDataURL != "" {
		t.Fatalf("expected light/dark slots empty when only legacy LogoURL configured, got light=%q dark=%q", payload.LogoLightDataURL, payload.LogoDarkDataURL)
	}
}

func TestBrandingSyncAssets_ConcurrentSyncSerialized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/slow") {
			time.Sleep(40 * time.Millisecond)
			_, _ = w.Write(samplePNGBytes())
			return
		}
		_, _ = w.Write(sampleWebPBytes())
	}))
	defer srv.Close()

	svcApp := newBrandingTestServiceApp(t, true)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
				ApplicationName: fmt.Sprintf("Brand-%d", idx),
				LogoURL:         fmt.Sprintf("%s/slow-%d", srv.URL, idx),
			})
		}()
	}
	wg.Wait()

	// Final sequential sync must settle deterministically without corrupting manifest/cache.
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "FinalBrand",
		LogoURL:         srv.URL + "/final.webp",
	})

	got := svcApp.GetAgentBranding()
	if got.ApplicationName != "FinalBrand" {
		t.Fatalf("ApplicationName = %q, want FinalBrand", got.ApplicationName)
	}
	if !strings.HasPrefix(got.LogoDataURL, "data:image/webp;base64,") {
		t.Fatalf("LogoDataURL = %q, want final webp data URI", got.LogoDataURL)
	}
	if _, err := os.Stat(filepath.Join(brandingCacheDir(), "logo.png")); !os.IsNotExist(err) {
		t.Fatalf("expected stale logo.png to be cleaned up after final .webp sync, err=%v", err)
	}
}

func TestBrandingSyncCachesFaviconForTrayIcon(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("ProgramData", tmp)

	icoBytes := []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00, 0x10, 0x10}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(icoBytes)
	}))
	defer srv.Close()

	svcApp := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{ServiceMode: true},
		},
	}
	svcApp.syncBrandingAssets(context.Background(), agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme Tray",
		FaviconURL:      srv.URL + "/favicon.ico",
	})

	if got := svcApp.cachedTrayIconBytes(); !bytes.Equal(got, icoBytes) {
		t.Fatalf("cachedTrayIconBytes() = %x, want %x", got, icoBytes)
	}
	if _, err := os.Stat(filepath.Join(brandingCacheDir(), "favicon.ico")); err != nil {
		t.Fatalf("expected favicon.ico in cache dir, err=%v", err)
	}

	// Reload from disk in a fresh ServiceMode App instance.
	reloaded := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{ServiceMode: true},
		},
	}
	reloaded.loadBrandingCacheFromDisk()
	if got := reloaded.cachedTrayIconBytes(); !bytes.Equal(got, icoBytes) {
		t.Fatalf("reloaded cachedTrayIconBytes() = %x, want %x", got, icoBytes)
	}
}
