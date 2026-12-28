//go:build linux

package remotesession

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// InputVersion define o contrato canônico de input (v1).
const InputVersion = 1

// InputEvent representa um evento de input do viewer (contrato canônico v1).
type InputEvent struct {
	Version     int            `json:"version"`
	Type        string         `json:"type"` // mouse.move|mouse.down|mouse.up|mouse.wheel|key.down|key.up|key.combo|clipboard
	FrameWidth  int            `json:"frameWidth"`
	FrameHeight int            `json:"frameHeight"`
	X           int            `json:"x"`
	Y           int            `json:"y"`
	Button      int            `json:"button"` // 0=left, 1=middle, 2=right
	DeltaX      float64        `json:"deltaX"`
	DeltaY      float64        `json:"deltaY"`
	Code        string         `json:"code"` // KeyboardEvent.code
	Key         string         `json:"key"`  // KeyboardEvent.key
	Modifiers   InputModifiers `json:"modifiers"`
	Combo       string         `json:"combo"`
	Sequence    uint64         `json:"sequence"`
}

// InputModifiers representa teclas modificadoras.
type InputModifiers struct {
	Ctrl  bool `json:"ctrl"`
	Alt   bool `json:"alt"`
	Shift bool `json:"shift"`
	Meta  bool `json:"meta"`
}

// LinuxPointerKeyboardInjector abstrai a injeção de entrada no Linux:
//   - X11 (XTest / xdotool sob o UID da sessão)
//   - Wayland (xdg-desktop-portal RemoteDesktop: NotifyPointer*/NotifyKeyboardKeycode)
type LinuxPointerKeyboardInjector interface {
	MoveMouse(x, y, frameW, frameH int) error
	MouseButton(button int, down bool) error
	MouseWheel(deltaX, deltaY float64) error
	KeyEvent(code, key string, evdevKeycode uint16, keysym uint32, down bool) error
	Close() error
}

// LinuxClipboardEnv descreve as credenciais e variáveis de ambiente da sessão
// gráfica ativa para leitura/escrita segura de clipboard (nunca como root).
type LinuxClipboardEnv struct {
	DisplayServer  string // "x11" | "wayland"
	Username       string
	Display        string
	WaylandDisplay string
	XAuthority     string
	XdgRuntimeDir  string
	DBusAddress    string
	UID            uint32
	GID            uint32
}

var (
	keyStuckTimeout = 2 * time.Second
	keyWatchdogTick = 500 * time.Millisecond
)

type linuxTrackedKey struct {
	code   string
	key    string
	evdev  uint16
	keysym uint32
}

// InputController gerencia entrada do viewer (v1 + legado), rate limit,
// watchdog anti-tecla-presa e clipboard bidirecional no Linux Desktop.
type InputController struct {
	sessionID string
	injector  LinuxPointerKeyboardInjector

	mu                sync.Mutex
	injectMu          sync.Mutex
	lastSeq           uint64
	frameW, frameH    int
	capW, capH        int
	frameOriginX      int
	frameOriginY      int
	keysDown          map[string]linuxTrackedKey
	modsActive        map[uint16]linuxTrackedKey
	lastKeyActivity   time.Time
	keyWatchdogStop   chan struct{}
	keyWatchdogDone   chan struct{}
	closeOnce         sync.Once
	closed            bool
	lastEventTime     time.Time
	eventCount        int
	maxEventsPerS     int
	lastErrLog        time.Time
	netstatsHandler   func(NetworkFeedback)
	specialKeyHandler func(combo, method string, err error)
	frameAckHandler   func(seq uint32)
	rttPingHandler    func(ts float64)

	clipMu         sync.Mutex
	clipEnv        LinuxClipboardEnv
	lastClipText   string
	lastRemoteClip string
}

// NewInputController cria um controlador de input Linux.
func NewInputController(sessionID string, injector LinuxPointerKeyboardInjector) *InputController {
	c := &InputController{
		sessionID:       sessionID,
		injector:        injector,
		maxEventsPerS:   300,
		keysDown:        make(map[string]linuxTrackedKey),
		modsActive:      make(map[uint16]linuxTrackedKey),
		keyWatchdogStop: make(chan struct{}),
		keyWatchdogDone: make(chan struct{}),
	}
	go c.watchdogLoop()
	return c
}

