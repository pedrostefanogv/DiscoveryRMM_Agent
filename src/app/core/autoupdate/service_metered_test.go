package autoupdate

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/appstore"
	"discovery/app/core/maintenance"
	"discovery/app/core/models"
)

func TestAutoUpdate_MeteredDefersAndResumes(t *testing.T) {
	var metered atomic.Bool
	metered.Store(true)

	var policyCalls atomic.Int32
	svc := New(Deps{
		LoadPolicy: func(ctx context.Context) (appstore.EffectivePolicy, error) {
			policyCalls.Add(1)
			return appstore.EffectivePolicy{}, nil
		},
		PendingUpdates: func() ([]models.UpgradeItem, error) {
			return nil, nil
		},
		Upgrade: func(ctx context.Context, target string) (string, error) {
			return "", nil
		},
		Window: func() maintenance.Window {
			return maintenance.Window{
				Enabled:         true,
				StartUTC:        "00:00",
				DurationMinutes: 1440,
			}
		},
		IsMeteredNetwork: func() (bool, string) {
			if metered.Load() {
				return true, "rede limitada (teste)"
			}
			return false, ""
		},
		StartDelay:   5 * time.Millisecond,
		RunInterval:  1 * time.Hour,
		RunJitterMax: 1 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.Run(ctx)
	}()

	// Aguarda o ciclo inicial rodar e ser adiado por rede limitada.
	deadline := time.Now().Add(1 * time.Second)
	for !svc.IsDeferredByMetered() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !svc.IsDeferredByMetered() {
		t.Fatalf("expected IsDeferredByMetered=true after initial RunOnce")
	}
	if policyCalls.Load() != 0 {
		t.Fatalf("expected LoadPolicy not called while metered, got %d", policyCalls.Load())
	}

	// Libera a rede e notifica retomada.
	metered.Store(false)
	svc.NotifyNetworkUnmetered()

	deadline = time.Now().Add(1 * time.Second)
	for policyCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if policyCalls.Load() == 0 {
		t.Fatalf("expected LoadPolicy to run immediately after NotifyNetworkUnmetered")
	}
	if svc.IsDeferredByMetered() {
		t.Fatalf("expected IsDeferredByMetered=false after unmetered resume")
	}

	cancel()
	<-done
}
