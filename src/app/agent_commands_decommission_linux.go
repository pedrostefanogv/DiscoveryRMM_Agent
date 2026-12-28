//go:build linux

package app

import (
	"fmt"
	"os/exec"
	"syscall"
)

// readUninstallerFromRegistry retorna um marcador virtual no Linux indicando
// que a desinstalação será executada via script detached systemd/FHS.
func readUninstallerFromRegistry() string {
	return "/bin/sh"
}

// launchAgentUninstallerDetached agenda a desinstalação limpa do agente Linux
// em processo desacoplado (Setsid) para devolver o ACK antes de encerrar o serviço.
func launchAgentUninstallerDetached(_ string) (uint32, error) {
	script := `sleep 2; ` +
		`systemctl disable --now discovery-agent >/dev/null 2>&1 || true; ` +
		`rm -f /etc/systemd/system/discovery-agent.service /etc/systemd/system/discovery-agent-rollback.service; ` +
		`systemctl daemon-reload >/dev/null 2>&1 || true; ` +
		`rm -rf /etc/discovery-rmm /var/lib/discovery-rmm /run/discovery-rmm /usr/bin/discovery-agent /usr/bin/discovery-agent.bak`

	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("falha ao iniciar desinstalação Linux: %w", err)
	}
	return uint32(cmd.Process.Pid), nil
}
