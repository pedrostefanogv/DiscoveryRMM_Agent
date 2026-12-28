//go:build windows

package inventory

import (
	"context"
	"errors"
	"math"
	"runtime"
	"testing"
	"time"

	"discovery/app/core/agentconn"
)

func TestApplyHeartbeatCPUFallback_UsesCollectorWhenMissing(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fallback de CPU testado apenas no Windows")
	}

	previousCollector := collectWindowsCPUPercentFunc
	collectWindowsCPUPercentFunc = func(context.Context) (float64, bool) {
		return 37.5, true
	}
	defer func() {
		collectWindowsCPUPercentFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{CpuPercent: -1}
	applyHeartbeatCPUFallback(context.Background(), metrics)
	if metrics.CpuPercent != 37.5 {
		t.Fatalf("CpuPercent = %v, want 37.5", metrics.CpuPercent)
	}
}

func TestApplyHeartbeatCPUFallback_PreservesExistingCPU(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fallback de CPU testado apenas no Windows")
	}

	called := false
	previousCollector := collectWindowsCPUPercentFunc
	collectWindowsCPUPercentFunc = func(context.Context) (float64, bool) {
		called = true
		return 88.8, true
	}
	defer func() {
		collectWindowsCPUPercentFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{CpuPercent: 12.3}
	applyHeartbeatCPUFallback(context.Background(), metrics)
	if called {
		t.Fatalf("collector nao deveria ser chamado quando CpuPercent ja e valido")
	}
	if metrics.CpuPercent != 12.3 {
		t.Fatalf("CpuPercent alterado indevidamente: got %v want 12.3", metrics.CpuPercent)
	}
}

func TestApplyHeartbeatDiskIOFallback_UsesCollectorWhenMissing(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fallback de disco testado apenas no Windows")
	}

	previousCollector := collectWindowsDiskIOMetricsFunc
	collectWindowsDiskIOMetricsFunc = func(context.Context) (float64, float64, float64, float64, bool) {
		return 24.0, 24.0, 0.0, 7.345, true
	}
	defer func() {
		collectWindowsDiskIOMetricsFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{DiskPercent: -1, DiskReadPercent: -1, DiskWritePercent: -1, DiskResponseMs: -1}
	applyHeartbeatDiskIOFallback(context.Background(), metrics)
	if metrics.DiskReadPercent != 24.0 {
		t.Fatalf("DiskReadPercent = %v, want 24.0", metrics.DiskReadPercent)
	}
	if metrics.DiskWritePercent != 0.0 {
		t.Fatalf("DiskWritePercent = %v, want 0.0", metrics.DiskWritePercent)
	}
	if metrics.DiskPercent != 24.0 {
		t.Fatalf("DiskPercent = %v, want 24.0", metrics.DiskPercent)
	}
	if metrics.DiskResponseMs != 7.345 {
		t.Fatalf("DiskResponseMs = %v, want 7.345", metrics.DiskResponseMs)
	}
}

func TestApplyHeartbeatDiskIOFallback_PreservesExistingValues(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fallback de disco testado apenas no Windows")
	}

	called := false
	previousCollector := collectWindowsDiskIOMetricsFunc
	collectWindowsDiskIOMetricsFunc = func(context.Context) (float64, float64, float64, float64, bool) {
		called = true
		return 91.0, 77.0, 66.0, 9.999, true
	}
	defer func() {
		collectWindowsDiskIOMetricsFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{DiskPercent: 13.3, DiskReadPercent: 11.1, DiskWritePercent: 22.2, DiskResponseMs: 4.2}
	applyHeartbeatDiskIOFallback(context.Background(), metrics)
	if called {
		t.Fatalf("collector nao deveria ser chamado quando DiskPercent/DiskReadPercent/DiskWritePercent/DiskResponseMs ja sao validos")
	}
	if metrics.DiskPercent != 13.3 {
		t.Fatalf("DiskPercent alterado indevidamente: got %v want 13.3", metrics.DiskPercent)
	}
	if metrics.DiskReadPercent != 11.1 {
		t.Fatalf("DiskReadPercent alterado indevidamente: got %v want 11.1", metrics.DiskReadPercent)
	}
	if metrics.DiskWritePercent != 22.2 {
		t.Fatalf("DiskWritePercent alterado indevidamente: got %v want 22.2", metrics.DiskWritePercent)
	}
	if metrics.DiskResponseMs != 4.2 {
		t.Fatalf("DiskResponseMs alterado indevidamente: got %v want 4.2", metrics.DiskResponseMs)
	}
}

