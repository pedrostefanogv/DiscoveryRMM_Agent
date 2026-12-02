//go:build !windows

package platform

import "fmt"

// Stubs não-Windows: o watchdog via Task Scheduler / SCM é específico do Windows.
const (
	ServiceWatchdogTaskName        = "DiscoveryAgentWatchdog"
	DefaultWatchdogIntervalMinutes = 10
	WatchdogArg                    = "--ensure-service-running"
)

// ServiceWatchdogDecision espelha as decisões do watchdog no Windows.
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
	return fmt.Sprintf("decision(%d)", int(d))
}

// EnsureServiceRunning não tem efeito fora do Windows.
func EnsureServiceRunning(serviceName, exePath string) (ServiceWatchdogDecision, error) {
	return WatchdogNoopManualOrOther, nil
}

// EnsureServiceWatchdogTask não tem efeito fora do Windows.
func EnsureServiceWatchdogTask(exePath string, intervalMinutes int) error {
	return nil
}
