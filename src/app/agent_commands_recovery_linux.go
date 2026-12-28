//go:build linux

package app

import (
	"fmt"
	"os/exec"
)

// launchAgentServiceRestart reinicia o serviço systemd discovery-agent no Linux.
func launchAgentServiceRestart() error {
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return fmt.Errorf("systemctl não encontrado para reiniciar discovery-agent: %w", err)
	}
	if err := exec.Command(systemctl, "restart", "--no-block", "discovery-agent").Start(); err != nil {
		return fmt.Errorf("falha ao reiniciar discovery-agent via systemd: %w", err)
	}
	return nil
}
