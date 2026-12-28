//go:build linux

package remotesession

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/screen"
)

// LinuxScreenSessionDeps agrupa as dependências injetadas para uma sessão de
// tela remota no Linux.
type LinuxScreenSessionDeps struct {
	Capturer     screen.LinuxScreenCapturer
	Injector     LinuxPointerKeyboardInjector
	ClipboardEnv LinuxClipboardEnv
	Quality      *QualityManager
	Bandwidth    *BandwidthGate
}

// LinuxScreenCapturerFactory cria o capturer e injector adequados para uma
// sessão Linux Desktop (X11 ou Wayland).
type LinuxScreenCapturerFactory func(ctx context.Context, sessionID string, payload map[string]any) (LinuxScreenSessionDeps, error)

// X11InputTarget define os métodos de injeção de entrada expostos pelo
// capturer X11 (XTest).
type X11InputTarget interface {
	InjectPointerMove(x, y int) error
	InjectPointerButton(button int, down bool) error
	InjectPointerWheel(deltaX, deltaY float64) error
	InjectKey(x11Keysym uint32, down bool) error
}

type linuxGeometryProvider interface {
	Geometry() (x, y, w, h int)
}

// X11InjectorAdapter adapta X11InputTarget para LinuxPointerKeyboardInjector.
type X11InjectorAdapter struct {
	target X11InputTarget
}

// NewX11InjectorAdapter cria um LinuxPointerKeyboardInjector sobre um X11InputTarget.
func NewX11InjectorAdapter(target X11InputTarget) LinuxPointerKeyboardInjector {
	if target == nil {
		return nil
	}
	return &X11InjectorAdapter{target: target}
}

func (a *X11InjectorAdapter) MoveMouse(x, y, frameW, frameH int) error {
	if a == nil || a.target == nil {
		return nil
	}
	tx, ty := x, y
	if geo, ok := a.target.(linuxGeometryProvider); ok {
		gx, gy, gw, gh := geo.Geometry()
		if frameW > 0 && frameH > 0 && gw > 0 && gh > 0 {
			tx = gx + int(math.Round(float64(x)*float64(gw)/float64(frameW)))
			ty = gy + int(math.Round(float64(y)*float64(gh)/float64(frameH)))
		} else if gx != 0 || gy != 0 {
			tx = gx + x
			ty = gy + y
		}
	}
	return a.target.InjectPointerMove(tx, ty)
}

func (a *X11InjectorAdapter) MouseButton(button int, down bool) error {
	if a == nil || a.target == nil {
		return nil
	}
	return a.target.InjectPointerButton(button, down)
}

func (a *X11InjectorAdapter) MouseWheel(deltaX, deltaY float64) error {
	if a == nil || a.target == nil {
		return nil
	}
	return a.target.InjectPointerWheel(deltaX, deltaY)
}

func (a *X11InjectorAdapter) KeyEvent(code, key string, _ uint16, keysym uint32, down bool) error {
	if a == nil || a.target == nil {
		return nil
	}
	if keysym == 0 {
		keysym = MapBrowserCodeToX11Keysym(code, key)
	}
	if keysym == 0 {
		return nil
	}
	return a.target.InjectKey(keysym, down)
}

func (a *X11InjectorAdapter) Close() error { return nil }

// WaylandPortalInjectorAdapter adapta screen.WaylandPortalInputInjector para
// LinuxPointerKeyboardInjector.
type WaylandPortalInjectorAdapter struct {
	Portal   screen.WaylandPortalInputInjector
	Capturer screen.Capturer
	StreamID uint32
}

func (a *WaylandPortalInjectorAdapter) MoveMouse(x, y, frameW, frameH int) error {
	if a == nil || a.Portal == nil || frameW <= 0 || frameH <= 0 {
		return nil
	}
	sx, sy := float64(x), float64(y)
	var gp linuxGeometryProvider
	if a.Capturer != nil {
		gp = a.Capturer
	} else if p, ok := a.Portal.(linuxGeometryProvider); ok {
		gp = p
	}
	if gp != nil {
		_, _, gw, gh := gp.Geometry()
		if gw > 0 && gh > 0 {
			sx = float64(x) * float64(gw) / float64(frameW)
			sy = float64(y) * float64(gh) / float64(frameH)
		}
	}
	return a.Portal.NotifyPointerMotionAbsolute(a.StreamID, sx, sy)
}

func (a *WaylandPortalInjectorAdapter) MouseButton(button int, down bool) error {
	if a == nil || a.Portal == nil {
		return nil
	}
	// Linux evdev BTN_LEFT=0x110 (272), BTN_RIGHT=0x111 (273), BTN_MIDDLE=0x112 (274)
	var code int32 = 272
	switch button {
	case 1:
		code = 274
	case 2:
		code = 273
	}
	var state uint32
	if down {
		state = 1
	}
	return a.Portal.NotifyPointerButton(code, state)
}

