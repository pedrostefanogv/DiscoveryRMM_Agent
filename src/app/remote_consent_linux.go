//go:build linux

package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"discovery/app/core/inventory"
	"discovery/app/core/remotesession"
	"discovery/app/core/screen"
)

// LinuxGraphicalEnv carrega as credenciais e variáveis de ambiente da sessão
// gráfica ativa descoberta via systemd-logind (nunca executa UI como root).
type LinuxGraphicalEnv struct {
	Active         bool
	DisplayServer  string // "x11" | "wayland" | ""
	Username       string
	UID            uint32
	GID            uint32
	Display        string
	WaylandDisplay string
	XAuthority     string
	XdgRuntimeDir  string
	DBusAddress    string
}

var (
	linuxGraphicalEnvMu       sync.RWMutex
	linuxGraphicalEnvProvider func() LinuxGraphicalEnv

	linuxConsentEndpointMu sync.RWMutex
	linuxConsentEndpointFn func() (apiBase, token, agentID string)
)

// setLinuxGraphicalEnvProvider injeta o detector de sessão gráfica ativa
// (core/inventory). Mantém o módulo desacoplado e testável.
func setLinuxGraphicalEnvProvider(fn func() LinuxGraphicalEnv) {
	linuxGraphicalEnvMu.Lock()
	defer linuxGraphicalEnvMu.Unlock()
	linuxGraphicalEnvProvider = fn
}

func currentLinuxGraphicalEnv() LinuxGraphicalEnv {
	linuxGraphicalEnvMu.RLock()
	fn := linuxGraphicalEnvProvider
	linuxGraphicalEnvMu.RUnlock()
	if fn != nil {
		return fn()
	}
	info := inventory.DetectGraphicalSession(context.Background())
	return LinuxGraphicalEnv{
		Active:         info.Active,
		DisplayServer:  info.DisplayServer,
		Username:       info.Username,
		UID:            info.UID,
		GID:            info.GID,
		Display:        info.Display,
		WaylandDisplay: info.WaylandDisplay,
		XAuthority:     info.XAuthority,
		XdgRuntimeDir:  info.XdgRuntimeDir,
		DBusAddress:    info.DBusAddress,
	}
}

func linuxInteractiveUser() string {
	env := currentLinuxGraphicalEnv()
	if !env.Active {
		return ""
	}
	return strings.TrimSpace(env.Username)
}

func wireLinuxRemoteConsentManager(mgr *remotesession.Manager, getEndpoint func() (apiBase, token, agentID string)) {
	linuxConsentEndpointMu.Lock()
	linuxConsentEndpointFn = getEndpoint
	linuxConsentEndpointMu.Unlock()

	if mgr == nil {
		return
	}
	mgr.SetInteractiveUser(linuxInteractiveUser)
	mgr.SetConsentPrompt(promptLinuxConsent)
	mgr.SetConsentReporter(func(ctx context.Context, sessionID string, decision remotesession.ConsentDecision) error {
		apiBase, token, agentID := getEndpoint()
		return reportRemoteConsentDecisionWithEndpoint(ctx, apiBase, token, agentID, sessionID, decision)
	})
	mgr.SetSessionStatusFetcher(func(ctx context.Context, sessionID string) (remotesession.RemoteSessionStatus, error) {
		apiBase, token, agentID := getEndpoint()
		return fetchRemoteSessionStatusWithEndpoint(ctx, apiBase, token, agentID, sessionID)
	})
	mgr.SetBannerFactory(func(opts remotesession.BannerOptions) (remotesession.SessionBanner, error) {
		env := currentLinuxGraphicalEnv()
		return newLinuxNotificationBanner(env, opts, func() {
			if opts.SessionID != "" {
				mgr.StopByUser(opts.SessionID, "banner-disconnect")
			}
		}), nil
	})
	mgr.SetScreenCapturerFactory(newLinuxScreenCapturerDeps)
}

// reportAgentInitiatedCloseIfNeeded sincroniza com o servidor os encerramentos
// decididos pelo agente Linux (banner, viewer-timeout, expiração, max-duration).
// Best-effort e idempotente no servidor (espelha remote_consent_prompt.go).
func reportAgentInitiatedCloseIfNeeded(sessionID, reason string) {
	switch reason {
	case "banner-disconnect", "viewer-timeout", "peer-timeout", "expired", "max-duration":
	default:
		return
	}
	linuxConsentEndpointMu.RLock()
	getEndpoint := linuxConsentEndpointFn
	linuxConsentEndpointMu.RUnlock()
	if getEndpoint == nil {
		return
	}
	go func() {
		apiBase, token, agentID := getEndpoint()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = reportRemoteSessionStopWithEndpoint(ctx, apiBase, token, agentID, sessionID, reason)
	}()
}

