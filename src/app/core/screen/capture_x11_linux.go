//go:build linux

package screen

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	x11ReqQueryPointer       = 38
	x11ReqGetImage           = 73
	x11ReqQueryExtension     = 98
	x11ReqGetKeyboardMapping = 101

	x11FormatZPixmap = 2

	x11RRQueryVersion           = 0
	x11RRGetOutputInfo          = 9
	x11RRGetCrtcInfo            = 20
	x11RRGetScreenResourcesCurr = 25
	x11RRGetOutputPrimary       = 31
	x11XFixesQueryVersion       = 0
	x11XFixesGetCursorImage     = 4
	x11XTestGetVersion          = 0
	x11XTestFakeInput           = 2

	x11EventKeyPress      = 2
	x11EventKeyRelease    = 3
	x11EventButtonPress   = 4
	x11EventButtonRelease = 5
	x11EventMotionNotify  = 6
	x11EventGenericEvent  = 35

	x11ErrBadMatch = 8

	x11AuthFamilyInternet  = 0
	x11AuthFamilyInternet6 = 6
	x11AuthFamilyLocal     = 256
	x11AuthFamilyWild      = 65535
	x11ReplyError          = 0
	x11ReplyOK             = 1
	x11MaxCursorDim        = 256
	x11DefaultDialTimeout  = 5 * time.Second
	x11DefaultIOTimeout    = 5 * time.Second
)

type x11ProtocolError struct {
	Code  byte
	Major byte
	Minor uint16
}

func (e *x11ProtocolError) Error() string {
	return fmt.Sprintf("x11 error code=%d major=%d minor=%d", e.Code, e.Major, e.Minor)
}

// X11Capturer is a pure-Go (CGO_ENABLED=0) X11 screen capturer using the X11
// wire protocol directly with RandR monitor enumeration, ZPixmap GetImage
// BGRA capture, XFixes cursor capture, and XTEST input injection.
type X11Capturer struct {
	mu           sync.Mutex
	conn         net.Conn
	seq          uint16
	closed       bool
	display      string
	rootWindow   uint32
	rootWidth    int
	rootHeight   int
	rootDepth    byte
	minKeycode   byte
	maxKeycode   byte
	monitorIndex int
	monitors     []Monitor
	activeMon    Monitor

	randrOpcode  byte
	randrPresent bool
	xfixesOpcode byte
	xfixesOk     bool
	xtestOpcode  byte
	xtestOk      bool

	keysymToKeycode map[uint32]byte

	frameBuf      []byte
	lastCursorSer uint32
}

// NewX11Capturer opens a pure-Go X11 connection to the given DISPLAY using
// optional XAUTHORITY credentials and selects monitorIndex.
func NewX11Capturer(display, xauthority string, monitorIndex int) (*X11Capturer, error) {
	if strings.TrimSpace(display) == "" {
		display = ":0"
	}

	network, addr, dispNum, err := parseX11Display(display)
	if err != nil {
		return nil, err
	}

	conn, err := net.DialTimeout(network, addr, x11DefaultDialTimeout)
	if err != nil {
		return nil, fmt.Errorf("x11 dial %s (%s): %w", display, addr, err)
	}

	authName, authData := loadXAuthority(xauthority, dispNum)
	c := &X11Capturer{
		conn:         conn,
		display:      display,
		monitorIndex: monitorIndex,
	}

	if err := c.handshake(authName, authData); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("x11 handshake: %w", err)
	}

	if present, op := c.queryExtension("RANDR"); present {
		c.randrPresent = true
		c.randrOpcode = op
		_, _ = c.rrQueryVersion(1, 3)
	}
	if present, op := c.queryExtension("XFIXES"); present {
		c.xfixesOk = true
		c.xfixesOpcode = op
		_, _ = c.xfixesQueryVersion(4, 0)
	}
	if present, op := c.queryExtension("XTEST"); present {
		c.xtestOk = true
		c.xtestOpcode = op
		_, _ = c.xtestGetVersion(2, 2)
	}

	c.loadKeyboardMappingLocked()
	c.refreshMonitorsLocked(monitorIndex)

	return c, nil
}

