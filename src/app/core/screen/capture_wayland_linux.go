//go:build linux

package screen

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	portalBusName              = "org.freedesktop.portal.Desktop"
	portalObjectPath           = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	portalRemoteDesktopIface   = "org.freedesktop.portal.RemoteDesktop"
	portalScreenCastIface      = "org.freedesktop.portal.ScreenCast"
	portalRequestIface         = "org.freedesktop.portal.Request"
	portalDefaultRestorePath   = "/var/lib/discovery-rmm/wayland-restore-token"
	portalDefaultResponseWait  = 60 * time.Second
	portalPersistModePermanent = uint32(2)
	portalDeviceTypeKeyboard   = uint32(1)
	portalDeviceTypePointer    = uint32(2)
	portalSourceTypeMonitor    = uint32(1)

	waylandMaxFrameDim   = 16384
	waylandMaxFrameBytes = 128 * 1024 * 1024
	waylandMaxDiagBytes  = 4096
)

type portalStreamInfo struct {
	nodeID uint32
	width  int
	height int
}

type waylandWorkerCmd struct {
	Type         string  `json:"type"` // "init", "move", "button", "axis", "key", "close"
	Stream       uint32  `json:"stream,omitempty"`
	X            float64 `json:"x,omitempty"`
	Y            float64 `json:"y,omitempty"`
	Button       int32   `json:"button,omitempty"`
	State        uint32  `json:"state,omitempty"`
	Axis         uint32  `json:"axis,omitempty"`
	Steps        int32   `json:"steps,omitempty"`
	Keycode      int32   `json:"keycode,omitempty"`
	RestoreToken string  `json:"restoreToken,omitempty"`
}

type waylandWorkerEvent struct {
	Type         string `json:"type"` // "ready", "error", "log"
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	NodeID       uint32 `json:"nodeId,omitempty"`
	RestoreToken string `json:"restoreToken,omitempty"`
	Message      string `json:"message,omitempty"`
}

// WaylandCapturer implements LinuxScreenCapturer and WaylandPortalInputInjector
// via xdg-desktop-portal (RemoteDesktop + ScreenCast) over D-Bus and PipeWire.
//
// When running as root (os.Geteuid() == 0) targeting a non-root user session,
// NewWaylandCapturer spawns the current executable with --wayland-portal-worker
// under the user's UID/GID so /run/user/<uid>/bus accepts AUTH EXTERNAL.
type WaylandCapturer struct {
	mu               sync.Mutex
	readMu           sync.Mutex // serializes stdout reads vs cmd.Wait() in Close()
	writeMu          sync.Mutex // serializes JSON-line commands to worker stdin
	closed           bool
	workerMode       bool
	dbusAddr         string
	waylandDisplay   string
	xdgRuntimeDir    string
	uid              uint32
	gid              uint32
	restoreTokenPath string

	streamNodeID uint32
	width        int
	height       int

	// Worker process mode (used when running as root for a non-root session).
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	cancel   context.CancelFunc
	diagMu   sync.Mutex
	lastDiag string

	// Direct in-process mode (used when already running as the target UID).
	direct *waylandPortalSession

	frameBuf []byte
}

// NewWaylandCapturer opens an xdg-desktop-portal RemoteDesktop + ScreenCast
// session on the user's D-Bus, persists the restore token, and starts a
// PipeWire GStreamer capture pipeline.
func NewWaylandCapturer(dbusAddr, waylandDisplay, xdgRuntimeDir string, uid, gid uint32, restoreTokenPath string) (*WaylandCapturer, error) {
	if strings.TrimSpace(dbusAddr) == "" {
		return nil, errors.New("wayland capturer requires DBUS_SESSION_BUS_ADDRESS")
	}
	if strings.TrimSpace(restoreTokenPath) == "" {
		restoreTokenPath = portalDefaultRestorePath
	}

	wc := &WaylandCapturer{
		dbusAddr:         dbusAddr,
		waylandDisplay:   waylandDisplay,
		xdgRuntimeDir:    xdgRuntimeDir,
		uid:              uid,
		gid:              gid,
		restoreTokenPath: restoreTokenPath,
	}

	if os.Geteuid() == 0 && uid != 0 {
		wc.workerMode = true
		if err := wc.startWorker(); err != nil {
			_ = wc.Close()
			return nil, err
		}
		return wc, nil
	}

	sess, err := openWaylandPortalSession(context.Background(), dbusAddr, waylandDisplay, xdgRuntimeDir, readRestoreToken(restoreTokenPath))
	if err != nil {
		return nil, err
	}
	if sess.newRestoreToken != "" {
		_ = writeRestoreToken(restoreTokenPath, sess.newRestoreToken)
	}
	wc.direct = sess
	wc.streamNodeID = sess.streamNodeID
	wc.width = sess.width
	wc.height = sess.height
	return wc, nil
}

