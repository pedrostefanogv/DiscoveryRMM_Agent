//go:build windows

package sysctrl

import "fmt"

// KillProcessSignal no Windows delega para KillProcess (não há distinção SIGTERM/SIGKILL).
func KillProcessSignal(pid uint32, _ bool) error {
	return KillProcess(pid)
}

// EnableService / DisableService ainda são exclusivos de systemd (Linux).
func EnableService(_ string) error {
	return fmt.Errorf("enableService não suportado no Windows")
}

func DisableService(_ string) error {
	return fmt.Errorf("disableService não suportado no Windows")
}