func (a *WaylandPortalInjectorAdapter) MouseWheel(deltaX, deltaY float64) error {
	if a == nil || a.Portal == nil {
		return nil
	}
	if deltaY != 0 {
		steps := int32(deltaY / 100)
		if steps == 0 {
			if deltaY > 0 {
				steps = 1
			} else {
				steps = -1
			}
		}
		return a.Portal.NotifyPointerAxisDiscrete(0, steps)
	}
	if deltaX != 0 {
		steps := int32(deltaX / 100)
		if steps == 0 {
			if deltaX > 0 {
				steps = 1
			} else {
				steps = -1
			}
		}
		return a.Portal.NotifyPointerAxisDiscrete(1, steps)
	}
	return nil
}

func (a *WaylandPortalInjectorAdapter) KeyEvent(_, _ string, evdevKeycode uint16, _ uint32, down bool) error {
	if a == nil || a.Portal == nil || evdevKeycode == 0 {
		return nil
	}
	var state uint32
	if down {
		state = 1
	}
	return a.Portal.NotifyKeyboardKeycode(int32(evdevKeycode), state)
}

func (a *WaylandPortalInjectorAdapter) Close() error { return nil }

const linuxFrameHeaderLen = 12

// encodeLinuxFramePayload monta o header binário de 12 bytes compatível com RemoteScreenViewer.tsx:
//
//	seq (uint32 BE) | tsUnixMs (uint32 BE) | w (uint16 BE) | h (uint16 BE) | payload
func encodeLinuxFramePayload(seq uint32, tsUnixMs uint32, width, height int, payload []byte) []byte {
	buf := make([]byte, linuxFrameHeaderLen+len(payload))
	binary.BigEndian.PutUint32(buf[0:4], seq)
	binary.BigEndian.PutUint32(buf[4:8], tsUnixMs)
	binary.BigEndian.PutUint16(buf[8:10], uint16(width))
	binary.BigEndian.PutUint16(buf[10:12], uint16(height))
	copy(buf[linuxFrameHeaderLen:], payload)
	return buf
}

// LinuxScreenSession gerencia o ciclo de vida de streaming de tela, input e
// clipboard de uma sessão remota no Linux Desktop.
type LinuxScreenSession struct {
	sessionID  string
	stream     *NatsStreamHandler
	capturer   screen.LinuxScreenCapturer
	encoder    screen.Encoder
	detector   *screen.DirtyDetector
	scratch    screen.TileScratch
	inputCtrl  *InputController
	quality    *QualityManager
	bandwidth  *BandwidthGate
	sendWebRtc func([]byte) bool

	useDirtyRect  bool
	forceKeyFrame atomic.Bool
	frameSeq      atomic.Uint32
	lastAckedSeq  atomic.Uint32
	ackEnabled    atomic.Bool

	mu       sync.Mutex
	stopped  bool
	stopCh   chan struct{}
	stopOnce sync.Once
	inputSub *nats.Subscription
	clipSub  *nats.Subscription
}

func NewLinuxScreenSession(
	sessionID string,
	stream *NatsStreamHandler,
	deps LinuxScreenSessionDeps,
) *LinuxScreenSession {
	q := deps.Quality
	if q == nil {
		qm := NewQualityManager(QualityConfig{JpegQuality: 70, Fps: 15, ScaleFactor: 1.0})
		q = &qm
	}
	ctrl := NewInputController(sessionID, deps.Injector)
	ctrl.SetClipboardEnv(deps.ClipboardEnv)

	s := &LinuxScreenSession{
		sessionID: sessionID,
		stream:    stream,
		capturer:  deps.Capturer,
		encoder:   screen.NewJPEGEncoder(),
		detector:  screen.NewDirtyDetector(32),
		inputCtrl: ctrl,
		quality:   q,
		bandwidth: deps.Bandwidth,
		stopCh:    make(chan struct{}),
	}

	ctrl.SetFrameAckHandler(s.ObserveFrameAck)
	ctrl.SetNetstatsHandler(func(fb NetworkFeedback) {
		if s.quality != nil {
			s.quality.UpdateNetworkMetrics(fb, time.Now())
		}
		if s.bandwidth != nil {
			s.bandwidth.Observe(fb.RecvKbps, fb.RecvFrames)
		}
	})
	ctrl.SetRttPingHandler(func(ts float64) {
		if s.stream == nil {
			return
		}
		if pongRaw, err := json.Marshal(map[string]any{"type": "rtt-pong", "ts": ts}); err == nil {
			_ = s.stream.PublishRawEvent(s.sessionID, pongRaw)
		}
	})
	ctrl.SetSpecialKeyHandler(func(combo, method string, err error) {
		if s.stream == nil {
			return
		}
		data := map[string]any{"combo": combo, "method": method, "ok": err == nil}
		if err != nil {
			data["error"] = err.Error()
		}
		_ = s.stream.PublishEvent(s.sessionID, "special_key", data)
	})

	return s
}