func (c *X11Capturer) Name() string          { return "x11" }
func (c *X11Capturer) DisplayServer() string { return "x11" }
func (c *X11Capturer) ReleaseFrame()         {}

func (c *X11Capturer) Geometry() (x, y, w, h int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activeMon.X, c.activeMon.Y, c.activeMon.Width, c.activeMon.Height
}

func (c *X11Capturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

func (c *X11Capturer) ListMonitors() ([]Monitor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("x11 capturer closed")
	}
	mons, err := c.listMonitorsLocked()
	if err != nil {
		return nil, err
	}
	c.monitors = mons
	out := make([]Monitor, len(mons))
	copy(out, mons)
	return out, nil
}

func (c *X11Capturer) AcquireNextFrame() (*Frame, error) {
	c.mu.Lock()
	idx := c.monitorIndex
	c.mu.Unlock()
	return c.CaptureFrame(idx)
}

func (c *X11Capturer) CaptureFrame(monitorIndex int) (*Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("x11 capturer closed")
	}

	mon := c.selectMonitorLocked(monitorIndex)
	body, err := c.getImageLocked(mon)
	if err != nil {
		var xerr *x11ProtocolError
		if errors.As(err, &xerr) && xerr.Code == x11ErrBadMatch {
			// Monitor layout likely changed (resize/hotplug); refresh and retry once.
			c.refreshMonitorsLocked(monitorIndex)
			mon = c.activeMon
			body, err = c.getImageLocked(mon)
		}
		if err != nil {
			return nil, fmt.Errorf("x11 GetImage: %w", err)
		}
	}

	wantBytes := mon.Width * mon.Height * 4
	if len(body) < wantBytes {
		return nil, fmt.Errorf("x11 GetImage short frame: got %d want %d", len(body), wantBytes)
	}

	if cap(c.frameBuf) < wantBytes {
		c.frameBuf = make([]byte, wantBytes)
	} else {
		c.frameBuf = c.frameBuf[:wantBytes]
	}
	copy(c.frameBuf, body[:wantBytes])

	return &Frame{
		Data:    c.frameBuf,
		Width:   mon.Width,
		Height:  mon.Height,
		Stride:  mon.Width * 4,
		OriginX: mon.X,
		OriginY: mon.Y,
	}, nil
}

func (c *X11Capturer) selectMonitorLocked(monitorIndex int) Monitor {
	if monitorIndex >= 0 && monitorIndex < len(c.monitors) {
		c.monitorIndex = monitorIndex
		c.activeMon = c.monitors[monitorIndex]
	}
	return c.activeMon
}

func (c *X11Capturer) refreshMonitorsLocked(monitorIndex int) {
	mons, err := c.listMonitorsLocked()
	if err != nil || len(mons) == 0 {
		mons = []Monitor{{
			Index:     0,
			X:         0,
			Y:         0,
			Width:     c.rootWidth,
			Height:    c.rootHeight,
			Name:      "X11 Screen 0",
			IsPrimary: true,
		}}
	}
	c.monitors = mons
	if monitorIndex < 0 || monitorIndex >= len(mons) {
		monitorIndex = 0
	}
	c.monitorIndex = monitorIndex
	c.activeMon = mons[monitorIndex]
}

func (c *X11Capturer) getImageLocked(mon Monitor) ([]byte, error) {
	if mon.Width <= 0 || mon.Height <= 0 {
		return nil, fmt.Errorf("invalid monitor geometry: %dx%d", mon.Width, mon.Height)
	}
	// X11 GetImage (opcode 73, ZPixmap=2), 20 bytes total.
	var req [20]byte
	req[0] = x11ReqGetImage
	req[1] = x11FormatZPixmap
	binary.LittleEndian.PutUint16(req[2:4], 5)
	binary.LittleEndian.PutUint32(req[4:8], c.rootWindow)
	binary.LittleEndian.PutUint16(req[8:10], uint16(int16(mon.X)))
	binary.LittleEndian.PutUint16(req[10:12], uint16(int16(mon.Y)))
	binary.LittleEndian.PutUint16(req[12:14], uint16(mon.Width))
	binary.LittleEndian.PutUint16(req[14:16], uint16(mon.Height))
	binary.LittleEndian.PutUint32(req[16:20], 0xFFFFFFFF)

	_, body, err := c.roundTripLocked(req[:])
	return body, err
}

