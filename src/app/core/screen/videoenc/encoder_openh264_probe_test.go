//go:build windows

package videoenc

import (
	"compress/bzip2"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Sonda opt-in do H.264 em software (Cisco OpenH264). O download verificado
// usa o mesmo EnsureOpenH264DLL do agente; sem rede o teste falha explicitamente.
func TestRateProbe_OpenH264RespondsToDynamicBitrate(t *testing.T) {
	if os.Getenv("DISCOVERY_RATE_PROBE") != "1" {
		t.Skip("sonda de taxa: defina DISCOVERY_RATE_PROBE=1")
	}
	_ = downloadOpenH264ForProbe(t)
	const w, h = 1280, 720
	enc, err := NewEncoder(Config{Codec: CodecH264, Width: w, Height: h, FPS: 30, BitrateKbps: 622, LowLatency: true}, SelectOptions{Mode: "h264", HardwareEncodeEnabled: false, OpenH264FallbackEnabled: true})
	if err != nil {
		t.Fatalf("OpenH264 não inicializou: %v", err)
	}
	defer enc.Close()
	frame := make([]byte, w*h*4)
	measure := func(n0, count int) (avg int, samples int, keys int) {
		for i := 0; i < count; i++ {
			fillRateProbeFrame(frame, w, h, n0+i)
			// Captura por dirty-rect é VFR: arrancada periódica de 80 ms para
			// exercitar o mesmo warning de framerate visto nos logs reais.
			pts := time.Duration(n0+i) * 33 * time.Millisecond
			if (n0+i)%3 == 0 { pts += 80 * time.Millisecond }
			s, e := enc.EncodeBGRA(frame, w*4, pts)
			if e != nil {
				t.Fatalf("encode: %v", e)
			}
			if s != nil && len(s.Data) > 0 {
				avg += len(s.Data)
				samples++
				if s.IsKeyframe {
					keys++
				}
			}
		}
		if samples > 0 {
			avg /= samples
		}
		return
	}
	enc.ForceKeyframe()
	low, lowN, lowKeys := measure(0, 36)
	if lowN == 0 {
		t.Fatal("OpenH264 não produziu quadros no bitrate baixo")
	}
	if err := enc.SetBitrate(9331); err != nil {
		t.Fatalf("SetBitrate dinâmico: %v", err)
	}
	enc.ForceKeyframe()
	high, highN, highKeys := measure(36, 48)
	t.Logf("backend=%s low622=%dB (%d quadros, %d keyframes) high9331=%dB (%d quadros, %d keyframes) ratio=%.2f", enc.Name(), low, lowN, lowKeys, high, highN, highKeys, float64(high)/float64(low))
	if low <= 0 || high < low*2 {
		t.Fatalf("OpenH264 não respondeu ao alvo alto: low=%d high=%d", low, high)
	}
}

// A sonda baixa para t.TempDir e NÃO usa o hardening de ProgramData (que exige
// elevação e pertence ao agente instalado). O SHA-256 oficial continua igual.
func downloadOpenH264ForProbe(t *testing.T) string {
	t.Helper()
	resp, err := http.Get(openH264URL)
	if err != nil {
		t.Fatalf("baixar OpenH264: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OpenH264 HTTP %d", resp.StatusCode)
	}
	path := filepath.Join(t.TempDir(), openH264DLLName)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(f, io.LimitReader(bzip2.NewReader(resp.Body), 32*1024*1024))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("descompactar: %v / %v", copyErr, closeErr)
	}
	if err := verifyOpenH264SHA256(path); err != nil {
		t.Fatalf("SHA-256 OpenH264: %v", err)
	}
	openH264Cached = path
	return path
}