func (w *WaylandCapturer) Name() string          { return "wayland" }
func (w *WaylandCapturer) DisplayServer() string { return "wayland" }
func (w *WaylandCapturer) ReleaseFrame()         {}

func (w *WaylandCapturer) StreamNodeID() uint32 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.streamNodeID
}

func (w *WaylandCapturer) Geometry() (x, y, width, height int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return 0, 0, w.width, w.height
}

func (w *WaylandCapturer) ListMonitors() ([]Monitor, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.width <= 0 || w.height <= 0 {
		return nil, errors.New("wayland stream geometry unavailable")
	}
	return []Monitor{{
		Index:     0,
		X:         0,
		Y:         0,
		Width:     w.width,
		Height:    w.height,
		Name:      "Wayland Screen 0",
		IsPrimary: true,
	}}, nil
}

func (w *WaylandCapturer) AcquireNextFrame() (*Frame, error) {
	return w.CaptureFrame(0)
}

func (w *WaylandCapturer) CaptureFrame(_ int) (*Frame, error) {
	w.readMu.Lock()
	defer w.readMu.Unlock()

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, errors.New("wayland capturer closed")
	}
	workerMode := w.workerMode
	stdout := w.stdout
	direct := w.direct
	width := w.width
	height := w.height
	w.mu.Unlock()

	if workerMode {
		if stdout == nil {
			return nil, errors.New("wayland worker stdout closed")
		}
		fw, fh, buf, err := readWaylandFrame(stdout, w.frameBuf)
		if err != nil {
			diag := w.getDiag()
			if diag != "" {
				return nil, fmt.Errorf("wayland worker frame read failed (%w): %s", err, diag)
			}
			return nil, fmt.Errorf("wayland worker frame read failed: %w", err)
		}
		w.frameBuf = buf
		if fw != width || fh != height {
			w.mu.Lock()
			w.width = fw
			w.height = fh
			w.mu.Unlock()
		}
		return &Frame{
			Data:    buf,
			Width:   fw,
			Height:  fh,
			Stride:  fw * 4,
			OriginX: 0,
			OriginY: 0,
		}, nil
	}

	if direct == nil || direct.stdout == nil {
		return nil, errors.New("wayland direct stream closed")
	}
	need := width * height * 4
	if cap(w.frameBuf) < need {
		w.frameBuf = make([]byte, need)
	} else {
		w.frameBuf = w.frameBuf[:need]
	}
	if _, err := io.ReadFull(direct.stdout, w.frameBuf); err != nil {
		diag := direct.stderrSummary()
		if diag != "" {
			return nil, fmt.Errorf("wayland pipewire stream ended (%w): %s", err, diag)
		}
		return nil, fmt.Errorf("wayland pipewire stream ended: %w", err)
	}
	return &Frame{
		Data:    w.frameBuf,
		Width:   width,
		Height:  height,
		Stride:  width * 4,
		OriginX: 0,
		OriginY: 0,
	}, nil
}

// CaptureCursor returns nil on Wayland because cursor metadata is composited
// into the PipeWire stream or unavailable via the portal API.
func (w *WaylandCapturer) CaptureCursor() (*CursorInfo, *CursorImage, error) {
	return nil, nil, nil
}

func (w *WaylandCapturer) NotifyPointerMotionAbsolute(stream uint32, x, y float64) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errors.New("wayland capturer closed")
	}
	if stream == 0 {
		stream = w.streamNodeID
	}
	workerMode := w.workerMode
	direct := w.direct
	w.mu.Unlock()

	if workerMode {
		return w.sendWorkerCmd(waylandWorkerCmd{
			Type:   "move",
			Stream: stream,
			X:      x,
			Y:      y,
		})
	}
	if direct == nil {
		return errors.New("wayland portal session inactive")
	}
	return direct.notifyPointerMotionAbsolute(stream, x, y)
}

func (w *WaylandCapturer) NotifyPointerButton(button int32, state uint32) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errors.New("wayland capturer closed")
	}
	workerMode := w.workerMode
	direct := w.direct
	w.mu.Unlock()

	if workerMode {
		return w.sendWorkerCmd(waylandWorkerCmd{
			Type:   "button",
			Button: button,
			State:  state,
		})
	}
	if direct == nil {
		return errors.New("wayland portal session inactive")
	}
	return direct.notifyPointerButton(button, state)
}

