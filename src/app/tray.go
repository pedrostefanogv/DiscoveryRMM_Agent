package app

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	"discovery/app/core/processutil"
)

const (
	trayIconStateUnknown int32 = iota
	trayIconStateNormal
	trayIconStateProvisioning
	trayIconStateOffline
)

func resolveTrayIconState(configured bool, connected bool) int32 {
	if !configured {
		return trayIconStateProvisioning
	}
	if !connected {
		return trayIconStateOffline
	}
	return trayIconStateNormal
}

func (a *App) currentTrayIconState() int32 {
	configured := a.hasServerCredentialsEffective()
	if !configured {
		return resolveTrayIconState(false, false)
	}
	status := a.GetAgentStatus()
	return resolveTrayIconState(true, status.Connected)
}

func (a *App) trayIconForState(state int32) []byte {
	switch state {
	case trayIconStateProvisioning:
		if len(a.trayProvisioning) > 0 {
			return a.trayProvisioning
		}
	case trayIconStateOffline:
		if len(a.trayOffline) > 0 {
			return a.trayOffline
		}
	default:
		if custom := a.cachedTrayIconBytes(); len(custom) > 0 {
			return custom
		}
	}
	return a.trayIcon
}

func (a *App) syncTrayVisualState() {
	if a.systemTray == nil {
		return
	}
	state := a.currentTrayIconState()
	if a.trayIconState.Load() == state {
		return
	}
	icon := a.trayIconForState(state)
	if len(icon) == 0 {
		return
	}
	a.systemTray.SetIcon(icon)
	a.trayIconState.Store(state)
}

func (a *App) runTrayStateLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.syncTrayVisualState()
			a.updateTrayMenu()
			a.updateTrayTooltip()
		}
	}
}

// startTray initialises the system-tray icon using the Wails v3 native tray.
// The icon bytes come from a.trayIcon (set via AppStartupOptions.TrayIcon).
// It must be called after the Wails application is created (a.app != nil).
func (a *App) startTray() {
	if a.app == nil {
		log.Println("[tray] aviso: aplicação Wails não disponível; tray não iniciado")
		return
	}

	a.trayReady.Store(false)
	a.trayIconState.Store(trayIconStateUnknown)

	// Cria o tray nativo do Wails v3.
	tray := a.app.SystemTray().New()
	a.systemTray = tray

	tray.SetTooltip(a.effectiveBrandName())

	// Clique simples/duplo: mostra a janela fora da thread da janela do tray
	// (wndProc do Wails v3 roda síncrono na main thread; chamar ShowMainWindow
	// síncrono permite reentrância da bomba de mensagens COM/STA do WebView2,
	// ex: WM_LBUTTONUP + WM_LBUTTONDBLCLK, causando deadlock em ensureMainWindow).
	tray.OnClick(func() {
		go a.safeTrayAction("tray-click", func() {
			a.ShowMainWindow()
		})
	})
	tray.OnDoubleClick(func() {
		go a.safeTrayAction("tray-double-click", func() {
			a.ShowMainWindow()
		})
	})

	// Menu do tray.
	menu := a.app.Menu().New()

	// ── Submenu de status (informativo, itens desabilitados) ──
	// Mostra o estado atual do agente de forma visível no tray.
	statusMenu := menu.AddSubmenu("Status")
	a.trayStatusHostname = statusMenu.Add("Hostname: —")
	a.trayStatusHostname.SetEnabled(false)
	a.trayStatusVersion = statusMenu.Add("Versão: —")
	a.trayStatusVersion.SetEnabled(false)
	a.trayStatusConnection = statusMenu.AddCheckbox("Conectado", false)
	a.trayStatusConnection.SetEnabled(false)

	// ── Ações ──
	menu.Add("Abrir").OnClick(func(_ *uiContext) {
		go a.safeTrayAction("tray-menu-open", func() {
			a.ShowMainWindow()
		})
	})

	menu.Add("Abrir Chamado").OnClick(func(_ *uiContext) {
		go a.safeTrayAction("tray-menu-new-ticket", func() {
			a.ShowMainWindow()
			a.EmitEvent("support:open_new_ticket")
		})
	})

	// Debug-only: "Abrir no navegador" menu item.
	// Only shown when the debug HTTP server is running.
	if a.RuntimeFlags.DebugMode && a.GetDebugHTTPPort() > 0 {
		displayURL := fmt.Sprintf("http://127.0.0.1:%d", a.GetDebugHTTPPort())
		launchURL := a.GetDebugHTTPURL()
		menu.Add("Abrir no navegador").OnClick(func(_ *uiContext) {
			a.safeTrayAction("tray-menu-browser", func() {
				cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", launchURL)
				processutil.HideWindow(cmd)
				_ = cmd.Start()

				// Log na UI sem expor o token de sessão
				a.Logs.Append("[debug-http] abrindo " + displayURL + " no navegador")
			})
		})
	}

	menu.AddSeparator()

	menu.Add("Sair").OnClick(func(_ *uiContext) {
		a.safeTrayAction("tray-menu-quit", func() {
			a.RequestAppClose()
			go a.QuitApp()
		})
	})

	tray.SetMenu(menu)

	a.trayReady.Store(true)
	a.syncTrayVisualState()
	a.updateTrayMenu()
	a.updateTrayTooltip()
	go a.runTrayStateLoop()
	log.Println("[tray] pronto: icone e menu inicializados (Wails v3 nativo)")
}

