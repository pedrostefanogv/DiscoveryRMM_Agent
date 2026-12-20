package app

import "strings"

// ── Toque de chamada: trazer a janela principal e acordar o banner ──────────
//
// A notificação support_call_ringing chega pelo IPC do serviço. A UI já tem um
// banner acionável (support-call-ui.js), mas ele é inútil se a janela principal
// estiver oculta/minimizada no tray. Esta camada:
//   - só chama ShowMainWindow (criar/restaurar/focar) quando a janela sumiu,
//     não está visível OU está minimizada; se já visível, NÃO rouba foco;
//   - quando o WebView já confirmou conteúdo (MainWindowContentReady), executa
//     o wake do controller JS via ExecJS para forçar SupportCallCurrent agora;
//   - numa janela lazy/nova o conteúdo ainda não existe: nada de ExecJS (não
//     haveria handler); o autoInit/poll da página consulta Current ao carregar.
// O trabalho pesado roda fora do loop IPC e é single-flight para rajadas de
// notificações do mesmo toque não repetirem ShowMainWindow/foco.

// supportCallRingWakeJS é executado via ExecJS quando a janela já está
// carregada. wakeForIncomingCall é idempotente/coalescido no JS e cuida do
// Current; aqui não passamos dados sensíveis nem disparamos getUserMedia.
const supportCallRingWakeJS = `(function(){try{var ui=window.DiscoverySupportCallUi;if(ui&&typeof ui.wakeForIncomingCall==="function"){Promise.resolve(ui.wakeForIncomingCall({})).catch(function(){});}}catch(_){}})();`

func isSupportCallRingingNotification(payload map[string]any) bool {
	if payload == nil {
		return false
	}
	eventType, _ := payload["eventType"].(string)
	return strings.EqualFold(strings.TrimSpace(eventType), "support_call_ringing")
}

// mainWindowVisibility lê o estado sob windowMu (a publicação da janela lazy
// acontece no mesmo mutex). IsVisible/IsMinimised são chamados fora do lock.
func (a *App) mainWindowVisibility() (uiWindow, bool, bool) {
	a.windowMu.Lock()
	win := a.mainWindow
	a.windowMu.Unlock()
	if win == nil {
		return nil, false, false
	}
	return win, win.IsVisible(), win.IsMinimised()
}

// handleSupportCallRingingNotification é o ponto chamado pelo ramo
// notification:new do IPC. Devolve true para eventType reconhecido (mesmo
// quando uma notificação repetida foi coalescida).
func (a *App) handleSupportCallRingingNotification(payload map[string]any) bool {
	if a == nil {
		return false
	}
	return a.handleSupportCallRingingNotificationWith(payload, a.surfaceSupportCallRingingWindow)
}

// handleSupportCallRingingNotificationWith separa a detecção single-flight
// do trabalho de janela (surface é injetável nos testes).
func (a *App) handleSupportCallRingingNotificationWith(payload map[string]any, surface func()) bool {
	if a == nil || !isSupportCallRingingNotification(payload) {
		return false
	}
	if !a.supportCallRingSurfacing.CompareAndSwap(false, true) {
		return true // já há um tratamento em voo: não repetir foco/ExecJS
	}
	go func() {
		defer a.supportCallRingSurfacing.Store(false)
		if surface != nil {
			surface()
		}
	}()
	return true
}

// surfaceSupportCallRingingWindow executa a decisão de visibilidade com os
// helpers reais da janela (ShowMainWindow/ExecJS).
func (a *App) surfaceSupportCallRingingWindow() {
	a.surfaceSupportCallRingingWindowWith(a.ShowMainWindow, func(win uiWindow, script string) {
		win.ExecJS(script)
	})
}

// surfaceSupportCallRingingWindowWith concentra a decisão testável:
// janela visível e não minimizada nunca chama show; oculta/minimizada/ausente
// chama. Só executa o wake quando o conteúdo principal já foi confirmado.
func (a *App) surfaceSupportCallRingingWindowWith(show func(), execJS func(uiWindow, string)) {
	if a == nil {
		return
	}
	win, visible, minimised := a.mainWindowVisibility()
	if win == nil || !visible || minimised {
		if show != nil {
			show()
		}
		win, _, _ = a.mainWindowVisibility()
	}
	if win == nil || !a.mainWindowContentLoaded.Load() {
		return
	}
	if execJS != nil {
		execJS(win, supportCallRingWakeJS)
	}
}
