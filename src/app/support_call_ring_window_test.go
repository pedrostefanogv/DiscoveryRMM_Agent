package app

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// supportCallRingWindowStub cobre só o necessário para a decisão de surfacing
// (IsVisible/IsMinimised/ExecJS). O ShowMainWindow real tem testes próprios de
// criação lazy; aqui a chamada de show é injetada para contar sem abrir janela.
type supportCallRingWindowStub struct {
	uiWindow
	mu        sync.Mutex
	visible   bool
	minimised bool
	scripts   []string
}

func (w *supportCallRingWindowStub) IsVisible() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.visible
}

func (w *supportCallRingWindowStub) IsMinimised() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.minimised
}

func (w *supportCallRingWindowStub) ExecJS(js string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.scripts = append(w.scripts, js)
}

func (w *supportCallRingWindowStub) setVisibility(visible, minimised bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.visible, w.minimised = visible, minimised
}

func (w *supportCallRingWindowStub) execCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.scripts)
}

func (w *supportCallRingWindowStub) lastScript() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.scripts) == 0 {
		return ""
	}
	return w.scripts[len(w.scripts)-1]
}

func waitSupportCallRing(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timeout aguardando %s", what)
}

func TestSupportCallRingingNotificationVisibleWindowWakesWithoutFocus(t *testing.T) {
	a := &App{}
	win := &supportCallRingWindowStub{visible: true}
	a.SetMainWindow(win)
	a.mainWindowContentLoaded.Store(true)

	// O serviço entrega notification:new pelo pipe já achatado em {name, <campos>}
	// por buildIPCEventPayload. O handler usa msg.Payload (map); eventData é
	// reconstruído desse MESMO mapa. Confirma que o eventType fica no topo.
	wirePayload := buildIPCEventPayload("notification:new", map[string]any{
		"id": "n-ring-1", "eventType": "support_call_ringing", "mode": "notify_only", "layout": "toast",
		"metadata": map[string]any{"payload": map[string]any{"callId": "call-1"}},
	})
	name, eventData := ipcEventToFrontend(wirePayload)
	if name != "notification:new" {
		t.Fatalf("nome do evento IPC = %q", name)
	}
	obj, ok := eventData[0].(map[string]any)
	if !ok || obj["eventType"] != "support_call_ringing" {
		t.Fatalf("eventData deveria carregar o mesmo eventType do msg.Payload: %#v", eventData)
	}
	if !a.handleSupportCallRingingNotification(wirePayload) {
		t.Fatal("support_call_ringing deveria ser reconhecido pelo payload IPC")
	}
	waitSupportCallRing(t, "ExecJS de wake", func() bool { return win.execCount() == 1 })
	waitSupportCallRing(t, "single-flight terminar", func() bool { return !a.supportCallRingSurfacing.Load() })
	script := win.lastScript()
	if !strings.Contains(script, "window.DiscoverySupportCallUi") || !strings.Contains(script, "wakeForIncomingCall") {
		t.Fatalf("ExecJS deveria acordar a UI de chamada; veio %q", script)
	}
}

func TestSupportCallRingingVisibilityDecision(t *testing.T) {
	cases := []struct {
		name        string
		visible     bool
		minimised   bool
		contentLoad bool
		wantShow    bool
		wantExec    bool
	}{
		{"visible e carregada não rouba foco", true, false, true, false, true},
		{"oculta é mostrada", false, false, true, true, true},
		{"minimizada é mostrada", true, true, true, true, true},
		{"visível mas conteúdo ainda não pronto: sem ExecJS", true, false, false, false, false},
		{"oculta e conteúdo ainda não pronto: mostra, sem ExecJS", false, false, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{}
			win := &supportCallRingWindowStub{visible: tc.visible, minimised: tc.minimised}
			a.SetMainWindow(win)
			a.mainWindowContentLoaded.Store(tc.contentLoad)
			showCalls := 0
			execCalls := 0
			a.surfaceSupportCallRingingWindowWith(func() {
				showCalls++
				win.setVisibility(true, false) // simula ShowMainWindow restaurando/mostrando
			}, func(target uiWindow, script string) {
				execCalls++
				if target != win {
					t.Errorf("ExecJS foi para a janela errada")
				}
				target.ExecJS(script)
			})
			if (showCalls > 0) != tc.wantShow {
				t.Fatalf("showCalls=%d, quer wantShow=%v", showCalls, tc.wantShow)
			}
			if (execCalls > 0) != tc.wantExec || win.execCount() != execCalls {
				t.Fatalf("execCalls=%d win=%d, quer wantExec=%v", execCalls, win.execCount(), tc.wantExec)
			}
			if tc.wantExec && !strings.Contains(win.lastScript(), "wakeForIncomingCall") {
				t.Fatalf("script de wake inesperado: %q", win.lastScript())
			}
		})
	}
}

