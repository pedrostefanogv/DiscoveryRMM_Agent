//go:build windows

package screenshot

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/screen"
)

func syntheticBGRAFrame(w, h int, seed byte) *screen.Frame {
	stride := w * 4
	data := make([]byte, stride*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*stride + x*4
			data[off+0] = seed + byte(x)     // B
			data[off+1] = seed/2 + byte(y)   // G
			data[off+2] = 40 + byte(x^y)     // R
			data[off+3] = 255                // A
		}
	}
	return &screen.Frame{
		Data:   data,
		Width:  w,
		Height: h,
		Stride: stride,
	}
}

func TestMP4VideoWriter_EncodesValidH264MP4(t *testing.T) {
	w, err := newMP4VideoWriter(1280, 720, 4, 600_000)
	if err != nil {
		t.Fatalf("newMP4VideoWriter failed: %v", err)
	}
	aborted := true
	defer func() {
		if aborted {
			w.Abort()
		}
	}()

	interval := 250 * time.Millisecond
	for i := 0; i < 8; i++ {
		frame := syntheticBGRAFrame(1280, 720, byte(i*25))
		if err := w.WriteBGRA(frame.Data, frame.Stride, time.Duration(i)*interval, interval); err != nil {
			t.Fatalf("WriteBGRA frame %d failed: %v", i, err)
		}
	}

	mp4Bytes, err := w.Finalize()
	aborted = false
	if err != nil {
		t.Fatalf("Finalize failed: %v", err)
	}
	if len(mp4Bytes) < 1024 {
		t.Fatalf("expected non-empty MP4 output, got %d bytes", len(mp4Bytes))
	}
	if !bytes.Contains(mp4Bytes[:minInt(len(mp4Bytes), 64)], []byte("ftyp")) {
		t.Fatalf("expected MP4 ftyp box in header")
	}
	if !bytes.Contains(mp4Bytes, []byte("moov")) {
		t.Fatalf("expected MP4 moov box")
	}
	if !bytes.Contains(mp4Bytes, []byte("avc1")) {
		t.Fatalf("expected H.264 avc1 track in MP4")
	}
}

func TestRecordFramesToMP4_PauseAndKeyframes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var paused atomic.Bool
	var calls atomic.Int32

	go func() {
		time.Sleep(300 * time.Millisecond)
		paused.Store(true)
		time.Sleep(350 * time.Millisecond)
		paused.Store(false)
		time.Sleep(600 * time.Millisecond)
		cancel()
	}()

	res, err := recordFramesToMP4(ctx, func() (*screen.Frame, error) {
		n := calls.Add(1)
		return syntheticBGRAFrame(640, 360, byte(n*35)), nil
	}, RecordOptions{
		MaxDuration:      10 * time.Second,
		FPS:              4,
		Bitrate:          600_000,
		MaxWidth:         0,
		ExtractKeyframes: true,
		MaxKeyframes:     4,
		IsPaused:         func() bool { return paused.Load() },
	})
	if err != nil {
		t.Fatalf("recordFramesToMP4 failed: %v", err)
	}
	if res.MimeType != "video/mp4" {
		t.Fatalf("expected video/mp4 mime, got %q", res.MimeType)
	}
	if !strings.HasSuffix(res.FileName, ".mp4") {
		t.Fatalf("expected .mp4 filename, got %q", res.FileName)
	}
	if res.Width != 640 || res.Height != 360 {
		t.Fatalf("expected native 640x360, got %dx%d", res.Width, res.Height)
	}
	if len(res.DataBytes) < 1024 {
		t.Fatalf("expected non-empty MP4 DataBytes, got %d", len(res.DataBytes))
	}
	if len(res.Keyframes) == 0 {
		t.Fatalf("expected extracted keyframes for AI chat")
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
