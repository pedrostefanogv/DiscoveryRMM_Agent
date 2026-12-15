package app

import (
	"context"
	"testing"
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