func TestApplyHeartbeatDiskIOFallback_CollectorFillsOnlyMissingSide(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fallback de disco testado apenas no Windows")
	}

	previousCollector := collectWindowsDiskIOMetricsFunc
	collectWindowsDiskIOMetricsFunc = func(context.Context) (float64, float64, float64, float64, bool) {
		return 24.0, 90.0, 30.0, 12.111, true
	}
	defer func() {
		collectWindowsDiskIOMetricsFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{DiskPercent: -1, DiskReadPercent: 40.0, DiskWritePercent: -1, DiskResponseMs: -1}
	applyHeartbeatDiskIOFallback(context.Background(), metrics)
	if metrics.DiskPercent != 24.0 {
		t.Fatalf("DiskPercent = %v, want 24.0", metrics.DiskPercent)
	}
	if metrics.DiskReadPercent != 40.0 {
		t.Fatalf("DiskReadPercent alterado indevidamente: got %v want 40.0", metrics.DiskReadPercent)
	}
	if metrics.DiskWritePercent != 30.0 {
		t.Fatalf("DiskWritePercent = %v, want 30.0", metrics.DiskWritePercent)
	}
	if metrics.DiskResponseMs != 12.111 {
		t.Fatalf("DiskResponseMs = %v, want 12.111", metrics.DiskResponseMs)
	}
}

func TestApplyHeartbeatDiskIOFallback_NoDerivationWhenCollectorFails(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("fallback de disco testado apenas no Windows")
	}

	previousCollector := collectWindowsDiskIOMetricsFunc
	collectWindowsDiskIOMetricsFunc = func(context.Context) (float64, float64, float64, float64, bool) {
		return -1, -1, -1, -1, false
	}
	defer func() {
		collectWindowsDiskIOMetricsFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{
		DiskPercent:      -1,
		DiskReadPercent:  24.0,
		DiskWritePercent: 0.0,
		DiskResponseMs:   -1,
	}
	applyHeartbeatDiskIOFallback(context.Background(), metrics)
	if metrics.DiskPercent != -1 {
		t.Fatalf("DiskPercent deveria permanecer omitido sem percent_disk_time: got %v want -1", metrics.DiskPercent)
	}
	if metrics.DiskReadPercent != 24.0 {
		t.Fatalf("DiskReadPercent alterado indevidamente: got %v want 24.0", metrics.DiskReadPercent)
	}
	if metrics.DiskWritePercent != 0.0 {
		t.Fatalf("DiskWritePercent alterado indevidamente: got %v want 0.0", metrics.DiskWritePercent)
	}
	if metrics.DiskResponseMs != -1 {
		t.Fatalf("DiskResponseMs alterado indevidamente: got %v want -1", metrics.DiskResponseMs)
	}
}