func (w *WaylandCapturer) NotifyPointerAxisDiscrete(axis uint32, steps int32) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errors.New("wayland capturer closed")
	}
	workerMode := w.workerMode
	direct := w.direct
	w.mu.Unlock()

	if workerMode {
		return w.sendWorkerCmd(waylandWorkerCmd{
			Type:  "axis",
			Axis:  axis,
			Steps: steps,
		})
	}
	if direct == nil {
		return errors.New("wayland portal session inactive")
	}
	return direct.notifyPointerAxisDiscrete(axis, steps)
}

func (w *WaylandCapturer) NotifyKeyboardKeycode(keycode int32, state uint32) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errors.New("wayland capturer closed")
	}
	workerMode := w.workerMode
	direct := w.direct
	w.mu.Unlock()

	if workerMode {
		return w.sendWorkerCmd(waylandWorkerCmd{
			Type:    "key",
			Keycode: keycode,
			State:   state,
		})
	}
	if direct == nil {
		return errors.New("wayland portal session inactive")
	}
	return direct.notifyKeyboardKeycode(keycode, state)
}

func (w *WaylandCapturer) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	cancel := w.cancel
	cmd := w.cmd
	stdin := w.stdin
	direct := w.direct
	w.cmd = nil
	w.stdin = nil
	w.stdout = nil
	w.cancel = nil
	w.direct = nil
	w.mu.Unlock()

	if stdin != nil {
		w.writeMu.Lock()
		_ = json.NewEncoder(stdin).Encode(waylandWorkerCmd{Type: "close"})
		_ = stdin.Close()
		w.writeMu.Unlock()
	}
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		// Kill entire process group so neither worker nor gst-launch-1.0 leaks.
		// This closes the write end of stdout and unblocks any in-flight CaptureFrame.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if direct != nil {
		direct.killProcess()
	}

	// Wait for any in-flight CaptureFrame() read on stdout to finish before
	// calling cmd.Wait() (which closes the StdoutPipe).
	w.readMu.Lock()
	if cmd != nil {
		_ = cmd.Wait()
	}
	if direct != nil {
		direct.waitAndClose()
	}
	w.readMu.Unlock()
	return nil
}

func (w *WaylandCapturer) startWorker() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("wayland worker executable: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, exe, "--wayland-portal-worker")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: w.uid,
			Gid: w.gid,
		},
		Setpgid: true,
	}
	cmd.Env = buildWaylandUserEnv(w.dbusAddr, w.waylandDisplay, w.xdgRuntimeDir, w.uid)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return fmt.Errorf("wayland worker stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return fmt.Errorf("wayland worker stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return fmt.Errorf("wayland worker stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("start wayland portal worker: %w", err)
	}

	w.cancel = cancel
	w.cmd = cmd
	w.stdin = stdin
	w.stdout = stdout

	// Send initial restore token over stdin (never via environ).
	if err := w.sendWorkerCmd(waylandWorkerCmd{
		Type:         "init",
		RestoreToken: readRestoreToken(w.restoreTokenPath),
	}); err != nil {
		return fmt.Errorf("wayland worker init send: %w", err)
	}

	type readyResult struct {
		ev  waylandWorkerEvent
		err error
	}
	readyCh := make(chan readyResult, 1)

	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 4096), 64*1024)
		sentReady := false
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var ev waylandWorkerEvent
			if jerr := json.Unmarshal([]byte(line), &ev); jerr == nil && ev.Type != "" {
				switch ev.Type {
				case "ready":
					if !sentReady {
						sentReady = true
						readyCh <- readyResult{ev: ev}
					}
				case "error":
					w.setDiag(ev.Message)
					if !sentReady {
						sentReady = true
						readyCh <- readyResult{err: errors.New(ev.Message)}
					}
				case "log":
					w.setDiag(ev.Message)
				}
			} else {
				w.setDiag(line)
			}
		}
		if !sentReady {
			diag := w.getDiag()
			if diag == "" {
				diag = "wayland portal worker exited before ready"
			}
			readyCh <- readyResult{err: errors.New(diag)}
		}
	}()

	timer := time.NewTimer(portalDefaultResponseWait + 10*time.Second)
	defer timer.Stop()

	select {
	case res := <-readyCh:
		if res.err != nil {
			return fmt.Errorf("wayland portal worker: %w", res.err)
		}
		if res.ev.Width <= 0 || res.ev.Height <= 0 || res.ev.NodeID == 0 {
			return fmt.Errorf("wayland portal worker invalid ready event: %+v", res.ev)
		}
		w.width = res.ev.Width
		w.height = res.ev.Height
		w.streamNodeID = res.ev.NodeID
		if res.ev.RestoreToken != "" {
			_ = writeRestoreToken(w.restoreTokenPath, res.ev.RestoreToken)
		}
		return nil
	case <-timer.C:
		return errors.New("timed out waiting for wayland portal worker ready")
	}
}