func (c *X11Capturer) CaptureCursor() (*CursorInfo, *CursorImage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, errors.New("x11 capturer closed")
	}

	if c.xfixesOk {
		hdr, body, err := c.xfixesGetCursorImageLocked()
		if err == nil && len(hdr) >= 24 {
			x := int(int16(binary.LittleEndian.Uint16(hdr[8:10])))
			y := int(int16(binary.LittleEndian.Uint16(hdr[10:12])))
			w := int(binary.LittleEndian.Uint16(hdr[12:14]))
			h := int(binary.LittleEndian.Uint16(hdr[14:16]))
			hotX := int(binary.LittleEndian.Uint16(hdr[16:18]))
			hotY := int(binary.LittleEndian.Uint16(hdr[18:20]))
			serial := binary.LittleEndian.Uint32(hdr[20:24])

			info := &CursorInfo{
				X:      x,
				Y:      y,
				Handle: uintptr(serial),
			}

			var imgOut *CursorImage
			if serial != c.lastCursorSer && w > 0 && h > 0 && w <= x11MaxCursorDim && h <= x11MaxCursorDim && len(body) >= w*h*4 {
				c.lastCursorSer = serial
				if pngBytes, perr := encodeXFixesCursorPNG(w, h, body); perr == nil {
					imgOut = &CursorImage{
						PNG:    pngBytes,
						Width:  w,
						Height: h,
						HotX:   hotX,
						HotY:   hotY,
					}
				}
			}
			return info, imgOut, nil
		}
	}

	// Fallback: QueryPointer (position only).
	var req [8]byte
	req[0] = x11ReqQueryPointer
	binary.LittleEndian.PutUint16(req[2:4], 2)
	binary.LittleEndian.PutUint32(req[4:8], c.rootWindow)
	hdr, _, err := c.roundTripLocked(req[:])
	if err != nil {
		return nil, nil, err
	}
	x := int(int16(binary.LittleEndian.Uint16(hdr[16:18])))
	y := int(int16(binary.LittleEndian.Uint16(hdr[18:20])))
	return &CursorInfo{X: x, Y: y}, nil, nil
}

// InjectPointerMove moves the X11 pointer to absolute root coordinates (x, y)
// using the XTEST FakeInput extension.
func (c *X11Capturer) InjectPointerMove(x, y int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("x11 capturer closed")
	}
	if !c.xtestOk {
		return errors.New("x11 XTEST extension unavailable")
	}
	req := buildXTestFakeInput(c.xtestOpcode, x11EventMotionNotify, 0, c.rootWindow, int16(x), int16(y))
	return c.sendOneWayLocked(req[:])
}

// InjectPointerButton presses or releases a mouse button via XTEST FakeInput.
// button follows the viewer convention: 0=left->1, 1=middle->2, 2=right->3.
func (c *X11Capturer) InjectPointerButton(button int, down bool) error {
	x11Btn, ok := mapViewerButtonToX11(button)
	if !ok {
		return fmt.Errorf("x11 unsupported mouse button %d", button)
	}
	evType := byte(x11EventButtonRelease)
	if down {
		evType = x11EventButtonPress
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("x11 capturer closed")
	}
	if !c.xtestOk {
		return errors.New("x11 XTEST extension unavailable")
	}
	req := buildXTestFakeInput(c.xtestOpcode, evType, x11Btn, 0, 0, 0)
	return c.sendOneWayLocked(req[:])
}

