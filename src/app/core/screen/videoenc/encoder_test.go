package videoenc

import (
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

func TestNewEncoder_TilesModeReturnsErr(t *testing.T) {
	_, err := NewEncoder(Config{Width: 1280, Height: 720}, SelectOptions{
		Mode:                    "tiles",
		HardwareEncodeEnabled:   true,
		OpenH264FallbackEnabled: true,
	})
	if err == nil {
		t.Fatal("modo tiles não deveria retornar VideoEncoder")
	}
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