// SetClipboardEnv configura o ambiente da sessão gráfica ativa para clipboard.
func (c *InputController) SetClipboardEnv(env LinuxClipboardEnv) {
	c.clipMu.Lock()
	defer c.clipMu.Unlock()
	c.clipEnv = env
}

// SetNetstatsHandler registra o receptor das métricas de rede do viewer.
func (c *InputController) SetNetstatsHandler(fn func(NetworkFeedback)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.netstatsHandler = fn
}

// SetSpecialKeyHandler registra o receptor do resultado de combinações especiais.
func (c *InputController) SetSpecialKeyHandler(fn func(combo, method string, err error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.specialKeyHandler = fn
}

// SetFrameAckHandler registra o receptor de confirmações de frame (frame_ack).
func (c *InputController) SetFrameAckHandler(fn func(seq uint32)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frameAckHandler = fn
}

// SetRttPingHandler registra o receptor de pings de RTT (rtt-ping).
func (c *InputController) SetRttPingHandler(fn func(ts float64)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rttPingHandler = fn
}

// UpdateFrameMetrics atualiza dimensões do frame e da captura.
func (c *InputController) UpdateFrameMetrics(frameW, frameH, capW, capH int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frameW = frameW
	c.frameH = frameH
	c.capW = capW
	c.capH = capH
}

// UpdateFrameDims atualiza apenas as dimensões do frame informado pelo viewer.
func (c *InputController) UpdateFrameDims(frameW, frameH int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frameW = frameW
	c.frameH = frameH
	if c.capW <= 0 || c.capH <= 0 {
		c.capW = frameW
		c.capH = frameH
	}
}

// UpdateFrameOrigin atualiza a origem (x, y) da captura no desktop virtual.
func (c *InputController) UpdateFrameOrigin(x, y int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frameOriginX = x
	c.frameOriginY = y
}

// Close encerra o watchdog e libera todas as teclas/modificadores pressionados.
func (c *InputController) Close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.keyWatchdogStop)
		<-c.keyWatchdogDone
		c.releaseAllKeys("sessão encerrada")
		if c.injector != nil {
			_ = c.injector.Close()
		}
	})
}

func (c *InputController) watchdogLoop() {
	defer close(c.keyWatchdogDone)
	ticker := time.NewTicker(keyWatchdogTick)
	defer ticker.Stop()
	for {
		select {
		case <-c.keyWatchdogStop:
			return
		case <-ticker.C:
			c.mu.Lock()
			hasDown := len(c.keysDown) > 0 || len(c.modsActive) > 0
			stale := !c.lastKeyActivity.IsZero() && time.Since(c.lastKeyActivity) >= keyStuckTimeout
			c.mu.Unlock()
			if hasDown && stale {
				c.releaseAllKeys("watchdog keyup perdido")
			}
		}
	}
}

func (c *InputController) releaseAllKeys(reason string) {
	c.mu.Lock()
	if len(c.keysDown) == 0 && len(c.modsActive) == 0 {
		c.mu.Unlock()
		return
	}
	seen := make(map[uint16]bool, len(c.modsActive)+len(c.keysDown))
	mods := make([]linuxTrackedKey, 0, len(c.modsActive))
	for ev, tk := range c.modsActive {
		mods = append(mods, tk)
		seen[ev] = true
	}
	down := make([]linuxTrackedKey, 0, len(c.keysDown))
	for _, tk := range c.keysDown {
		if tk.evdev != 0 && seen[tk.evdev] {
			continue
		}
		if tk.evdev != 0 {
			seen[tk.evdev] = true
		}
		down = append(down, tk)
	}
	c.keysDown = make(map[string]linuxTrackedKey)
	c.modsActive = make(map[uint16]linuxTrackedKey)
	inj := c.injector
	c.mu.Unlock()

	if inj == nil {
		return
	}

	c.injectMu.Lock()
	defer c.injectMu.Unlock()
	for _, tk := range mods {
		if err := inj.KeyEvent(tk.code, tk.key, tk.evdev, tk.keysym, false); err != nil {
			c.logInputFailure("release mod ("+reason+")", err)
		}
	}
	for _, tk := range down {
		if err := inj.KeyEvent(tk.code, tk.key, tk.evdev, tk.keysym, false); err != nil {
			c.logInputFailure("release key ("+reason+")", err)
		}
	}
}

