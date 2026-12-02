//go:build windows

package platform

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// ServiceWatchdogTaskName é o nome da tarefa agendada no Task Scheduler
	// que garante que o serviço DiscoveryAgent esteja rodando após boot,
	// logon, wake do sistema e periodicamente a cada 10 minutos.
	ServiceWatchdogTaskName = "DiscoveryAgentWatchdog"

	// DefaultWatchdogIntervalMinutes é o intervalo padrão (em minutos) da
	// repetição periódica da tarefa watchdog.
	DefaultWatchdogIntervalMinutes = 10

	// WatchdogArg é a flag passada ao discovery-service.exe pela tarefa
	// agendada para verificar e iniciar o serviço caso esteja parado.
	WatchdogArg = "--ensure-service-running"

	// updateBackupFreshnessWindow define a janela em que um arquivo
	// .bak_update recente indica atualização in-place em andamento (para não
	// disputar com o instalador). Arquivos muito antigos (>15 min) não
	// bloqueiam a recuperação do serviço.
	updateBackupFreshnessWindow = 15 * time.Minute

	schtasksTimeout = 30 * time.Second
)

// ServiceWatchdogDecision representa a decisão tomada pelo watchdog ao
// inspecionar o estado e a configuração do serviço no SCM.
type ServiceWatchdogDecision int

const (
	WatchdogNoopAlreadyRunning ServiceWatchdogDecision = iota
	WatchdogNoopStartPending
	WatchdogNoopStopPending
	WatchdogNoopDisabled
	WatchdogNoopManualOrOther
	WatchdogNoopUpdateInProgress
	WatchdogStartService
)

func (d ServiceWatchdogDecision) String() string {
	switch d {
	case WatchdogNoopAlreadyRunning:
		return "already_running"
	case WatchdogNoopStartPending:
		return "start_pending"
	case WatchdogNoopStopPending:
		return "stop_pending"
	case WatchdogNoopDisabled:
		return "disabled"
	case WatchdogNoopManualOrOther:
		return "manual_or_other"
	case WatchdogNoopUpdateInProgress:
		return "update_in_progress"
	case WatchdogStartService:
		return "start_service"
	default:
		return fmt.Sprintf("unknown(%d)", int(d))
	}
}

// DecideWatchdogAction decide, de forma pura e testável, se o watchdog deve
// iniciar o serviço com base no estado atual no SCM, no StartType e na
// sinalização de atualização em andamento.
func DecideWatchdogAction(currentState uint32, startType uint32, updateInProgress bool) ServiceWatchdogDecision {
	if updateInProgress {
		return WatchdogNoopUpdateInProgress
	}

	switch currentState {
	case windows.SERVICE_RUNNING:
		return WatchdogNoopAlreadyRunning
	case windows.SERVICE_START_PENDING, windows.SERVICE_CONTINUE_PENDING:
		return WatchdogNoopStartPending
	case windows.SERVICE_STOP_PENDING, windows.SERVICE_PAUSE_PENDING, windows.SERVICE_PAUSED:
		return WatchdogNoopStopPending
	}

	if startType == windows.SERVICE_DISABLED {
		return WatchdogNoopDisabled
	}
	if startType != windows.SERVICE_AUTO_START {
		return WatchdogNoopManualOrOther
	}
	if currentState == windows.SERVICE_STOPPED {
		return WatchdogStartService
	}
	return WatchdogNoopManualOrOther
}

// isUpdateInProgress verifica se existe um backup recente (.bak_update) ao
// lado do executável do serviço, indicando update in-place em andamento.
func isUpdateInProgress(exePath string, now time.Time) bool {
	if strings.TrimSpace(exePath) == "" {
		return false
	}
	info, err := os.Stat(exePath + ".bak_update")
	if err != nil || info.IsDir() {
		return false
	}
	age := now.Sub(info.ModTime())
	return age < updateBackupFreshnessWindow
}

