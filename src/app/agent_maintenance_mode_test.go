package app

import (
	"context"
	"testing"
	"time"

	"discovery/app/agentconfig"
	"discovery/app/appstore"
	"discovery/app/core/automation"
	"discovery/app/core/autoupdate"
)

func TestAppIsMaintenanceMode_RespectsUntilExpiry(t *testing.T) {
	a := &App{}
	if a.IsMaintenanceMode() {
		t.Fatal("expected false by default")
	}

	future := time.Now().UTC().Add(30 * time.Minute)
	a.AgentConfig = agentconfig.AgentConfiguration{
		MaintenanceEnabled:  true,
		MaintenanceReason:   "Atualização",
		MaintenanceUntilUtc: &future,
	}
	if !a.IsMaintenanceMode() {
		t.Fatal("expected true while MaintenanceUntilUtc is in future")
	}

	past := time.Now().UTC().Add(-1 * time.Minute)
	a.AgentConfig.MaintenanceUntilUtc = &past
	if a.IsMaintenanceMode() {
		t.Fatal("expected false once MaintenanceUntilUtc is in the past")
	}

	state := a.GetMaintenanceState()
	if state.Enabled {
		t.Fatal("expected GetMaintenanceState().Enabled=false when expired")
	}
}

func TestAutoUpdateRunOnce_PausesDuringMaintenance(t *testing.T) {
	called := false
	svc := autoupdate.New(autoupdate.Deps{
		IsMaintenance: func() bool { return true },
		LoadPolicy: func(ctx context.Context) (appstore.EffectivePolicy, error) {
			called = true
			return appstore.EffectivePolicy{}, nil
		},
	})
	if err := svc.RunOnce(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called {
		t.Fatal("expected LoadPolicy not to be called while in maintenance")
	}
}

func TestAutomationService_PausesDuringMaintenance(t *testing.T) {
	svc := automation.NewService(func() automation.RuntimeConfig {
		return automation.RuntimeConfig{AgentID: "agent-1"}
	}, nil)
	svc.SetMaintenanceModeSource(func() bool { return true })
	// TriggerAgentCheckInTasks returns immediately without panicking or executing
	svc.TriggerAgentCheckInTasks(context.Background())
}
