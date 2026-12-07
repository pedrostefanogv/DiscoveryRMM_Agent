package screenshot

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"sync/atomic"
	"testing"
	"time"
)

func solidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestRecordFramesToGIF_DeduplicatesStaticFrames(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	base := solidRGBA(120, 80, color.RGBA{R: 20, G: 40, B: 80, A: 255})

	res, err := RecordFramesToGIF(ctx, func() (*image.RGBA, error) {
		n := calls.Add(1)
		if n >= 5 {
			cancel()
		}
		return base, nil
	}, RecordOptions{
		MaxDuration: 10 * time.Second,
		FPS:         5,
		MaxWidth:    320,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	decoded, err := gif.DecodeAll(bytes.NewReader(res.GIFBytes))
	if err != nil {
		t.Fatalf("invalid gif: %v", err)
	}
	if len(decoded.Image) != 1 {
		t.Fatalf("expected 1 deduplicated frame for identical captures, got %d", len(decoded.Image))
	}
	if decoded.Delay[0] <= 20 {
		t.Fatalf("expected accumulated delay > 20cs, got %d", decoded.Delay[0])
	}
}

func TestRecordFramesToGIF_DirtyRectCroppingAndKeyframes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32

	res, err := RecordFramesToGIF(ctx, func() (*image.RGBA, error) {
		n := calls.Add(1)
		img := solidRGBA(200, 100, color.RGBA{R: 10, G: 10, B: 10, A: 255})
		if n >= 2 {
			// Pequeno retângulo alterado no canto inferior direito
			for y := 80; y < 90; y++ {
				for x := 170; x < 190; x++ {
					img.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
				}
			}
		}
		if n >= 3 {
			cancel()
		}
		return img, nil
	}, RecordOptions{
		MaxDuration:      10 * time.Second,
		FPS:              5,
		MaxWidth:         400,
		ExtractKeyframes: true,
		MaxKeyframes:     4,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	decoded, err := gif.DecodeAll(bytes.NewReader(res.GIFBytes))
	if err != nil {
		t.Fatalf("invalid gif: %v", err)
	}
	if len(decoded.Image) < 2 {
		t.Fatalf("expected at least 2 frames, got %d", len(decoded.Image))
	}
	deltaBounds := decoded.Image[1].Bounds()
	if deltaBounds.Dx() >= 200 || deltaBounds.Dy() >= 100 {
		t.Fatalf("expected cropped dirty-rect smaller than 200x100, got %v", deltaBounds)
	}
	if len(res.Keyframes) == 0 || len(res.Keyframes) > 4 {
		t.Fatalf("expected 1..4 keyframes, got %d", len(res.Keyframes))
	}
}

func TestRecordFramesToGIF_RespectsMaxBytesLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var calls atomic.Int32
	res, err := RecordFramesToGIF(ctx, func() (*image.RGBA, error) {
		n := byte(calls.Add(1) * 37)
		img := image.NewRGBA(image.Rect(0, 0, 160, 120))
		for y := 0; y < 120; y++ {
			for x := 0; x < 160; x++ {
				img.SetRGBA(x, y, color.RGBA{R: n + byte(x), G: byte(y * 2), B: n ^ byte(x+y), A: 255})
			}
		}
		return img, nil
	}, RecordOptions{
		MaxDuration: 10 * time.Second,
		FPS:         5,
		MaxBytes:    12000,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.GIFBytes) > 12000 {
		t.Fatalf("expected GIFBytes <= 12000, got %d", len(res.GIFBytes))
	}
	if !res.StoppedByLimit || res.LimitReason != "size" {
		t.Fatalf("expected StoppedByLimit=true LimitReason=size, got %v %q", res.StoppedByLimit, res.LimitReason)
	}
}

func TestRecordFramesToGIF_PauseSkipsCaptureAndFreezesDuration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var paused atomic.Bool
	var calls atomic.Int32
	var pausedCalls atomic.Int32

	go func() {
		// Aguarda primeira captura, pausa por 500ms, retoma e cancela após mais capturas.
		time.Sleep(150 * time.Millisecond)
		paused.Store(true)
		before := calls.Load()
		time.Sleep(500 * time.Millisecond)
		after := calls.Load()
		if after > before+1 {
			pausedCalls.Store(after - before)
		}
		paused.Store(false)
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()

	res, err := RecordFramesToGIF(ctx, func() (*image.RGBA, error) {
		n := calls.Add(1)
		c := color.RGBA{R: byte(n * 40), G: 60, B: 120, A: 255}
		return solidRGBA(80, 60, c), nil
	}, RecordOptions{
		MaxDuration: 5 * time.Second,
		FPS:         5,
		MaxWidth:    160,
		IsPaused:    func() bool { return paused.Load() },
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pausedCalls.Load() > 0 {
		t.Fatalf("expected no captures while paused, got %d", pausedCalls.Load())
	}
	if res.FrameCount < 2 {
		t.Fatalf("expected at least 2 frames after resuming, got %d", res.FrameCount)
	}
}