const waylandRestoreTokenPath = "/var/lib/discovery-rmm/wayland-restore-token"

func newLinuxScreenCapturerDeps(ctx context.Context, _ string, payload map[string]any) (remotesession.LinuxScreenSessionDeps, error) {
	info := inventory.DetectGraphicalSession(ctx)
	if !info.Active || strings.TrimSpace(info.DisplayServer) == "" {
		return remotesession.LinuxScreenSessionDeps{}, fmt.Errorf("nenhuma sessão gráfica Linux ativa")
	}

	clipEnv := remotesession.LinuxClipboardEnv{
		DisplayServer:  info.DisplayServer,
		Username:       info.Username,
		Display:        info.Display,
		WaylandDisplay: info.WaylandDisplay,
		XAuthority:     info.XAuthority,
		XdgRuntimeDir:  info.XdgRuntimeDir,
		DBusAddress:    info.DBusAddress,
		UID:            info.UID,
		GID:            info.GID,
	}

	if strings.EqualFold(info.DisplayServer, "wayland") {
		cap, err := screen.NewWaylandCapturer(
			info.DBusAddress,
			info.WaylandDisplay,
			info.XdgRuntimeDir,
			info.UID,
			info.GID,
			waylandRestoreTokenPath,
		)
		if err != nil {
			return remotesession.LinuxScreenSessionDeps{}, err
		}
		return remotesession.LinuxScreenSessionDeps{
			Capturer: cap,
			Injector: &remotesession.WaylandPortalInjectorAdapter{
				Portal:   cap,
				Capturer: cap,
				StreamID: cap.StreamNodeID(),
			},
			ClipboardEnv: clipEnv,
		}, nil
	}

	monitorIndex := 0
	if payload != nil {
		switch v := payload["monitorIndex"].(type) {
		case float64:
			if v >= 0 {
				monitorIndex = int(v)
			}
		case int:
			if v >= 0 {
				monitorIndex = v
			}
		}
	}
	cap, err := screen.NewX11Capturer(info.Display, info.XAuthority, monitorIndex)
	if err != nil {
		return remotesession.LinuxScreenSessionDeps{}, err
	}
	var injector remotesession.LinuxPointerKeyboardInjector
	if x11Target, ok := any(cap).(remotesession.X11InputTarget); ok {
		injector = remotesession.NewX11InjectorAdapter(x11Target)
	}
	return remotesession.LinuxScreenSessionDeps{
		Capturer:     cap,
		Injector:     injector,
		ClipboardEnv: clipEnv,
	}, nil
}

func consentTimeoutOutcome(accepted bool) string {
	if accepted {
		return "timeout-granted"
	}
	return "timeout-denied"
}

func resolveLinuxConsentUserHome(username string, uid uint32) (userName, homeDir string) {
	userName = strings.TrimSpace(username)
	var u *user.User
	var err error
	if userName != "" {
		u, err = user.Lookup(userName)
	}
	if (err != nil || u == nil) && uid != 0 {
		u, err = user.LookupId(strconv.FormatUint(uint64(uid), 10))
	}
	if err == nil && u != nil {
		if userName == "" {
			userName = u.Username
		}
		homeDir = u.HomeDir
	}
	if homeDir == "" && userName != "" {
		if userName == "root" {
			homeDir = "/root"
		} else {
			homeDir = "/home/" + userName
		}
	}
	return userName, homeDir
}

