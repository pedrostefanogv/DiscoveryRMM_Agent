//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func elevateEnrollmentProcess(_ []string) (int, error) {
	return 1, errors.New("execute com sudo/root para registrar o agente no Linux")
}

// restartAgentServiceForEnrollment reinicia o daemon systemd discovery-agent
// para que o bootstrap leia o convite pendente gravado pela CLI (--enroll=...).
func restartAgentServiceForEnrollment() error {
	systemctl, err := exec.LookPath("systemctl")
	if err != nil {
		return fmt.Errorf("systemctl nao encontrado para reiniciar discovery-agent: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, systemctl, "restart", "discovery-agent").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("systemctl restart discovery-agent falhou: %w (%s)", err, msg)
		}
		return fmt.Errorf("systemctl restart discovery-agent falhou: %w", err)
	}
	return nil
}