func (w *WaylandCapturer) sendWorkerCmd(cmd waylandWorkerCmd) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	w.mu.Lock()
	stdin := w.stdin
	closed := w.closed
	w.mu.Unlock()
	if closed || stdin == nil {
		return errors.New("wayland worker stdin closed")
	}
	return json.NewEncoder(stdin).Encode(cmd)
}

func (w *WaylandCapturer) setDiag(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	w.diagMu.Lock()
	w.lastDiag = msg
	w.diagMu.Unlock()
}

func (w *WaylandCapturer) getDiag() string {
	w.diagMu.Lock()
	defer w.diagMu.Unlock()
	return w.lastDiag
}

func buildWaylandUserEnv(dbusAddr, waylandDisplay, xdgRuntimeDir string, uid uint32) []string {
	pathVal := os.Getenv("PATH")
	if strings.TrimSpace(pathVal) == "" {
		pathVal = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	}
	if strings.TrimSpace(xdgRuntimeDir) == "" && uid > 0 {
		xdgRuntimeDir = "/run/user/" + strconv.FormatUint(uint64(uid), 10)
	}
	env := []string{
		"PATH=" + pathVal,
		"DBUS_SESSION_BUS_ADDRESS=" + dbusAddr,
	}
	if waylandDisplay != "" {
		env = append(env, "WAYLAND_DISPLAY="+waylandDisplay)
	}
	if xdgRuntimeDir != "" {
		env = append(env, "XDG_RUNTIME_DIR="+xdgRuntimeDir)
	}
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil && u != nil {
		if u.HomeDir != "" {
			env = append(env, "HOME="+u.HomeDir)
		}
		if u.Username != "" {
			env = append(env, "USER="+u.Username)
		}
	}
	return env
}

