package automation

import (
	"testing"
)

func TestDeferPackageActionOnMetered(t *testing.T) {
	svc := NewService(func() RuntimeConfig {
		return RuntimeConfig{AgentID: "agent-1"}
	}, nil)

	metered := true
	svc.SetMeteredNetworkSource(func() (bool, string) {
		if metered {
			return true, "rede limitada (franquia fixa)"
		}
		return false, ""
	})

	installTask := AutomationTask{
		TaskID:     "task-install-1",
		ActionType: ActionInstallPackage,
		PackageID:  "Git.Git",
	}
	removeTask := AutomationTask{
		TaskID:     "task-remove-1",
		ActionType: ActionRemovePackage,
		PackageID:  "Git.Git",
	}

	if !svc.deferPackageActionOnMetered("agent-1", installTask, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate) {
		t.Fatalf("expected ActionInstallPackage to be deferred on metered network")
	}
	if svc.MeteredDeferredCount() != 1 {
		t.Fatalf("expected MeteredDeferredCount=1, got %d", svc.MeteredDeferredCount())
	}

	// ActionRemovePackage não baixa dados da internet — não deve ser adiada.
	if svc.deferPackageActionOnMetered("agent-1", removeTask, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate) {
		t.Fatalf("expected ActionRemovePackage NOT to be deferred on metered network")
	}

	// Ao voltar para rede ilimitada, ResumeMeteredDeferredTasks drena o mapa.
	metered = false
	svc.ResumeMeteredDeferredTasks()
	if svc.MeteredDeferredCount() != 0 {
		t.Fatalf("expected MeteredDeferredCount=0 after resume, got %d", svc.MeteredDeferredCount())
	}
}