func (c *InputController) logInputFailure(op string, err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	if !c.lastErrLog.IsZero() && time.Since(c.lastErrLog) < 3*time.Second {
		c.mu.Unlock()
		return
	}
	c.lastErrLog = time.Now()
	c.mu.Unlock()
	log.Printf("[input-controller-linux] %s falhou: %v", op, err)
}

func (c *InputController) checkRateLimit(bypass bool) bool {
	if bypass {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if now.Sub(c.lastEventTime) >= time.Second {
		c.eventCount = 0
		c.lastEventTime = now
	}
	c.eventCount++
	return c.eventCount <= c.maxEventsPerS
}

// HandleInput processa um evento JSON do viewer (contrato v1 ou legado).
func (c *InputController) HandleInput(data []byte) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	var evt InputEvent
	if err := json.Unmarshal(data, &evt); err != nil {
		c.handleLegacyInput(data)
		return
	}
	if evt.Version == 0 {
		c.handleLegacyInput(data)
		return
	}
	if evt.Version != InputVersion {
		log.Printf("[input-controller-linux] versão não suportada: %d", evt.Version)
		return
	}
	if !c.checkRateLimit(evt.Type == "key.up") {
		return
	}

	c.mu.Lock()
	if evt.Sequence > 0 && evt.Sequence <= c.lastSeq {
		c.mu.Unlock()
		return
	}
	c.lastSeq = evt.Sequence
	if evt.FrameWidth > 0 && evt.FrameHeight > 0 {
		c.frameW = evt.FrameWidth
		c.frameH = evt.FrameHeight
		if c.capW <= 0 || c.capH <= 0 {
			c.capW = evt.FrameWidth
			c.capH = evt.FrameHeight
		}
	}
	inj := c.injector
	fw, fh := c.frameW, c.frameH
	c.mu.Unlock()

	if inj == nil {
		return
	}

	switch evt.Type {
	case "mouse.move":
		if fw > 0 && fh > 0 {
			if err := inj.MoveMouse(evt.X, evt.Y, fw, fh); err != nil {
				c.logInputFailure("mouse.move", err)
			}
		}
	case "mouse.down":
		if fw > 0 && fh > 0 {
			_ = inj.MoveMouse(evt.X, evt.Y, fw, fh)
		}
		if err := inj.MouseButton(evt.Button, true); err != nil {
			c.logInputFailure("mouse.down", err)
		}
	case "mouse.up":
		if err := inj.MouseButton(evt.Button, false); err != nil {
			c.logInputFailure("mouse.up", err)
		}
	case "mouse.wheel":
		if err := inj.MouseWheel(evt.DeltaX, evt.DeltaY); err != nil {
			c.logInputFailure("mouse.wheel", err)
		}
	case "key.down":
		c.handleKey(evt.Code, evt.Key, true, evt.Modifiers)
	case "key.up":
		c.handleKey(evt.Code, evt.Key, false, evt.Modifiers)
	case "key.combo":
		c.handleCombo(evt.Combo)
	}
}

