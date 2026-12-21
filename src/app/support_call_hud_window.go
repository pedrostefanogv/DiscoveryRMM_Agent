package app

import (
	"log"
	"sync/atomic"
)

const (
	supportCallMiniHUDVoiceWidth  = 316
	supportCallMiniHUDVoiceHeight = 96
	supportCallMiniHUDVideoWidth  = 320
	supportCallMiniHUDVideoHeight = 240
	supportCallMiniHUDMargin      = 16
	supportCallHUDModeEventName   = "supportcall:hud-mode"
)

type supportCallHUDWindowState struct {
	x, y      int
	w, h      int
	maximised bool
	frameless bool
}

// supportCallDefaultFrameless guarda o modo inicial da janela principal (usado
// para restaurar o chrome correto quando o Mini-HUD sai). Em main.go é gravado
// antes do primeiro show.
var supportCallMainWindowFrameless atomic.Bool

// SetMainWindowFramelessDefault registra se a janela principal nasceu frameless.
//
//wails:ignore
func SetMainWindowFramelessDefault(frameless bool) {
	supportCallMainWindowFrameless.Store(frameless)
}

// supportCallMiniHUDSize devolve as dimensões em DIP do Mini-HUD para voz ou vídeo.
func supportCallMiniHUDSize(hasVideo bool) (int, int) {
	if hasVideo {
		return supportCallMiniHUDVideoWidth, supportCallMiniHUDVideoHeight
	}
	return supportCallMiniHUDVoiceWidth, supportCallMiniHUDVoiceHeight
}

// supportCallMiniHUDRect calcula a geometria do Mini-HUD em DIP dentro da
// WorkArea do monitor (próximo ao relógio por padrão, ou preservando uma
// posição customizada arrastada pelo usuário, sempre com clamp seguro).
func supportCallMiniHUDRect(work uiRect, hasVideo bool, customPos *uiPoint) uiRect {
	w, h := supportCallMiniHUDSize(hasVideo)
	if work.Width > 0 && work.Height > 0 {
		if maxW := work.Width - 2*supportCallMiniHUDMargin; maxW > 0 && w > maxW {
			w = maxW
		}
		if maxH := work.Height - 2*supportCallMiniHUDMargin; maxH > 0 && h > maxH {
			h = maxH
		}
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}

	var x, y int
	if customPos != nil {
		x, y = customPos.X, customPos.Y
	} else if work.Width > 0 && work.Height > 0 {
		x = work.X + work.Width - w - supportCallMiniHUDMargin
		y = work.Y + work.Height - h - supportCallMiniHUDMargin
	}

	if work.Width > 0 && work.Height > 0 {
		if x < work.X {
			x = work.X
		}
		if y < work.Y {
			y = work.Y
		}
		if x+w > work.X+work.Width {
			x = work.X + work.Width - w
		}
		if y+h > work.Y+work.Height {
			y = work.Y + work.Height - h
		}
	}

	return uiRect{X: x, Y: y, Width: w, Height: h}
}

// IsSupportCallActive informa se existe chamada de voz/vídeo ativa (joined) no companion.
//
//wails:ignore
func (a *App) IsSupportCallActive() bool {
	return a != nil && a.supportCallActive.Load()
}

// IsSupportCallMiniHUDActive informa se a janela principal está atualmente no modo Mini-HUD.
//
//wails:ignore
func (a *App) IsSupportCallMiniHUDActive() bool {
	return a != nil && a.supportCallMiniHUDActive.Load()
}

// SupportCallSetActive é chamado pelo frontend da chamada (support-call-ui.js)
// sempre que o estado joined ou a visibilidade de vídeo muda.
func (a *App) SupportCallSetActive(active bool, hasVideo bool) {
	if a == nil {
		return
	}
	prevActive := a.supportCallActive.Swap(active)
	prevVideo := a.supportCallHasVideo.Swap(hasVideo)

	if !a.supportCallMiniHUDActive.Load() {
		return
	}

	if !active {
		log.Println("[support-call-hud] chamada encerrada em Mini-HUD; restaurando janela e ocultando no tray")
		a.exitMiniHUDInternal(true)
		return
	}

	if prevActive && prevVideo != hasVideo {
		a.resizeMiniHUDForVideo(hasVideo)
	}
}

