//go:build windows

package screen

import (
	"math"
	"testing"
)

func TestHalfToFloat(t *testing.T) {
	cases := []struct {
		h    uint16
		want float32
	}{
		{0x0000, 0},            // +0
		{0x3C00, 1.0},          // 1.0
		{0x4000, 2.0},          // 2.0
		{0x3800, 0.5},          // 0.5
		{0x0001, 0.0000000596}, // subnormal mínimo
		{0x7BFF, 65504},        // maior half normal
		{0x8000, 0},            // -0
		{0xBC00, -1.0},         // -1.0
	}
	for _, c := range cases {
		got := halfToFloat(c.h)
		if math.Abs(float64(got-c.want)) > 0.001 {
			t.Errorf("halfToFloat(0x%04X) = %v, want %v", c.h, got, c.want)
		}
	}
}

func TestSDRWhiteScale(t *testing.T) {
	cases := []struct {
		level uint32
		want  float32
	}{
		{0, 1}, // indisponível: fallback 80 nits
		{1000, 1}, {1500, 1.5}, {2000, 2}, {2400, 2.4}, {3000, 3},
	}
	for _, c := range cases {
		if got := sdrWhiteScale(c.level); math.Abs(float64(got-c.want)) > 1e-6 {
			t.Errorf("sdrWhiteScale(%d) = %v, want %v", c.level, got, c.want)
		}
	}
}

func TestCompressHighlight(t *testing.T) {
	const peak float32 = 4
	if got := compressHighlight(hdrToneKnee, peak); got != hdrToneKnee {
		t.Fatalf("knee deve ser contínuo: %v", got)
	}
	if got := compressHighlight(peak, peak); got != 1 {
		t.Fatalf("peak deve mapear para 1: %v", got)
	}
	if got := compressHighlight(peak*2, peak); got != 1 {
		t.Fatalf("acima do peak deve permanecer 1: %v", got)
	}
	if got := compressHighlight(0.5, peak); got != 0.5 {
		t.Fatalf("abaixo do knee deve ser identidade: %v", got)
	}
	prev := float32(0)
	for i := 0; i <= 1000; i++ {
		x := float32(i) * peak / 1000
		y := compressHighlight(x, peak)
		if y < prev-1e-6 {
			t.Fatalf("compressHighlight não é monotônico: x=%v y=%v prev=%v", x, y, prev)
		}
		if y < 0 || y > 1 {
			t.Fatalf("compressHighlight fora de [0,1]: x=%v y=%v", x, y)
		}
		prev = y
	}
	// C1 na junção: pequeno delta em torno do knee produz pequeno delta na saída.
	d := compressHighlight(hdrToneKnee+0.001, peak) - compressHighlight(hdrToneKnee-0.001, peak)
	if d < 0 || d > 0.005 {
		t.Fatalf("descontinuidade no knee: delta=%v", d)
	}
}

// float32ToHalfBits auxilia os testes (valores normais; arredonda para o
// half mais próximo). Não faz parte da implementação.
func float32ToHalfBits(v float32) uint16 {
	bits := math.Float32bits(v)
	sign := uint16((bits >> 16) & 0x8000)
	exp := int((bits>>23)&0xff) - 127
	mant := bits & 0x7fffff
	if exp == 128 {
		if mant != 0 {
			return sign | 0x7e00
		}
		return sign | 0x7c00
	}
	if exp > 15 {
		return sign | 0x7c00
	}
	if exp < -14 {
		return sign
	}
	m := (mant + 0x1000) >> 13
	if m == 0x400 {
		exp++
		m = 0
	}
	if exp > 15 {
		return sign | 0x7c00
	}
	return sign | uint16(exp+15)<<10 | uint16(m)
}

func srgbCodeToLinear(code int) float32 {
	s := float32(code) / 255
	if s <= 0.04045 {
		return s / 12.92
	}
	return float32(math.Pow(float64((s+0.055)/1.055), 2.4))
}