func (c *InputController) handleLegacyInput(data []byte) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return
	}
	typ, _ := raw["type"].(string)

	switch typ {
	case "rtt-ping":
		c.mu.Lock()
		fn := c.rttPingHandler
		c.mu.Unlock()
		if fn != nil {
			if ts, ok := linuxToFloat64(raw["ts"]); ok {
				fn(ts)
			}
		}
		return
	case "frame_ack":
		c.mu.Lock()
		fn := c.frameAckHandler
		c.mu.Unlock()
		if fn != nil {
			if seq, ok := linuxToFloat64(raw["seq"]); ok && seq >= 0 {
				fn(uint32(seq))
			}
		}
		return
	case "netstats":
		c.mu.Lock()
		fn := c.netstatsHandler
		c.mu.Unlock()
		if fn != nil {
			var fb NetworkFeedback
			fb.RTTMs, _ = linuxToFloat64(raw["rttMs"])
			fb.RecvKbps, _ = linuxToFloat64(raw["recvKbps"])
			rf, _ := linuxToFloat64(raw["recvFrames"])
			fb.RecvFrames = int(rf)
			fb.LossPct, _ = linuxToFloat64(raw["lossPct"])
			fb.JitterMs, _ = linuxToFloat64(raw["jitterMs"])
			fb.FrameAgeMs, _ = linuxToFloat64(raw["frameAgeMs"])
			fv, _ := linuxToFloat64(raw["feedbackVersion"])
			fb.FeedbackVersion = int(fv)
			sv, _ := linuxToFloat64(raw["samples"])
			fb.Samples = int(sv)
			fn(fb)
		}
		return
	}

	if !c.checkRateLimit(typ == "keyup") {
		return
	}

	if fw, ok := linuxToFloat64(raw["frameWidth"]); ok && fw > 0 {
		if fh, ok2 := linuxToFloat64(raw["frameHeight"]); ok2 && fh > 0 {
			c.UpdateFrameDims(int(fw), int(fh))
		}
	}

	c.mu.Lock()
	inj := c.injector
	fw, fh := c.frameW, c.frameH
	c.mu.Unlock()
	if inj == nil {
		return
	}

	switch typ {
	case "mousemove":
		x, _ := linuxToFloat64(raw["x"])
		y, _ := linuxToFloat64(raw["y"])
		if fw <= 0 || fh <= 0 {
			fw, fh = 1920, 1080
		}
		if err := inj.MoveMouse(int(x), int(y), fw, fh); err != nil {
			c.logInputFailure("mousemove", err)
		}
	case "mousedown":
		x, _ := linuxToFloat64(raw["x"])
		y, _ := linuxToFloat64(raw["y"])
		btn, _ := linuxToFloat64(raw["button"])
		if _, hasX := raw["x"]; hasX {
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			_ = inj.MoveMouse(int(x), int(y), fw, fh)
		}
		if err := inj.MouseButton(int(btn), true); err != nil {
			c.logInputFailure("mousedown", err)
		}
	case "mouseup":
		btn, _ := linuxToFloat64(raw["button"])
		if err := inj.MouseButton(int(btn), false); err != nil {
			c.logInputFailure("mouseup", err)
		}
	case "wheel":
		dx, _ := linuxToFloat64(raw["deltaX"])
		dy, _ := linuxToFloat64(raw["deltaY"])
		if err := inj.MouseWheel(dx, dy); err != nil {
			c.logInputFailure("wheel", err)
		}
	case "keydown":
		code, _ := raw["code"].(string)
		key, _ := raw["key"].(string)
		ctrl, _ := raw["ctrl"].(bool)
		alt, _ := raw["alt"].(bool)
		shift, _ := raw["shift"].(bool)
		meta, _ := raw["meta"].(bool)
		c.handleKey(code, key, true, InputModifiers{Ctrl: ctrl, Alt: alt, Shift: shift, Meta: meta})
	case "keyup":
		code, _ := raw["code"].(string)
		key, _ := raw["key"].(string)
		ctrl, _ := raw["ctrl"].(bool)
		alt, _ := raw["alt"].(bool)
		shift, _ := raw["shift"].(bool)
		meta, _ := raw["meta"].(bool)
		c.handleKey(code, key, false, InputModifiers{Ctrl: ctrl, Alt: alt, Shift: shift, Meta: meta})
	case "keycombo":
		combo, _ := raw["combo"].(string)
		c.handleCombo(combo)
	}
}

