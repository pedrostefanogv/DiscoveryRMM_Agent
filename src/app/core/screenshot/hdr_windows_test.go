//go:build windows

package screenshot

import (
	"testing"

	"discovery/app/core/screen"
)

// Monitor HDR com sinal HDR10 (DXGI_OUTPUT_DESC1.ColorSpace = G2084_NONE_P2020)
// continua sendo capturado em R16G16B16A16_FLOAT/scRGB pelo DuplicateOutput1.
// O gate antigo só aceitava G10 e pulava o tone mapping nesse caso.
func TestToneMapIfHDRAceitaColorSpaceHDR10(t *testing.T) {
	data := make([]byte, 2*8)
	// pixel 0: scRGB 2.0 (metade float 0x4000); com SDRWhiteLevel=2000 → branco SDR.
	for i := 0; i < 3; i++ {
		data[i*2] = 0x00
		data[i*2+1] = 0x40
	}
	data[7] = 0x3c
	f := &screen.Frame{
		Data: data, Width: 2, Height: 1, Stride: 16,
		ColorSpace:    screen.DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020,
		SDRWhiteLevel: 2000,
	}
	got := toneMapIfHDR(f)
	if got == f || got.ColorSpace != 0 || got.Stride != 8 {
		t.Fatalf("HDR10 deveria ser tone-mapped: %+v", got)
	}
	for i := 0; i < 3; i++ {
		if got.Data[i] != 255 {
			t.Fatalf("canal %d: got %d want 255 (2.0 scRGB com branco 160 nits)", i, got.Data[i])
		}
	}
	if got.Data[3] != 255 {
		t.Fatalf("alpha = %d, want 255", got.Data[3])
	}
}

func TestToneMapIfHDRNaoTentaLerBGRAComoFloat(t *testing.T) {
	f := &screen.Frame{
		Data: make([]byte, 2*4), Width: 2, Height: 1, Stride: 8,
		ColorSpace: screen.DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020,
	}
	if got := toneMapIfHDR(f); got != f {
		t.Fatal("frame 4 B/px não pode entrar no tone mapping de float16")
	}
}