func (s *LinuxScreenSession) SetWebRtcSendFrame(fn func([]byte) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sendWebRtc = fn
}

func (s *LinuxScreenSession) HandleWebRtcInput(data []byte) {
	if s.inputCtrl != nil {
		s.inputCtrl.HandleInput(data)
	}
}

func (s *LinuxScreenSession) RequestKeyFrame() {
	s.forceKeyFrame.Store(true)
	if s.detector != nil {
		s.detector.Reset()
	}
}

func (s *LinuxScreenSession) ObserveFrameAck(seq uint32) {
	s.ackEnabled.Store(true)
	for {
		cur := s.lastAckedSeq.Load()
		if int32(seq-cur) <= 0 {
			return
		}
		if s.lastAckedSeq.CompareAndSwap(cur, seq) {
			return
		}
	}
}

func (s *LinuxScreenSession) QualityManager() *QualityManager {
	return s.quality
}

func (s *LinuxScreenSession) BandwidthGate() *BandwidthGate {
	return s.bandwidth
}

func (s *LinuxScreenSession) Stop() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopped = true
		close(s.stopCh)
		inputSub := s.inputSub
		clipSub := s.clipSub
		s.inputSub = nil
		s.clipSub = nil
		s.mu.Unlock()

		if inputSub != nil {
			_ = inputSub.Unsubscribe()
		}
		if clipSub != nil {
			_ = clipSub.Unsubscribe()
		}
		if s.inputCtrl != nil {
			s.inputCtrl.Close()
		}
		if s.capturer != nil {
			_ = s.capturer.Close()
		}
	})
}

func (s *LinuxScreenSession) publishFrame(data []byte) error {
	s.mu.Lock()
	webrtcSend := s.sendWebRtc
	s.mu.Unlock()

	if webrtcSend != nil && webrtcSend(data) {
		return nil
	}
	if s.stream != nil {
		return s.stream.PublishFrame(s.sessionID, data)
	}
	return fmt.Errorf("nenhum transporte disponível para frame")
}