func TestSupportCallRingingLazyWindowIsNilSafe(t *testing.T) {
	// Ausência total de janela/fábrica não pode entrar em pânico nem chamar ExecJS.
	nilApp := &App{}
	nilApp.surfaceSupportCallRingingWindowWith(nil, nil)
	if nilApp.HasMainWindow() {
		t.Fatal("sem fábrica não deveria criar janela")
	}
	// Fábrica/Show cria a janela lazy. Depois que o conteúdo confirma, o wake é executado.
	a := &App{}
	win := &supportCallRingWindowStub{}
	showCalls := 0
	execCalls := 0
	a.surfaceSupportCallRingingWindowWith(func() {
		showCalls++
		a.SetMainWindow(win)
		a.mainWindowContentLoaded.Store(true)
		win.setVisibility(true, false)
	}, func(target uiWindow, script string) {
		execCalls++
		target.ExecJS(script)
	})
	if showCalls != 1 || execCalls != 1 || !a.HasMainWindow() {
		t.Fatalf("lazy: show=%d exec=%d hasWindow=%v", showCalls, execCalls, a.HasMainWindow())
	}
	if !strings.Contains(win.lastScript(), "wakeForIncomingCall") {
		t.Fatalf("script de wake ausente: %q", win.lastScript())
	}
}

func TestSupportCallRingingRepeatedAfterShownDoesNotRefocus(t *testing.T) {
	a := &App{}
	win := &supportCallRingWindowStub{}
	a.SetMainWindow(win)
	a.mainWindowContentLoaded.Store(true)
	showCalls := 0
	execCalls := 0
	show := func() {
		showCalls++
		win.setVisibility(true, false)
	}
	exec := func(target uiWindow, script string) {
		execCalls++
		target.ExecJS(script)
	}
	for i := 0; i < 3; i++ {
		a.surfaceSupportCallRingingWindowWith(show, exec)
	}
	if showCalls != 1 {
		t.Fatalf("após a primeira exibição, notificações repetidas não podem focar de novo: showCalls=%d", showCalls)
	}
	if execCalls != 3 {
		t.Fatalf("cada toque ainda pode acordar o banner sem roubar foco: execCalls=%d", execCalls)
	}
}

func TestSupportCallRingingHandlerWithNilWindowDoesNotPanic(t *testing.T) {
	a := &App{}
	if !a.handleSupportCallRingingNotification(map[string]any{"eventType": "support_call_ringing"}) {
		t.Fatal("eventType deveria ser reconhecido")
	}
	// ShowMainWindow tenta a fábrica lazy, falha com log e retorna; a goroutine
	// não pode entrar em pânico nem ficar presa no single-flight.
	waitSupportCallRing(t, "handler sem janela terminar", func() bool { return !a.supportCallRingSurfacing.Load() })
	var nilApp *App
	if nilApp.handleSupportCallRingingNotification(map[string]any{"eventType": "support_call_ringing"}) {
		t.Fatal("App nil não deveria reconhecer toque")
	}
}

func TestSupportCallRingingNotificationFiltersOtherEventTypes(t *testing.T) {
	a := &App{}
	var surfaced atomic.Int32
	surface := func() { surfaced.Add(1) }
	for _, payload := range []map[string]any{
		nil,
		{"eventType": "support_call_ended"},
		{"eventType": "support_chat_message"},
		{"eventType": ""},
		{"id": "sem-tipo"},
	} {
		if a.handleSupportCallRingingNotificationWith(payload, surface) {
			t.Fatalf("eventType não-toque deveria ser ignorado: %#v", payload)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if surfaced.Load() != 0 {
		t.Fatalf("surface chamado %d vezes para evento não-toque", surfaced.Load())
	}
	if a.supportCallRingSurfacing.Load() {
		t.Fatal("flag single-flight ficou preso para evento não-toque")
	}
	if !isSupportCallRingingNotification(map[string]any{"eventType": " Support_Call_Ringing "}) {
		t.Fatal("eventType deveria ser aceito sem sensibilidade a caixa/espaços")
	}
}

func TestSupportCallRingingNotificationCoalescesRepeatedAlerts(t *testing.T) {
	a := &App{}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var surfaces atomic.Int32
	surface := func() {
		surfaces.Add(1)
		started <- struct{}{}
		<-release
	}
	payload := map[string]any{"eventType": "support_call_ringing", "id": "n-ring-repeat"}
	if !a.handleSupportCallRingingNotificationWith(payload, surface) {
		t.Fatal("primeiro toque deveria ser reconhecido")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("surface do primeiro toque não iniciou")
	}
	// Rajada do mesmo toque enquanto o primeiro surface ainda está em voo.
	for i := 0; i < 5; i++ {
		if !a.handleSupportCallRingingNotificationWith(payload, surface) {
			t.Fatal("repetição do toque deveria ser reconhecida e coalescida")
		}
	}
	select {
	case <-started:
		t.Fatal("repetição em voo não pode chamar ShowMainWindow/ExecJS outra vez")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	waitSupportCallRing(t, "liberar single-flight", func() bool { return !a.supportCallRingSurfacing.Load() })
	if surfaces.Load() != 1 {
		t.Fatalf("surface chamado %d vezes, quer 1", surfaces.Load())
	}
}