// SupportCallEnterMiniHUD transforma a janela principal em um Mini-HUD sempre
// no topo próximo ao relógio, preservando o WebView2 (zero queda de mídia).
func (a *App) SupportCallEnterMiniHUD() bool {
	if a == nil || !a.supportCallActive.Load() {
		return false
	}
	a.windowMu.Lock()
	win := a.mainWindow
	a.windowMu.Unlock()
	if win == nil {
		return false
	}
	if a.screenshotOverlayActive.Load() {
		return false
	}
	if a.supportCallMiniHUDActive.Load() {
		return true
	}

	maximised := false
	if m, ok := win.(interface{ IsMaximised() bool }); ok {
		maximised = m.IsMaximised()
	}
	minimised := win.IsMinimised()
	if maximised {
		if u, ok := win.(interface{ UnMaximise() }); ok {
			u.UnMaximise()
		}
	}
	if minimised {
		win.UnMinimise()
	}

	// Captura bounds normais depois de restaurar de minimizado/maximizado para evitar (-32000,-32000).
	x, y := win.Position()
	w, h := win.Size()

	a.supportCallHUDMu.Lock()
	a.supportCallHUDSaved = &supportCallHUDWindowState{
		x:         x,
		y:         y,
		w:         w,
		h:         h,
		maximised: maximised,
		frameless: supportCallMainWindowFrameless.Load(),
	}
	customPos := a.cloneMiniHUDCustomPosLocked()
	a.supportCallHUDMu.Unlock()

	work := a.resolveMiniHUDWorkArea(win, customPos)
	rect := supportCallMiniHUDRect(work, a.supportCallHasVideo.Load(), customPos)

	// Marca antes dos eventos de resize para que FitWindowToWorkArea não desfaça o HUD.
	a.supportCallMiniHUDActive.Store(true)

	win.SetFrameless(true)
	if r, ok := win.(interface{ SetResizable(bool) }); ok {
		r.SetResizable(false)
	}
	if m, ok := win.(interface{ SetMinSize(int, int) }); ok {
		m.SetMinSize(rect.Width, rect.Height)
	}
	win.SetSize(rect.Width, rect.Height)
	win.SetPosition(rect.X, rect.Y)
	win.SetAlwaysOnTop(true)
	win.Show()

	log.Printf("[support-call-hud] Mini-HUD ativado (%dx%d em %d,%d, video=%v)",
		rect.Width, rect.Height, rect.X, rect.Y, a.supportCallHasVideo.Load())
	a.EmitEvent(supportCallHUDModeEventName, "active", true, "hasVideo", a.supportCallHasVideo.Load())
	return true
}

// SupportCallExitMiniHUD restaura a janela principal a partir do Mini-HUD.
func (a *App) SupportCallExitMiniHUD() bool {
	if a == nil {
		return false
	}
	return a.exitMiniHUDInternal(false)
}