// InjectPointerWheel synthesizes scroll wheel clicks via XTEST FakeInput using
// standard X11 buttons: 4=up, 5=down, 6=left, 7=right.
func (c *X11Capturer) InjectPointerWheel(deltaX, deltaY float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("x11 capturer closed")
	}
	if !c.xtestOk {
		return errors.New("x11 XTEST extension unavailable")
	}

	if deltaY != 0 {
		btn := byte(5) // scroll down
		if deltaY < 0 {
			btn = 4 // scroll up
		}
		steps := wheelStepsFromDelta(deltaY)
		for i := 0; i < steps; i++ {
			press := buildXTestFakeInput(c.xtestOpcode, x11EventButtonPress, btn, 0, 0, 0)
			if err := c.sendOneWayLocked(press[:]); err != nil {
				return err
			}
			release := buildXTestFakeInput(c.xtestOpcode, x11EventButtonRelease, btn, 0, 0, 0)
			if err := c.sendOneWayLocked(release[:]); err != nil {
				return err
			}
		}
	}
	if deltaX != 0 {
		btn := byte(7) // scroll right
		if deltaX < 0 {
			btn = 6 // scroll left
		}
		steps := wheelStepsFromDelta(deltaX)
		for i := 0; i < steps; i++ {
			press := buildXTestFakeInput(c.xtestOpcode, x11EventButtonPress, btn, 0, 0, 0)
			if err := c.sendOneWayLocked(press[:]); err != nil {
				return err
			}
			release := buildXTestFakeInput(c.xtestOpcode, x11EventButtonRelease, btn, 0, 0, 0)
			if err := c.sendOneWayLocked(release[:]); err != nil {
				return err
			}
		}
	}
	return nil
}

// InjectKey resolves x11Keysym to a hardware keycode via the cached X11
// keyboard mapping and injects KeyPress (2) or KeyRelease (3) via XTEST.
func (c *X11Capturer) InjectKey(x11Keysym uint32, down bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("x11 capturer closed")
	}
	if !c.xtestOk {
		return errors.New("x11 XTEST extension unavailable")
	}
	kc, ok := c.keysymToKeycode[x11Keysym]
	if !ok || kc == 0 {
		return fmt.Errorf("x11 keysym 0x%x not mapped to any keycode", x11Keysym)
	}
	evType := byte(x11EventKeyRelease)
	if down {
		evType = x11EventKeyPress
	}
	req := buildXTestFakeInput(c.xtestOpcode, evType, kc, 0, 0, 0)
	return c.sendOneWayLocked(req[:])
}

func mapViewerButtonToX11(button int) (byte, bool) {
	switch button {
	case 0:
		return 1, true
	case 1:
		return 2, true
	case 2:
		return 3, true
	default:
		return 0, false
	}
}

func wheelStepsFromDelta(delta float64) int {
	abs := math.Abs(delta)
	if abs == 0 {
		return 0
	}
	var steps int
	if abs <= 10 {
		steps = int(math.Round(abs))
	} else {
		steps = int(math.Round(abs / 100.0))
	}
	if steps < 1 {
		return 1
	}
	if steps > 10 {
		return 10
	}
	return steps
}

func buildXTestFakeInput(xtestOpcode, evType, detail byte, root uint32, rootX, rootY int16) [36]byte {
	var req [36]byte
	req[0] = xtestOpcode
	req[1] = x11XTestFakeInput
	binary.LittleEndian.PutUint16(req[2:4], 9) // 36 bytes / 4
	req[4] = evType
	req[5] = detail
	// req[8:12] = time (0 = CurrentTime)
	binary.LittleEndian.PutUint32(req[12:16], root)
	binary.LittleEndian.PutUint16(req[24:26], uint16(rootX))
	binary.LittleEndian.PutUint16(req[26:28], uint16(rootY))
	return req
}

