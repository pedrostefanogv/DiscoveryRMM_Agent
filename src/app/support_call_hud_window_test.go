package app

import "testing"

type fakeHUDWindow struct {
	x, y        int
	w, h        int
	minW, minH  int
	alwaysOnTop bool
	frameless   bool
	resizable   bool
	maximised   bool
	minimised   bool
	visible     bool
	screen      *uiScreen
	showCalls   int
	hideCalls   int
}

func (f *fakeHUDWindow) Close()                                        {}
func (f *fakeHUDWindow) ExecJS(string)                                 {}
func (f *fakeHUDWindow) Focus()                                        {}
func (f *fakeHUDWindow) GetScreen() (*uiScreen, error)                 { return f.screen, nil }
func (f *fakeHUDWindow) Hide()                                         { f.visible = false; f.hideCalls++ }
func (f *fakeHUDWindow) IsFocused() bool                               { return true }
func (f *fakeHUDWindow) IsMinimised() bool                             { return f.minimised }
func (f *fakeHUDWindow) IsVisible() bool                               { return f.visible }
func (f *fakeHUDWindow) Minimise()                                     { f.minimised = true }
func (f *fakeHUDWindow) NativeWindow() uintptr                         { return 0 }
func (f *fakeHUDWindow) Position() (int, int)                          { return f.x, f.y }
func (f *fakeHUDWindow) Reload()                                       {}
func (f *fakeHUDWindow) RegisterHook(uiWindowEventType, func(uiWindowEvent)) func() {
	return func() {}
}
func (f *fakeHUDWindow) SetAlwaysOnTop(b bool)    { f.alwaysOnTop = b }
func (f *fakeHUDWindow) SetFrameless(b bool)      { f.frameless = b }
func (f *fakeHUDWindow) SetMinSize(w, h int)      { f.minW, f.minH = w, h }
func (f *fakeHUDWindow) SetPosition(x, y int)     { f.x, f.y = x, y }
func (f *fakeHUDWindow) SetResizable(b bool)      { f.resizable = b }
func (f *fakeHUDWindow) SetSize(w, h int)         { f.w, f.h = w, h }
func (f *fakeHUDWindow) SetURL(string)            {}
func (f *fakeHUDWindow) Show()                    { f.visible = true; f.showCalls++ }
func (f *fakeHUDWindow) Size() (int, int)         { return f.w, f.h }
func (f *fakeHUDWindow) UnMinimise()              { f.minimised = false }
func (f *fakeHUDWindow) IsMaximised() bool        { return f.maximised }
func (f *fakeHUDWindow) Maximise()                { f.maximised = true }
func (f *fakeHUDWindow) UnMaximise()              { f.maximised = false }

func TestSupportCallMiniHUDRect_PositionsNearClockAndClamps(t *testing.T) {
	work := uiRect{X: 0, Y: 0, Width: 1920, Height: 1040}

	voice := supportCallMiniHUDRect(work, false, nil)
	if voice.Width != supportCallMiniHUDVoiceWidth || voice.Height != supportCallMiniHUDVoiceHeight {
		t.Fatalf("voice size = %dx%d", voice.Width, voice.Height)
	}
	wantX := 1920 - voice.Width - supportCallMiniHUDMargin
	wantY := 1040 - voice.Height - supportCallMiniHUDMargin
	if voice.X != wantX || voice.Y != wantY {
		t.Fatalf("voice pos = (%d,%d), want (%d,%d)", voice.X, voice.Y, wantX, wantY)
	}

	video := supportCallMiniHUDRect(work, true, nil)
	if video.Width != supportCallMiniHUDVideoWidth || video.Height != supportCallMiniHUDVideoHeight {
		t.Fatalf("video size = %dx%d", video.Width, video.Height)
	}

	offscreen := &uiPoint{X: 5000, Y: -200}
	clamped := supportCallMiniHUDRect(work, true, offscreen)
	if clamped.X != 1920-video.Width || clamped.Y != 0 {
		t.Fatalf("clamped pos = (%d,%d)", clamped.X, clamped.Y)
	}
}

