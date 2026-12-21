//go:build windows && cgo

package videoenc

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidateBGRABuffer_BoundsChecks(t *testing.T) {
	tests := []struct {
		name    string
		bufLen  int
		stride  int
		w, h    int
		wantErr bool
	}{
		{"exact_tight", 640 * 360 * 4, 640 * 4, 640, 360, false},
		{"padded_stride_exact", (360-1)*(640*4+64) + 640*4, 640*4 + 64, 640, 360, false},
		{"empty_buffer", 0, 640 * 4, 640, 360, true},
		{"short_by_one_byte", 640*360*4 - 1, 640 * 4, 640, 360, true},
		{"stride_too_small", 640 * 360 * 4, 640*4 - 4, 640, 360, true},
		{"negative_stride", 640 * 360 * 4, -640 * 4, 640, 360, true},
		{"zero_dimensions", 16, 8, 0, 2, true},
		{"padded_stride_short_buf", 640 * 360 * 4, 640*4 + 64, 640, 360, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := make([]byte, tc.bufLen)
			err := validateBGRABuffer(buf, tc.stride, tc.w, tc.h)
			if tc.wantErr && err == nil {
				t.Fatalf("esperado erro para %+v, obteve nil", tc)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("erro inesperado para %+v: %v", tc, err)
			}
		})
	}
}

func TestEncodeBGRA_RejectsInvalidBoundsWithoutCGOCrash(t *testing.T) {
	caps := ProbeCapabilities()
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
		t.Skipf("HW encoder indisponível: %v", err)
	}
	defer enc.Close()

	// Slice curto demais não deve acionar CGO nem causar SIGSEGV.
	if _, err := enc.EncodeBGRA(make([]byte, 100), 640*4, 0); err == nil {
		t.Fatal("esperado erro para buffer BGRA curto")
	}
	// Stride menor que width*4 não deve acionar CGO.
	if _, err := enc.EncodeBGRA(make([]byte, 640*360*4), 640*4-4, 0); err == nil {
		t.Fatal("esperado erro para stride BGRA menor que width*4")
	}
	// Stride com padding mas slice sem espaço para o padding não deve acionar CGO.
	if _, err := enc.EncodeBGRA(make([]byte, 640*360*4), 640*4+128, 0); err == nil {
		t.Fatal("esperado erro para slice curto com stride maior que width*4")
	}
}

func TestVerifyOpenH264SHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fake.dll")
	payload := []byte("MZ-fake-openh264-test-payload")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sum := sha256.Sum256(payload)
	goodHex := hex.EncodeToString(sum[:])

	// Sem env var: usa openH264DefaultSHA256 obrigatório e rejeita arquivo divergente.
	t.Setenv(openH264ExpectedSHA256Env, "")
	if err := verifyOpenH264SHA256(path); err == nil {
		t.Fatal("verifyOpenH264SHA256 deveria rejeitar arquivo que nao bate com o hash padrao obrigatorio")
	}

	// Override com hash divergente: rejeita.
	t.Setenv(openH264ExpectedSHA256Env, "0000000000000000000000000000000000000000000000000000000000000000")
	if err := verifyOpenH264SHA256(path); err == nil {
		t.Fatal("verifyOpenH264SHA256 deveria rejeitar hash divergente")
	}

	// Override com hash correspondente (incluindo maiusculas/espacos): aceita.
	t.Setenv(openH264ExpectedSHA256Env, "  "+goodHex+"  ")
	if err := verifyOpenH264SHA256(path); err != nil {
		t.Fatalf("verifyOpenH264SHA256 deveria aceitar hash valido, got err=%v", err)
	}
}

func TestComputeFrameDuration_VariablePTS(t *testing.T) {
	const fps = 30
	fallback := time.Second / fps

	// Primeiro frame (sem lastPTS) usa fallback 1s/fps.
	if got := computeFrameDuration(100*time.Millisecond, 0, false, fps); got != fallback {
		t.Fatalf("primeiro frame: got=%v want=%v", got, fallback)
	}

	// Delta variavel normal (42ms).
	if got := computeFrameDuration(142*time.Millisecond, 100*time.Millisecond, true, fps); got != 42*time.Millisecond {
		t.Fatalf("delta 42ms: got=%v want=42ms", got)
	}

	// Delta muito pequeno (< 1ms) deve ser limitado a 1ms.
	if got := computeFrameDuration(100*time.Millisecond+200*time.Microsecond, 100*time.Millisecond, true, fps); got != time.Millisecond {
		t.Fatalf("clamp minimo: got=%v want=1ms", got)
	}

	// Delta muito grande (> 1s) deve ser limitado a 1s.
	if got := computeFrameDuration(3*time.Second, 100*time.Millisecond, true, fps); got != time.Second {
		t.Fatalf("clamp maximo: got=%v want=1s", got)
	}

	// PTS nao-monotonico (igual ou regressivo) usa fallback 1s/fps.
	if got := computeFrameDuration(100*time.Millisecond, 100*time.Millisecond, true, fps); got != fallback {
		t.Fatalf("pts igual: got=%v want=%v", got, fallback)
	}
	if got := computeFrameDuration(50*time.Millisecond, 100*time.Millisecond, true, fps); got != fallback {
		t.Fatalf("pts regressivo: got=%v want=%v", got, fallback)
	}
}

func TestMFHWEncoder_RingPoolAndVariablePTSDuration(t *testing.T) {
	caps := ProbeCapabilities()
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
		t.Skipf("HW encoder indisponível: %v", err)
	}
	defer enc.Close()

	bgra := make([]byte, 640*360*4)
	ptsList := []time.Duration{
		0,
		20 * time.Millisecond,
		65 * time.Millisecond,
		110 * time.Millisecond,
		190 * time.Millisecond,
		240 * time.Millisecond,
		300 * time.Millisecond,
		350 * time.Millisecond,
	}
	var durations []time.Duration
	for i, pts := range ptsList {
		fillBGRAFrame(bgra, i)
		sample, err := enc.EncodeBGRA(bgra, 640*4, pts)
		if err != nil {
			t.Fatalf("EncodeBGRA frame %d falhou: %v", i, err)
		}
		if sample != nil && len(sample.Data) > 0 {
			durations = append(durations, sample.Duration)
		}
	}
	if len(durations) < 3 {
		t.Fatalf("esperado >= 3 samples emitidos, obtido %d", len(durations))
	}
	// Verifica que pelo menos um sample refletiu delta real diferente do fallback fixo 33.33ms.
	fallback := time.Second / 30
	sawVariable := false
	for _, d := range durations[1:] {
		if d != fallback && d >= time.Millisecond && d <= time.Second {
			sawVariable = true
			break
		}
	}
	if !sawVariable {
		t.Fatalf("esperado Duration variavel a partir do PTS, obtido: %v", durations)
	}
}