func (c *X11Capturer) handshake(authName, authData []byte) error {
	_ = c.conn.SetDeadline(time.Now().Add(x11DefaultIOTimeout))
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()

	namePad := pad4(len(authName))
	dataPad := pad4(len(authData))
	buf := make([]byte, 12+len(authName)+namePad+len(authData)+dataPad)
	buf[0] = 'l' // LSB first
	binary.LittleEndian.PutUint16(buf[2:4], 11)
	binary.LittleEndian.PutUint16(buf[4:6], 0)
	binary.LittleEndian.PutUint16(buf[6:8], uint16(len(authName)))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(len(authData)))
	off := 12
	copy(buf[off:], authName)
	off += len(authName) + namePad
	copy(buf[off:], authData)

	if _, err := c.conn.Write(buf); err != nil {
		return err
	}

	var replyHdr [8]byte
	if _, err := io.ReadFull(c.conn, replyHdr[:]); err != nil {
		return err
	}
	extraLen := int(binary.LittleEndian.Uint16(replyHdr[6:8])) * 4
	extra := make([]byte, extraLen)
	if extraLen > 0 {
		if _, err := io.ReadFull(c.conn, extra); err != nil {
			return err
		}
	}
	if replyHdr[0] != x11ReplyOK {
		reasonLen := int(replyHdr[1])
		reason := ""
		if reasonLen > 0 && reasonLen <= len(extra) {
			reason = string(extra[:reasonLen])
		}
		return fmt.Errorf("status=%d reason=%q", replyHdr[0], reason)
	}
	if len(extra) < 32 {
		return errors.New("short setup reply")
	}

	vendorLen := int(binary.LittleEndian.Uint16(extra[16:18]))
	numFormats := int(extra[21])
	c.minKeycode = extra[26]
	c.maxKeycode = extra[27]
	screenOff := 32 + vendorLen + pad4(vendorLen) + numFormats*8
	if screenOff+40 > len(extra) {
		return errors.New("setup reply missing root screen")
	}
	c.rootWindow = binary.LittleEndian.Uint32(extra[screenOff : screenOff+4])
	c.rootWidth = int(binary.LittleEndian.Uint16(extra[screenOff+20 : screenOff+22]))
	c.rootHeight = int(binary.LittleEndian.Uint16(extra[screenOff+22 : screenOff+24]))
	c.rootDepth = extra[screenOff+38]
	return nil
}

func (c *X11Capturer) sendOneWayLocked(req []byte) error {
	c.seq++
	_ = c.conn.SetWriteDeadline(time.Now().Add(x11DefaultIOTimeout))
	defer func() { _ = c.conn.SetWriteDeadline(time.Time{}) }()
	_, err := c.conn.Write(req)
	return err
}

func (c *X11Capturer) roundTripLocked(req []byte) (hdr [32]byte, body []byte, err error) {
	c.seq++
	wantSeq := c.seq

	_ = c.conn.SetDeadline(time.Now().Add(x11DefaultIOTimeout))
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()

	if _, err = c.conn.Write(req); err != nil {
		return hdr, nil, err
	}

	for {
		if _, err = io.ReadFull(c.conn, hdr[:]); err != nil {
			return hdr, nil, err
		}
		replyType := hdr[0]
		replySeq := binary.LittleEndian.Uint16(hdr[2:4])
		switch replyType {
		case x11ReplyError:
			if replySeq == wantSeq {
				return hdr, nil, &x11ProtocolError{
					Code:  hdr[1],
					Major: hdr[10],
					Minor: binary.LittleEndian.Uint16(hdr[8:10]),
				}
			}
		case x11ReplyOK:
			extraWords := binary.LittleEndian.Uint32(hdr[4:8])
			extraBytes := int(extraWords) * 4
			if extraBytes > 0 {
				body = make([]byte, extraBytes)
				if _, err = io.ReadFull(c.conn, body); err != nil {
					return hdr, nil, err
				}
			}
			if replySeq == wantSeq {
				return hdr, body, nil
			}
		default:
			// Asynchronous X11 event (32 bytes already consumed).
			// GenericEvent (opcode 35) carries additional 4*length bytes beyond 32.
			if (replyType & 0x7f) == x11EventGenericEvent {
				extraBytes := int64(binary.LittleEndian.Uint32(hdr[4:8])) * 4
				if extraBytes > 0 {
					if _, err = io.CopyN(io.Discard, c.conn, extraBytes); err != nil {
						return hdr, nil, err
					}
				}
			}
		}
	}
}