func (a *App) exitMiniHUDInternal(hideAfter bool) bool {
	if !a.supportCallMiniHUDActive.CompareAndSwap(true, false) {
		return false
	}

	a.windowMu.Lock()
	win := a.mainWindow
	a.windowMu.Unlock()

	// Memoriza posição atual se o usuário arrastou o Mini-HUD antes de sair.
	var lastHUDPos *uiPoint
	if win != nil {
		hx, hy := win.Position()
		lastHUDPos = &uiPoint{X: hx, Y: hy}
	}

	a.supportCallHUDMu.Lock()
	saved := a.supportCallHUDSaved
	a.supportCallHUDSaved = nil
	if lastHUDPos != nil {
		a.supportCallHUDCustomPos = lastHUDPos
	}
	a.supportCallHUDMu.Unlock()

	if win != nil {
		win.SetAlwaysOnTop(false)
		if saved != nil {
			win.SetFrameless(saved.frameless)
		} else {
			win.SetFrameless(supportCallMainWindowFrameless.Load())
		}
		if r, ok := win.(interface{ SetResizable(bool) }); ok {
			r.SetResizable(true)
		}

		restoreW, restoreH := WindowWidth, WindowHeight
		restoreX, restoreY := 0, 0
		hasPos := false
		if saved != nil && saved.w >= WindowMinWidth && saved.h >= WindowMinHeight {
			restoreW, restoreH = saved.w, saved.h
			restoreX, restoreY = saved.x, saved.y
			hasPos = true
		}

		if hideAfter {
			win.Hide()
		}

		win.SetSize(restoreW, restoreH)
		if m, ok := win.(interface{ SetMinSize(int, int) }); ok {
			m.SetMinSize(WindowMinWidth, WindowMinHeight)
		}
		if hasPos {
			win.SetPosition(restoreX, restoreY)
		}
		if saved != nil && saved.maximised && !hideAfter {
			if mx, ok := win.(interface{ Maximise() }); ok {
				mx.Maximise()
			}
		}
		if !hideAfter {
			win.Show()
		}
	}

	log.Printf("[support-call-hud] Mini-HUD desativado (hideAfter=%v)", hideAfter)
	a.EmitEvent(supportCallHUDModeEventName, "active", false, "hasVideo", a.supportCallHasVideo.Load())
	return true
}

func (a *App) resizeMiniHUDForVideo(hasVideo bool) {
	a.windowMu.Lock()
	win := a.mainWindow
	a.windowMu.Unlock()
	if win == nil {
		return
	}

	curX, curY := win.Position()
	curW, curH := win.Size()

	// Mantém o canto inferior direito ancorado ao alternar entre voz e vídeo,
	// preservando o monitor onde o usuário arrastou o Mini-HUD.
	targetW, targetH := supportCallMiniHUDSize(hasVideo)
	anchor := &uiPoint{
		X: curX + curW - targetW,
		Y: curY + curH - targetH,
	}
	work := a.resolveMiniHUDWorkArea(win, anchor)
	rect := supportCallMiniHUDRect(work, hasVideo, anchor)

	a.supportCallHUDMu.Lock()
	a.supportCallHUDCustomPos = &uiPoint{X: rect.X, Y: rect.Y}
	a.supportCallHUDMu.Unlock()

	if m, ok := win.(interface{ SetMinSize(int, int) }); ok {
		m.SetMinSize(rect.Width, rect.Height)
	}
	win.SetSize(rect.Width, rect.Height)
	win.SetPosition(rect.X, rect.Y)
	a.EmitEvent(supportCallHUDModeEventName, "active", true, "hasVideo", hasVideo)
}

func (a *App) resolveMiniHUDWorkArea(win uiWindow, preferredPos *uiPoint) uiRect {
	if preferredPos != nil && a.app != nil {
		for _, s := range a.app.Screens() {
			if s == nil {
				continue
			}
			w := s.WorkArea
			if w.Width > 0 && w.Height > 0 &&
				preferredPos.X >= w.X && preferredPos.X < w.X+w.Width &&
				preferredPos.Y >= w.Y && preferredPos.Y < w.Y+w.Height {
				return w
			}
		}
	}
	if win != nil {
		if screen, err := win.GetScreen(); err == nil && screen != nil {
			return screen.WorkArea
		}
	}
	return uiRect{}
}

func (a *App) cloneMiniHUDCustomPosLocked() *uiPoint {
	if a.supportCallHUDCustomPos == nil {
		return nil
	}
	cp := *a.supportCallHUDCustomPos
	return &cp
}