func buildLinuxUserCmd(ctx context.Context, env LinuxGraphicalEnv, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	var cmdEnv []string
	if env.Display != "" {
		cmdEnv = append(cmdEnv, "DISPLAY="+env.Display)
	}
	if env.WaylandDisplay != "" {
		cmdEnv = append(cmdEnv, "WAYLAND_DISPLAY="+env.WaylandDisplay)
	}
	if env.XAuthority != "" {
		cmdEnv = append(cmdEnv, "XAUTHORITY="+env.XAuthority)
	}
	if env.XdgRuntimeDir != "" {
		cmdEnv = append(cmdEnv, "XDG_RUNTIME_DIR="+env.XdgRuntimeDir)
	}
	if env.DBusAddress != "" {
		cmdEnv = append(cmdEnv, "DBUS_SESSION_BUS_ADDRESS="+env.DBusAddress)
	} else if env.UID != 0 {
		cmdEnv = append(cmdEnv, fmt.Sprintf("DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%d/bus", env.UID))
	}
	if uName, homeDir := resolveLinuxConsentUserHome(env.Username, env.UID); uName != "" || homeDir != "" {
		if uName != "" {
			cmdEnv = append(cmdEnv, "USER="+uName)
		}
		if homeDir != "" {
			cmdEnv = append(cmdEnv, "HOME="+homeDir)
		}
	}
	cmdEnv = append(cmdEnv, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	cmd.Env = cmdEnv

	attr := &syscall.SysProcAttr{Setpgid: true}
	if env.UID != 0 {
		attr.Credential = &syscall.Credential{Uid: env.UID, Gid: env.GID}
	}
	cmd.SysProcAttr = attr
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	return cmd
}

// promptLinuxConsent exibe o pedido de consentimento remoto na sessão gráfica
// ativa do usuário (sob UID/GID/env do usuário, nunca como root):
//  1. zenity --question (GNOME/Zorin/Ubuntu/XFCE)
//  2. kdialog --yesno (KDE Plasma)
//  3. D-Bus org.freedesktop.Notifications.Notify com ações ["allow","Permitir","deny","Recusar"]
func promptLinuxConsent(ctx context.Context, req remotesession.ConsentRequest) remotesession.ConsentDecision {
	env := currentLinuxGraphicalEnv()
	if !env.Active || strings.TrimSpace(env.Username) == "" {
		accepted := strings.EqualFold(req.TimeoutAction, "approve")
		return remotesession.ConsentDecision{
			Accepted:      accepted,
			Auto:          true,
			Outcome:       consentTimeoutOutcome(accepted),
			Reason:        "no-interactive-user",
			PromptBackend: "none",
			DecidedAt:     time.Now().UTC(),
		}
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem < timeout {
			timeout = rem
		}
	}
	if timeout <= 0 {
		accepted := strings.EqualFold(req.TimeoutAction, "approve")
		return remotesession.ConsentDecision{
			Accepted:      accepted,
			Auto:          true,
			Outcome:       consentTimeoutOutcome(accepted),
			Reason:        "deadline-exceeded",
			PromptBackend: "timeout",
			DecidedAt:     time.Now().UTC(),
		}
	}
	timeoutSec := int(timeout.Seconds())
	if timeoutSec < 1 {
		timeoutSec = 1
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		brand := strings.TrimSpace(req.BrandName)
		if brand == "" {
			brand = "Discovery RMM"
		}
		title = brand + " — Acesso Remoto"
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		op := strings.TrimSpace(req.Operator)
		if op == "" {
			op = "Um operador de suporte"
		}
		message = fmt.Sprintf("%s solicita acesso remoto à sua tela. Permitir?", op)
	}

	promptCtx, cancel := context.WithTimeout(ctx, timeout+2*time.Second)
	defer cancel()

	// Prioridade 1A: zenity (GNOME/Zorin/Ubuntu/XFCE)
	if _, err := exec.LookPath("zenity"); err == nil {
		cmd := buildLinuxUserCmd(promptCtx, env, "zenity",
			"--question",
			"--no-markup",
			"--title="+title,
			"--text="+message,
			"--ok-label=Permitir",
			"--cancel-label=Recusar",
			"--timeout="+strconv.Itoa(timeoutSec),
		)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		if promptCtx.Err() == nil && isLinuxDialogRuntimeError(err, stderr.String(), "zenity") {
			log.Printf("[remote-consent-linux] zenity falhou (%v, stderr=%q) — tentando fallback", err, strings.TrimSpace(stderr.String()))
		} else {
			return classifyLinuxDialogResult(err, promptCtx, req, "zenity")
		}
	}

	// Prioridade 1B: kdialog (KDE Plasma)
	if _, err := exec.LookPath("kdialog"); err == nil {
		cmd := buildLinuxUserCmd(promptCtx, env, "kdialog",
			"--title", title,
			"--yesno", message,
			"--yes-label", "Permitir",
			"--no-label", "Recusar",
		)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		if promptCtx.Err() == nil && isLinuxDialogRuntimeError(err, stderr.String(), "kdialog") {
			log.Printf("[remote-consent-linux] kdialog falhou (%v, stderr=%q) — tentando fallback", err, strings.TrimSpace(stderr.String()))
		} else {
			return classifyLinuxDialogResult(err, promptCtx, req, "kdialog")
		}
	}

	// Prioridade 2: D-Bus org.freedesktop.Notifications.Notify via gdbus (peer UID correto)
	if _, err := exec.LookPath("gdbus"); err == nil {
		if dec, ok := promptLinuxDBusNotification(promptCtx, env, req, title, message, timeoutSec); ok {
			return dec
		}
	}

	return remotesession.ConsentDecision{
		Accepted:      false,
		Auto:          true,
		Outcome:       "denied",
		Reason:        "nenhum backend de consentimento disponível (zenity/kdialog/gdbus)",
		PromptBackend: "none",
		DecidedAt:     time.Now().UTC(),
	}
}

func isLinuxDialogRuntimeError(err error, stderr, backend string) bool {
	if err == nil {
		return false
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return true
	}
	code := exitErr.ExitCode()
	if backend == "zenity" && code == 5 {
		return false // timeout normal do zenity
	}
	if code != 1 {
		return true // erro de execução/toolkit/display (ex.: 255, -1, 2, 127)
	}
	lower := strings.ToLower(stderr)
	for _, needle := range []string{
		"cannot open display",
		"failed to open display",
		"could not connect to display",
		"cannot connect to x server",
		"unable to initialize",
		"no display",
		"authorization required",
		"gtk-critical",
		"gtk-error",
		"qt.qpa",
		"fatal io error",
		"broken pipe",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func classifyLinuxDialogResult(err error, ctx context.Context, req remotesession.ConsentRequest, backend string) remotesession.ConsentDecision {
	now := time.Now().UTC()
	if err == nil {
		return remotesession.ConsentDecision{
			Accepted:      true,
			Auto:          false,
			Outcome:       "granted",
			Reason:        "user-approved",
			PromptBackend: backend,
			DecidedAt:     now,
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		accepted := strings.EqualFold(req.TimeoutAction, "approve")
		return remotesession.ConsentDecision{
			Accepted:      accepted,
			Auto:          true,
			Outcome:       consentTimeoutOutcome(accepted),
			Reason:        "timeout",
			PromptBackend: backend,
			DecidedAt:     now,
		}
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		code := exitErr.ExitCode()
		// zenity retorna 5 em timeout; 1 em Recusar/fechar janela.
		if backend == "zenity" && code == 5 {
			accepted := strings.EqualFold(req.TimeoutAction, "approve")
			return remotesession.ConsentDecision{
				Accepted:      accepted,
				Auto:          true,
				Outcome:       consentTimeoutOutcome(accepted),
				Reason:        "timeout",
				PromptBackend: backend,
				DecidedAt:     now,
			}
		}
	}
	return remotesession.ConsentDecision{
		Accepted:      false,
		Auto:          false,
		Outcome:       "denied",
		Reason:        "user-denied",
		PromptBackend: backend,
		DecidedAt:     now,
	}
}

func promptLinuxDBusNotification(ctx context.Context, env LinuxGraphicalEnv, req remotesession.ConsentRequest, title, message string, timeoutSec int) (remotesession.ConsentDecision, bool) {
	// Escuta ActionInvoked na sessão do usuário antes de disparar Notify.
	monCtx, monCancel := context.WithCancel(ctx)
	defer monCancel()
	monCmd := buildLinuxUserCmd(monCtx, env, "gdbus", "monitor", "--session",
		"--dest", "org.freedesktop.Notifications",
		"--object-path", "/org/freedesktop/Notifications",
	)
	stdout, err := monCmd.StdoutPipe()
	if err != nil {
		return remotesession.ConsentDecision{}, false
	}
	if err := monCmd.Start(); err != nil {
		return remotesession.ConsentDecision{}, false
	}
	defer func() {
		monCancel()
		_ = monCmd.Wait()
	}()

	// Dispara notificação com ações ["allow","Permitir","deny","Recusar"].
	notifyCmd := buildLinuxUserCmd(ctx, env, "gdbus", "call", "--session",
		"--dest", "org.freedesktop.Notifications",
		"--object-path", "/org/freedesktop/Notifications",
		"--method", "org.freedesktop.Notifications.Notify",
		"Discovery RMM", "0", "dialog-information",
		title, message,
		`["allow", "Permitir", "deny", "Recusar"]`,
		`{"urgency": <byte 2>}`,
		strconv.Itoa(timeoutSec*1000),
	)
	out, err := notifyCmd.Output()
	if err != nil {
		log.Printf("[remote-consent-linux] gdbus Notify falhou: %v", err)
		return remotesession.ConsentDecision{}, false
	}
	notifID := parseGDBusUint32(string(out))

	decisionCh := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			id, act, ok := parseActionInvokedLine(scanner.Text())
			if !ok {
				continue
			}
			if notifID != "" && id != notifID {
				continue
			}
			if act == "allow" || act == "deny" {
				decisionCh <- act
				return
			}
		}
	}()

	select {
	case act := <-decisionCh:
		accepted := act == "allow"
		outcome := "denied"
		if accepted {
			outcome = "granted"
		}
		return remotesession.ConsentDecision{
			Accepted:      accepted,
			Auto:          false,
			Outcome:       outcome,
			Reason:        "user-" + act,
			PromptBackend: "dbus-notification",
			DecidedAt:     time.Now().UTC(),
		}, true
	case <-ctx.Done():
		if notifID != "" {
			cctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			_ = buildLinuxUserCmd(cctx, env, "gdbus", "call", "--session",
				"--dest", "org.freedesktop.Notifications",
				"--object-path", "/org/freedesktop/Notifications",
				"--method", "org.freedesktop.Notifications.CloseNotification",
				notifID,
			).Run()
			c()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			accepted := strings.EqualFold(req.TimeoutAction, "approve")
			return remotesession.ConsentDecision{
				Accepted:      accepted,
				Auto:          true,
				Outcome:       consentTimeoutOutcome(accepted),
				Reason:        "timeout",
				PromptBackend: "dbus-notification",
				DecidedAt:     time.Now().UTC(),
			}, true
		}
		return remotesession.ConsentDecision{
			Accepted:      false,
			Auto:          true,
			Outcome:       "stopped-by-server",
			Reason:        "stopped_by_server",
			PromptBackend: "dbus-notification",
			DecidedAt:     time.Now().UTC(),
		}, true
	}
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseActionInvokedLine extrai (notifID, action) de uma linha do `gdbus monitor`,
// aceitando tanto `(42, 'allow')` quanto `(uint32 42, 'allow')` com verificação
// exata de fronteira numérica.
func parseActionInvokedLine(line string) (string, string, bool) {
	idx := strings.Index(line, "ActionInvoked")
	if idx < 0 {
		return "", "", false
	}
	rest := line[idx+len("ActionInvoked"):]
	open := strings.IndexByte(rest, '(')
	if open < 0 {
		return "", "", false
	}
	close := strings.LastIndexByte(rest[open:], ')')
	if close < 0 {
		return "", "", false
	}
	args := strings.TrimSpace(rest[open+1 : open+close])
	comma := strings.IndexByte(args, ',')
	if comma < 0 {
		return "", "", false
	}
	idPart := strings.TrimSpace(args[:comma])
	if strings.HasPrefix(idPart, "uint32") {
		after := idPart[len("uint32"):]
		if len(after) == 0 || (after[0] != ' ' && after[0] != '\t') {
			return "", "", false
		}
		idPart = strings.TrimSpace(after)
	}
	if !isAllASCIIDigits(idPart) {
		return "", "", false
	}
	actPart := strings.TrimSpace(args[comma+1:])
	if len(actPart) >= 2 && ((actPart[0] == '\'' && actPart[len(actPart)-1] == '\'') || (actPart[0] == '"' && actPart[len(actPart)-1] == '"')) {
		actPart = actPart[1 : len(actPart)-1]
	}
	if actPart == "" {
		return "", "", false
	}
	return idPart, actPart, true
}

func parseGDBusUint32(s string) string {
	// Saída esperada: "(uint32 42,)\n" ou "(42,)\n"
	open := strings.IndexByte(s, '(')
	close := strings.LastIndexByte(s, ')')
	if open < 0 || close <= open {
		return ""
	}
	inner := strings.TrimSpace(s[open+1 : close])
	inner = strings.TrimSuffix(inner, ",")
	inner = strings.TrimSpace(inner)
	if strings.HasPrefix(inner, "uint32") {
		after := inner[len("uint32"):]
		if len(after) == 0 || (after[0] != ' ' && after[0] != '\t') {
			return ""
		}
		inner = strings.TrimSpace(after)
	}
	if !isAllASCIIDigits(inner) {
		return ""
	}
	return inner
}

// ── Banner de sessão ativa (D-Bus Notifications com botão "Encerrar sessão") ──

type linuxNotificationBanner struct {
	env          LinuxGraphicalEnv
	opts         remotesession.BannerOptions
	onDisconnect func()

	mu      sync.Mutex
	closed  bool
	notifID string
	cancel  context.CancelFunc
	done    chan struct{}
}

func newLinuxNotificationBanner(env LinuxGraphicalEnv, opts remotesession.BannerOptions, onDisconnect func()) *linuxNotificationBanner {
	b := &linuxNotificationBanner{
		env:          env,
		opts:         opts,
		onDisconnect: onDisconnect,
		done:         make(chan struct{}),
	}
	b.start()
	return b
}

func (b *linuxNotificationBanner) start() {
	if !b.env.Active {
		close(b.done)
		return
	}
	if _, err := exec.LookPath("gdbus"); err != nil {
		close(b.done)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel

	title := strings.TrimSpace(b.opts.BrandName)
	if title == "" {
		title = "Discovery RMM"
	}
	title += " — Sessão Remota Ativa"
	text := strings.TrimSpace(b.opts.Text)
	if text == "" {
		op := strings.TrimSpace(b.opts.Operator)
		if op == "" {
			op = "Um operador de suporte"
		}
		text = fmt.Sprintf("%s está conectado à sua tela.", op)
	}
	actions := `[]`
	if b.opts.AllowDisconnect {
		actions = `["disconnect", "Encerrar sessão"]`
	}

	go func() {
		defer close(b.done)
		var monStdout io.ReadCloser
		var monCmd *exec.Cmd
		if b.opts.AllowDisconnect {
			monCmd = buildLinuxUserCmd(ctx, b.env, "gdbus", "monitor", "--session",
				"--dest", "org.freedesktop.Notifications",
				"--object-path", "/org/freedesktop/Notifications",
			)
			if p, err := monCmd.StdoutPipe(); err == nil {
				if err := monCmd.Start(); err == nil {
					monStdout = p
				}
			}
		}

		notifyCmd := buildLinuxUserCmd(ctx, b.env, "gdbus", "call", "--session",
			"--dest", "org.freedesktop.Notifications",
			"--object-path", "/org/freedesktop/Notifications",
			"--method", "org.freedesktop.Notifications.Notify",
			"Discovery RMM", "0", "video-display",
			title, text, actions, `{"resident": <true>, "urgency": <byte 1>}`, "0",
		)
		if out, err := notifyCmd.Output(); err == nil {
			b.mu.Lock()
			b.notifID = parseGDBusUint32(string(out))
			b.mu.Unlock()
		}

		if monStdout != nil {
			scanner := bufio.NewScanner(monStdout)
			for scanner.Scan() {
				id, act, ok := parseActionInvokedLine(scanner.Text())
				if !ok || act != "disconnect" {
					continue
				}
				b.mu.Lock()
				expectedID := b.notifID
				b.mu.Unlock()
				if expectedID == "" || id == expectedID {
					if b.onDisconnect != nil {
						go b.onDisconnect()
					}
					break
				}
			}
			_ = monCmd.Wait()
		}
	}()
}

func (b *linuxNotificationBanner) RequestClose() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	cancel := b.cancel
	notifID := b.notifID
	b.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if notifID != "" {
		go func() {
			cctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			defer c()
			_ = buildLinuxUserCmd(cctx, b.env, "gdbus", "call", "--session",
				"--dest", "org.freedesktop.Notifications",
				"--object-path", "/org/freedesktop/Notifications",
				"--method", "org.freedesktop.Notifications.CloseNotification",
				notifID,
			).Run()
		}()
	}
}

func (b *linuxNotificationBanner) Close() {
	b.RequestClose()
	select {
	case <-b.done:
	case <-time.After(2 * time.Second):
	}
}