func (c *X11Capturer) queryExtension(name string) (bool, byte) {
	pad := pad4(len(name))
	reqLen := 8 + len(name) + pad
	req := make([]byte, reqLen)
	req[0] = x11ReqQueryExtension
	binary.LittleEndian.PutUint16(req[2:4], uint16(reqLen/4))
	binary.LittleEndian.PutUint16(req[4:6], uint16(len(name)))
	copy(req[8:], name)

	hdr, _, err := c.roundTripLocked(req)
	if err != nil {
		return false, 0
	}
	return hdr[8] != 0, hdr[9]
}

func (c *X11Capturer) rrQueryVersion(major, minor uint32) ([32]byte, error) {
	var req [12]byte
	req[0] = c.randrOpcode
	req[1] = x11RRQueryVersion
	binary.LittleEndian.PutUint16(req[2:4], 3)
	binary.LittleEndian.PutUint32(req[4:8], major)
	binary.LittleEndian.PutUint32(req[8:12], minor)
	hdr, _, err := c.roundTripLocked(req[:])
	return hdr, err
}

func (c *X11Capturer) xfixesQueryVersion(major, minor uint32) ([32]byte, error) {
	var req [12]byte
	req[0] = c.xfixesOpcode
	req[1] = x11XFixesQueryVersion
	binary.LittleEndian.PutUint16(req[2:4], 3)
	binary.LittleEndian.PutUint32(req[4:8], major)
	binary.LittleEndian.PutUint32(req[8:12], minor)
	hdr, _, err := c.roundTripLocked(req[:])
	return hdr, err
}

func (c *X11Capturer) xtestGetVersion(major byte, minor uint16) ([32]byte, error) {
	var req [8]byte
	req[0] = c.xtestOpcode
	req[1] = x11XTestGetVersion
	binary.LittleEndian.PutUint16(req[2:4], 2)
	req[4] = major
	binary.LittleEndian.PutUint16(req[6:8], minor)
	hdr, _, err := c.roundTripLocked(req[:])
	return hdr, err
}

func (c *X11Capturer) loadKeyboardMappingLocked() {
	if c.minKeycode < 8 || c.maxKeycode < c.minKeycode {
		return
	}
	count := int(c.maxKeycode) - int(c.minKeycode) + 1
	if count <= 0 || count > 255 {
		return
	}
	var req [8]byte
	req[0] = x11ReqGetKeyboardMapping
	binary.LittleEndian.PutUint16(req[2:4], 2)
	req[4] = c.minKeycode
	req[5] = byte(count)
	hdr, body, err := c.roundTripLocked(req[:])
	if err != nil {
		return
	}
	keysymsPerKeycode := int(hdr[1])
	c.keysymToKeycode = parseKeyboardMapping(c.minKeycode, keysymsPerKeycode, body)
}

func parseKeyboardMapping(minKeycode byte, keysymsPerKeycode int, body []byte) map[uint32]byte {
	out := make(map[uint32]byte)
	if keysymsPerKeycode <= 0 || len(body) < 4 {
		return out
	}
	numKeycodes := len(body) / (keysymsPerKeycode * 4)
	bestCol := make(map[uint32]int)
	for i := 0; i < numKeycodes; i++ {
		kc := int(minKeycode) + i
		if kc > 255 {
			break
		}
		for col := 0; col < keysymsPerKeycode; col++ {
			off := (i*keysymsPerKeycode + col) * 4
			ks := binary.LittleEndian.Uint32(body[off : off+4])
			if ks == 0 {
				continue
			}
			if prevCol, exists := bestCol[ks]; !exists || col < prevCol {
				out[ks] = byte(kc)
				bestCol[ks] = col
			}
		}
	}
	return out
}

func (c *X11Capturer) xfixesGetCursorImageLocked() ([32]byte, []byte, error) {
	var req [4]byte
	req[0] = c.xfixesOpcode
	req[1] = x11XFixesGetCursorImage
	binary.LittleEndian.PutUint16(req[2:4], 1)
	return c.roundTripLocked(req[:])
}