func TestApplyHeartbeatMemoryFallback_UsesCollectorWhenMissing(t *testing.T) {
	previousNative := collectWindowsMemoryNativeFunc
	previousCollector := collectHeartbeatMemoryMetricsFunc
	collectWindowsMemoryNativeFunc = func() (float64, float64, float64, bool) {
		return -1, -1, -1, false
	}
	collectHeartbeatMemoryMetricsFunc = func(context.Context) (float64, float64, float64, bool) {
		return 16.0, 6.5, 40.6, true
	}
	defer func() {
		collectWindowsMemoryNativeFunc = previousNative
		collectHeartbeatMemoryMetricsFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{MemoryPercent: -1, MemoryTotalGb: 0, MemoryUsedGb: 0}
	applyHeartbeatMemoryFallback(context.Background(), metrics)

	if metrics.MemoryTotalGb != 16.0 {
		t.Fatalf("MemoryTotalGb = %v, want 16.0", metrics.MemoryTotalGb)
	}
	if metrics.MemoryUsedGb != 6.5 {
		t.Fatalf("MemoryUsedGb = %v, want 6.5", metrics.MemoryUsedGb)
	}
	if metrics.MemoryPercent != 40.6 {
		t.Fatalf("MemoryPercent = %v, want 40.6", metrics.MemoryPercent)
	}
}

func TestApplyHeartbeatMemoryFallback_DerivesPercentWithoutCollector(t *testing.T) {
	called := false
	previousNative := collectWindowsMemoryNativeFunc
	previousCollector := collectHeartbeatMemoryMetricsFunc
	collectWindowsMemoryNativeFunc = func() (float64, float64, float64, bool) {
		return -1, -1, -1, false
	}
	collectHeartbeatMemoryMetricsFunc = func(context.Context) (float64, float64, float64, bool) {
		called = true
		return 99.0, 88.0, 77.0, true
	}
	defer func() {
		collectWindowsMemoryNativeFunc = previousNative
		collectHeartbeatMemoryMetricsFunc = previousCollector
	}()

	metrics := &agentconn.AgentHeartbeatMetrics{MemoryPercent: -1, MemoryTotalGb: 32.0, MemoryUsedGb: 8.0}
	applyHeartbeatMemoryFallback(context.Background(), metrics)

	if called {
		t.Fatalf("collector nao deveria ser chamado quando total/usado ja permitem derivar percentual")
	}
	if metrics.MemoryPercent != 25.0 {
		t.Fatalf("MemoryPercent = %v, want 25.0", metrics.MemoryPercent)
	}
}

func TestCollectHeartbeatMetrics_ReturnsMemoryFallbackWithoutOsquery(t *testing.T) {
	previousFind := findOsqueryBinaryFunc
	previousMemoryNative := collectWindowsMemoryNativeFunc
	previousMemoryCollector := collectHeartbeatMemoryMetricsFunc
	previousCPUCollector := collectWindowsCPUPercentFunc
	previousDiskCollector := collectWindowsDiskIOMetricsFunc
	previousCPUNative := collectWindowsCPUPercentNativeFunc
	previousDiskSpaceNative := collectDiskSpaceNativeFunc
	previousUptime := collectUptimeSecondsFunc
	previousProcessCount := collectProcessCountNativeFunc

	findOsqueryBinaryFunc = func() (string, error) {
		return "", errors.New("osquery indisponivel")
	}
	collectWindowsMemoryNativeFunc = func() (float64, float64, float64, bool) {
		return -1, -1, -1, false
	}
	collectHeartbeatMemoryMetricsFunc = func(context.Context) (float64, float64, float64, bool) {
		return 24.0, 10.0, 41.7, true
	}
	collectWindowsCPUPercentFunc = func(context.Context) (float64, bool) {
		return -1, false
	}
	collectWindowsCPUPercentNativeFunc = func() (float64, bool) {
		return -1, false
	}
	collectWindowsDiskIOMetricsFunc = func(context.Context) (float64, float64, float64, float64, bool) {
		return -1, -1, -1, -1, false
	}
	collectDiskSpaceNativeFunc = func() (float64, float64, float64, bool) {
		return -1, -1, -1, false
	}
	collectUptimeSecondsFunc = func() int64 {
		return -1
	}
	collectProcessCountNativeFunc = func() int {
		return -1
	}

	defer func() {
		findOsqueryBinaryFunc = previousFind
		collectWindowsMemoryNativeFunc = previousMemoryNative
		collectHeartbeatMemoryMetricsFunc = previousMemoryCollector
		collectWindowsCPUPercentFunc = previousCPUCollector
		collectWindowsCPUPercentNativeFunc = previousCPUNative
		collectWindowsDiskIOMetricsFunc = previousDiskCollector
		collectDiskSpaceNativeFunc = previousDiskSpaceNative
		collectUptimeSecondsFunc = previousUptime
		collectProcessCountNativeFunc = previousProcessCount
	}()

	metrics := CollectHeartbeatMetrics(context.Background())
	if metrics == nil {
		t.Fatalf("CollectHeartbeatMetrics retornou nil mesmo com fallback de memoria disponivel")
	}
	if metrics.MemoryTotalGb != 24.0 {
		t.Fatalf("MemoryTotalGb = %v, want 24.0", metrics.MemoryTotalGb)
	}
	if metrics.MemoryUsedGb != 10.0 {
		t.Fatalf("MemoryUsedGb = %v, want 10.0", metrics.MemoryUsedGb)
	}
	if metrics.MemoryPercent != 41.7 {
		t.Fatalf("MemoryPercent = %v, want 41.7", metrics.MemoryPercent)
	}
}

// TestHasAnyHeartbeatMetric_IncludesLoggedUser garante que o usuário logado,
// sozinho, mantém o heartbeat válido (não descarta o payload quando os
// coletores numéricos falham).
func TestHasAnyHeartbeatMetric_IncludesLoggedUser(t *testing.T) {
	// Sentinela idêntico ao estado inicial de CollectHeartbeatMetrics: nenhum
	// coletor numérico preencheu nada.
	emptyMetrics := func() *agentconn.AgentHeartbeatMetrics {
		return &agentconn.AgentHeartbeatMetrics{
			CpuPercent:            -1,
			MemoryPercent:         -1,
			DiskPercent:           -1,
			DiskReadPercent:       -1,
			DiskWritePercent:      -1,
			DiskResponseMs:        -1,
			CpuTemperatureCelsius: -1,
		}
	}

	if hasAnyHeartbeatMetric(emptyMetrics()) {
		t.Fatalf("métricas sem nenhum coletor válido deveriam ser inválidas")
	}

	withUser := emptyMetrics()
	withUser.LoggedUser = "CORP\\pedro"
	if !hasAnyHeartbeatMetric(withUser) {
		t.Fatalf("loggedUser preenchido deveria contar como métrica de heartbeat")
	}
}

// TestMapLoggedUserRow valida o parser da query osquery logged_in_users
// (fallback de usuário logado fora do Windows).
func TestMapLoggedUserRow(t *testing.T) {
	user, since := mapLoggedUserRow([]map[string]any{
		{"user": "", "time": "100"},
		{"user": "  joao.silva  ", "time": "1767225845"},
	})
	if user != "joao.silva" {
		t.Fatalf("user = %q, want joao.silva", user)
	}
	if since.Unix() != 1767225845 {
		t.Fatalf("since = %v, want unix 1767225845", since)
	}

	if u, s := mapLoggedUserRow(nil); u != "" || !s.IsZero() {
		t.Fatalf("linhas vazias deveriam devolver zero, veio %q/%v", u, s)
	}
}

func TestCollectWindowsCPUPercent_Local(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("coleta local de CPU suportada apenas no Windows")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cpuPercent, ok := CollectWindowsCPUPercent(ctx)
	if !ok {
		t.Fatalf("coleta local de CPU falhou via PowerShell/CIM")
	}
	if cpuPercent < 0 || cpuPercent > 100 {
		t.Fatalf("CpuPercent fora da faixa: %v", cpuPercent)
	}
}

// TestCollectHeartbeatMetrics_IncludesLoggedUser garante que o usuário logado
// coletado nativamente entra no payload do heartbeat (campo usado pelo console
// web para exibir/buscar o "usuário logado no Windows").
func TestCollectHeartbeatMetrics_IncludesLoggedUser(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("coleta nativa de usuário logado testada apenas no Windows")
	}

	previous := collectLoggedUserNativeFunc
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	collectLoggedUserNativeFunc = func() heartbeatLoggedUser {
		return heartbeatLoggedUser{User: "  CORP\\pedro  ", Since: since}
	}
	defer func() { collectLoggedUserNativeFunc = previous }()

	metrics := CollectHeartbeatMetrics(context.Background())
	if metrics == nil {
		t.Fatalf("CollectHeartbeatMetrics retornou nil")
	}
	if metrics.LoggedUser != "CORP\\pedro" {
		t.Fatalf("LoggedUser = %q, want %q", metrics.LoggedUser, "CORP\\pedro")
	}
	if !metrics.LoggedUserSince.Equal(since) {
		t.Fatalf("LoggedUserSince = %v, want %v", metrics.LoggedUserSince, since)
	}
}

