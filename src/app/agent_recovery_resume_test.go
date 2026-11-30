package app

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/testutil"
)

// resumeAgentRecoveryIfPending só REINICIA — nunca re-apaga. No caminho feliz o
// marcador morre junto com o banco; se ele ainda existe, a limpeza já
// aconteceu (ou o processo caiu antes dela, caso em que o config.json
// permanece íntegro e repetir a remoção não teria como revalidar o token).
func TestResumeAgentRecoveryIfPending_RestartsOnce(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryRestartDelay = 0

	var launches atomic.Int32
	agentRecoveryLaunchServiceRestart = func() error {
		launches.Add(1)
		return nil
	}

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	mkdirAll(t, dataDir)
	a, _ := recoveryTestApp(t, dataDir)

	// Marcador presente (limpeza concluída, só faltou o reinício).
	a.markAgentRecoveryRequested()
	a.markAgentRecoveryCleanupCompleted(true, 12)

	a.resumeAgentRecoveryIfPending()

	deadline := time.Now().Add(2 * time.Second)
	for launches.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := launches.Load(); got != 1 {
		t.Fatalf("o resume deveria reiniciar exatamente 1x, got %d", got)
	}
}

func TestResumeAgentRecoveryIfPending_NoopWithoutMarker(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryRestartDelay = 0

	var launches atomic.Int32
	agentRecoveryLaunchServiceRestart = func() error {
		launches.Add(1)
		return nil
	}

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	mkdirAll(t, dataDir)
	a, _ := recoveryTestApp(t, dataDir)

	a.resumeAgentRecoveryIfPending()

	time.Sleep(150 * time.Millisecond)
	if launches.Load() != 0 {
		t.Fatal("sem marcador o resume NAO pode reiniciar nada")
	}
}

// Nil-safety: a função roda no startup e precisa sobreviver a um App sem banco.
func TestResumeAgentRecoveryIfPending_NilSafe(t *testing.T) {
	resetRecoveryTestState(t)
	var launches atomic.Int32
	agentRecoveryLaunchServiceRestart = func() error {
		launches.Add(1)
		return nil
	}

	var nilApp *App
	nilApp.resumeAgentRecoveryIfPending()
	(&App{}).resumeAgentRecoveryIfPending()

	time.Sleep(100 * time.Millisecond)
	if launches.Load() != 0 {
		t.Fatal("App sem banco nao pode disparar reinício")
	}
}

// O resume PRECISA ignorar um pedido já em andamento (o CAS protege contra
// dois reinícios concorrentes no mesmo processo).
func TestResumeAgentRecoveryIfPending_SkipsWhenAlreadyLaunching(t *testing.T) {
	resetRecoveryTestState(t)
	agentRecoveryRestartDelay = 0

	var launches atomic.Int32
	agentRecoveryLaunchServiceRestart = func() error {
		launches.Add(1)
		return nil
	}

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	mkdirAll(t, dataDir)
	a, _ := recoveryTestApp(t, dataDir)
	a.markAgentRecoveryRequested()

	agentRecoveryLaunching.Store(true)
	a.resumeAgentRecoveryIfPending()

	time.Sleep(150 * time.Millisecond)
	if launches.Load() != 0 {
		t.Fatal("com o CAS tomado o resume nao pode reiniciar")
	}
}

func TestDescribeAgentRecovery_ReportsPendingRequest(t *testing.T) {
	resetRecoveryTestState(t)

	root := testutil.TempDir(t)
	dataDir := filepath.Join(root, "Discovery")
	mkdirAll(t, dataDir)
	a, _ := recoveryTestApp(t, dataDir)

	if got := a.describeAgentRecovery(); got != "" {
		t.Fatalf("sem pedido o resumo deveria ser vazio, veio %q", got)
	}

	a.markAgentRecoveryRequested()
	if got := a.describeAgentRecovery(); got == "" {
		t.Fatal("com pedido o resumo precisa descrever o estado")
	}
}

func mkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}