// EnsureServiceRunning consulta o serviço no SCM do Windows e o inicia caso
// esteja parado com StartType=Auto e sem atualização em andamento.
func EnsureServiceRunning(serviceName, exePath string) (ServiceWatchdogDecision, error) {
	if isUpdateInProgress(exePath, time.Now()) {
		return WatchdogNoopUpdateInProgress, nil
	}

	mgr, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return WatchdogNoopManualOrOther, fmt.Errorf("OpenSCManager: %w", err)
	}
	defer windows.CloseServiceHandle(mgr)

	namePtr, err := windows.UTF16PtrFromString(serviceName)
	if err != nil {
		return WatchdogNoopManualOrOther, fmt.Errorf("nome do serviço inválido: %w", err)
	}

	h, err := windows.OpenService(mgr, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG|windows.SERVICE_START)
	if err != nil {
		return WatchdogNoopManualOrOther, fmt.Errorf("OpenService(%s): %w", serviceName, err)
	}
	defer windows.CloseServiceHandle(h)

	var status windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &status); err != nil {
		return WatchdogNoopManualOrOther, fmt.Errorf("QueryServiceStatus(%s): %w", serviceName, err)
	}

	var bytesNeeded uint32
	err = windows.QueryServiceConfig(h, nil, 0, &bytesNeeded)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return WatchdogNoopManualOrOther, fmt.Errorf("QueryServiceConfig(size): %w", err)
	}
	if bytesNeeded < uint32(unsafe.Sizeof(windows.QUERY_SERVICE_CONFIG{})) {
		bytesNeeded = uint32(unsafe.Sizeof(windows.QUERY_SERVICE_CONFIG{}))
	}

	buf := make([]byte, bytesNeeded)
	cfg := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err := windows.QueryServiceConfig(h, cfg, bytesNeeded, &bytesNeeded); err != nil {
		return WatchdogNoopManualOrOther, fmt.Errorf("QueryServiceConfig(%s): %w", serviceName, err)
	}

	decision := DecideWatchdogAction(status.CurrentState, cfg.StartType, false)
	if decision != WatchdogStartService {
		return decision, nil
	}

	if err := windows.StartService(h, 0, nil); err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return WatchdogNoopAlreadyRunning, nil
		}
		return decision, fmt.Errorf("StartService(%s): %w", serviceName, err)
	}
	return WatchdogStartService, nil
}

// BuildWatchdogTaskXML gera o XML v1.2 do Task Scheduler do Windows para a
// tarefa DiscoveryAgentWatchdog rodando como SYSTEM (S-1-5-18).
func BuildWatchdogTaskXML(exePath string, intervalMinutes int) (string, error) {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return "", fmt.Errorf("exePath vazio para watchdog task")
	}
	if intervalMinutes <= 0 {
		intervalMinutes = DefaultWatchdogIntervalMinutes
	}

	var escapedExe bytes.Buffer
	if err := xml.EscapeText(&escapedExe, []byte(trimmed)); err != nil {
		return "", fmt.Errorf("escapar exePath XML: %w", err)
	}

	xmlStr := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Discovery Agent Service Watchdog - ensures DiscoveryAgent is running on boot, logon, wake, and every %d minutes</Description>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger>
      <Enabled>true</Enabled>
      <Delay>PT1M</Delay>
      <Repetition>
        <Interval>PT%dM</Interval>
        <StopAtDurationEnd>false</StopAtDurationEnd>
      </Repetition>
    </BootTrigger>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <Delay>PT30S</Delay>
    </LogonTrigger>
    <EventTrigger>
      <Enabled>true</Enabled>
      <Delay>PT15S</Delay>
      <Subscription>&lt;QueryList&gt;&lt;Query Id="0" Path="System"&gt;&lt;Select Path="System"&gt;*[System[Provider[@Name='Microsoft-Windows-Power-Troubleshooter'] and EventID=1]]&lt;/Select&gt;&lt;/Query&gt;&lt;/QueryList&gt;</Subscription>
    </EventTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT1M</ExecutionTimeLimit>
    <Priority>7</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>%s</Arguments>
    </Exec>
  </Actions>
</Task>
`, intervalMinutes, intervalMinutes, escapedExe.String(), WatchdogArg)

	return xmlStr, nil
}

// EnsureServiceWatchdogTask cria ou atualiza a tarefa agendada
// DiscoveryAgentWatchdog no Task Scheduler do Windows via schtasks.exe /Create /XML.
func EnsureServiceWatchdogTask(exePath string, intervalMinutes int) error {
	xmlContent, err := BuildWatchdogTaskXML(exePath, intervalMinutes)
	if err != nil {
		return err
	}

	tempDir := filepath.Join(os.TempDir(), "Discovery")
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return fmt.Errorf("criar diretório temporário %s: %w", tempDir, err)
	}

	tmpFile, err := os.CreateTemp(tempDir, "discovery_watchdog_task_*.xml")
	if err != nil {
		return fmt.Errorf("criar arquivo XML temporário: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if _, err := tmpFile.WriteString(xmlContent); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("gravar XML do watchdog: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("fechar XML do watchdog: %w", err)
	}

	schtasksPath := "schtasks.exe"
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		candidate := filepath.Join(sysRoot, "System32", "schtasks.exe")
		if _, statErr := os.Stat(candidate); statErr == nil {
			schtasksPath = candidate
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), schtasksTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, schtasksPath, "/Create", "/TN", ServiceWatchdogTaskName, "/XML", tmpPath, "/F")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks /Create %s: %w (output=%s)", ServiceWatchdogTaskName, err, strings.TrimSpace(string(out)))
	}
	return nil
}