func (c *InputController) handleKey(code, key string, down bool, mods InputModifiers) {
	c.mu.Lock()
	if c.closed || c.injector == nil {
		c.mu.Unlock()
		return
	}
	inj := c.injector
	c.mu.Unlock()

	evdev := MapBrowserCodeToEvdev(code, key)
	keysym := MapBrowserCodeToX11Keysym(code, key)
	if evdev == 0 && keysym == 0 {
		return
	}

	tk := linuxTrackedKey{code: code, key: key, evdev: evdev, keysym: keysym}
	keyID := code + "|" + key
	if keyID == "|" {
		keyID = fmt.Sprintf("ev:%d", evdev)
	}
	isMod := evdev == evdevLeftCtrl || evdev == evdevRightCtrl ||
		evdev == evdevLeftAlt || evdev == evdevRightAlt ||
		evdev == evdevLeftShift || evdev == evdevRightShift ||
		evdev == evdevLeftMeta || evdev == evdevRightMeta

	c.mu.Lock()
	c.lastKeyActivity = time.Now()
	if down {
		c.keysDown[keyID] = tk
	} else {
		delete(c.keysDown, keyID)
	}
	c.mu.Unlock()

	c.injectMu.Lock()
	defer c.injectMu.Unlock()

	if isMod {
		c.mu.Lock()
		_, already := c.modsActive[evdev]
		if down && !already {
			c.modsActive[evdev] = tk
		}
		if !down {
			delete(c.modsActive, evdev)
		}
		c.mu.Unlock()
		if down && already {
			return
		}
	} else if down {
		c.syncModifiers(mods, true)
	}

	if err := inj.KeyEvent(code, key, evdev, keysym, down); err != nil {
		c.logInputFailure(fmt.Sprintf("key %s down=%t", code, down), err)
	}
	if !down && !isMod {
		c.syncModifiers(mods, false)
	}
}

func (c *InputController) syncModifiers(mods InputModifiers, down bool) {
	desired := make(map[uint16]linuxTrackedKey, 4)
	if mods.Ctrl {
		desired[evdevLeftCtrl] = linuxTrackedKey{code: "ControlLeft", key: "Control", evdev: evdevLeftCtrl, keysym: 0xffe3}
	}
	if mods.Alt {
		desired[evdevLeftAlt] = linuxTrackedKey{code: "AltLeft", key: "Alt", evdev: evdevLeftAlt, keysym: 0xffe9}
	}
	if mods.Shift {
		desired[evdevLeftShift] = linuxTrackedKey{code: "ShiftLeft", key: "Shift", evdev: evdevLeftShift, keysym: 0xffe1}
	}
	if mods.Meta {
		desired[evdevLeftMeta] = linuxTrackedKey{code: "MetaLeft", key: "Meta", evdev: evdevLeftMeta, keysym: 0xffeb}
	}

	c.mu.Lock()
	inj := c.injector
	var toInject, toRelease []linuxTrackedKey
	if down {
		for ev, tk := range desired {
			if _, active := c.modsActive[ev]; !active {
				c.modsActive[ev] = tk
				toInject = append(toInject, tk)
			}
		}
	} else {
		for ev, tk := range c.modsActive {
			if _, wanted := desired[ev]; !wanted {
				delete(c.modsActive, ev)
				toRelease = append(toRelease, tk)
			}
		}
	}
	c.mu.Unlock()

	if inj == nil {
		return
	}
	for _, tk := range toInject {
		_ = inj.KeyEvent(tk.code, tk.key, tk.evdev, tk.keysym, true)
	}
	for _, tk := range toRelease {
		_ = inj.KeyEvent(tk.code, tk.key, tk.evdev, tk.keysym, false)
	}
}

