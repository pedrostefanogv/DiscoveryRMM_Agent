//go:build linux

package screen

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestParseX11Display(t *testing.T) {
	cases := []struct {
		in      string
		net     string
		addr    string
		dispNum string
		wantErr bool
	}{
		{":0", "unix", "/tmp/.X11-unix/X0", "0", false},
		{":1.0", "unix", "/tmp/.X11-unix/X1", "1", false},
		{"unix/:2", "unix", "/tmp/.X11-unix/X2", "2", false},
		{"127.0.0.1:0", "tcp", "127.0.0.1:6000", "0", false},
		{"bad", "", "", "", true},
	}
	for _, tc := range cases {
		netw, addr, num, err := parseX11Display(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("parseX11Display(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
		}
		if !tc.wantErr && (netw != tc.net || addr != tc.addr || num != tc.dispNum) {
			t.Fatalf("parseX11Display(%q) = (%q,%q,%q), want (%q,%q,%q)", tc.in, netw, addr, num, tc.net, tc.addr, tc.dispNum)
		}
	}
}

func TestLoadXAuthority(t *testing.T) {
	var buf bytes.Buffer
	writeField := func(s string) {
		_ = binary.Write(&buf, binary.BigEndian, uint16(len(s)))
		buf.WriteString(s)
	}
	_ = binary.Write(&buf, binary.BigEndian, uint16(x11AuthFamilyWild))
	writeField("")
	writeField("0")
	writeField("MIT-MAGIC-COOKIE-1")
	writeField("0123456789abcdef")

	tmp := filepath.Join(t.TempDir(), "Xauthority")
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	name, data := loadXAuthority(tmp, "0")
	if string(name) != "MIT-MAGIC-COOKIE-1" || string(data) != "0123456789abcdef" {
		t.Fatalf("unexpected auth: name=%q data=%q", string(name), string(data))
	}
}

func TestEncodeXFixesCursorPNG(t *testing.T) {
	// 2x2 opaque white cursor in ARGB LE (B, G, R, A)
	argb := []byte{
		255, 255, 255, 255, 255, 255, 255, 255,
		255, 255, 255, 255, 0, 0, 0, 0,
	}
	pngBytes, err := encodeXFixesCursorPNG(2, 2, argb)
	if err != nil {
		t.Fatalf("encodeXFixesCursorPNG failed: %v", err)
	}
	if len(pngBytes) < 8 || !bytes.HasPrefix(pngBytes, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("expected valid PNG header, got %d bytes", len(pngBytes))
	}
}

func TestParseRROutputInfo(t *testing.T) {
	var ohdr [32]byte
	ohdr[0] = x11ReplyOK
	binary.LittleEndian.PutUint32(ohdr[12:16], 77) // crtc
	ohdr[24] = 0                                   // connected
	binary.LittleEndian.PutUint16(ohdr[26:28], 2)  // numCrtcs
	binary.LittleEndian.PutUint16(ohdr[28:30], 3)  // numModes
	binary.LittleEndian.PutUint16(ohdr[30:32], 1)  // numPreferred

	// obody: [2B numClones][2B nameLen][2*4B crtcs][3*4B modes][1*4B clones]["HDMI-1"]
	name := "HDMI-1"
	obody := make([]byte, 4+(2+3+1)*4+len(name))
	binary.LittleEndian.PutUint16(obody[0:2], 1) // numClones
	binary.LittleEndian.PutUint16(obody[2:4], uint16(len(name)))
	copy(obody[4+(2+3+1)*4:], name)

	crtc, conn, gotName, ok := parseRROutputInfo(ohdr, obody)
	if !ok {
		t.Fatal("parseRROutputInfo returned ok=false")
	}
	if crtc != 77 || conn != 0 || gotName != "HDMI-1" {
		t.Fatalf("got crtc=%d conn=%d name=%q, want 77/0/HDMI-1", crtc, conn, gotName)
	}
}

func TestRoundTripSkipsGenericEvent(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	c := &X11Capturer{conn: client}

	go func() {
		// Read the 8-byte QueryPointer request.
		var req [8]byte
		_, _ = io.ReadFull(server, req[:])

		// Send a GenericEvent (opcode 35) with 3 extra 4-byte words (12 bytes).
		var ge [32]byte
		ge[0] = x11EventGenericEvent
		binary.LittleEndian.PutUint32(ge[4:8], 3)
		_, _ = server.Write(ge[:])
		_, _ = server.Write(make([]byte, 12))

		// Send the actual Reply for sequence 1.
		var rep [32]byte
		rep[0] = x11ReplyOK
		binary.LittleEndian.PutUint16(rep[2:4], 1)
		binary.LittleEndian.PutUint16(rep[16:18], 320)
		binary.LittleEndian.PutUint16(rep[18:20], 240)
		_, _ = server.Write(rep[:])
	}()

	var req [8]byte
	req[0] = x11ReqQueryPointer
	binary.LittleEndian.PutUint16(req[2:4], 2)
	hdr, _, err := c.roundTripLocked(req[:])
	if err != nil {
		t.Fatalf("roundTripLocked failed: %v", err)
	}
	x := binary.LittleEndian.Uint16(hdr[16:18])
	y := binary.LittleEndian.Uint16(hdr[18:20])
	if x != 320 || y != 240 {
		t.Fatalf("got (%d,%d), want (320,240)", x, y)
	}
}

func TestCaptureFrameRefreshesOnBadMatch(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	c := &X11Capturer{
		conn:       client,
		rootWindow: 1,
		rootWidth:  2,
		rootHeight: 2,
		monitors:   []Monitor{{Index: 0, X: 0, Y: 0, Width: 4, Height: 4, IsPrimary: true}},
		activeMon:  Monitor{Index: 0, X: 0, Y: 0, Width: 4, Height: 4, IsPrimary: true},
	}

	go func() {
		// 1st GetImage (stale 4x4) -> return BadMatch (code 8)
		var req1 [20]byte
		_, _ = io.ReadFull(server, req1[:])
		var errRep [32]byte
		errRep[0] = x11ReplyError
		errRep[1] = x11ErrBadMatch
		binary.LittleEndian.PutUint16(errRep[2:4], 1)
		_, _ = server.Write(errRep[:])

		// 2nd GetImage (refreshed 2x2 root fallback) -> return 16 bytes of pixels
		var req2 [20]byte
		_, _ = io.ReadFull(server, req2[:])
		var okRep [32]byte
		okRep[0] = x11ReplyOK
		binary.LittleEndian.PutUint16(okRep[2:4], 2)
		binary.LittleEndian.PutUint32(okRep[4:8], 4) // 4 words = 16 bytes
		_, _ = server.Write(okRep[:])
		pixels := bytes.Repeat([]byte{0x11, 0x22, 0x33, 0xFF}, 4)
		_, _ = server.Write(pixels)
	}()

	frame, err := c.CaptureFrame(0)
	if err != nil {
		t.Fatalf("CaptureFrame failed after BadMatch refresh: %v", err)
	}
	if frame.Width != 2 || frame.Height != 2 || len(frame.Data) != 16 {
		t.Fatalf("unexpected refreshed frame: %dx%d len=%d", frame.Width, frame.Height, len(frame.Data))
	}
}

func TestParseKeyboardMappingAndXTestInjection(t *testing.T) {
	// minKeycode=8, 2 keysyms per keycode, 2 keycodes (8 and 9).
	body := make([]byte, 2*2*4)
	binary.LittleEndian.PutUint32(body[0:4], 0x0061)  // 'a' at keycode 8, col 0
	binary.LittleEndian.PutUint32(body[4:8], 0x0041)  // 'A' at keycode 8, col 1
	binary.LittleEndian.PutUint32(body[8:12], 0xFF0D) // Return at keycode 9, col 0

	km := parseKeyboardMapping(8, 2, body)
	if km[0x0061] != 8 || km[0x0041] != 8 || km[0xFF0D] != 9 {
		t.Fatalf("unexpected keymap: %+v", km)
	}

	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	c := &X11Capturer{
		conn:            client,
		rootWindow:      0x100,
		xtestOk:         true,
		xtestOpcode:     132,
		keysymToKeycode: km,
	}

	readPacket := func() [36]byte {
		var p [36]byte
		if _, err := io.ReadFull(server, p[:]); err != nil {
			t.Errorf("readPacket: %v", err)
		}
		return p
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		// 1. Move(150, 250)
		p := readPacket()
		if p[0] != 132 || p[1] != x11XTestFakeInput || p[4] != x11EventMotionNotify || p[5] != 0 ||
			binary.LittleEndian.Uint32(p[12:16]) != 0x100 ||
			int16(binary.LittleEndian.Uint16(p[24:26])) != 150 ||
			int16(binary.LittleEndian.Uint16(p[26:28])) != 250 {
			t.Errorf("unexpected move packet: %x", p)
		}
		// 2. Right button down (button 2 -> X11 3)
		p = readPacket()
		if p[4] != x11EventButtonPress || p[5] != 3 {
			t.Errorf("unexpected button packet: type=%d detail=%d", p[4], p[5])
		}
		// 3. Wheel down (deltaY=120 -> button 5 press + release)
		p1 := readPacket()
		p2 := readPacket()
		if p1[4] != x11EventButtonPress || p1[5] != 5 || p2[4] != x11EventButtonRelease || p2[5] != 5 {
			t.Errorf("unexpected wheel packets: (%d,%d) (%d,%d)", p1[4], p1[5], p2[4], p2[5])
		}
		// 4. Key Return down (0xFF0D -> keycode 9)
		p = readPacket()
		if p[4] != x11EventKeyPress || p[5] != 9 {
			t.Errorf("unexpected key packet: type=%d detail=%d", p[4], p[5])
		}
	}()

	if err := c.InjectPointerMove(150, 250); err != nil {
		t.Fatalf("InjectPointerMove: %v", err)
	}
	if err := c.InjectPointerButton(2, true); err != nil {
		t.Fatalf("InjectPointerButton: %v", err)
	}
	if err := c.InjectPointerWheel(0, 120); err != nil {
		t.Fatalf("InjectPointerWheel: %v", err)
	}
	if err := c.InjectKey(0xFF0D, true); err != nil {
		t.Fatalf("InjectKey: %v", err)
	}
	<-done
	if c.seq != 5 {
		t.Fatalf("expected seq=5 after 5 XTestFakeInput packets, got %d", c.seq)
	}
}
