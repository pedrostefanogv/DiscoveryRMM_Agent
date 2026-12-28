//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// isPsadtAlertCommandType checks command aliases for PSADT alerts.
func isPsadtAlertCommandType(cmdType string) bool {
	switch strings.ToLower(strings.TrimSpace(cmdType)) {
	case "9", "showpsadtalert", "show_psadt_alert", "psadt_alert", "psadtalert":
		return true
	default:
		return false
	}
}

// parsePsadtAlertPayload parses the ExecuteCommand payload into PsadtAlertPayload.
func parsePsadtAlertPayload(payload any) (PsadtAlertPayload, error) {
	if payload == nil {
		return PsadtAlertPayload{}, fmt.Errorf("payload ausente")
	}

	var raw []byte
	switch typed := payload.(type) {
	case string:
		raw = []byte(typed)
	default:
		var err error
		raw, err = json.Marshal(typed)
		if err != nil {
			return PsadtAlertPayload{}, fmt.Errorf("falha ao serializar payload psadt-alert: %w", err)
		}
	}

	var p PsadtAlertPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return PsadtAlertPayload{}, fmt.Errorf("payload psadt-alert invalido: %w", err)
	}

	p.Type = strings.ToLower(strings.TrimSpace(p.Type))
	p.Icon = normalizePsadtAlertIcon(p.Icon)
	if p.Type == "" {
		p.Type = "toast"
	}
	switch {
	case p.Type == "toast":
		if p.TimeoutSeconds <= 0 {
			p.TimeoutSeconds = 15
		}
	case p.WaitForUser:
		// Modal aguardando clique do usuário: 0 = sem timeout.
		p.TimeoutSeconds = 0
	case p.TimeoutSeconds <= 0:
		p.TimeoutSeconds = 120
	}

	return p, nil
}

func normalizePsadtAlertIcon(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "warning", "warn":
		return "Warning"
	case "error", "stop":
		return "Error"
	case "success", "info", "information":
		return "Information"
	case "question":
		return "Question"
	default:
		return "Information"
	}
}

func (a *App) handlePsadtAlert(_ context.Context, p PsadtAlertPayload) (int, string, string) {
	body, _ := json.Marshal(map[string]string{"action": "skipped_non_windows"})
	if a != nil {
		a.Logs.Append("[agent] psadt-alert ignorado: não é windows type=" + p.Type + " alertId=" + p.AlertID)
	}
	return 0, string(body), ""
}