func putHalfRGBA(data []byte, off int, r, g, b float32) {
	for i, v := range [3]float32{r, g, b} {
		h := float32ToHalfBits(v)
		data[off+i*2] = byte(h)
		data[off+i*2+1] = byte(h >> 8)
	}
	data[off+6], data[off+7] = 0, 0x3c // alpha 1.0
}

func TestLinearToSRGBByte(t *testing.T) {
	cases := []struct {
		in   float32
		want byte
	}{
		{0, 0},
		{1.0, 255},
		{0.5, 187}, // ~0.5 linear → ~0.735 sRGB → 187
		{0.25, 137},
	}
	for _, c := range cases {
		got := linearToSRGBByte(c.in)
		if got != c.want {
			t.Errorf("linearToSRGBByte(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestToneMapHDRToSDRRestoresSDRWithWhiteLevel(t *testing.T) {
	// Um pixel SDR sRGB N no DWM HDR vira linear(N) × (SDRWhiteLevel/1000) em
	// scRGB. O tone map precisa devolvê-lo como N (erro de quantização ≤ 1).
	for _, level := range []uint32{1000, 1500, 1850, 2000, 2400, 3000} {
		scale := float32(level) / 1000
		const w = 256
		data := make([]byte, w*8)
		for i := 0; i < w; i++ {
			v := srgbCodeToLinear(i) * scale
			putHalfRGBA(data, i*8, v, v, v)
		}
		frame := &Frame{
			Data: data, Width: w, Height: 1, Stride: w * 8,
			ColorSpace: DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709, SDRWhiteLevel: level,
		}
		out := ToneMapHDRToSDR(frame)
		for i := 0; i < w; i++ {
			got := int(out.Data[i*4+2]) // R em BGRA
			if diff := got - i; diff < -1 || diff > 1 {
				t.Fatalf("level=%d código sRGB %d → %d (diff %d)", level, i, got, diff)
			}
			if out.Data[i*4] != out.Data[i*4+2] || out.Data[i*4+1] != out.Data[i*4+2] {
				t.Fatalf("cinza deveria ficar cinza: level=%d i=%d %v", level, i, out.Data[i*4:i*4+4])
			}
			if out.Data[i*4+3] != 255 {
				t.Fatalf("alpha deveria ser 255 (nível %d i=%d): %d", level, i, out.Data[i*4+3])
			}
		}
	}
}

func TestToneMapHDRToSDRCompressesHighlights(t *testing.T) {
	const w = 3
	data := make([]byte, w*8)
	putHalfRGBA(data, 0, 0.75, 0.75, 0.75) // knee: preservado
	putHalfRGBA(data, 8, 1, 1, 1)          // branco SDR, comprimido quando há HDR
	putHalfRGBA(data, 16, 4, 2, 1)         // pico 4; deve preservar o matiz
	frame := &Frame{Data: data, Width: w, Height: 1, Stride: w * 8, ColorSpace: DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709}
	out := ToneMapHDRToSDR(frame)

	if got, want := out.Data[2], linearToSRGBByte(0.75); got != want {
		t.Fatalf("pixel no knee: %d, esperado %d", got, want)
	}
	wantWhite := linearToSRGBByte(compressHighlight(1, 4))
	if got := out.Data[6]; got != wantWhite {
		t.Fatalf("branco SDR comprimido: %d, esperado %d", got, wantWhite)
	}
	if out.Data[6] >= 255 {
		t.Fatalf("branco SDR com HDR deveria reservar headroom (ficou 255)")
	}
	// Pixel 3 (4,2,1): escala global 1/4 → (1, 0.5, 0.25). Matiz preservado.
	if got, want := out.Data[8], linearToSRGBByte(0.25); got != want {
		t.Fatalf("canal B do destaque: %d, esperado %d", got, want)
	}
	if got, want := out.Data[9], linearToSRGBByte(0.5); got != want {
		t.Fatalf("canal G do destaque: %d, esperado %d", got, want)
	}
	if got := out.Data[10]; got != 255 {
		t.Fatalf("canal R no pico deveria ser 255, foi %d", got)
	}
	if got := maxChannel3(0.75, 0.75, 0.75); got != 0.75 {
		t.Fatalf("maxChannel3 = %v", got)
	}
}

func TestToneMapHDRToSDRNonFinite(t *testing.T) {
	const w = 3
	data := make([]byte, w*8)
	// pixel 0: NaN em todos os canais → preto, sem pânico
	for i := 0; i < 6; i++ {
		data[i] = 0x00
	}
	data[1], data[3], data[5] = 0x7e, 0x7e, 0x7e // 0x7e00 (NaN)
	// pixel 1: +Inf → branco
	for i := 0; i < 3; i++ {
		h := uint16(0x7c00)
		data[8+i*2] = byte(h)
		data[8+i*2+1] = byte(h >> 8)
	}
	// pixel 2: valores negativos (fora do gamut sRGB) → preto
	putHalfRGBA(data, 16, -1, -1, -1)
	frame := &Frame{Data: data, Width: w, Height: 1, Stride: w * 8, ColorSpace: DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709}
	out := ToneMapHDRToSDR(frame)
	for i := 0; i < 3; i++ {
		if out.Data[i] != 0 {
			t.Fatalf("NaN deveria virar preto; canal %d = %d", i, out.Data[i])
		}
		if out.Data[4+i] != 255 {
			t.Fatalf("Inf deveria virar branco; canal %d = %d", i, out.Data[4+i])
		}
		if out.Data[8+i] != 0 {
			t.Fatalf("negativo deveria virar preto; canal %d = %d", i, out.Data[8+i])
		}
	}
}

func TestIsHDRColorSpace(t *testing.T) {
	if !isHDRColorSpace(DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709) {
		t.Error("scRGB deveria ser HDR")
	}
	if !isHDRColorSpace(DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020) {
		t.Error("HDR10 deveria ser HDR")
	}
	if isHDRColorSpace(DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709) {
		t.Error("SDR não deveria ser HDR")
	}
}

func TestSwapRB_BGRA(t *testing.T) {
	// RGBA (R,G,B,A) → BGRA (B,G,R,A). Verde (#00FF00) permanece intacto;
	// vermelho (#FF0000) e azul (#0000FF) trocam entre si — reproduz o bug.
	cases := []struct {
		name string
		in   []byte
		want []byte
	}{
		{"vermelho pra azul", []byte{0xFF, 0x00, 0x00, 0xFF}, []byte{0x00, 0x00, 0xFF, 0xFF}},
		{"azul pra vermelho", []byte{0x00, 0x00, 0xFF, 0xFF}, []byte{0xFF, 0x00, 0x00, 0xFF}},
		{"verde permanece", []byte{0x00, 0xFF, 0x00, 0xFF}, []byte{0x00, 0xFF, 0x00, 0xFF}},
		{"grayscale invariante", []byte{0x80, 0x80, 0x80, 0xAA}, []byte{0x80, 0x80, 0x80, 0xAA}},
		{"multi pixel", []byte{0xFF, 0x00, 0x00, 0xFF, 0x00, 0xFF, 0x00, 0xFF},
			[]byte{0x00, 0x00, 0xFF, 0xFF, 0x00, 0xFF, 0x00, 0xFF}},
	}
	for _, c := range cases {
		buf := append([]byte(nil), c.in...)
		swapRB_BGRA(buf)
		if string(buf) != string(c.want) {
			t.Errorf("%s: swapRB_BGRA(%v) = %v, want %v", c.name, c.in, buf, c.want)
		}
		// Idempotência: aplicar de novo deve restaurar o original.
		swapRB_BGRA(buf)
		if string(buf) != string(c.in) {
			t.Errorf("%s: segunda chamada não é idempotente: %v", c.name, buf)
		}
	}

	// Buffer vazio e buffer com tamanho não-múltiplo de 4 não devem causar
	// panic (path de fallback byte-a-byte).
	for _, edge := range [][]byte{nil, {}, {0xFF}, {0xFF, 0x00}} {
		swapRB_BGRA(edge) // só garante que não panica
	}
}
