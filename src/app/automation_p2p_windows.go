//go:build windows

package app

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"discovery/app/core/selfupdate"
)

// launchInstallerViaUAC lança o instalador com elevação UAC via
// ShellExecuteEx("runas") e aguarda a conclusão (com timeout) para capturar o
// exit code. Reaproveita LaunchInstallerElevated do selfupdate.
func launchInstallerViaUAC(executable string, args []string) (string, error) {
	_, handle, err := selfupdate.LaunchInstallerElevated(executable, strings.Join(args, " "))
	if err != nil {
		return "", fmt.Errorf("elevação UAC falhou: %w", err)
	}
	defer windows.CloseHandle(handle)

	const waitTimeout = 20 * time.Minute
	event, err := windows.WaitForSingleObject(handle, uint32(waitTimeout.Milliseconds()))
	if err != nil {
		return "", fmt.Errorf("espera do instalador elevado falhou: %w", err)
	}
	const waitTimeoutConst = 0x00000102 // WAIT_TIMEOUT
	if event == waitTimeoutConst {
		return "", fmt.Errorf("timeout aguardando instalador elevado")
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(handle, &exitCode); err != nil {
		return "", fmt.Errorf("obtendo exit code do instalador elevado: %w", err)
	}
	if exitCode == 0 || exitCode == 3010 || exitCode == 1641 {
		return "instalação concluída via UAC (elevação aceita)", nil
	}
	return "", fmt.Errorf("instalador elevado saiu com código %d", exitCode)
}
