package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPreloadFlightKeyAndArtifactID(t *testing.T) {
	w := p2pPreloadPackage{PackageID: "AnyDesk.AnyDesk"}
	if got := preloadFlightKey(w); got != "winget:anydeskanydesk" {
		t.Fatalf("expected winget:anydeskanydesk, got %q", got)
	}
	if got := preloadArtifactID(w); got != "winget:anydeskanydesk" {
		t.Fatalf("expected winget:anydeskanydesk, got %q", got)
	}

	c := p2pPreloadPackage{PackageID: "My-App", InstallationType: "custom", Version: "v2.1.0"}
	if got := preloadFlightKey(c); got != "custom:myapp" {
		t.Fatalf("expected custom:myapp, got %q", got)
	}
	if got := preloadArtifactID(c); got != "custom:myapp:v2.1.0" {
		t.Fatalf("expected custom:myapp:v2.1.0, got %q", got)
	}
}

func TestCancelPreloadsCancelsMatchingContext(t *testing.T) {
	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel1()
	defer cancel2()

	preloadInFlight.Store("winget:7zip7zip", cancel1)
	preloadInFlight.Store("custom:erpapp", cancel2)
	defer preloadInFlight.Delete("winget:7zip7zip")
	defer preloadInFlight.Delete("custom:erpapp")

	cancelled := cancelPreloads([]p2pPreloadPackage{{PackageID: "7zip.7zip"}})
	if cancelled != 1 {
		t.Fatalf("expected 1 cancelled, got %d", cancelled)
	}
	if ctx1.Err() == nil {
		t.Fatalf("expected ctx1 to be cancelled")
	}
	if ctx2.Err() != nil {
		t.Fatalf("expected ctx2 to remain active")
	}

	// Cancelar sem packages cancela todos os em andamento.
	cancelledAll := cancelPreloads(nil)
	if cancelledAll != 1 {
		t.Fatalf("expected 1 remaining cancelled, got %d", cancelledAll)
	}
	if ctx2.Err() == nil {
		t.Fatalf("expected ctx2 to be cancelled")
	}
}

func TestPinnedArtifactSurvivesTTLCleanup(t *testing.T) {
	tmpDir := t.TempDir()

	pinnedFile := filepath.Join(tmpDir, "erp-setup.exe")
	pinnedMeta := pinnedFile + ".meta"
	unpinnedFile := filepath.Join(tmpDir, "old-temp.exe")

	for _, f := range []string{pinnedFile, pinnedMeta, unpinnedFile} {
		if err := os.WriteFile(f, []byte("data"), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
		old := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatalf("chtimes %s: %v", f, err)
		}
	}

	if err := pinArtifactFile(pinnedFile); err != nil {
		t.Fatalf("pinArtifactFile: %v", err)
	}
	oldPin := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(artifactPinPath(pinnedFile), oldPin, oldPin)

	removed, err := cleanupExpiredP2PTempDir(tmpDir, 1*time.Hour, time.Now(), nil)
	if err != nil {
		t.Fatalf("cleanupExpiredP2PTempDir: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 removed (only unpinned), got %d", removed)
	}
	if _, err := os.Stat(pinnedFile); err != nil {
		t.Fatalf("pinned file should survive cleanup: %v", err)
	}
	if _, err := os.Stat(pinnedMeta); err != nil {
		t.Fatalf("pinned sidecar .meta should survive cleanup: %v", err)
	}
	if _, err := os.Stat(unpinnedFile); !os.IsNotExist(err) {
		t.Fatalf("unpinned expired file should be removed")
	}

	if err := unpinArtifactFile(pinnedFile); err != nil {
		t.Fatalf("unpinArtifactFile: %v", err)
	}
	if isArtifactPinned(pinnedFile) {
		t.Fatalf("expected pinnedFile to be unpinned")
	}
}

func TestDecodeP2pPreloadPayload_StringAndMap(t *testing.T) {
	jsonStr := `{"action":"preload","packages":[{"packageId":"google.chrome","installationType":"winget","version":"159.0"}]}`
	req, err := decodeP2pPreloadPayload(jsonStr)
	if err != nil {
		t.Fatalf("string payload failed: %v", err)
	}
	if req.Action != "preload" || len(req.Packages) != 1 || req.Packages[0].PackageID != "google.chrome" {
		t.Fatalf("unexpected decoded string payload: %+v", req)
	}

	// Duplamente encodada
	doubleEncoded := `"` + `{\"action\":\"preload\",\"packages\":[{\"packageId\":\"7zip.7zip\"}]}` + `"`
	req2, err := decodeP2pPreloadPayload([]byte(doubleEncoded))
	if err != nil {
		t.Fatalf("double-encoded payload failed: %v", err)
	}
	if req2.Action != "preload" || len(req2.Packages) != 1 || req2.Packages[0].PackageID != "7zip.7zip" {
		t.Fatalf("unexpected decoded double payload: %+v", req2)
	}

	// Map
	req3, err := decodeP2pPreloadPayload(map[string]any{
		"action": "pin",
		"packages": []map[string]any{
			{"packageId": "AnyDesk.AnyDesk", "pin": true},
		},
	})
	if err != nil {
		t.Fatalf("map payload failed: %v", err)
	}
	if req3.Action != "pin" || len(req3.Packages) != 1 || !req3.Packages[0].Pin {
		t.Fatalf("unexpected decoded map payload: %+v", req3)
	}
}