func findLinuxPowerCommand(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin"} {
		candidate := dir + "/" + name
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func (a *App) appendPowerLog(msg string) {
	if a != nil {
		a.Logs.Append(msg)
	}
}

// executeSystemPowerAction executa reinício ou desligamento no Linux:
//   - delaySeconds > 0: usa `shutdown -r +M` / `shutdown -h +M` (com mensagem opcional)
//   - delaySeconds == 0: usa `systemctl --no-block reboot` / `systemctl --no-block poweroff`
//     (com fallback para `shutdown -r now` / `shutdown -h now` se systemctl indisponível).
func (a *App) executeSystemPowerAction(ctx context.Context, action string, delaySeconds int, _ bool, message string) (int, string, string) {
	act := strings.ToLower(strings.TrimSpace(action))
	if delaySeconds < 0 {
		delaySeconds = 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	msg := strings.TrimSpace(message)

	var label, shutdownFlag, systemctlVerb string
	var systemctlExtraArgs []string
	switch act {
	case "restart", "reboot":
		label = "restart"
		shutdownFlag = "-r"
		systemctlVerb = "reboot"
	case powerActionRestartFirmware:
		label = "restart-firmware"
		shutdownFlag = "-r"
		systemctlVerb = "reboot"
		systemctlExtraArgs = []string{"--firmware-setup"}
	case "shutdown":
		label = "shutdown"
		shutdownFlag = "-h"
		systemctlVerb = "poweroff"
	default:
		errMsg := fmt.Sprintf("acao de energia %q nao suportada no Linux", strings.TrimSpace(action))
		a.appendPowerLog("[agent] power-action [ERRO] " + errMsg)
		return 1, "", errMsg
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if delaySeconds > 0 {
		shutdownBin := findLinuxPowerCommand("shutdown")
		if shutdownBin == "" {
			errMsg := fmt.Sprintf("comando shutdown nao encontrado para agendar %s", label)
			a.appendPowerLog("[agent] " + label + "-action [ERRO] " + errMsg)
			return 1, "", errMsg
		}
		mins := (delaySeconds + 59) / 60
		args := []string{shutdownFlag, fmt.Sprintf("+%d", mins)}
		if msg != "" {
			args = append(args, msg)
		}
		a.appendPowerLog(fmt.Sprintf("[agent] %s-action [EXEC] exe=%s args=%s (delay=%ds)", label, shutdownBin, strings.Join(args, " "), delaySeconds))
		out, err := exec.CommandContext(cmdCtx, shutdownBin, args...).CombinedOutput()
		output := strings.TrimSpace(string(out))
		if err != nil {
			a.appendPowerLog(fmt.Sprintf("[agent] %s-action [ERRO] exe=%s err=%v output=%q", label, shutdownBin, err, output))
			return 1, output, fmt.Sprintf("falha ao agendar %s (%s): %v", label, shutdownBin, err)
		}
		a.appendPowerLog(fmt.Sprintf("[agent] %s-action [OK] exe=%s (+%dm)", label, shutdownBin, mins))
		return 0, fmt.Sprintf("%s agendado com sucesso (delay=%ds)", label, delaySeconds), ""
	}

	if systemctl := findLinuxPowerCommand("systemctl"); systemctl != "" {
		args := append([]string{"--no-block", systemctlVerb}, systemctlExtraArgs...)
		a.appendPowerLog(fmt.Sprintf("[agent] %s-action [EXEC] exe=%s args=%s", label, systemctl, strings.Join(args, " ")))
		out, err := exec.CommandContext(cmdCtx, systemctl, args...).CombinedOutput()
		output := strings.TrimSpace(string(out))
		if err != nil {
			a.appendPowerLog(fmt.Sprintf("[agent] %s-action [ERRO] exe=%s err=%v output=%q", label, systemctl, err, output))
			return 1, output, fmt.Sprintf("falha ao executar %s (%s %s): %v", label, systemctl, systemctlVerb, err)
		}
		a.appendPowerLog(fmt.Sprintf("[agent] %s-action [OK] exe=%s %s", label, systemctl, systemctlVerb))
		return 0, fmt.Sprintf("%s iniciado com sucesso", label), ""
	}

	if shutdownBin := findLinuxPowerCommand("shutdown"); shutdownBin != "" {
		args := []string{shutdownFlag, "now"}
		if msg != "" {
			args = append(args, msg)
		}
		a.appendPowerLog(fmt.Sprintf("[agent] %s-action [EXEC] exe=%s args=%s", label, shutdownBin, strings.Join(args, " ")))
		out, err := exec.CommandContext(cmdCtx, shutdownBin, args...).CombinedOutput()
		output := strings.TrimSpace(string(out))
		if err != nil {
			a.appendPowerLog(fmt.Sprintf("[agent] %s-action [ERRO] exe=%s err=%v output=%q", label, shutdownBin, err, output))
			return 1, output, fmt.Sprintf("falha ao executar %s (%s): %v", label, shutdownBin, err)
		}
		a.appendPowerLog(fmt.Sprintf("[agent] %s-action [OK] exe=%s now", label, shutdownBin))
		return 0, fmt.Sprintf("%s iniciado com sucesso", label), ""
	}

	errMsg := fmt.Sprintf("nem systemctl nem shutdown encontrados para executar %s", label)
	a.appendPowerLog("[agent] " + label + "-action [ERRO] " + errMsg)
	return 1, "", errMsg
}

// cancelPendingSystemShutdown executa `shutdown -c` para cancelar um
// desligamento ou reinício agendado no Linux. Exit code diferente de zero
// (ex.: nada agendado) é tratado como benigno, alinhado ao comportamento Windows.
func (a *App) cancelPendingSystemShutdown(ctx context.Context) (string, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	shutdownBin := findLinuxPowerCommand("shutdown")
	if shutdownBin == "" {
		return "", "comando shutdown nao encontrado para cancelar energia pendente"
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	a.appendPowerLog(fmt.Sprintf("[agent] %s [EXEC] exe=%s args=-c", powerActionCancel, shutdownBin))
	out, err := exec.CommandContext(cmdCtx, shutdownBin, "-c").CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			a.appendPowerLog(fmt.Sprintf("[agent] %s [ERRO] exe=%s err=%v output=%q", powerActionCancel, shutdownBin, err, output))
			return output, fmt.Sprintf("falha ao executar shutdown -c: %v", err)
		}
		a.appendPowerLog(fmt.Sprintf("[agent] %s [INFO] shutdown -c retornou exit %d: %q", powerActionCancel, exitErr.ExitCode(), output))
		return output, ""
	}
	a.appendPowerLog(fmt.Sprintf("[agent] %s [OK] shutdown -c executado", powerActionCancel))
	return output, ""
}
