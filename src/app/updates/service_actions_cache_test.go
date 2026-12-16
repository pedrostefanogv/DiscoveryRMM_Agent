package updates

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type fakeActionsApps struct {
	installedCalls  atomic.Int32
	upgradableCalls atomic.Int32
	chocoCalls      atomic.Int32
}

func (f *fakeActionsApps) ListInstalled(context.Context) (string, error) {
	f.installedCalls.Add(1)
	return "Name   Id             Version\r\n-----------------------------\r\nChrome Google.Chrome  151.0\r\n", nil
}

func (f *fakeActionsApps) ListUpgradable(context.Context) (string, error) {
	f.upgradableCalls.Add(1)
	return "Name   Id             Version Available Source\r\n----------------------------------------------\r\nChrome Google.Chrome  151.0   152.0     winget\r\n", nil
}

func (f *fakeActionsApps) ListInstalledChocolatey(context.Context) (string, error) {
	return "", nil
}

func (f *fakeActionsApps) ListUpgradableChocolatey(context.Context) (string, error) {
	f.chocoCalls.Add(1)
	return "", nil
}

func TestGetPackageActionsUsesCacheAndInvalidates(t *testing.T) {
	apps := &fakeActionsApps{}
	now := time.Now()
	svc := NewService(Options{
		Apps: apps,
		Now:  func() time.Time { return now },
	})

	first, err := svc.GetPackageActions()
	if err != nil {
		t.Fatalf("GetPackageActions (1): %v", err)
	}
	if first["google.chrome"] != packageActionUpgrade {
		t.Fatalf("esperava upgrade para google.chrome, veio %q", first["google.chrome"])
	}

	// Mutação externa do mapa retornado não pode corromper o cache interno.
	first["google.chrome"] = "mutated"

	second, err := svc.GetPackageActions()
	if err != nil {
		t.Fatalf("GetPackageActions (2): %v", err)
	}
	if second["google.chrome"] != packageActionUpgrade {
		t.Fatalf("cache interno foi corrompido: %q", second["google.chrome"])
	}
	if apps.installedCalls.Load() != 1 || apps.upgradableCalls.Load() != 1 {
		t.Fatalf("esperava 1 execução em cache hit (installed=%d, upgradable=%d)",
			apps.installedCalls.Load(), apps.upgradableCalls.Load())
	}

	// Após invalidação explícita, deve recoletar.
	svc.InvalidatePackageActionsCache()
	if _, err := svc.GetPackageActions(); err != nil {
		t.Fatalf("GetPackageActions (3): %v", err)
	}
	if apps.installedCalls.Load() != 2 || apps.upgradableCalls.Load() != 2 {
		t.Fatalf("esperava nova coleta após invalidação (installed=%d, upgradable=%d)",
			apps.installedCalls.Load(), apps.upgradableCalls.Load())
	}
}
