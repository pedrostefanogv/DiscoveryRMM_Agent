//go:build linux

package remotesession

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type mockLinuxInjector struct {
	mu       sync.Mutex
	moves    [][2]int
	buttons  []struct{ btn int; down bool }
	wheels   [][2]float64
	keys     []struct{ code string; evdev uint16; down bool }
	closed   bool
}

func (m *mockLinuxInjector) MoveMouse(x, y, _, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.moves = append(m.moves, [2]int{x, y})
	return nil
}

func (m *mockLinuxInjector) MouseButton(button int, down bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.buttons = append(m.buttons, struct{ btn int; down bool }{button, down})
	return nil
}

func (m *mockLinuxInjector) MouseWheel(dx, dy float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wheels = append(m.wheels, [2]float64{dx, dy})
	return nil
}

func (m *mockLinuxInjector) KeyEvent(code, _ string, evdev uint16, _ uint32, down bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys = append(m.keys, struct{ code string; evdev uint16; down bool }{code, evdev, down})
	return nil
}

func (m *mockLinuxInjector) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

func TestLinuxInputControllerV1AndLegacy(t *testing.T) {
	inj := &mockLinuxInjector{}
	ctrl := NewInputController("sess-1", inj)
	defer ctrl.Close()

	var acked uint32
	var rttTs float64
	var netFb NetworkFeedback
	ctrl.SetFrameAckHandler(func(seq uint32) { acked = seq })
	ctrl.SetRttPingHandler(func(ts float64) { rttTs = ts })
	ctrl.SetNetstatsHandler(func(fb NetworkFeedback) { netFb = fb })

	// Legacy control messages
	ctrl.HandleInput([]byte(`{"type":"frame_ack","seq":42}`))
	ctrl.HandleInput([]byte(`{"type":"rtt-ping","ts":1234.5}`))
	ctrl.HandleInput([]byte(`{"type":"netstats","rttMs":18.5,"recvKbps":4200,"recvFrames":30,"lossPct":0.5,"jitterMs":2.1}`))

	if acked != 42 {
		t.Fatalf("expected frame_ack=42, got %d", acked)
	}
	if rttTs != 1234.5 {
		t.Fatalf("expected rtt-ping ts=1234.5, got %v", rttTs)
	}
	if netFb.RecvKbps != 4200 || netFb.RTTMs != 18.5 {
		t.Fatalf("unexpected netstats: %+v", netFb)
	}

	// Canonical v1 mouse.move + mouse.down
	v1Move, _ := json.Marshal(InputEvent{
		Version: 1, Type: "mouse.move", FrameWidth: 1280, FrameHeight: 720, X: 640, Y: 360, Sequence: 1,
	})
	ctrl.HandleInput(v1Move)
	v1Down, _ := json.Marshal(InputEvent{
		Version: 1, Type: "mouse.down", FrameWidth: 1280, FrameHeight: 720, X: 640, Y: 360, Button: 0, Sequence: 2,
	})
	ctrl.HandleInput(v1Down)

	// Legacy keydown + keyup
	ctrl.HandleInput([]byte(`{"type":"keydown","code":"KeyA","key":"a"}`))
	ctrl.HandleInput([]byte(`{"type":"keyup","code":"KeyA","key":"a"}`))

	inj.mu.Lock()
	defer inj.mu.Unlock()
	if len(inj.moves) != 2 || inj.moves[0] != [2]int{640, 360} {
		t.Fatalf("unexpected moves: %+v", inj.moves)
	}
	if len(inj.buttons) != 1 || inj.buttons[0].btn != 0 || !inj.buttons[0].down {
		t.Fatalf("unexpected buttons: %+v", inj.buttons)
	}
	if len(inj.keys) != 2 || inj.keys[0].evdev != 30 || !inj.keys[0].down || inj.keys[1].down {
		t.Fatalf("unexpected keys: %+v", inj.keys)
	}
}

func TestLinuxInputControllerRateLimitNeverDropsKeyUp(t *testing.T) {
	inj := &mockLinuxInjector{}
	ctrl := NewInputController("sess-2", inj)
	defer ctrl.Close()

	ctrl.UpdateFrameDims(1000, 1000)
	// Saturate rate limit (300/s)
	for i := 0; i < 320; i++ {
		ctrl.HandleInput([]byte(`{"type":"mousemove","x":10,"y":20}`))
	}
	ctrl.HandleInput([]byte(`{"type":"keyup","code":"KeyB","key":"b"}`))

	inj.mu.Lock()
	defer inj.mu.Unlock()
	if len(inj.moves) != 300 {
		t.Fatalf("expected rate limit to cap moves at 300, got %d", len(inj.moves))
	}
	if len(inj.keys) != 1 || inj.keys[0].code != "KeyB" || inj.keys[0].down {
		t.Fatalf("expected keyup never dropped, got %+v", inj.keys)
	}
}

func TestLinuxInputControllerWatchdogReleasesStuckKeys(t *testing.T) {
	oldTimeout, oldTick := keyStuckTimeout, keyWatchdogTick
	keyStuckTimeout = 60 * time.Millisecond
	keyWatchdogTick = 20 * time.Millisecond
	defer func() {
		keyStuckTimeout = oldTimeout
		keyWatchdogTick = oldTick
	}()

	inj := &mockLinuxInjector{}
	ctrl := NewInputController("sess-3", inj)
	defer ctrl.Close()

	ctrl.HandleInput([]byte(`{"type":"keydown","code":"KeyC","key":"c"}`))
	time.Sleep(160 * time.Millisecond)

	inj.mu.Lock()
	defer inj.mu.Unlock()
	if len(inj.keys) < 2 || inj.keys[len(inj.keys)-1].down {
		t.Fatalf("expected watchdog to emit keyup, got %+v", inj.keys)
	}
}