// updateTrayMenu atualiza dinamicamente os itens de status do menu do tray
// (hostname, versão e estado de conexão). Deve ser chamado sempre que o
// estado do agente mudar (ex: no loop de estado do tray).
//
// IMPORTANTE: usa apenas dados locais (os.Hostname, Version, GetAgentStatus)
// para evitar chamadas HTTP ao servidor a cada ciclo (GetStatusOverview faz
// uma requisição a /api/v1/agent-auth/me/realtime/status).
func (a *App) updateTrayMenu() {
	if a == nil || !a.trayReady.Load() || a.systemTray == nil {
		return
	}
	a.safeTrayAction("tray-update-menu", func() {
		if a.trayStatusHostname != nil {
			host := ""
			if h, err := os.Hostname(); err == nil {
				host = strings.TrimSpace(h)
			}
			if host == "" {
				host = "—"
			}
			a.trayStatusHostname.SetLabel("Hostname: " + host)
		}
		if a.trayStatusVersion != nil {
			ver := strings.TrimSpace(Version)
			if ver == "" {
				ver = "dev"
			}
			a.trayStatusVersion.SetLabel("Versão: " + ver)
		}
		if a.trayStatusConnection != nil {
			a.trayStatusConnection.SetChecked(a.GetAgentStatus().Connected)
		}
	})
}

func formatTrayTooltip(brand string, remoteSessions int32, connected bool) string {
	b := strings.TrimSpace(brand)
	if b == "" {
		b = defaultBrandAppName
	}
	if remoteSessions > 0 {
		if remoteSessions == 1 {
			return b + " - 1 sessão remota ativa"
		}
		return fmt.Sprintf("%s - %d sessões remotas ativas", b, remoteSessions)
	}
	if connected {
		return b + " - Online"
	}
	return b + " - Offline"
}

// updateTrayTooltip atualiza o tooltip do tray com o estado de conexão.
// Mantém a indicação de sessões remotas ativas quando houver.
//
// Usa apenas dados locais (GetAgentStatus) — sem chamadas HTTP.
func (a *App) updateTrayTooltip() {
	if a == nil || !a.trayReady.Load() || a.systemTray == nil {
		return
	}
	a.safeTrayAction("tray-tooltip", func() {
		brand := a.effectiveBrandName()
		// Sessões remotas ativas têm prioridade na indicação.
		if count := a.activeRemoteSessions.Load(); count > 0 {
			a.systemTray.SetTooltip(formatTrayTooltip(brand, count, false))
			return
		}

		// Modo eficiência tem prioridade sobre o estado de conexão.
		if efficiencyModeEnabled {
			// O updateTrayIdleState cuida do tooltip nesse modo.
			return
		}

		st := a.GetAgentStatus()
		tip := formatTrayTooltip(brand, 0, st.Connected)
		if st.NetworkMetered {
			tip += " — Rede limitada (downloads adiados)"
		}
		a.systemTray.SetTooltip(tip)
	})
}

func (a *App) safeTrayAction(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[tray] PANIC em callback '%s': %v\n%s", name, r, debug.Stack())
		}
	}()
	fn()
}

func (a *App) updateTrayIdleState(idle bool, supported bool) {
	if a == nil || !a.trayReady.Load() || a.systemTray == nil {
		return
	}

	a.safeTrayAction("tray-idle-state", func() {
		brand := a.effectiveBrandName()
		if !efficiencyModeEnabled {
			a.systemTray.SetTooltip(brand)
			return
		}

		if !supported {
			a.systemTray.SetTooltip(brand)
			return
		}

		if idle {
			a.systemTray.SetTooltip(brand + " - Modo de eficiência ativo (aguardo)")
			return
		}

		a.systemTray.SetTooltip(brand + " - Processando")
	})
}

// syncRemoteSessionTray atualiza o tooltip da tray com indicacao de sessoes
// remotas ativas, fornecendo visibilidade ao usuario local.
func (a *App) syncRemoteSessionTray() {
	if a == nil || !a.trayReady.Load() || a.systemTray == nil {
		return
	}

	a.safeTrayAction("tray-remote-session", func() {
		brand := a.effectiveBrandName()
		count := a.activeRemoteSessions.Load()
		if count <= 0 {
			if efficiencyModeEnabled {
				a.systemTray.SetTooltip(brand)
			} else {
				a.updateTrayTooltip()
			}
			return
		}
		a.systemTray.SetTooltip(formatTrayTooltip(brand, count, false))
	})
}