func TestSanitizePdhCounterValue(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PDH Windows-only")
	}
	if got := sanitizePdhCounterValue(math.NaN()); got != -1 {
		t.Fatalf("NaN = %v, want -1", got)
	}
	if got := sanitizePdhCounterValue(math.Inf(1)); got != -1 {
		t.Fatalf("+Inf = %v, want -1", got)
	}
	if got := sanitizePdhCounterValue(math.Inf(-1)); got != -1 {
		t.Fatalf("-Inf = %v, want -1", got)
	}
	if got := sanitizePdhCounterValue(-5); got != 0 {
		t.Fatalf("-5 = %v, want 0", got)
	}
	if got := sanitizePdhCounterValue(142.5); got != 100 {
		t.Fatalf("142.5 = %v, want 100", got)
	}
	if got := sanitizePdhCounterValue(42.5); got != 42.5 {
		t.Fatalf("42.5 = %v, want 42.5", got)
	}
}

func TestSystemDriveRootPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only")
	}
	t.Setenv("SystemDrive", "D:")
	if got := systemDriveRootPath(); got != `D:\` {
		t.Fatalf("got %q, want D:\\", got)
	}
	t.Setenv("SystemDrive", "")
	if got := systemDriveRootPath(); got != `C:\` {
		t.Fatalf("got %q, want C:\\", got)
	}
}

func TestCollectHeartbeatMetrics_FirstBootSeedSkipsPowerShellFallback(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only")
	}
	origNative := collectWindowsCPUPercentNativeFunc
	origSeeded := isWindowsCPUBaselineSeededFunc
	origFallback := collectWindowsCPUPercentFunc
	t.Cleanup(func() {
		collectWindowsCPUPercentNativeFunc = origNative
		isWindowsCPUBaselineSeededFunc = origSeeded
		collectWindowsCPUPercentFunc = origFallback
	})

	seeded := false
	isWindowsCPUBaselineSeededFunc = func() bool { return seeded }
	collectWindowsCPUPercentNativeFunc = func() (float64, bool) {
		seeded = true
		return -1, false
	}
	fallbackCalled := false
	collectWindowsCPUPercentFunc = func(context.Context) (float64, bool) {
		fallbackCalled = true
		return 55.0, true
	}

	m := &agentconn.AgentHeartbeatMetrics{CpuPercent: -1}
	collectHeartbeatMetricsWindows(context.Background(), m)
	if fallbackCalled {
		t.Fatal("PowerShell/WMI fallback não deveria ser chamado quando o 1º tick apenas semeou a baseline")
	}
}
