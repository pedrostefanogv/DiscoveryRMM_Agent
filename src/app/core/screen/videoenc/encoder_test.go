package videoenc

import (
	"os"
	"testing"
	"time"
)

func TestAlignEvenDimensions(t *testing.T) {
	w, h := AlignEvenDimensions(1921, 1081)
	if w != 1920 || h != 1080 {
		t.Fatalf("esperado 1920x1080, obtido %dx%d", w, h)
	}
	w2, h2 := AlignEvenDimensions(0, 1)
	if w2 != 2 || h2 != 2 {
		t.Fatalf("esperado 2x2 mínimo, obtido %dx%d", w2, h2)
	}
}

func TestOpenH264_LiveEncodeIfCached(t *testing.T) {
	dllPath := `C:\ProgramData\DiscoveryRMM\codecs\openh264-2.4.1-win64.dll`
	if _, err := os.Stat(dllPath); err != nil {
		t.Skipf("OpenH264 DLL not cached at %s: %v", dllPath, err)
	}
	enc, err := NewEncoder(Config{
		Codec:       CodecH264,
		Width:       1400,
		Height:      1050,
		FPS:         30,
		BitrateKbps: 8000,
		LowLatency:  true,
	}, SelectOptions{
		Mode:                    "h264",
		HardwareEncodeEnabled:   false,
		OpenH264FallbackEnabled: true,
	})
	if err != nil {
		t.Fatalf("NewEncoder(openh264) failed: %v", err)
	}
	defer enc.Close()

	bgra := make([]byte, 1400*1050*4)
	enc.ForceKeyframe()
	nonEmpty := 0
	for f := 0; f < 10; f++ {
		if f == 3 {
			if err := enc.SetBitrate(500); err != nil {
				t.Fatalf("SetBitrate(500) failed: %v", err)
			}
		} else if f == 6 {
			if err := enc.SetBitrate(6000); err != nil {
				t.Fatalf("SetBitrate(6000) failed: %v", err)
			}
		}
		for i := 0; i < len(bgra); i += 4 {
			bgra[i] = byte((40 + f*17) & 0xff)
			bgra[i+1] = byte((120 + f*9) & 0xff)
			bgra[i+2] = byte((200 + f*5) & 0xff)
			bgra[i+3] = 255
		}
		sample, err := enc.EncodeBGRA(bgra, 1400*4, time.Duration(f)*33*time.Millisecond)
		if err != nil {
			t.Fatalf("EncodeBGRA frame %d failed: %v", f, err)
		}
		if f == 0 && (sample == nil || len(sample.Data) == 0 || !sample.IsKeyframe) {
			t.Fatalf("expected non-empty keyframe at frame 0, got sample=%v", sample)
		}
		if sample != nil && len(sample.Data) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty < 6 {
		t.Fatalf("expected at least 6/10 encoded frames from OpenH264, got %d/10", nonEmpty)
	}
	t.Logf("OpenH264 (%s) encoded %d/10 frames at 1400x1050", enc.Name(), nonEmpty)
}

func TestProbeCapabilities_AndLiveHWEncodeIfAvailable(t *testing.T) {
	caps := ProbeCapabilities()
	t.Logf("GPU caps: vendor=%q h264HW=%v av1HW=%v backends=%v",
		caps.GPUVendor, caps.H264HW, caps.AV1HW, caps.HWBackends)

	if !caps.H264HW {
		t.Skip("sem encoder H.264 HW neste host")
	}

	enc, err := NewEncoder(Config{
		Codec:       CodecH264,
		Width:       640,
		Height:      360,
		FPS:         30,
		BitrateKbps: 2000,
		LowLatency:  true,
	}, SelectOptions{
		Mode:                    "h264",
		HardwareEncodeEnabled:   true,
		OpenH264FallbackEnabled: false,
	})
	if err != nil {
		t.Skipf("HW encoder não inicializou neste host (fallback para OpenH264/Tiles funcionará): %v", err)
	}
	defer enc.Close()

	bgra := make([]byte, 640*360*4)
	enc.ForceKeyframe()
	var sample *EncodedSample
	for i := 0; i < 5 && sample == nil; i++ {
		sample, err = enc.EncodeBGRA(bgra, 640*4, time.Duration(i)*33*time.Millisecond)
		if err != nil {
			t.Fatalf("EncodeBGRA falhou: %v", err)
		}
	}
	if sample == nil || len(sample.Data) < 4 {
		t.Fatalf("encoder HW não produziu NALU após 5 frames")
	}
	t.Logf("Encoded %d bytes (keyframe=%v, backend=%s)", len(sample.Data), sample.IsKeyframe, enc.Name())
}

// fillBGRAFrame preenche o buffer BGRA com um padrao simples que varia por frame.
func fillBGRAFrame(bgra []byte, f int) {
	for i := 0; i < len(bgra); i += 4 {
		bgra[i] = byte((40 + f*17) & 0xff)
		bgra[i+1] = byte((120 + f*9) & 0xff)
		bgra[i+2] = byte((200 + f*5) & 0xff)
		bgra[i+3] = 255
	}
}

func newOpenH264ForTest(t *testing.T, w, h, fps int) VideoEncoder {
	t.Helper()
	enc, err := NewEncoder(Config{
		Codec:       CodecH264,
		Width:       w,
		Height:      h,
		FPS:         fps,
		BitrateKbps: 2000,
		LowLatency:  true,
	}, SelectOptions{
		Mode:                    "h264",
		HardwareEncodeEnabled:   false,
		OpenH264FallbackEnabled: true,
	})
	if err != nil {
		t.Fatalf("NewEncoder(openh264) failed: %v", err)
	}
	return enc
}

// TestOpenH264_GOPIfCached valida o IDR periodico do GOP de software do
// OpenH264: o primeiro frame precisa ser IDR e, com GOP pequeno, novos IDRs
// devem aparecer durante a sessao para o decoder conseguir ressincronizar
// (sem IDR periodico, uma perda do unico IDR congela o viewer em 0 FPS).
func TestOpenH264_GOPIfCached(t *testing.T) {
	dllPath := `C:\ProgramData\DiscoveryRMM\codecs\openh264-2.4.1-win64.dll`
	if _, err := os.Stat(dllPath); err != nil {
		t.Skipf("OpenH264 DLL not cached at %s: %v", dllPath, err)
	}

	countIDRs := func(fps, frames int) (idrs int, firstIsKey bool) {
		enc := newOpenH264ForTest(t, 640, 360, fps)
		defer enc.Close()
		bgra := make([]byte, 640*360*4)
		for f := 0; f < frames; f++ {
			fillBGRAFrame(bgra, f)
			sample, err := enc.EncodeBGRA(bgra, 640*4, time.Duration(f)*time.Second/time.Duration(fps))
			if err != nil {
				t.Fatalf("EncodeBGRA frame %d (fps=%d) falhou: %v", f, fps, err)
			}
			if sample != nil && sample.IsKeyframe {
				idrs++
				if f == 0 {
					firstIsKey = true
				}
			}
		}
		return idrs, firstIsKey
	}

	// 30 fps: GOP de 60 frames, entao em 10 frames o esperado e o IDR inicial.
	idrs, firstIsKey := countIDRs(30, 10)
	if !firstIsKey {
		t.Fatalf("primeiro frame deveria ser IDR (keyframe) a 30 fps")
	}
	if idrs < 1 {
		t.Fatalf("esperado >= 1 IDR em 10 frames a 30 fps, obtido %d", idrs)
	}
	t.Logf("GOP 30fps: %d IDR(s) em 10 frames (GOP=%d)", idrs, max(1, 2*30))

	// 2 fps: GOP de 4 frames (~2s), entao 10 frames devem conter >= 2 IDRs.
	idrs2, firstIsKey2 := countIDRs(2, 10)
	if !firstIsKey2 {
		t.Fatalf("primeiro frame deveria ser IDR (keyframe) a 2 fps")
	}
	if idrs2 < 2 {
		t.Fatalf("IDR periodico ausente: esperado >= 2 IDRs em 10 frames a 2 fps (GOP=4), obtido %d", idrs2)
	}
	t.Logf("GOP 2fps: %d IDR(s) em 10 frames (GOP=%d)", idrs2, max(1, 2*2))
}
