package selfupdate

import (
	"context"
	"errors"
	"testing"
)

func TestCheckAndUpdate_MeteredNetworkDefersAndForceOverrides(t *testing.T) {
	u := &Updater{
		GetToken:   func() string { return "tok" },
		GetAgentID: func() string { return "agent-1" },
		GetPolicy:  func() Policy { return DefaultPolicy() },
		IsMeteredNetwork: func() (bool, string) {
			return true, "rede limitada (franquia fixa)"
		},
	}

	err := u.CheckAndUpdate(context.Background(), false)
	if !errors.Is(err, ErrMeteredNetwork) {
		t.Fatalf("expected ErrMeteredNetwork, got %v", err)
	}
	if !u.IsDeferred() || !u.IsDeferredByMetered() {
		t.Fatalf("expected IsDeferred=true and IsDeferredByMetered=true")
	}

	// force=true não deve retornar ErrMeteredNetwork (vai tentar falar com a API e falhar por falta de servidor).
	u.ApiScheme = "http"
	u.ApiServer = "127.0.0.1:1"
	errForce := u.CheckAndUpdate(context.Background(), true)
	if errors.Is(errForce, ErrMeteredNetwork) {
		t.Fatalf("force=true must not return ErrMeteredNetwork")
	}
	if u.IsDeferredByMetered() {
		t.Fatalf("expected IsDeferredByMetered=false after clearDeferred in force mode")
	}
}