func TestBrowserCodeToEvdevAndKeysym(t *testing.T) {
	if got := MapBrowserCodeToEvdev("Enter", "Enter"); got != 28 {
		t.Fatalf("Enter evdev=%d want 28", got)
	}
	if got := MapBrowserCodeToEvdev("", "a"); got != 30 {
		t.Fatalf("KeyA fallback evdev=%d want 30", got)
	}
	if got := MapBrowserCodeToX11Keysym("Escape", "Escape"); got != 0xff1b {
		t.Fatalf("Escape keysym=0x%x want 0xff1b", got)
	}
	if got := MapBrowserCodeToX11Keysym("KeyZ", "z"); got != 'z' {
		t.Fatalf("KeyZ keysym=0x%x want 'z'", got)
	}
}

type mockX11Target struct {
	gx, gy, gw, gh int
	moves          [][2]int
	buttons        []struct {
		btn  int
		down bool
	}
	wheels [][2]float64
	keys   []struct {
		ks   uint32
		down bool
	}
}

func (m *mockX11Target) Geometry() (int, int, int, int) { return m.gx, m.gy, m.gw, m.gh }
func (m *mockX11Target) InjectPointerMove(x, y int) error {
	m.moves = append(m.moves, [2]int{x, y})
	return nil
}
func (m *mockX11Target) InjectPointerButton(button int, down bool) error {
	m.buttons = append(m.buttons, struct {
		btn  int
		down bool
	}{button, down})
	return nil
}
func (m *mockX11Target) InjectPointerWheel(dx, dy float64) error {
	m.wheels = append(m.wheels, [2]float64{dx, dy})
	return nil
}
func (m *mockX11Target) InjectKey(ks uint32, down bool) error {
	m.keys = append(m.keys, struct {
		ks   uint32
		down bool
	}{ks, down})
	return nil
}

func TestX11InjectorAdapterScalingAndKeysym(t *testing.T) {
	tgt := &mockX11Target{gx: 1920, gy: 0, gw: 2560, gh: 1440}
	adj := NewX11InjectorAdapter(tgt)
	if err := adj.MoveMouse(640, 360, 1280, 720); err != nil {
		t.Fatalf("MoveMouse err: %v", err)
	}
	if len(tgt.moves) != 1 || tgt.moves[0] != [2]int{1920 + 1280, 720} {
		t.Fatalf("unexpected scaled move: %+v", tgt.moves)
	}
	if err := adj.MouseButton(2, true); err != nil {
		t.Fatalf("MouseButton err: %v", err)
	}
	if err := adj.MouseWheel(0, 120); err != nil {
		t.Fatalf("MouseWheel err: %v", err)
	}
	if err := adj.KeyEvent("Escape", "Escape", 0, 0, true); err != nil {
		t.Fatalf("KeyEvent err: %v", err)
	}
	if len(tgt.keys) != 1 || tgt.keys[0].ks != 0xff1b || !tgt.keys[0].down {
		t.Fatalf("unexpected keys: %+v", tgt.keys)
	}
}

type mockWaylandPortal struct {
	gw, gh int
	moves  [][2]float64
}

func (m *mockWaylandPortal) Geometry() (int, int, int, int) { return 0, 0, m.gw, m.gh }
func (m *mockWaylandPortal) NotifyPointerMotionAbsolute(_ uint32, x, y float64) error {
	m.moves = append(m.moves, [2]float64{x, y})
	return nil
}
func (m *mockWaylandPortal) NotifyPointerButton(_ int32, _ uint32) error        { return nil }
func (m *mockWaylandPortal) NotifyPointerAxisDiscrete(_ uint32, _ int32) error  { return nil }
func (m *mockWaylandPortal) NotifyKeyboardKeycode(_ int32, _ uint32) error      { return nil }

func TestWaylandPortalInjectorAdapterScaling(t *testing.T) {
	portal := &mockWaylandPortal{gw: 1920, gh: 1080}
	adj := &WaylandPortalInjectorAdapter{Portal: portal, StreamID: 7}
	if err := adj.MoveMouse(640, 360, 1280, 720); err != nil {
		t.Fatalf("MoveMouse err: %v", err)
	}
	if len(portal.moves) != 1 || portal.moves[0] != [2]float64{960, 540} {
		t.Fatalf("unexpected wayland scaled move: %+v", portal.moves)
	}
}

func TestWebRtcSendMediaFrameNoNatsSpillWhenConnected(t *testing.T) {
	h := &linuxWebRtcHandle{
		sessionID: "abc",
		stack:     &WebRtcMediaStack{},
		state:     "webrtc",
	}
	// When connected, SendMediaFrame returns true (handled/dropped) so caller does NOT spill to NATS.
	if !h.SendMediaFrame([]byte{1, 2, 3}) {
		t.Fatalf("expected SendMediaFrame=true when state==webrtc")
	}
	h.state = "nats"
	if h.SendMediaFrame([]byte{1, 2, 3}) {
		t.Fatalf("expected SendMediaFrame=false when state==nats")
	}
}