// parseRROutputInfo parses the 36-byte fixed header (32B ohdr + 4B prefix of
// obody) and variable-length body of an XRandR RRGetOutputInfo reply.
func parseRROutputInfo(ohdr [32]byte, obody []byte) (crtc uint32, connection byte, name string, ok bool) {
	if len(obody) < 4 {
		return 0, 0, "", false
	}
	crtc = binary.LittleEndian.Uint32(ohdr[12:16])
	connection = ohdr[24]
	numCrtcs := int(binary.LittleEndian.Uint16(ohdr[26:28]))
	numModes := int(binary.LittleEndian.Uint16(ohdr[28:30]))
	numClones := int(binary.LittleEndian.Uint16(obody[0:2]))
	nameLen := int(binary.LittleEndian.Uint16(obody[2:4]))
	nameOff := 4 + (numCrtcs+numModes+numClones)*4
	if nameLen > 0 && nameOff+nameLen <= len(obody) {
		name = string(obody[nameOff : nameOff+nameLen])
	}
	return crtc, connection, name, true
}

func (c *X11Capturer) listMonitorsLocked() ([]Monitor, error) {
	if !c.randrPresent {
		return []Monitor{{
			Index:     0,
			X:         0,
			Y:         0,
			Width:     c.rootWidth,
			Height:    c.rootHeight,
			Name:      "X11 Screen 0",
			IsPrimary: true,
		}}, nil
	}

	var primaryOutput uint32
	{
		var preq [8]byte
		preq[0] = c.randrOpcode
		preq[1] = x11RRGetOutputPrimary
		binary.LittleEndian.PutUint16(preq[2:4], 2)
		binary.LittleEndian.PutUint32(preq[4:8], c.rootWindow)
		if hdr, _, err := c.roundTripLocked(preq[:]); err == nil {
			primaryOutput = binary.LittleEndian.Uint32(hdr[8:12])
		}
	}

	var req [8]byte
	req[0] = c.randrOpcode
	req[1] = x11RRGetScreenResourcesCurr
	binary.LittleEndian.PutUint16(req[2:4], 2)
	binary.LittleEndian.PutUint32(req[4:8], c.rootWindow)
	hdr, body, err := c.roundTripLocked(req[:])
	if err != nil {
		return nil, err
	}

	cfgTS := binary.LittleEndian.Uint32(hdr[12:16])
	numCrtcs := int(binary.LittleEndian.Uint16(hdr[16:18]))
	numOutputs := int(binary.LittleEndian.Uint16(hdr[18:20]))
	outputsOff := numCrtcs * 4
	if outputsOff+numOutputs*4 > len(body) {
		return nil, errors.New("randr short screen resources")
	}

	var mons []Monitor
	for i := 0; i < numOutputs; i++ {
		outID := binary.LittleEndian.Uint32(body[outputsOff+i*4 : outputsOff+(i+1)*4])
		var oreq [12]byte
		oreq[0] = c.randrOpcode
		oreq[1] = x11RRGetOutputInfo
		binary.LittleEndian.PutUint16(oreq[2:4], 3)
		binary.LittleEndian.PutUint32(oreq[4:8], outID)
		binary.LittleEndian.PutUint32(oreq[8:12], cfgTS)
		ohdr, obody, oerr := c.roundTripLocked(oreq[:])
		if oerr != nil {
			continue
		}
		crtc, connection, name, parsed := parseRROutputInfo(ohdr, obody)
		if !parsed || connection != 0 || crtc == 0 {
			continue
		}
		if name == "" {
			name = fmt.Sprintf("Display %d", len(mons)+1)
		}

		var creq [12]byte
		creq[0] = c.randrOpcode
		creq[1] = x11RRGetCrtcInfo
		binary.LittleEndian.PutUint16(creq[2:4], 3)
		binary.LittleEndian.PutUint32(creq[4:8], crtc)
		binary.LittleEndian.PutUint32(creq[8:12], cfgTS)
		chdr, _, cerr := c.roundTripLocked(creq[:])
		if cerr != nil {
			continue
		}
		x := int(int16(binary.LittleEndian.Uint16(chdr[12:14])))
		y := int(int16(binary.LittleEndian.Uint16(chdr[14:16])))
		w := int(binary.LittleEndian.Uint16(chdr[16:18]))
		h := int(binary.LittleEndian.Uint16(chdr[18:20]))
		if w <= 0 || h <= 0 {
			continue
		}

		mons = append(mons, Monitor{
			X:         x,
			Y:         y,
			Width:     w,
			Height:    h,
			Name:      name,
			IsPrimary: outID == primaryOutput,
		})
	}

	if len(mons) == 0 {
		return []Monitor{{
			Index:     0,
			X:         0,
			Y:         0,
			Width:     c.rootWidth,
			Height:    c.rootHeight,
			Name:      "X11 Screen 0",
			IsPrimary: true,
		}}, nil
	}

	// Put primary monitor at index 0 to match Windows capturer convention.
	sorted := make([]Monitor, 0, len(mons))
	for _, m := range mons {
		if m.IsPrimary {
			sorted = append([]Monitor{m}, sorted...)
		} else {
			sorted = append(sorted, m)
		}
	}
	for i := range sorted {
		sorted[i].Index = i
	}
	return sorted, nil
}

