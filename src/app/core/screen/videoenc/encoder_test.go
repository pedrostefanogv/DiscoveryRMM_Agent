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
		Width:       640,
		Height:      360,
		FPS:         30,
		BitrateKbps: 1500,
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

	bgra := make([]byte, 640*360*4)
	for i := 0; i < len(bgra); i += 4 {
		bgra[i] = 40
		bgra[i+1] = 120
		bgra[i+2] = 200
		bgra[i+3] = 255
	}
	enc.ForceKeyframe()
	sample, err := enc.EncodeBGRA(bgra, 640*4, 0)
	if err != nil {
		t.Fatalf("EncodeBGRA failed: %v", err)
	}
	if sample == nil || len(sample.Data) == 0 || !sample.IsKeyframe {
		t.Fatalf("expected non-empty keyframe, got sample=%v", sample)
	}
	t.Logf("OpenH264 (%s) encoded %d bytes (keyframe=%v)", enc.Name(), len(sample.Data), sample.IsKeyframe)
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
