//go:build linux

package screen

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestExtractFirstPortalStream(t *testing.T) {
	// Simulate godbus/dbus/v5 decoded a(ua{sv}) format: [][]interface{}
	results := map[string]dbus.Variant{
		"streams": dbus.MakeVariant([][]interface{}{
			{
				uint32(42),
				map[string]dbus.Variant{
					"size": dbus.MakeVariant([]interface{}{int32(1920), int32(1080)}),
				},
			},
		}),
	}

	info, err := extractFirstPortalStream(results)
	if err != nil {
		t.Fatalf("extractFirstPortalStream failed: %v", err)
	}
	if info.nodeID != 42 || info.width != 1920 || info.height != 1080 {
		t.Fatalf("unexpected stream info: %+v", info)
	}
}

func TestPredictPortalRequestPath(t *testing.T) {
	got := predictPortalRequestPath(":1.42", "ds_req_abc123")
	want := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/1_42/ds_req_abc123")
	if got != want {
		t.Fatalf("predictPortalRequestPath = %q, want %q", got, want)
	}
}

func TestSelectDevicesAndSourcesOptions(t *testing.T) {
	devOpts := buildSelectDevicesOptions("req_dev", "tok_secret_123")
	if v, ok := devOpts["persist_mode"]; !ok || v.Value() != portalPersistModePermanent {
		t.Fatalf("SelectDevices missing persist_mode=2: %+v", devOpts)
	}
	if v, ok := devOpts["restore_token"]; !ok || v.Value() != "tok_secret_123" {
		t.Fatalf("SelectDevices missing restore_token: %+v", devOpts)
	}

	srcOpts := buildSelectSourcesOptions("req_src")
	if _, hasPersist := srcOpts["persist_mode"]; hasPersist {
		t.Fatalf("SelectSources must NOT include persist_mode: %+v", srcOpts)
	}
	if _, hasRestore := srcOpts["restore_token"]; hasRestore {
		t.Fatalf("SelectSources must NOT include restore_token: %+v", srcOpts)
	}
	if v, ok := srcOpts["types"]; !ok || v.Value() != portalSourceTypeMonitor {
		t.Fatalf("SelectSources missing monitor type: %+v", srcOpts)
	}
}

func TestWaylandBinaryFrameRoundTrip(t *testing.T) {
	var wire bytes.Buffer
	payload := make([]byte, 4*3*4)
	for i := range payload {
		payload[i] = byte(i)
	}
	if err := writeWaylandFrame(&wire, 4, 3, payload); err != nil {
		t.Fatalf("writeWaylandFrame: %v", err)
	}

	w, h, got, err := readWaylandFrame(&wire, nil)
	if err != nil {
		t.Fatalf("readWaylandFrame: %v", err)
	}
	if w != 4 || h != 3 || !bytes.Equal(got, payload) {
		t.Fatalf("unexpected frame: %dx%d len=%d", w, h, len(got))
	}

	// Next read on empty stream must return io.EOF (never ErrNoNewFrame).
	_, _, _, err = readWaylandFrame(&wire, got)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}
}

func TestWaylandCaptureFrameEOFReturnsFatalError(t *testing.T) {
	wc := &WaylandCapturer{
		workerMode: true,
		width:      2,
		height:     2,
		stdout:     io.NopCloser(bytes.NewReader(nil)),
		lastDiag:   "gst-launch-1.0 exited with code 1",
	}
	_, err := wc.CaptureFrame(0)
	if err == nil {
		t.Fatal("expected error on EOF, got nil")
	}
	if errors.Is(err, ErrNoNewFrame) {
		t.Fatalf("EOF must return fatal error, not ErrNoNewFrame: %v", err)
	}
}