func (c *InputController) handleCombo(combo string) {
	c.mu.Lock()
	closed := c.closed
	inj := c.injector
	handler := c.specialKeyHandler
	c.mu.Unlock()
	if closed || inj == nil {
		return
	}

	c.injectMu.Lock()
	defer c.injectMu.Unlock()

	var seq []linuxTrackedKey
	switch strings.ToLower(strings.TrimSpace(combo)) {
	case "ctrl+alt+del", "ctrl+alt+delete":
		seq = []linuxTrackedKey{
			{code: "ControlLeft", key: "Control", evdev: evdevLeftCtrl, keysym: 0xffe3},
			{code: "AltLeft", key: "Alt", evdev: evdevLeftAlt, keysym: 0xffe9},
			{code: "Delete", key: "Delete", evdev: 111, keysym: 0xffff},
		}
	case "ctrl+shift+esc":
		seq = []linuxTrackedKey{
			{code: "ControlLeft", key: "Control", evdev: evdevLeftCtrl, keysym: 0xffe3},
			{code: "ShiftLeft", key: "Shift", evdev: evdevLeftShift, keysym: 0xffe1},
			{code: "Escape", key: "Escape", evdev: 1, keysym: 0xff1b},
		}
	case "win+l", "meta+l":
		seq = []linuxTrackedKey{
			{code: "MetaLeft", key: "Meta", evdev: evdevLeftMeta, keysym: 0xffeb},
			{code: "KeyL", key: "l", evdev: 38, keysym: 'l'},
		}
	default:
		if handler != nil {
			handler(combo, "unsupported", fmt.Errorf("combo não suportado no Linux: %s", combo))
		}
		return
	}

	var err error
	for _, tk := range seq {
		if e := inj.KeyEvent(tk.code, tk.key, tk.evdev, tk.keysym, true); e != nil {
			err = e
		}
	}
	for i := len(seq) - 1; i >= 0; i-- {
		tk := seq[i]
		_ = inj.KeyEvent(tk.code, tk.key, tk.evdev, tk.keysym, false)
	}
	if handler != nil {
		handler(combo, "sequence", err)
	}
}

// ── Clipboard bidirecional (sob UID/GID/env da sessão gráfica ativa) ──

// SetRemoteClipboard escreve texto no clipboard da sessão gráfica do usuário
// e opcionalmente injeta Ctrl+V (quando paste=true).
func (c *InputController) SetRemoteClipboard(ctx context.Context, text string, paste bool) error {
	c.clipMu.Lock()
	env := c.clipEnv
	c.lastRemoteClip = text
	c.lastClipText = text
	c.clipMu.Unlock()

	if err := writeLinuxClipboard(ctx, env, text); err != nil {
		return err
	}
	if paste && c.injector != nil {
		c.injectMu.Lock()
		_ = c.injector.KeyEvent("ControlLeft", "Control", evdevLeftCtrl, 0xffe3, true)
		_ = c.injector.KeyEvent("KeyV", "v", 47, 'v', true)
		_ = c.injector.KeyEvent("KeyV", "v", 47, 'v', false)
		_ = c.injector.KeyEvent("ControlLeft", "Control", evdevLeftCtrl, 0xffe3, false)
		c.injectMu.Unlock()
	}
	return nil
}

// PollClipboard lê o clipboard da sessão gráfica e retorna (text, true) somente
// quando o conteúdo mudou e não foi um eco do último texto escrito pelo viewer.
func (c *InputController) PollClipboard(ctx context.Context) (string, bool) {
	c.clipMu.Lock()
	env := c.clipEnv
	c.clipMu.Unlock()

	text, err := readLinuxClipboard(ctx, env)
	if err != nil || text == "" {
		return "", false
	}

	c.clipMu.Lock()
	defer c.clipMu.Unlock()
	if text == c.lastClipText || text == c.lastRemoteClip {
		return "", false
	}
	c.lastClipText = text
	return text, true
}

