//go:build windows

package videoenc

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/kirides/go-d3d/d3d11"
)

// Sonda diagnóstica do MFT real. Não faz parte do CI comum; rodar com
// DISCOVERY_RATE_PROBE=1 em uma máquina com H264 por hardware.
func TestRateProbe_HardwareH264RespondsToDynamicBitrate(t *testing.T) {
	if os.Getenv("DISCOVERY_RATE_PROBE") != "1" {
		t.Skip("sonda de taxa: defina DISCOVERY_RATE_PROBE=1")
	}
	const w, h = 1400, 1050 // resolução real do DESKTOP-QCLFN6E
	caps := ProbeCapabilities()
	if !caps.H264HW {
		t.Skip("sem H.264 HW neste host")
	}
	enc, err := NewEncoder(Config{Codec: CodecH264, Width: w, Height: h, FPS: 30, BitrateKbps: 441, LowLatency: true}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: true, OpenH264FallbackEnabled: false})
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
	if err := enc.SetBitrate(3528); err != nil {
		t.Fatalf("SetBitrate dinâmico: %v", err)
	}
	enc.ForceKeyframe()
	highDynamic, _ := measure(36, 48)
	_ = enc.Close()
	enc, err = NewEncoder(Config{Codec: CodecH264, Width: w, Height: h, FPS: 30, BitrateKbps: 3528, LowLatency: true}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: true, OpenH264FallbackEnabled: false})
	if err != nil {
		t.Fatalf("recriação com bitrate alto: %v", err)
	}
	enc.ForceKeyframe()
	high, _ := measure(85, 48)
	t.Logf("backend=%s low441=%dB high_dynamic3528=%dB (%0.2fx) high_recriado3528=%dB (%0.2fx)", lowName, low, highDynamic, float64(highDynamic)/float64(low), high, float64(high)/float64(low))
	if low <= 0 || highDynamic < low*2 || high < low*2 {
		t.Fatalf("90%% não produziu taxa substancialmente maior: low=%d dinâmico=%d recriado=%d", low, highDynamic, high)
	}
}

// AV1 por hardware usa o mesmo controlador e orçamento de 75% do H.264.
// Sonda opt-in: 10% = 331 kbps e HD = 2.646 kbps em 1400×1050/30.
func TestRateProbe_HardwareAV1RespondsToBudget(t *testing.T) {
	if os.Getenv("DISCOVERY_RATE_PROBE") != "1" {
		t.Skip("sonda de taxa: defina DISCOVERY_RATE_PROBE=1")
	}
	if !ProbeCapabilities().AV1HW {
		t.Skip("sem AV1 HW neste host")
	}
	const w, h = 1400, 1050
	enc, err := NewEncoder(Config{Codec: CodecAV1, Width: w, Height: h, FPS: 30, BitrateKbps: 331, LowLatency: true}, SelectOptions{Mode: "av1", HardwareEncodeEnabled: true, OpenH264FallbackEnabled: false})
	if err != nil {
		t.Skipf("AV1 HW indisponível: %v", err)
	}
	defer enc.Close()
	frame := make([]byte, w*h*4)
	measure := func(n0, count int) int {
		sum, n := 0, 0
		for i := 0; i < count; i++ {
			fillRateProbeFrame(frame, w, h, n0+i)
			s, e := enc.EncodeBGRA(frame, w*4, time.Duration(n0+i)*33*time.Millisecond)
			if e != nil {
				// O MFT AV1 da AMD aparece na enumeração, mas devolve
				// MF_E_NOTACCEPTING/ProcessInput neste caminho. Não é uma
				// garantia de suporte: registra e pula a sonda neste host.
				t.Skipf("AV1 HW listado mas não operacional neste host (quadro %d): %v", n0+i, e)
			}
			if s != nil && len(s.Data) > 0 {
				sum += len(s.Data)
				n++
			}
		}
		if n == 0 {
			return 0
		}
		return sum / n
	}
	enc.ForceKeyframe()
	low := measure(0, 36)
	if low == 0 {
		t.Fatal("AV1 HW não produziu quadros")
	}
	if err := enc.SetBitrate(2646); err != nil {
		t.Fatalf("SetBitrate AV1: %v", err)
	}
	enc.ForceKeyframe()
	high := measure(36, 48)
	t.Logf("backend=%s low331=%dB high2646=%dB ratio=%.2f", enc.Name(), low, high, float64(high)/float64(low))
	if high < low*2 {
		t.Fatalf("AV1 não respondeu ao orçamento alto: low=%d high=%d", low, high)
	}
}

// Reproduz o capturer go-d3d compartilhando o device criado por ele (flags=0).
// Em drivers que não expõem ID3D11VideoDevice nesse device, o encoder precisa
// recriar em um adaptador com vídeo em vez de falhar com E_NOINTERFACE.
func TestRateProbe_HardwareH264WithGoD3DDevice(t *testing.T) {
	if os.Getenv("DISCOVERY_RATE_PROBE") != "1" {
		t.Skip("sonda de taxa: defina DISCOVERY_RATE_PROBE=1")
	}
	if !ProbeCapabilities().H264HW {
		t.Skip("sem H.264 HW neste host")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dev, devCtx, err := d3d11.NewD3D11Device()
	if err != nil || dev == nil {
		t.Skipf("D3D11CreateDevice go-d3d: %v", err)
	}
	defer dev.Release()
	if devCtx != nil {
		defer devCtx.Release()
	}
	enc, err := NewEncoder(Config{Codec: CodecH264, Width: 1280, Height: 720, FPS: 30, BitrateKbps: 4000, LowLatency: true, D3D11DevicePtr: uintptr(unsafe.Pointer(dev))}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: true, OpenH264FallbackEnabled: false})
	if err != nil {
		t.Fatalf("device go-d3d não inicializou o encoder (fallback falhou): %v", err)
	}
	defer enc.Close()
	frame := make([]byte, 1280*720*4)
	fillRateProbeFrame(frame, 1280, 720, 0)
	if got, err := enc.EncodeBGRA(frame, 1280*4, 0); err != nil || got == nil {
		t.Fatalf("encode após fallback: sample=%v err=%v", got, err)
	}
	t.Logf("fallback com device do capturer funcionou: backend=%s", enc.Name())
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
