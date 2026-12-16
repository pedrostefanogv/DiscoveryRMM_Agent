package appstore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/database"
)

func TestLoadEffectivePolicyStaleWhileRevalidate(t *testing.T) {
	db := openTestDB(t)

	var serverCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Response{
			InstallationType: "Winget",
			Count:            1,
			Items: []Item{
				{InstallationType: "Winget", PackageID: "Fresh.App", Name: "Fresh App"},
			},
			HasMore: false,
		})
	}))
	t.Cleanup(srv.Close)

	enabled := true
	updatedCh := make(chan EffectivePolicy, 1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	svc := New(Deps{
		GetDebugConfig: func() DebugConfig {
			return DebugConfig{
				ApiScheme: "http",
				ApiServer: strings.TrimPrefix(srv.URL, "http://"),
				AuthToken: "mdz_test-token",
				AgentID:   "019faa6f-8eaa-7c38-9878-36cc96f9be3e",
			}
		},
		GetAgentConfiguration: func() AgentConfiguration { return AgentConfiguration{AppStoreEnabled: &enabled} },
		FeatureEnabled:        func(v *bool) bool { return v == nil || *v },
		Logf:                  func(string) {},
		DB:                    func() *database.DB { return db },
		Cache:                 &PolicyCache{},
		BackgroundCtx:         func() context.Context { return ctx },
		OnPolicyUpdated: func(policy EffectivePolicy) {
			select {
			case updatedCh <- policy:
			default:
			}
		},
	})

	// Semeia política expirada (>7 dias) no SQLite.
	expired := EffectivePolicy{
		Items: []Item{
			{InstallationType: "Winget", PackageID: "Stale.App", Name: "Stale App"},
		},
		FetchedAt: time.Now().UTC().Add(-8 * 24 * time.Hour).Format(time.RFC3339),
		Scope:     svc.currentScopeKey(),
	}
	if err := svc.persistCompressedPolicy(db, expired); err != nil {
		t.Fatalf("persistCompressedPolicy: %v", err)
	}

	// Deve devolver imediatamente o cache stale sem bloquear na API.
	got, err := svc.LoadEffectivePolicy(t.Context(), false)
	if err != nil {
		t.Fatalf("LoadEffectivePolicy: %v", err)
	}
	if !got.Stale {
		t.Fatalf("esperava Stale=true no retorno imediato")
	}
	if len(got.Items) != 1 || got.Items[0].PackageID != "Stale.App" {
		t.Fatalf("esperava Stale.App do cache local, recebeu: %+v", got.Items)
	}

	// A revalidação em background deve concluir e notificar OnPolicyUpdated.
	select {
	case updated := <-updatedCh:
		if updated.Stale {
			t.Fatalf("esperava política fresca (Stale=false) após revalidação")
		}
		if len(updated.Items) != 1 || updated.Items[0].PackageID != "Fresh.App" {
			t.Fatalf("esperava Fresh.App após revalidação, recebeu: %+v", updated.Items)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout aguardando OnPolicyUpdated da revalidação em background")
	}

	if serverCalls.Load() == 0 {
		t.Fatalf("esperava ao menos 1 chamada à API em background")
	}

	// Chamada seguinte já deve retornar a política fresca da memória.
	after, err := svc.LoadEffectivePolicy(t.Context(), false)
	if err != nil {
		t.Fatalf("LoadEffectivePolicy pós-revalidação: %v", err)
	}
	if after.Stale {
		t.Fatalf("esperava Stale=false após revalidação")
	}
	if len(after.Items) != 1 || after.Items[0].PackageID != "Fresh.App" {
		t.Fatalf("esperava Fresh.App da memória, recebeu: %+v", after.Items)
	}
}