func TestSupportCallMiniHUD_EnterResizeAndRestore(t *testing.T) {
	SetMainWindowFramelessDefault(false)
	t.Cleanup(func() { SetMainWindowFramelessDefault(false) })

	fw := &fakeHUDWindow{
		x: 120, y: 80, w: 1280, h: 860,
		visible: true, resizable: true, maximised: true,
		screen: &uiScreen{WorkArea: uiRect{X: 0, Y: 0, Width: 1920, Height: 1040}},
	}
	a := &App{mainWindow: fw}

	// Sem chamada ativa não entra no Mini-HUD.
	if a.SupportCallEnterMiniHUD() {
		t.Fatal("nao deveria entrar no Mini-HUD sem chamada ativa")
	}

	a.SupportCallSetActive(true, false)
	if !a.SupportCallEnterMiniHUD() {
		t.Fatal("deveria entrar no Mini-HUD com chamada ativa")
	}
	if !a.IsSupportCallMiniHUDActive() || !fw.alwaysOnTop || !fw.frameless || fw.resizable || fw.maximised {
		t.Fatalf("estado HUD invalido: active=%v top=%v frameless=%v resizable=%v max=%v",
			a.IsSupportCallMiniHUDActive(), fw.alwaysOnTop, fw.frameless, fw.resizable, fw.maximised)
	}
	if fw.w != supportCallMiniHUDVoiceWidth || fw.h != supportCallMiniHUDVoiceHeight {
		t.Fatalf("tamanho voz inesperado: %dx%d", fw.w, fw.h)
	}

	// FitWindowToWorkArea precisa ser no-op durante Mini-HUD.
	a.FitWindowToWorkArea()
	if fw.w != supportCallMiniHUDVoiceWidth || fw.h != supportCallMiniHUDVoiceHeight {
		t.Fatalf("FitWindowToWorkArea alterou Mini-HUD: %dx%d", fw.w, fw.h)
	}

	// Simula arraste pelo usuário e depois liga vídeo: deve manter âncora inferior direita.
	fw.x, fw.y = 400, 300
	rightBefore, bottomBefore := fw.x+fw.w, fw.y+fw.h
	a.SupportCallSetActive(true, true)
	if fw.w != supportCallMiniHUDVideoWidth || fw.h != supportCallMiniHUDVideoHeight {
		t.Fatalf("tamanho video inesperado: %dx%d", fw.w, fw.h)
	}
	if fw.x+fw.w != rightBefore || fw.y+fw.h != bottomBefore {
		t.Fatalf("ancora inferior direita mudou: antes=(%d,%d) depois=(%d,%d)", rightBefore, bottomBefore, fw.x+fw.w, fw.y+fw.h)
	}

	// Voltar ao chat restaura geometria, frameless e maximizado.
	if !a.SupportCallExitMiniHUD() {
		t.Fatal("deveria sair do Mini-HUD")
	}
	if a.IsSupportCallMiniHUDActive() || fw.alwaysOnTop || fw.frameless || !fw.resizable || !fw.maximised {
		t.Fatalf("estado restaurado invalido: active=%v top=%v frameless=%v resizable=%v max=%v",
			a.IsSupportCallMiniHUDActive(), fw.alwaysOnTop, fw.frameless, fw.resizable, fw.maximised)
	}
	if fw.w != 1280 || fw.h != 860 || fw.x != 120 || fw.y != 80 {
		t.Fatalf("geometria restaurada = (%d,%d) %dx%d", fw.x, fw.y, fw.w, fw.h)
	}
	if fw.minW != WindowMinWidth || fw.minH != WindowMinHeight {
		t.Fatalf("minSize nao restaurado: %dx%d", fw.minW, fw.minH)
	}
}

func TestSupportCallMiniHUD_CallEndedHidesToTray(t *testing.T) {
	fw := &fakeHUDWindow{
		x: 100, y: 100, w: 1280, h: 860,
		visible: true, resizable: true,
		screen: &uiScreen{WorkArea: uiRect{X: 0, Y: 0, Width: 1920, Height: 1040}},
	}
	a := &App{mainWindow: fw}
	a.SupportCallSetActive(true, true)
	if !a.SupportCallEnterMiniHUD() {
		t.Fatal("deveria entrar no Mini-HUD")
	}

	a.SupportCallSetActive(false, false)
	if a.IsSupportCallMiniHUDActive() {
		t.Fatal("deveria sair do Mini-HUD quando a chamada encerra")
	}
	if fw.visible {
		t.Fatal("deveria ocultar janela no tray ao encerrar chamada em Mini-HUD")
	}
	if fw.w != 1280 || fw.h != 860 {
		t.Fatalf("deveria restaurar tamanho normal mesmo ocultando: %dx%d", fw.w, fw.h)
	}
}