// RunWaylandPortalWorker is the entrypoint for the internal
// `--wayland-portal-worker` subcommand. It runs under the active desktop user's
// UID/GID so D-Bus AUTH EXTERNAL succeeds, opens the xdg-desktop-portal
// RemoteDesktop + ScreenCast session, opens the PipeWire remote FD, spawns
// gst-launch-1.0, streams framed BGRx video on stdout, and handles JSON-line
// input commands on stdin.
func RunWaylandPortalWorker() int {
	emit := func(ev waylandWorkerEvent) {
		_ = json.NewEncoder(os.Stderr).Encode(ev)
	}

	dbusAddr := strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	if dbusAddr == "" {
		emit(waylandWorkerEvent{Type: "error", Message: "missing DBUS_SESSION_BUS_ADDRESS"})
		return 1
	}
	waylandDisplay := strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY"))
	xdgRuntimeDir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))

	stdinScanner := bufio.NewScanner(os.Stdin)
	stdinScanner.Buffer(make([]byte, 4096), 64*1024)

	var restoreToken string
	if stdinScanner.Scan() {
		var initCmd waylandWorkerCmd
		if err := json.Unmarshal(stdinScanner.Bytes(), &initCmd); err == nil && initCmd.Type == "init" {
			restoreToken = strings.TrimSpace(initCmd.RestoreToken)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sess, err := openWaylandPortalSession(ctx, dbusAddr, waylandDisplay, xdgRuntimeDir, restoreToken)
	if err != nil {
		emit(waylandWorkerEvent{Type: "error", Message: err.Error()})
		return 1
	}
	defer func() {
		sess.killProcess()
		sess.waitAndClose()
	}()

	emit(waylandWorkerEvent{
		Type:         "ready",
		Width:        sess.width,
		Height:       sess.height,
		NodeID:       sess.streamNodeID,
		RestoreToken: sess.newRestoreToken,
	})

	// Handle JSON-line input commands from parent on stdin.
	go func() {
		for stdinScanner.Scan() {
			line := strings.TrimSpace(stdinScanner.Text())
			if line == "" {
				continue
			}
			var cmd waylandWorkerCmd
			if err := json.Unmarshal([]byte(line), &cmd); err != nil {
				continue
			}
			switch cmd.Type {
			case "move":
				_ = sess.notifyPointerMotionAbsolute(cmd.Stream, cmd.X, cmd.Y)
			case "button":
				_ = sess.notifyPointerButton(cmd.Button, cmd.State)
			case "axis":
				_ = sess.notifyPointerAxisDiscrete(cmd.Axis, cmd.Steps)
			case "key":
				_ = sess.notifyKeyboardKeycode(cmd.Keycode, cmd.State)
			case "close":
				cancel()
				sess.killProcess()
				return
			}
		}
		// Parent closed stdin -> shut down cleanly.
		cancel()
		sess.killProcess()
	}()

	frameSize := sess.width * sess.height * 4
	frameBuf := make([]byte, frameSize)
	for {
		if _, err := io.ReadFull(sess.stdout, frameBuf); err != nil {
			diag := sess.stderrSummary()
			if diag != "" {
				emit(waylandWorkerEvent{Type: "error", Message: fmt.Sprintf("gst-launch-1.0 ended (%v): %s", err, diag)})
			} else {
				emit(waylandWorkerEvent{Type: "error", Message: fmt.Sprintf("gst-launch-1.0 ended: %v", err)})
			}
			return 1
		}
		if err := writeWaylandFrame(os.Stdout, sess.width, sess.height, frameBuf); err != nil {
			return 0
		}
	}
}

// writeWaylandFrame writes a length-prefixed binary BGRx frame:
// [4B width BE][4B height BE][4B byteLen BE][BGRx payload].
func writeWaylandFrame(w io.Writer, width, height int, data []byte) error {
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(hdr[4:8], uint32(height))
	binary.BigEndian.PutUint32(hdr[8:12], uint32(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

// readWaylandFrame reads a binary BGRx frame written by writeWaylandFrame,
// reusing buf when its capacity is sufficient.
func readWaylandFrame(r io.Reader, buf []byte) (width, height int, frame []byte, err error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	w := int(binary.BigEndian.Uint32(hdr[0:4]))
	h := int(binary.BigEndian.Uint32(hdr[4:8]))
	n := int(binary.BigEndian.Uint32(hdr[8:12]))
	if w <= 0 || h <= 0 || w > waylandMaxFrameDim || h > waylandMaxFrameDim {
		return 0, 0, nil, fmt.Errorf("invalid wayland frame dimensions %dx%d", w, h)
	}
	want := w * h * 4
	if n != want || n > waylandMaxFrameBytes {
		return 0, 0, nil, fmt.Errorf("invalid wayland frame length %d (want %d)", n, want)
	}
	if cap(buf) < n {
		buf = make([]byte, n)
	} else {
		buf = buf[:n]
	}
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, 0, nil, err
	}
	return w, h, buf, nil
}

// waylandPortalSession encapsulates the active D-Bus portal session and
// gst-launch-1.0 PipeWire child process.
type waylandPortalSession struct {
	mu              sync.Mutex
	conn            *dbus.Conn
	sessionPath     dbus.ObjectPath
	streamNodeID    uint32
	width           int
	height          int
	newRestoreToken string

	cmd       *exec.Cmd
	stdout    io.ReadCloser
	cancel    context.CancelFunc
	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer
}

func openWaylandPortalSession(ctx context.Context, dbusAddr, waylandDisplay, xdgRuntimeDir, restoreToken string) (*waylandPortalSession, error) {
	conn, err := dbus.Connect(dbusAddr)
	if err != nil {
		return nil, fmt.Errorf("wayland dbus connect %q: %w", dbusAddr, err)
	}

	s := &waylandPortalSession{
		conn: conn,
	}

	if err := s.negotiatePortal(ctx, restoreToken); err != nil {
		s.waitAndClose()
		return nil, err
	}

	pwFD, err := s.openPipeWireRemote()
	if err != nil {
		s.waitAndClose()
		return nil, err
	}

	if err := s.startGStreamer(dbusAddr, waylandDisplay, xdgRuntimeDir, pwFD); err != nil {
		s.waitAndClose()
		return nil, err
	}

	return s, nil
}

func (s *waylandPortalSession) negotiatePortal(ctx context.Context, restoreToken string) error {
	obj := s.conn.Object(portalBusName, portalObjectPath)

	// 1. RemoteDesktop.CreateSession
	reqToken := randomToken("ds_req_")
	sessToken := randomToken("ds_sess_")
	createOpts := map[string]dbus.Variant{
		"handle_token":         dbus.MakeVariant(reqToken),
		"session_handle_token": dbus.MakeVariant(sessToken),
	}
	res, err := s.callPortalRequest(ctx, reqToken, func() (dbus.ObjectPath, error) {
		var reqPath dbus.ObjectPath
		err := obj.Call(portalRemoteDesktopIface+".CreateSession", 0, createOpts).Store(&reqPath)
		return reqPath, err
	})
	if err != nil {
		return fmt.Errorf("portal RemoteDesktop.CreateSession: %w", err)
	}
	if v, ok := res["session_handle"]; ok {
		if sp, ok := v.Value().(string); ok {
			s.sessionPath = dbus.ObjectPath(sp)
		}
	}
	if s.sessionPath == "" {
		return errors.New("portal CreateSession returned empty session_handle")
	}

	// 2. RemoteDesktop.SelectDevices (keyboard + pointer + persist_mode/restore_token ONLY here)
	reqToken = randomToken("ds_req_")
	devOpts := buildSelectDevicesOptions(reqToken, restoreToken)
	if _, err := s.callPortalRequest(ctx, reqToken, func() (dbus.ObjectPath, error) {
		var reqPath dbus.ObjectPath
		err := obj.Call(portalRemoteDesktopIface+".SelectDevices", 0, s.sessionPath, devOpts).Store(&reqPath)
		return reqPath, err
	}); err != nil {
		return fmt.Errorf("portal RemoteDesktop.SelectDevices: %w", err)
	}

	// 3. ScreenCast.SelectSources (monitor; NO persist_mode or restore_token here)
	reqToken = randomToken("ds_req_")
	srcOpts := buildSelectSourcesOptions(reqToken)
	if _, err := s.callPortalRequest(ctx, reqToken, func() (dbus.ObjectPath, error) {
		var reqPath dbus.ObjectPath
		err := obj.Call(portalScreenCastIface+".SelectSources", 0, s.sessionPath, srcOpts).Store(&reqPath)
		return reqPath, err
	}); err != nil {
		return fmt.Errorf("portal ScreenCast.SelectSources: %w", err)
	}

	// 4. RemoteDesktop.Start
	reqToken = randomToken("ds_req_")
	startOpts := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(reqToken),
	}
	startRes, err := s.callPortalRequest(ctx, reqToken, func() (dbus.ObjectPath, error) {
		var reqPath dbus.ObjectPath
		err := obj.Call(portalRemoteDesktopIface+".Start", 0, s.sessionPath, "", startOpts).Store(&reqPath)
		return reqPath, err
	})
	if err != nil {
		return fmt.Errorf("portal RemoteDesktop.Start: %w", err)
	}

	if v, ok := startRes["restore_token"]; ok {
		if tok, ok := v.Value().(string); ok && strings.TrimSpace(tok) != "" {
			s.newRestoreToken = strings.TrimSpace(tok)
		}
	}

	stream, err := extractFirstPortalStream(startRes)
	if err != nil {
		return err
	}
	s.streamNodeID = stream.nodeID
	if stream.width > 0 && stream.height > 0 {
		s.width = stream.width
		s.height = stream.height
	} else {
		s.width = 1920
		s.height = 1080
	}
	return nil
}

// buildSelectDevicesOptions builds options for RemoteDesktop.SelectDevices.
// persist_mode and restore_token are passed ONLY here on combined sessions.
func buildSelectDevicesOptions(handleToken, restoreToken string) map[string]dbus.Variant {
	opts := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(handleToken),
		"types":        dbus.MakeVariant(portalDeviceTypeKeyboard | portalDeviceTypePointer),
		"persist_mode": dbus.MakeVariant(portalPersistModePermanent),
	}
	if tok := strings.TrimSpace(restoreToken); tok != "" {
		opts["restore_token"] = dbus.MakeVariant(tok)
	}
	return opts
}

// buildSelectSourcesOptions builds options for ScreenCast.SelectSources.
// Per xdg-desktop-portal spec, persist_mode/restore_token MUST NOT be set here
// on a RemoteDesktop session.
func buildSelectSourcesOptions(handleToken string) map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(handleToken),
		"types":        dbus.MakeVariant(portalSourceTypeMonitor),
		"multiple":     dbus.MakeVariant(false),
	}
}

