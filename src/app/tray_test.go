package app

import (
	"bytes"
	"strings"
	"testing"

	"discovery/app/agentconfig"
	"discovery/app/coreagent"
)

func TestResolveTrayIconState(t *testing.T) {
	tests := []struct {
		name       string
		configured bool
		connected  bool
		want       int32
	}{
		{name: "not provisioned uses provisioning icon", configured: false, connected: false, want: trayIconStateProvisioning},
		{name: "offline provisioned uses offline icon", configured: true, connected: false, want: trayIconStateOffline},
		{name: "connected provisioned uses normal icon", configured: true, connected: true, want: trayIconStateNormal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveTrayIconState(tt.configured, tt.connected); got != tt.want {
				t.Fatalf("resolveTrayIconState(%t, %t) = %d, want %d", tt.configured, tt.connected, got, tt.want)
			}
		})
	}
}

func TestTrayIconForStateFallsBackToNormal(t *testing.T) {
	a := &App{
		trayIcon:         []byte("normal"),
		trayProvisioning: []byte("provisioning"),
	}

	if got := a.trayIconForState(trayIconStateProvisioning); !bytes.Equal(got, []byte("provisioning")) {
		t.Fatalf("trayIconForState(provisioning) = %q, want provisioning", string(got))
	}

	if got := a.trayIconForState(trayIconStateOffline); !bytes.Equal(got, []byte("normal")) {
		t.Fatalf("trayIconForState(offline) fallback = %q, want normal", string(got))
	}
}

// Regressão do relato (ícone laranja eterno): a UI companion roda sem elevação
// e não consegue ler o config.json — endurecido para SYSTEM/Administrators.
// O estado "provisionado" tem de vir do serviço pelo snapshot IPC; sem isso o
// tray fica preso em provisioning mesmo com o agente online.
func TestTrayIconUsesCompanionOnboardingWhenLocalConfigUnreadable(t *testing.T) {
	prev := hasServerCredentials
	hasServerCredentials = func() bool { return false }
	t.Cleanup(func() { hasServerCredentials = prev })

	a := &App{ipcClient: &IPCClient{}}
	a.storeCompanionOnboarding("normal", true, "", "")

	if got := a.currentTrayIconState(); got == trayIconStateProvisioning {
		t.Fatal("com o serviço reportando configured=true o tray não pode ficar em provisioning (laranja)")
	}
}

// Sem snapshot do serviço (UI recém-aberta) o padrão seguro continua sendo
// "não provisionado": não inventamos provisionamento sem evidência.
func TestTrayIconStaysProvisioningWithoutCompanionSnapshot(t *testing.T) {
	prev := hasServerCredentials
	hasServerCredentials = func() bool { return false }
	t.Cleanup(func() { hasServerCredentials = prev })

	a := &App{ipcClient: &IPCClient{}}
	if got := a.currentTrayIconState(); got != trayIconStateProvisioning {
		t.Fatalf("sem snapshot do serviço, tray state = %d, esperado provisioning", got)
	}
}

// Regressão de ponta a ponta do caminho REAL: o payload do serviço
// (agent:status_snapshot, com as chaves onboarding*) precisa atravessar
// handleCompanionSnapshotEvent e mudar o ícone do tray. Os testes acima montam
// o estado por storeCompanionOnboarding direto; este cobre o mapeamento das
// chaves que o serviço envia (ipc_app_integration.go: onboardingConfigured).
func TestCompanionSnapshotFeedsTrayState(t *testing.T) {
	prev := hasServerCredentials
	hasServerCredentials = func() bool { return false }
	t.Cleanup(func() { hasServerCredentials = prev })

	a := &App{ipcClient: &IPCClient{}}
	a.handleCompanionSnapshotEvent(map[string]any{
		"name":                 "agent:status_snapshot",
		"connected":            true,
		"transportConnected":   true,
		"onboardingMode":       "normal",
		"onboardingConfigured": true,
		"onboardingMessage":    nil,
	})

	if got := a.currentTrayIconState(); got == trayIconStateProvisioning {
		t.Fatal("snapshot real do serviço com onboardingConfigured=true deve tirar o tray de provisioning")
	}

	// E o inverso: snapshot dizendo que o agente NÃO tem credenciais mantém o laranja.
	b := &App{ipcClient: &IPCClient{}}
	b.handleCompanionSnapshotEvent(map[string]any{
		"name":                 "agent:status_snapshot",
		"connected":            false,
		"onboardingMode":       "awaiting-auto-provisioning",
		"onboardingConfigured": false,
	})
	if got := b.currentTrayIconState(); got != trayIconStateProvisioning {
		t.Fatalf("onboardingConfigured=false deve manter provisioning, veio %d", got)
	}
}