func resolveLinuxUserIdentity(username string, uid uint32) (userName, homeDir string) {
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

func buildLinuxClipboardEnv(env LinuxClipboardEnv) []string {
	cmdEnv := make([]string, 0, 8)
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
	}
	if uName, homeDir := resolveLinuxUserIdentity(env.Username, env.UID); uName != "" || homeDir != "" {
		if uName != "" {
			cmdEnv = append(cmdEnv, "USER="+uName)
		}
		if homeDir != "" {
			cmdEnv = append(cmdEnv, "HOME="+homeDir)
		}
	}
	return append(cmdEnv, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
}

func linuxUserCommand(ctx context.Context, env LinuxClipboardEnv, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = buildLinuxClipboardEnv(env)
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

func readLinuxClipboard(ctx context.Context, env LinuxClipboardEnv) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var candidates [][]string
	if strings.EqualFold(env.DisplayServer, "wayland") || env.WaylandDisplay != "" {
		candidates = append(candidates, []string{"wl-paste", "--no-newline"})
	}
	candidates = append(candidates,
		[]string{"xclip", "-selection", "clipboard", "-o"},
		[]string{"xsel", "--clipboard", "--output"},
	)

	var lastErr error
	for _, args := range candidates {
		if _, err := exec.LookPath(args[0]); err != nil {
			lastErr = err
			continue
		}
		out, err := linuxUserCommand(cctx, env, args[0], args[1:]...).Output()
		if err == nil {
			return string(out), nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("nenhum utilitário de clipboard disponível")
	}
	return "", lastErr
}

func writeLinuxClipboard(ctx context.Context, env LinuxClipboardEnv, text string) error {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var candidates [][]string
	if strings.EqualFold(env.DisplayServer, "wayland") || env.WaylandDisplay != "" {
		candidates = append(candidates, []string{"wl-copy"})
	}
	candidates = append(candidates,
		[]string{"xclip", "-selection", "clipboard"},
		[]string{"xsel", "--clipboard", "--input"},
	)

	var lastErr error
	for _, args := range candidates {
		if _, err := exec.LookPath(args[0]); err != nil {
			lastErr = err
			continue
		}
		// Não usar CommandContext com SIGKILL no process group: xclip e wl-copy
		// fazem fork de um processo residente no mesmo pgid para servir colagens
		// futuras. Stdout/Stderr nil (/dev/null) evita bloqueio em pipe após o
		// processo pai sair, mantendo o holder vivo após conclusão normal.
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Env = buildLinuxClipboardEnv(env)
		cmd.Stdin = bytes.NewBufferString(text)
		cmd.Stdout = nil
		cmd.Stderr = nil
		attr := &syscall.SysProcAttr{Setpgid: true}
		if env.UID != 0 {
			attr.Credential = &syscall.Credential{Uid: env.UID, Gid: env.GID}
		}
		cmd.SysProcAttr = attr
		if err := cmd.Start(); err != nil {
			lastErr = err
			continue
		}
		done := make(chan error, 1)
		go func() {
			done <- cmd.Wait()
		}()
		select {
		case err := <-done:
			if err == nil {
				return nil
			}
			lastErr = err
		case <-cctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			<-done
			lastErr = cctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("nenhum utilitário de clipboard disponível")
	}
	return lastErr
}

// ── Keycode mapping: Browser KeyboardEvent.code/key -> Linux evdev & X11 keysym ──

const (
	evdevLeftShift  uint16 = 42
	evdevRightShift uint16 = 54
	evdevLeftCtrl   uint16 = 29
	evdevRightCtrl  uint16 = 97
	evdevLeftAlt    uint16 = 56
	evdevRightAlt   uint16 = 100
	evdevLeftMeta   uint16 = 125
	evdevRightMeta  uint16 = 126
)

var browserCodeToEvdev = map[string]uint16{
	"Escape": 1, "Digit1": 2, "Digit2": 3, "Digit3": 4, "Digit4": 5, "Digit5": 6,
	"Digit6": 7, "Digit7": 8, "Digit8": 9, "Digit9": 10, "Digit0": 11, "Minus": 12,
	"Equal": 13, "Backspace": 14, "Tab": 15,
	"KeyQ": 16, "KeyW": 17, "KeyE": 18, "KeyR": 19, "KeyT": 20, "KeyY": 21,
	"KeyU": 22, "KeyI": 23, "KeyO": 24, "KeyP": 25, "BracketLeft": 26, "BracketRight": 27,
	"Enter": 28, "ControlLeft": evdevLeftCtrl,
	"KeyA": 30, "KeyS": 31, "KeyD": 32, "KeyF": 33, "KeyG": 34, "KeyH": 35,
	"KeyJ": 36, "KeyK": 37, "KeyL": 38, "Semicolon": 39, "Quote": 40, "Backquote": 41,
	"ShiftLeft": evdevLeftShift, "Backslash": 43,
	"KeyZ": 44, "KeyX": 45, "KeyC": 46, "KeyV": 47, "KeyB": 48, "KeyN": 49, "KeyM": 50,
	"Comma": 51, "Period": 52, "Slash": 53, "ShiftRight": evdevRightShift,
	"NumpadMultiply": 55, "AltLeft": evdevLeftAlt, "Space": 57, "CapsLock": 58,
	"F1": 59, "F2": 60, "F3": 61, "F4": 62, "F5": 63, "F6": 64,
	"F7": 65, "F8": 66, "F9": 67, "F10": 68, "NumLock": 69, "ScrollLock": 70,
	"Numpad7": 71, "Numpad8": 72, "Numpad9": 73, "NumpadSubtract": 74,
	"Numpad4": 75, "Numpad5": 76, "Numpad6": 77, "NumpadAdd": 78,
	"Numpad1": 79, "Numpad2": 80, "Numpad3": 81, "Numpad0": 82, "NumpadDecimal": 83,
	"F11": 87, "F12": 88, "NumpadEnter": 96, "ControlRight": evdevRightCtrl,
	"NumpadDivide": 98, "PrintScreen": 99, "AltRight": evdevRightAlt,
	"Home": 102, "ArrowUp": 103, "PageUp": 104, "ArrowLeft": 105, "ArrowRight": 106,
	"End": 107, "ArrowDown": 108, "PageDown": 109, "Insert": 110, "Delete": 111,
	"Pause": 119, "MetaLeft": evdevLeftMeta, "MetaRight": evdevRightMeta, "ContextMenu": 127,
}

var browserCodeToX11Keysym = map[string]uint32{
	"Escape": 0xff1b, "Backspace": 0xff08, "Tab": 0xff09, "Enter": 0xff0d, "NumpadEnter": 0xff8d,
	"ShiftLeft": 0xffe1, "ShiftRight": 0xffe2, "ControlLeft": 0xffe3, "ControlRight": 0xffe4,
	"AltLeft": 0xffe9, "AltRight": 0xffea, "MetaLeft": 0xffeb, "MetaRight": 0xffec,
	"CapsLock": 0xffe5, "NumLock": 0xff7f, "ScrollLock": 0xff14, "Space": 0x0020,
	"ArrowLeft": 0xff51, "ArrowUp": 0xff52, "ArrowRight": 0xff53, "ArrowDown": 0xff54,
	"Home": 0xff50, "End": 0xff57, "PageUp": 0xff55, "PageDown": 0xff56,
	"Insert": 0xff63, "Delete": 0xffff, "PrintScreen": 0xff61, "Pause": 0xff13, "ContextMenu": 0xff67,
	"F1": 0xffbe, "F2": 0xffbf, "F3": 0xffc0, "F4": 0xffc1, "F5": 0xffc2, "F6": 0xffc3,
	"F7": 0xffc4, "F8": 0xffc5, "F9": 0xffc6, "F10": 0xffc7, "F11": 0xffc8, "F12": 0xffc9,
}

// MapBrowserCodeToEvdev converte KeyboardEvent.code/key para Linux evdev keycode.
func MapBrowserCodeToEvdev(code, key string) uint16 {
	if ev, ok := browserCodeToEvdev[code]; ok {
		return ev
	}
	if len(key) == 1 {
		ch := key[0]
		if ch >= 'a' && ch <= 'z' {
			ch = ch - 'a' + 'A'
		}
		if ch >= 'A' && ch <= 'Z' {
			return browserCodeToEvdev["Key"+string(ch)]
		}
		if ch >= '0' && ch <= '9' {
			return browserCodeToEvdev["Digit"+string(ch)]
		}
	}
	return 0
}

// MapBrowserCodeToX11Keysym converte KeyboardEvent.code/key para X11 KeySym.
func MapBrowserCodeToX11Keysym(code, key string) uint32 {
	if ks, ok := browserCodeToX11Keysym[code]; ok {
		return ks
	}
	if len(key) == 1 && key[0] >= 0x20 && key[0] <= 0x7e {
		return uint32(key[0])
	}
	if strings.HasPrefix(code, "Key") && len(code) == 4 {
		ch := code[3]
		if ch >= 'A' && ch <= 'Z' {
			return uint32(ch - 'A' + 'a')
		}
	}
	if strings.HasPrefix(code, "Digit") && len(code) == 6 {
		return uint32(code[5])
	}
	return 0
}

func linuxToFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}