func parseX11Display(display string) (network, addr, dispNum string, err error) {
	d := strings.TrimSpace(display)
	if strings.HasPrefix(d, "unix/") {
		d = strings.TrimPrefix(d, "unix/")
	}
	colon := strings.LastIndexByte(d, ':')
	if colon < 0 {
		return "", "", "", fmt.Errorf("invalid X11 DISPLAY %q", display)
	}
	host := d[:colon]
	rest := d[colon+1:]
	if dot := strings.IndexByte(rest, '.'); dot >= 0 {
		rest = rest[:dot]
	}
	n, perr := strconv.Atoi(rest)
	if perr != nil || n < 0 {
		return "", "", "", fmt.Errorf("invalid X11 display number in %q", display)
	}
	dispNum = strconv.Itoa(n)
	if host == "" || host == "unix" {
		return "unix", filepath.Join("/tmp/.X11-unix", "X"+dispNum), dispNum, nil
	}
	return "tcp", fmt.Sprintf("%s:%d", host, 6000+n), dispNum, nil
}

func loadXAuthority(path, dispNum string) (name, data []byte) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}

	hostname, _ := os.Hostname()
	r := bytes.NewReader(raw)
	var fallbackName, fallbackData []byte

	for r.Len() > 0 {
		var family uint16
		if err := binary.Read(r, binary.BigEndian, &family); err != nil {
			break
		}
		addrBytes, ok1 := readXAuthField(r)
		numBytes, ok2 := readXAuthField(r)
		nameBytes, ok3 := readXAuthField(r)
		dataBytes, ok4 := readXAuthField(r)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			break
		}
		num := string(numBytes)
		if num != "" && num != dispNum {
			continue
		}
		if string(nameBytes) == "MIT-MAGIC-COOKIE-1" {
			if family == x11AuthFamilyWild || (family == x11AuthFamilyLocal && (len(addrBytes) == 0 || string(addrBytes) == hostname)) {
				return nameBytes, dataBytes
			}
			if fallbackName == nil {
				fallbackName, fallbackData = nameBytes, dataBytes
			}
		} else if fallbackName == nil && (family == x11AuthFamilyInternet || family == x11AuthFamilyInternet6 || family == x11AuthFamilyLocal || family == x11AuthFamilyWild) {
			fallbackName, fallbackData = nameBytes, dataBytes
		}
	}
	return fallbackName, fallbackData
}

func readXAuthField(r *bytes.Reader) ([]byte, bool) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, false
	}
	if n == 0 {
		return nil, true
	}
	if int(n) > r.Len() {
		return nil, false
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, false
	}
	return b, true
}

func encodeXFixesCursorPNG(w, h int, argb []byte) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			b := argb[off]
			g := argb[off+1]
			r := argb[off+2]
			a := argb[off+3]
			if a > 0 && a < 255 {
				// Un-premultiply ARGB -> NRGBA
				r = uint8(min(255, int(r)*255/int(a)))
				g = uint8(min(255, int(g)*255/int(a)))
				b = uint8(min(255, int(b)*255/int(a)))
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: a})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pad4(n int) int {
	return (4 - (n % 4)) % 4
}
