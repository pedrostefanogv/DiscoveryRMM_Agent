//go:build linux

package app

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// sdNotify envia notificações de ciclo de vida ao systemd (READY=1, WATCHDOG=1, STOPPING=1)
// usando o socket unixgram em NOTIFY_SOCKET. No-op quando não rodando sob systemd.
func sdNotify(state string) {
	socketPath := strings.TrimSpace(os.Getenv("NOTIFY_SOCKET"))
	if socketPath == "" {
		return
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: socketPath, Net: "unixgram"})
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(state))
}

func startSystemdWatchdog(ctx context.Context) {
	usecStr := strings.TrimSpace(os.Getenv("WATCHDOG_USEC"))
	if usecStr == "" {
		return
	}
	usec, err := strconv.ParseInt(usecStr, 10, 64)
	if err != nil || usec <= 0 {
		return
	}
	interval := time.Duration(usec) * time.Microsecond / 2
	if interval < 5*time.Second {
		interval = 5 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sdNotify("WATCHDOG=1")
			}
		}
	}()
}

// RunServiceMode executa o core headless do Discovery Agent no Linux (daemon systemd).
func RunServiceMode() {
	log.Println("[service] iniciando Discovery RMM Agent (Linux headless daemon)")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := NewApp(AppStartupOptions{})
	a.RuntimeFlags.ServiceMode = true

	if err := a.RunCore(ctx); err != nil {
		log.Fatalf("[service] falha ao iniciar core: %v", err)
	}

	sdNotify("READY=1")
	cleanupStaleLinuxRollbackBackup()
	startSystemdWatchdog(ctx)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	sig := <-sigCh
	log.Printf("[service] sinal recebido (%s) — encerrando graciosamente", sig)
	sdNotify("STOPPING=1")
	cancel()
	_ = a.ServiceShutdown()
	log.Println("[service] encerramento concluído")
}

// cleanupStaleLinuxRollbackBackup remove o backup .bak gerado pelo self-update
// após o daemon subir saudável (RunCore + READY=1). Sem essa limpeza, um crash
// não relacionado meses depois acionaria discovery-agent-rollback.service e
// faria downgrade silencioso para um binário antigo.
func cleanupStaleLinuxRollbackBackup() {
	candidates := []string{"/usr/bin/discovery-agent.bak"}
	if exe, err := os.Executable(); err == nil {
		if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
			exe = resolved
		}
		if bak := exe + ".bak"; bak != candidates[0] {
			candidates = append(candidates, bak)
		}
	}
	for _, path := range candidates {
		if err := os.Remove(path); err == nil {
			log.Printf("[service] backup de rollback removido após startup saudável: %s", path)
		} else if !os.IsNotExist(err) {
			log.Printf("[service] aviso: não foi possível remover backup de rollback %s: %v", path, err)
		}
	}
}

// IsWindowsServiceProcess retorna sempre false no Linux.
func IsWindowsServiceProcess() bool { return false }