func (s *LinuxScreenSession) Start(ctx context.Context) error {
	defer s.Stop()

	if s.capturer == nil {
		return errors.New("capturer Linux não configurado")
	}

	// Publica monitores inicialmente (.monitors)
	if monitors, err := s.capturer.ListMonitors(); err == nil && len(monitors) > 0 && s.stream != nil {
		if perr := s.stream.PublishMonitors(s.sessionID, monitors); perr != nil {
			log.Printf("[session-screen-linux] falha ao publicar monitores: %v", perr)
		}
	}

	// Subscreve a .input e .clipboard.req
	if s.stream != nil {
		if sub, err := s.stream.SubscribeToInput(s.sessionID, func(data []byte) {
			s.inputCtrl.HandleInput(data)
		}); err == nil {
			s.mu.Lock()
			s.inputSub = sub
			s.mu.Unlock()
		} else {
			log.Printf("[session-screen-linux] falha ao assinar .input: %v", err)
		}

		if sub, err := s.stream.SubscribeToClipboardReq(s.sessionID, func(text string, paste bool) {
			if err := s.inputCtrl.SetRemoteClipboard(ctx, text, paste); err != nil {
				log.Printf("[session-screen-linux] falha ao gravar clipboard: %v", err)
			}
		}); err == nil {
			s.mu.Lock()
			s.clipSub = sub
			s.mu.Unlock()
		}
	}

	// Polling leve de clipboard (Linux -> viewer) com supressão de eco
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.stopCh:
				return
			case <-ticker.C:
				if text, changed := s.inputCtrl.PollClipboard(ctx); changed && s.stream != nil {
					_ = s.stream.PublishClipboard(s.sessionID, text)
				}
			}
		}
	}()

	// Polling leve do cursor (X11/Wayland) para exibir posição e forma no viewer
	if s.stream != nil {
		go s.pollCursorLoop(ctx)
	}

	const (
		idleDelay         = 50 * time.Millisecond
		afterFailureDelay = 100 * time.Millisecond
	)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.stopCh:
			return nil
		default:
		}

		qcfg := s.quality.Current()
		fps := qcfg.EffectiveFps()
		if fps <= 0 {
			fps = 15
		}
		frameInterval := time.Second / time.Duration(fps)
		frameStart := time.Now()

		// Gate de banda opcional
		if s.bandwidth != nil && s.bandwidth.Paused() {
			time.Sleep(idleDelay)
			continue
		}

		frame, err := s.capturer.AcquireNextFrame()
		if err != nil {
			if errors.Is(err, screen.ErrNoNewFrame) {
				time.Sleep(idleDelay)
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			select {
			case <-s.stopCh:
				return nil
			case <-time.After(afterFailureDelay):
			}
			continue
		}
		if frame == nil || frame.Width <= 0 || frame.Height <= 0 || len(frame.Data) == 0 {
			s.capturer.ReleaseFrame()
			time.Sleep(idleDelay)
			continue
		}

		gx, gy, gw, gh := s.capturer.Geometry()
		if gw <= 0 || gh <= 0 {
			gw, gh = frame.Width, frame.Height
		}
		s.inputCtrl.UpdateFrameOrigin(gx, gy)
		s.inputCtrl.UpdateFrameMetrics(frame.Width, frame.Height, gw, gh)

		forceKF := s.forceKeyFrame.Swap(false) || !s.useDirtyRect || (s.quality != nil && s.quality.ConsumeRecoveryFrame())
		jpegQ := qcfg.EffectiveJpegQuality()
		var payload []byte
		if forceKF {
			s.detector.Reset()
			_ = s.detector.Detect(frame)
			payload, err = s.encoder.Encode(frame, jpegQ)
			if err == nil {
				s.useDirtyRect = true
			}
		} else {
			rects := s.detector.Detect(frame)
			if len(rects) == 0 {
				s.capturer.ReleaseFrame()
				time.Sleep(idleDelay)
				continue
			}
			payload, err = screen.EncodeDirtyRectsCodecScratch(frame, rects, jpegQ, "jpeg", &s.scratch)
		}
		w, h := frame.Width, frame.Height
		s.capturer.ReleaseFrame()

		if err != nil || len(payload) == 0 {
			if err != nil {
				log.Printf("[session-screen-linux] encode erro: %v", err)
			}
			time.Sleep(afterFailureDelay)
			continue
		}

		seq := s.frameSeq.Add(1)
		tsMs := uint32(time.Now().UnixMilli())
		packet := encodeLinuxFramePayload(seq, tsMs, w, h, payload)
		if err := s.publishFrame(packet); err != nil {
			log.Printf("[session-screen-linux] publishFrame erro: %v", err)
		} else if s.quality != nil {
			s.quality.RecordFrame(len(packet), time.Now())
		}

		if elapsed := time.Since(frameStart); elapsed < frameInterval {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-s.stopCh:
				return nil
			case <-time.After(frameInterval - elapsed):
			}
		}
	}
}

func encodeLinuxCursorPacket(x, y int, visible bool) []byte {
	if x < 0 {
		x = 0
	} else if x > 32767 {
		x = 32767
	}
	if y < 0 {
		y = 0
	} else if y > 32767 {
		y = 32767
	}
	buf := make([]byte, 6)
	if visible {
		buf[0] = 1
	}
	binary.BigEndian.PutUint16(buf[1:3], uint16(int16(x)))
	binary.BigEndian.PutUint16(buf[3:5], uint16(int16(y)))
	buf[5] = 0
	return buf
}

func (s *LinuxScreenSession) pollCursorLoop(ctx context.Context) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	var (
		hasLast    bool
		lastX      int
		lastY      int
		lastHandle uintptr
		lastPNG    []byte
	)

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stopCh:
			return
		case <-ticker.C:
			if s.capturer == nil || s.stream == nil {
				return
			}
			info, img, err := s.capturer.CaptureCursor()
			if err != nil {
				continue
			}
			if info != nil {
				gx, gy, _, _ := s.capturer.Geometry()
				rx := info.X - gx
				ry := info.Y - gy
				if !hasLast || rx != lastX || ry != lastY {
					hasLast = true
					lastX = rx
					lastY = ry
					_ = s.stream.PublishCursor(s.sessionID, encodeLinuxCursorPacket(rx, ry, true))
				}
			}
			if img != nil && len(img.PNG) > 0 {
				shapeChanged := false
				if info != nil && info.Handle != 0 {
					if info.Handle != lastHandle {
						lastHandle = info.Handle
						shapeChanged = true
					}
				} else if !bytes.Equal(img.PNG, lastPNG) {
					lastPNG = append(lastPNG[:0], img.PNG...)
					shapeChanged = true
				}
				if shapeChanged {
					_ = s.stream.PublishCursorImage(s.sessionID, &CursorImagePayload{
						PNG:    img.PNG,
						Width:  img.Width,
						Height: img.Height,
						HotX:   img.HotX,
						HotY:   img.HotY,
					})
				}
			}
		}
	}
}