// predictPortalRequestPath computes the deterministic Request object path that
// xdg-desktop-portal emits its Response signal on for a given D-Bus sender
// unique name and handle_token.
func predictPortalRequestPath(senderName, handleToken string) dbus.ObjectPath {
	clean := strings.TrimPrefix(strings.TrimSpace(senderName), ":")
	clean = strings.ReplaceAll(clean, ".", "_")
	return dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + clean + "/" + handleToken)
}

// callPortalRequest registers the D-Bus signal match and channel for the
// predicted request path BEFORE invoking the portal method, eliminating the
// classic race where fast portals emit Response before AddMatchSignal runs.
func (s *waylandPortalSession) callPortalRequest(ctx context.Context, handleToken string, invoke func() (dbus.ObjectPath, error)) (map[string]dbus.Variant, error) {
	names := s.conn.Names()
	if len(names) == 0 {
		return nil, errors.New("dbus connection has no unique name")
	}
	expectedPath := predictPortalRequestPath(names[0], handleToken)

	if err := s.conn.AddMatchSignal(
		dbus.WithMatchObjectPath(expectedPath),
		dbus.WithMatchInterface(portalRequestIface),
		dbus.WithMatchMember("Response"),
	); err != nil {
		return nil, fmt.Errorf("add match signal %s: %w", expectedPath, err)
	}
	defer func() {
		_ = s.conn.RemoveMatchSignal(
			dbus.WithMatchObjectPath(expectedPath),
			dbus.WithMatchInterface(portalRequestIface),
			dbus.WithMatchMember("Response"),
		)
	}()

	ch := make(chan *dbus.Signal, 4)
	s.conn.Signal(ch)
	defer s.conn.RemoveSignal(ch)

	actualPath, err := invoke()
	if err != nil {
		return nil, err
	}
	targetPath := expectedPath
	if actualPath != "" && actualPath != expectedPath {
		targetPath = actualPath
		if err := s.conn.AddMatchSignal(
			dbus.WithMatchObjectPath(targetPath),
			dbus.WithMatchInterface(portalRequestIface),
			dbus.WithMatchMember("Response"),
		); err == nil {
			defer func() {
				_ = s.conn.RemoveMatchSignal(
					dbus.WithMatchObjectPath(targetPath),
					dbus.WithMatchInterface(portalRequestIface),
					dbus.WithMatchMember("Response"),
				)
			}()
		}
	}

	timer := time.NewTimer(portalDefaultResponseWait)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, errors.New("timed out waiting for portal response")
		case sig := <-ch:
			if sig == nil || sig.Path != targetPath || sig.Name != portalRequestIface+".Response" {
				continue
			}
			if len(sig.Body) < 2 {
				return nil, errors.New("malformed portal response signal")
			}
			code, ok := sig.Body[0].(uint32)
			if !ok {
				return nil, errors.New("invalid portal response code")
			}
			if code != 0 {
				return nil, fmt.Errorf("portal request rejected (code=%d)", code)
			}
			results, _ := sig.Body[1].(map[string]dbus.Variant)
			return results, nil
		}
	}
}