// Serviço reportando configured=false precisa manter o laranja (agente
// realmente sem credenciais).
func TestTrayIconHonoursCompanionConfiguredFalse(t *testing.T) {
	prev := hasServerCredentials
	hasServerCredentials = func() bool { return false }
	t.Cleanup(func() { hasServerCredentials = prev })

	a := &App{ipcClient: &IPCClient{}}
	a.storeCompanionOnboarding("awaiting-auto-provisioning", false, "aguardando auto-provisioning", "not-provisioned")

	if got := a.currentTrayIconState(); got != trayIconStateProvisioning {
		t.Fatalf("configured=false do serviço deve manter provisioning, veio %d", got)
	}
}

type stubSystemTray struct {
	tooltip string
	icon    []byte
	menu    uiMenu
}

func (s *stubSystemTray) SetIcon(icon []byte)       { s.icon = icon }
func (s *stubSystemTray) SetTooltip(tooltip string) { s.tooltip = tooltip }
func (s *stubSystemTray) OnClick(fn func())         {}
func (s *stubSystemTray) OnDoubleClick(fn func())   {}
func (s *stubSystemTray) SetMenu(menu uiMenu)       { s.menu = menu }

func TestEffectiveBrandNames(t *testing.T) {
	a := &App{}
	if got := a.effectiveBrandName(); got != "Discovery" {
		t.Fatalf("default effectiveBrandName = %q, want Discovery", got)
	}
	if got := a.effectiveBrandDisplayName(); got != "Discovery Agent" {
		t.Fatalf("default effectiveBrandDisplayName = %q, want Discovery Agent", got)
	}

	a.AgentConfig.BrandingSettings = agentconfig.AgentBrandingConfig{
		ApplicationName: "Acme RMM",
		CompanyName:     "Acme Managed Services",
	}
	if got := a.effectiveBrandName(); got != "Acme RMM" {
		t.Fatalf("effectiveBrandName = %q, want Acme RMM", got)
	}
	if got := a.effectiveBrandDisplayName(); got != "Acme Managed Services" {
		t.Fatalf("effectiveBrandDisplayName = %q, want Acme Managed Services", got)
	}

	a.AgentConfig.BrandingSettings.CompanyName = ""
	if got := a.effectiveBrandDisplayName(); got != "Acme RMM" {
		t.Fatalf("effectiveBrandDisplayName fallback to ApplicationName = %q, want Acme RMM", got)
	}
}

func TestFormatTrayTooltip(t *testing.T) {
	tests := []struct {
		name           string
		brand          string
		remoteSessions int32
		connected      bool
		want           string
	}{
		{name: "empty brand falls back online", brand: "", remoteSessions: 0, connected: true, want: "Discovery - Online"},
		{name: "empty brand falls back offline", brand: "", remoteSessions: 0, connected: false, want: "Discovery - Offline"},
		{name: "branded online", brand: "Acme RMM", remoteSessions: 0, connected: true, want: "Acme RMM - Online"},
		{name: "branded offline", brand: "Acme RMM", remoteSessions: 0, connected: false, want: "Acme RMM - Offline"},
		{name: "single active remote session", brand: "Acme RMM", remoteSessions: 1, connected: true, want: "Acme RMM - 1 sessão remota ativa"},
		{name: "multiple active remote sessions", brand: "Acme RMM", remoteSessions: 3, connected: true, want: "Acme RMM - 3 sessões remotas ativas"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatTrayTooltip(tt.brand, tt.remoteSessions, tt.connected); got != tt.want {
				t.Fatalf("formatTrayTooltip(%q, %d, %t) = %q, want %q", tt.brand, tt.remoteSessions, tt.connected, got, tt.want)
			}
		})
	}
}

func TestUpdateTrayTooltipLiveBrandingRefresh(t *testing.T) {
	tray := &stubSystemTray{}
	a := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{ServiceMode: false},
		},
		ipcClient:  &IPCClient{},
		systemTray: tray,
	}
	a.trayReady.Store(true)

	a.updateTrayTooltip()
	if tray.tooltip != "Discovery - Offline" {
		t.Fatalf("initial tooltip = %q, want %q", tray.tooltip, "Discovery - Offline")
	}

	// Simulate live branding:updated event arriving from service via IPC.
	a.handleCompanionBrandingEvent(map[string]any{
		"applicationName": "Partner Desk",
		"companyName":     "Partner Corp",
		"primaryColor":    "#2563eb",
	})
	if tray.tooltip != "Partner Desk - Offline" {
		t.Fatalf("live branded tooltip = %q, want %q", tray.tooltip, "Partner Desk - Offline")
	}

	a.activeRemoteSessions.Store(2)
	a.updateTrayTooltip()
	if tray.tooltip != "Partner Desk - 2 sessões remotas ativas" {
		t.Fatalf("remote session tooltip = %q, want %q", tray.tooltip, "Partner Desk - 2 sessões remotas ativas")
	}
}

