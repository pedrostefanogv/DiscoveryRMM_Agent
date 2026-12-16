package inventory

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/models"
)

func TestMarkCatalogInstalledCachedNonBlockingAndWarmup(t *testing.T) {
	gate := make(chan struct{})
	var calls atomic.Int32

	svc := &Service{
		installedPackages: func(ctx context.Context) ([]models.InstalledPackage, error) {
			calls.Add(1)
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []models.InstalledPackage{
				{Name: "Google Chrome", ID: "Google.Chrome", Version: "151.0", Source: "winget"},
			}, nil
		},
	}

	catalog := marketplaceCatalog(wingetItem("Google.Chrome", "Google Chrome"))
	warmupDone := make(chan struct{}, 1)

	start := time.Now()
	got := svc.MarkCatalogInstalledCached(context.Background(), catalog, func() {
		select {
		case warmupDone <- struct{}{}:
		default:
		}
	})
	elapsed := time.Since(start)

	if elapsed > 200*time.Millisecond {
		t.Fatalf("MarkCatalogInstalledCached bloqueou com cache frio (%v)", elapsed)
	}
	if got.Packages[0].Installed {
		t.Fatalf("com cache frio não deveria marcar instalado antes do warmup")
	}

	// Libera o provider lento e aguarda o callback de warmup.
	close(gate)
	select {
	case <-warmupDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout aguardando callback onWarmupComplete")
	}

	// Segunda chamada com cache aquecido deve marcar imediatamente sem chamar provider de novo.
	gotAfter := svc.MarkCatalogInstalledCached(context.Background(), catalog, nil)
	if !gotAfter.Packages[0].Installed {
		t.Fatalf("esperava Installed=true após warmup em background")
	}
	if calls.Load() != 1 {
		t.Fatalf("esperava exatamente 1 chamada ao provider (cache quente), teve %d", calls.Load())
	}
}