func (s *waylandPortalSession) openPipeWireRemote() (*os.File, error) {
	obj := s.conn.Object(portalBusName, portalObjectPath)
	var pwFD dbus.UnixFD
	if err := obj.Call(portalScreenCastIface+".OpenPipeWireRemote", 0, s.sessionPath, map[string]dbus.Variant{}).Store(&pwFD); err != nil {
		return nil, fmt.Errorf("portal ScreenCast.OpenPipeWireRemote: %w", err)
	}
	f := os.NewFile(uintptr(pwFD), "pipewire-remote")
	if f == nil {
		return nil, errors.New("portal ScreenCast.OpenPipeWireRemote returned invalid fd")
	}
	return f, nil
}

func (s *waylandPortalSession) startGStreamer(dbusAddr, waylandDisplay, xdgRuntimeDir string, pwFile *os.File) error {
	defer func() {
		if pwFile != nil {
			_ = pwFile.Close()
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	caps := fmt.Sprintf("video/x-raw,format=BGRx,width=%d,height=%d", s.width, s.height)
	args := []string{
		"-q",
		"pipewiresrc",
		"fd=3",
		fmt.Sprintf("path=%d", s.streamNodeID),
		"do-timestamp=true",
		"!",
		"videoconvert",
		"!",
		"videoscale",
		"!",
		caps,
		"!",
		"fdsink",
		"fd=1",
	}

	cmd := exec.CommandContext(ctx, "gst-launch-1.0", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{pwFile}

	env := os.Environ()
	if dbusAddr != "" {
		env = append(env, "DBUS_SESSION_BUS_ADDRESS="+dbusAddr)
	}
	if waylandDisplay != "" {
		env = append(env, "WAYLAND_DISPLAY="+waylandDisplay)
	}
	if xdgRuntimeDir != "" {
		env = append(env, "XDG_RUNTIME_DIR="+xdgRuntimeDir)
	}
	cmd.Env = env

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return err
	}

	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("start gst-launch-1.0: %w", err)
	}

	go func() {
		buf := make([]byte, 1024)
		for {
			n, rerr := stderr.Read(buf)
			if n > 0 {
				s.stderrMu.Lock()
				if s.stderrBuf.Len() < waylandMaxDiagBytes {
					remain := waylandMaxDiagBytes - s.stderrBuf.Len()
					if n > remain {
						n = remain
					}
					_, _ = s.stderrBuf.Write(buf[:n])
				}
				s.stderrMu.Unlock()
			}
			if rerr != nil {
				return
			}
		}
	}()

	s.cancel = cancel
	s.cmd = cmd
	s.stdout = stdout
	return nil
}

func (s *waylandPortalSession) stderrSummary() string {
	s.stderrMu.Lock()
	defer s.stderrMu.Unlock()
	return strings.TrimSpace(s.stderrBuf.String())
}

func (s *waylandPortalSession) notifyPointerMotionAbsolute(stream uint32, x, y float64) error {
	s.mu.Lock()
	conn := s.conn
	sess := s.sessionPath
	if stream == 0 {
		stream = s.streamNodeID
	}
	s.mu.Unlock()
	if conn == nil || sess == "" {
		return errors.New("wayland portal session inactive")
	}
	obj := conn.Object(portalBusName, portalObjectPath)
	return obj.Call(portalRemoteDesktopIface+".NotifyPointerMotionAbsolute", 0, sess, map[string]dbus.Variant{}, stream, x, y).Err
}

func (s *waylandPortalSession) notifyPointerButton(button int32, state uint32) error {
	s.mu.Lock()
	conn := s.conn
	sess := s.sessionPath
	s.mu.Unlock()
	if conn == nil || sess == "" {
		return errors.New("wayland portal session inactive")
	}
	obj := conn.Object(portalBusName, portalObjectPath)
	return obj.Call(portalRemoteDesktopIface+".NotifyPointerButton", 0, sess, map[string]dbus.Variant{}, button, state).Err
}

func (s *waylandPortalSession) notifyPointerAxisDiscrete(axis uint32, steps int32) error {
	s.mu.Lock()
	conn := s.conn
	sess := s.sessionPath
	s.mu.Unlock()
	if conn == nil || sess == "" {
		return errors.New("wayland portal session inactive")
	}
	obj := conn.Object(portalBusName, portalObjectPath)
	return obj.Call(portalRemoteDesktopIface+".NotifyPointerAxisDiscrete", 0, sess, map[string]dbus.Variant{}, axis, steps).Err
}

func (s *waylandPortalSession) notifyKeyboardKeycode(keycode int32, state uint32) error {
	s.mu.Lock()
	conn := s.conn
	sess := s.sessionPath
	s.mu.Unlock()
	if conn == nil || sess == "" {
		return errors.New("wayland portal session inactive")
	}
	obj := conn.Object(portalBusName, portalObjectPath)
	return obj.Call(portalRemoteDesktopIface+".NotifyKeyboardKeycode", 0, sess, map[string]dbus.Variant{}, keycode, state).Err
}

func (s *waylandPortalSession) killProcess() {
	s.mu.Lock()
	cancel := s.cancel
	cmd := s.cmd
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func (s *waylandPortalSession) waitAndClose() {
	s.mu.Lock()
	cmd := s.cmd
	conn := s.conn
	sess := s.sessionPath
	s.cmd = nil
	s.stdout = nil
	s.cancel = nil
	s.conn = nil
	s.sessionPath = ""
	s.mu.Unlock()

	if cmd != nil {
		_ = cmd.Wait()
	}
	if conn != nil {
		if sess != "" {
			_ = conn.Object(portalBusName, sess).Call("org.freedesktop.portal.Session.Close", 0).Err
		}
		_ = conn.Close()
	}
}

func extractFirstPortalStream(results map[string]dbus.Variant) (portalStreamInfo, error) {
	v, ok := results["streams"]
	if !ok {
		return portalStreamInfo{}, errors.New("portal Start returned no streams")
	}

	var nodeID uint32
	var props map[string]dbus.Variant
	found := false

	switch raw := v.Value().(type) {
	case [][]interface{}:
		if len(raw) > 0 && len(raw[0]) >= 2 {
			if id, ok := raw[0][0].(uint32); ok {
				nodeID = id
				props, _ = raw[0][1].(map[string]dbus.Variant)
				found = true
			}
		}
	case []interface{}:
		if len(raw) > 0 {
			if entry, ok := raw[0].([]interface{}); ok && len(entry) >= 2 {
				if id, ok := entry[0].(uint32); ok {
					nodeID = id
					props, _ = entry[1].(map[string]dbus.Variant)
					found = true
				}
			}
		}
	case []struct {
		NodeID uint32
		Props  map[string]dbus.Variant
	}:
		if len(raw) > 0 {
			nodeID = raw[0].NodeID
			props = raw[0].Props
			found = true
		}
	}

	if !found {
		return portalStreamInfo{}, fmt.Errorf("portal Start streams empty or unexpected type %T", v.Value())
	}

	info := portalStreamInfo{nodeID: nodeID}
	if props != nil {
		if sizeVar, ok := props["size"]; ok {
			if pair, ok := sizeVar.Value().([]interface{}); ok && len(pair) == 2 {
				if wi, ok := pair[0].(int32); ok {
					info.width = int(wi)
				}
				if hi, ok := pair[1].(int32); ok {
					info.height = int(hi)
				}
			}
		}
	}
	return info, nil
}

func readRestoreToken(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func writeRestoreToken(path, token string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.TrimSpace(token)+"\n"), 0o600)
}

func randomToken(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
