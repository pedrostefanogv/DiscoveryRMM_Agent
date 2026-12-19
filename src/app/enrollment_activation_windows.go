//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"discovery/app/core/selfupdate"
)

// elevateEnrollmentProcess relança o próprio executável elevado (UAC) com os
// argumentos já normalizados e espera o auxiliar terminar, devolvendo o exit code.
func elevateEnrollmentProcess(args []string) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 1, fmt.Errorf("descobrir executavel: %w", err)
	}
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, syscall.EscapeArg(a))
	}
	_, handle, err := selfupdate.LaunchInstallerElevated(exe, strings.Join(quoted, " "))
	if err != nil {
		return 1, err
	}
	defer windows.CloseHandle(handle)
	if _, err := windows.WaitForSingleObject(handle, windows.INFINITE); err != nil {
		return 1, fmt.Errorf("aguardar auxiliar elevado: %w", err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return 1, fmt.Errorf("ler exit code do auxiliar: %w", err)
	}
	return int(code), nil
}

// restartAgentServiceForEnrollment para (se preciso) e inicia o serviço
// DiscoveryAgent para que o bootstrap leia o convite pendente.
func restartAgentServiceForEnrollment() error {
	namePtr, err := windows.UTF16PtrFromString("DiscoveryAgent")
	if err != nil {
		return err
	}
	mgr, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("OpenSCManager: %w", err)
	}
	defer windows.CloseServiceHandle(mgr)
	h, err := windows.OpenService(mgr, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_STOP|windows.SERVICE_START)
	if err != nil {
		return fmt.Errorf("OpenService(DiscoveryAgent): %w", err)
	}
	defer windows.CloseServiceHandle(h)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &st); err != nil {
		return fmt.Errorf("QueryServiceStatus: %w", err)
	}
	if st.CurrentState != windows.SERVICE_STOPPED {
		if st.CurrentState == windows.SERVICE_RUNNING {
			if err := windows.ControlService(h, windows.SERVICE_CONTROL_STOP, &st); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
				return fmt.Errorf("parar servico: %w", err)
			}
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			if err := windows.QueryServiceStatus(h, &st); err != nil {
				return fmt.Errorf("QueryServiceStatus: %w", err)
			}
			if st.CurrentState == windows.SERVICE_STOPPED {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timeout aguardando o servico parar (estado=%d)", st.CurrentState)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	if err := windows.StartService(h, 0, nil); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("iniciar servico: %w", err)
	}
	return nil
}
