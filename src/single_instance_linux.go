//go:build linux && wailsui

package main

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func desktopSingleInstanceSocketPath() string {
	if runtimeDir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); runtimeDir != "" {
		return filepath.Join(runtimeDir, "discovery-desktop.sock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("discovery-desktop-%d.sock", os.Getuid()))
}

// trySignalExistingDesktopInstance tenta focar uma instância já aberta de
// discovery-agent-desktop via $XDG_RUNTIME_DIR/discovery-desktop.sock.
// Retorna true se outra instância respondeu ao sinal "open".
func trySignalExistingDesktopInstance(openWindow bool) bool {
	sockPath := desktopSingleInstanceSocketPath()
	conn, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(1 * time.Second))
	cmd := "ping\n"
	if openWindow {
		cmd = "open\n"
	}
	if _, err := conn.Write([]byte(cmd)); err != nil {
		return false
	}
	return true
}

// startDesktopSingleInstanceListener escuta comandos "open" em
// $XDG_RUNTIME_DIR/discovery-desktop.sock para trazer a janela existente para
// frente quando o usuário clica no atalho do menu (--open).
func startDesktopSingleInstanceListener(onOpen func()) func() {
	sockPath := desktopSingleInstanceSocketPath()
	_ = os.Remove(sockPath)
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		log.Printf("[single-instance] aviso: falha ao escutar %s: %v", sockPath, err)
		return func() {}
	}
	_ = os.Chmod(sockPath, 0o600)

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				line, err := bufio.NewReader(c).ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimSpace(line) == "open" && onOpen != nil {
					onOpen()
				}
			}(conn)
		}
	}()

	return func() {
		_ = l.Close()
		_ = os.Remove(sockPath)
	}
}
