//go:build windows

package videoenc

import (
	"os"
	"testing"
	"time"
)

// Sonda diagnóstica do MFT real. Não faz parte do CI comum; rodar com
// DISCOVERY_RATE_PROBE=1 em uma máquina com H264 por hardware.
func TestRateProbe_HardwareH264RespondsToDynamicBitrate(t *testing.T) {
	if os.Getenv("DISCOVERY_RATE_PROBE") != "1" {
		t.Skip("sonda de taxa: defina DISCOVERY_RATE_PROBE=1")
	}
	const w, h = 1280, 720
	caps := ProbeCapabilities()
	if !caps.H264HW {
		t.Skip("sem H.264 HW neste host")
	}
	enc, err := NewEncoder(Config{Codec: CodecH264, Width: w, Height: h, FPS: 30, BitrateKbps: 622, LowLatency: true}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: true, OpenH264FallbackEnabled: false})
	if err != nil {
		t.Skipf("HW indisponível: %v", err)
	}
	defer enc.Close()
	frame := make([]byte, w*h*4)
	fill := func(n int) { fillRateProbeFrame(frame, w, h, n) }
	measure := func(n0, count int) (avg int, samples int) {
		sum := 0
		for i := 0; i < count; i++ {
			fill(n0 + i)
			s, e := enc.EncodeBGRA(frame, w*4, time.Duration(n0+i)*33*time.Millisecond)
			if e != nil {
				t.Fatalf("encode: %v", e)
			}
			if s != nil && len(s.Data) > 0 {
				sum += len(s.Data)
				samples++
			}
		}
		if samples == 0 {
			return 0, 0
		}
		return sum / samples, samples
	}
	enc.ForceKeyframe()
	low, _ := measure(0, 36)
	lowName := enc.Name()
	if err := enc.SetBitrate(9331); err != nil {
		t.Fatalf("SetBitrate dinâmico: %v", err)
	}
	enc.ForceKeyframe()
	highDynamic, _ := measure(36, 48)
	_ = enc.Close()
	enc, err = NewEncoder(Config{Codec: CodecH264, Width: w, Height: h, FPS: 30, BitrateKbps: 9331, LowLatency: true}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: true, OpenH264FallbackEnabled: false})
	if err != nil {
		t.Fatalf("recriação com bitrate alto: %v", err)
	}
	enc.ForceKeyframe()
	high, _ := measure(85, 48)
	t.Logf("backend=%s low622=%dB high_dynamic9331=%dB (%0.2fx) high_recriado9331=%dB (%0.2fx)", lowName, low, highDynamic, float64(highDynamic)/float64(low), high, float64(high)/float64(low))
	if low <= 0 || highDynamic < low*2 || high < low*2 {
		t.Fatalf("90%% não produziu taxa substancialmente maior: low=%d dinâmico=%d recriado=%d", low, highDynamic, high)
	}
}

// Conteúdo tipo tela: gradiente + linhas de "texto" e uma janela que se move.
// Ruído em todos os pixels não é representativo de RMM e satura o RC.
func fillRateProbeFrame(frame []byte, w, h, n int) {
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			v := uint8(35 + (x*85)/w + (y*35)/h + ((x*13 + y*7 + n*3) & 15))
			frame[i], frame[i+1], frame[i+2], frame[i+3] = v, v, v, 255
			// Xadrez de 2 px: bordas finas que o alvo baixo suaviza e o alto preserva.
			if ((x/2)+(y/2)+n)%2 == 0 {
				frame[i], frame[i+1], frame[i+2] = v+50, v+50, v+50
			}
			if (x/24+y/19+n/4)%17 == 0 {
				frame[i], frame[i+1], frame[i+2] = 235, 235, 235
			}
		}
	}
	x0 := (n * 19) % (w - 260)
	for y := 180; y < 460; y++ {
		for x := x0; x < x0+260; x++ {
			i := (y*w + x) * 4
			frame[i], frame[i+1], frame[i+2] = 20, 150, 240
		}
	}
}