func TestTrayIconForStateUsesCachedFaviconOnlyForNormalState(t *testing.T) {
	defaultNormal := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1}
	provIcon := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 2}
	offlineIcon := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 3}
	customFavicon := []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00}

	a := &App{
		trayIcon:         defaultNormal,
		trayProvisioning: provIcon,
		trayOffline:      offlineIcon,
		trayIconBytes:    customFavicon,
	}

	if got := a.trayIconForState(trayIconStateNormal); string(got) != string(customFavicon) {
		t.Fatalf("normal state should return custom cached favicon, got %x", got)
	}
	if got := a.trayIconForState(trayIconStateProvisioning); string(got) != string(provIcon) {
		t.Fatalf("provisioning state should keep provisioning icon, got %x", got)
	}
	if got := a.trayIconForState(trayIconStateOffline); string(got) != string(offlineIcon) {
		t.Fatalf("offline state should keep offline icon, got %x", got)
	}

	a.brandingMu.Lock()
	a.trayIconBytes = nil
	a.brandingMu.Unlock()
	if got := a.trayIconForState(trayIconStateNormal); string(got) != string(defaultNormal) {
		t.Fatalf("without custom favicon normal state should fallback to embedded icon, got %x", got)
	}

	// Companion mode receiving branding:updated with faviconDataUrl must update tray icon live.
	compTray := &stubSystemTray{}
	compApp := &App{
		CoreAgent: coreagent.CoreAgent{
			RuntimeFlags: RuntimeFlags{ServiceMode: false},
		},
		ipcClient:        &IPCClient{},
		systemTray:       compTray,
		trayIcon:         defaultNormal,
		trayProvisioning: provIcon,
		trayOffline:      offlineIcon,
	}
	compApp.trayReady.Store(true)
	prevCreds := hasServerCredentials
	hasServerCredentials = func() bool { return true }
	t.Cleanup(func() { hasServerCredentials = prevCreds })
	compApp.handleCompanionSnapshotEvent(map[string]any{
		"name":                 "agent:status_snapshot",
		"connected":            true,
		"transportConnected":   true,
		"onboardingMode":       "normal",
		"onboardingConfigured": true,
	})

	compApp.handleCompanionBrandingEvent(map[string]any{
		"applicationName": "Live Brand",
		"faviconDataUrl":  encodeBrandingDataURI("image/x-icon", customFavicon),
	})
	if string(compApp.trayIconForState(trayIconStateNormal)) != string(customFavicon) {
		t.Fatalf("companion tray icon was not updated from faviconDataUrl")
	}
	if compApp.trayIconState.Load() != trayIconStateNormal {
		t.Fatalf("trayIconState = %d, want normal (%d)", compApp.trayIconState.Load(), trayIconStateNormal)
	}
}

// Regressão do deadlock de reentrância no tray: Wails v3 executa os callbacks
// OnClick/OnDoubleClick/menu.OnClick sincronamente dentro do wndProc na main
// thread. Chamar ShowMainWindow() síncrono ali permite reentrância do message
// pump durante a criação COM/STA do WebView2 (ex.: duplo-clique enviando
// WM_LBUTTONUP + WM_LBUTTONDBLCLK), travando a main thread em ensureMainWindow.
func TestTrayShowMainWindowRunsAsync(t *testing.T) {
	src := readFileString(t, "tray.go")
	start := strings.Index(src, "func (a *App) startTray()")
	if start < 0 {
		t.Fatal("startTray não encontrado em tray.go")
	}
	end := strings.Index(src[start:], "func (a *App) updateTrayMenu()")
	if end < 0 {
		t.Fatal("fim de startTray não encontrado em tray.go")
	}
	body := src[start : start+end]

	for _, action := range []string{
		`"tray-click"`,
		`"tray-double-click"`,
		`"tray-menu-open"`,
		`"tray-menu-new-ticket"`,
	} {
		expected := "go a.safeTrayAction(" + action
		if !strings.Contains(body, expected) {
			t.Fatalf("startTray precisa disparar %s em goroutine (%q) para não bloquear nem reentrar no wndProc da main thread", action, expected)
		}
	}
}
