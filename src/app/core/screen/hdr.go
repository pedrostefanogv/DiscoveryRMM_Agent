//go:build windows

package screen

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// ── HDR / Advanced Color ──
//
// Detecção de Advanced Color (HDR) via IDXGIOutput6::GetDesc1 e tone mapping
// HDR→SDR (scRGB → sRGB 8-bit) para captura de tela remota.
//
// Em telas HDR, o Windows usa Advanced Color e o desktop DXGI pode entregar o
// frame em scRGB (R16G16B16A16_FLOAT) ou HDR10 (R10G10B10A2). Se capturarmos
// direto em 8-bit SDR, o driver faz um clamp simples (sem tone mapping) e o
// conteúdo HDR fica lavado/desbotado. Aqui detectamos o color space e, quando
// HDR, capturamos em scRGB float e aplicamos tone mapping para SDR 8-bit.

// GUID do IDXGIOutput6.
var IID_IDXGIOutput6 = windowsGUID{0x068346e8, 0xaaec, 0x4b84, [8]byte{0xad, 0xd7, 0x13, 0x7f, 0x51, 0x3f, 0x77, 0x01}}

// DXGI_COLOR_SPACE_TYPE (valores oficiais dxgi1_4.h / dxgi1_6.h).
const (
	DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709                       = 0
	DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709                       = 1 // scRGB (HDR)
	DXGI_COLOR_SPACE_RGB_STUDIO_G22_NONE_P709                     = 2
	DXGI_COLOR_SPACE_RGB_STUDIO_G22_NONE_P2020                    = 3
	DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020                    = 6 // HDR10 (PQ)
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_LEFT_P2020                = 7
	DXGI_COLOR_SPACE_RGB_STUDIO_G2084_NONE_P2020                  = 8 // HDR10 (PQ studio)
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G22_LEFT_P709                   = 9
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G22_LEFT_P2020                  = 10
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G22_TOPLEFT_P2020               = 11
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_TOPLEFT_P2020             = 12
	DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P2020                      = 13 // Wide gamut (P2020)
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_LEFT_P2020_FIXED_POINT    = 14
	DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020_FIXED_POINT        = 15
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G22_TOPLEFT_P2020_FIXED_POINT   = 16
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_TOPLEFT_P2020_FIXED_POINT = 17
	DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P2020_FIXED_POINT          = 18
	DXGI_COLOR_SPACE_YCBCR_STUDIO_G22_NONE_P2020_FIXED_POINT      = 19
	// NOTA: o SDK oficial repete os nomes *_FIXED_POINT com valores 20-22
	// (quirk do DXGI_COLOR_SPACE_TYPE). Em Go não podemos ter nomes duplicados,
	// então omitimos os valores 20-22 (não usados na detecção de HDR).
	DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709_FIXED_POINT = 23 // scRGB fixed-point (HDR)
	DXGI_COLOR_SPACE_CUSTOM                             = 0xFFFFFFFF
)

// DXGI_FORMAT_R16G16B16A16_FLOAT (scRGB) — 8 bytes/pixel (4 × half-float).
const DXGI_FORMAT_R16G16B16A16_FLOAT = 10

// VTable slot: IDXGIOutput6::GetDesc1 (após IDXGIOutput5::DuplicateOutput1).
const slotOutput6GetDesc1 = 27

// DXGI_OUTPUT_DESC1 (layout x64 verificado contra dxgi1_6.h).
type dxgiOutputDesc1 struct {
	DeviceName            [32]uint16
	DesktopCoordinates    rect
	AttachedToDesktop     int32
	Rotation              uint32
	Monitor               syscall.Handle
	BitsPerColor          uint32
	ColorSpace            uint32
	RedPrimary            [2]float32
	GreenPrimary          [2]float32
	BluePrimary           [2]float32
	WhitePoint            [2]float32
	MinLuminance          float32
	MaxLuminance          float32
	MaxFullFrameLuminance float32
}

// AdvancedColorInfo descreve o estado de Advanced Color/HDR de um monitor.
type AdvancedColorInfo struct {
	Supported             bool
	IsHDR                 bool
	ColorSpace            uint32
	ColorSpaceName        string
	BitsPerColor          uint32
	MaxLuminance          float64
	MinLuminance          float64
	MaxFullFrameLuminance float64

	// SDRWhiteLevel é o valor cru de DISPLAYCONFIG_SDR_WHITE_LEVEL: multiplicador
	// do branco SDR em relação aos 80 nits nominais do scRGB, vezes 1000
	// (2000 = 160 nits = scRGB 2.0). Zero = indisponível; usar 80 nits.
	SDRWhiteLevel uint32
}

func colorSpaceName(cs uint32) string {
	switch cs {
	case DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709:
		return "SDR (sRGB)"
	case DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709:
		return "scRGB (HDR)"
	case DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020:
		return "HDR10 (PQ)"
	case DXGI_COLOR_SPACE_RGB_STUDIO_G2084_NONE_P2020:
		return "HDR10 (PQ studio)"
	case DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P2020:
		return "Wide gamut (P2020)"
	case DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709_FIXED_POINT:
		return "scRGB fixed-point (HDR)"
	default:
		return fmt.Sprintf("ColorSpace %d", cs)
	}
}

func isHDRColorSpace(cs uint32) bool {
	switch cs {
	case DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709,
		DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020,
		DXGI_COLOR_SPACE_RGB_STUDIO_G2084_NONE_P2020,
		DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_LEFT_P2020,
		DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_TOPLEFT_P2020,
		DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_LEFT_P2020_FIXED_POINT,
		DXGI_COLOR_SPACE_YCBCR_STUDIO_G2084_TOPLEFT_P2020_FIXED_POINT,
		DXGI_COLOR_SPACE_RGB_FULL_G2084_NONE_P2020_FIXED_POINT,
		DXGI_COLOR_SPACE_RGB_FULL_G10_NONE_P709_FIXED_POINT:
		return true
	}
	return false
}

// DetectAdvancedColor consulta IDXGIOutput6::GetDesc1 para detectar
// Advanced Color / HDR no monitor especificado (0 = primário).
// Retorna um AdvancedColorInfo mesmo quando o monitor não é HDR ou quando
// IDXGIOutput6 não está disponível (Windows antigo) — nesses casos IsHDR=false.
func DetectAdvancedColor(monitorIndex int) (*AdvancedColorInfo, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var factory unsafe.Pointer
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&IID_IDXGIFactory1)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if hr != 0 || factory == nil {
		return nil, fmt.Errorf("CreateDXGIFactory1: HRESULT 0x%X", uint64(hr))
	}
	defer comRelease(factory)

	if monitorIndex < 0 {
		monitorIndex = 0
	}

	// Itera todos os adaptadores DXGI (notebooks híbridos / multi-GPU) seguindo
	// a mesma ordem de enumeração do NewDXGICapturer até encontrar monitorIndex.
	var output unsafe.Pointer
	globalIdx := 0
	for adapterIdx := uintptr(0); ; adapterIdx++ {
		var adapter unsafe.Pointer
		hr, _, _ = comCall(factory, slotFactoryEnumAdapters1, adapterIdx, uintptr(unsafe.Pointer(&adapter)))
		if hr != 0 || adapter == nil {
			break
		}
		for outIdx := uintptr(0); ; outIdx++ {
			var cand unsafe.Pointer
			ohr, _, _ := comCall(adapter, slotAdapterEnumOutputs, outIdx, uintptr(unsafe.Pointer(&cand)))
			if ohr != 0 || cand == nil {
				break
			}
			if globalIdx == monitorIndex {
				output = cand
				break
			}
			comRelease(cand)
			globalIdx++
		}
		comRelease(adapter)
		if output != nil {
			break
		}
	}
	if output == nil {
		return nil, fmt.Errorf("EnumOutputs(%d): monitor nao encontrado nos adaptadores DXGI", monitorIndex)
	}
	defer comRelease(output)

	var output6 unsafe.Pointer
	hr, _, _ = comCall(output, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IDXGIOutput6)), uintptr(unsafe.Pointer(&output6)))
	if hr != 0 || output6 == nil {
		// IDXGIOutput6 indisponível (Windows < 10 ou driver antigo) — sem HDR.
		return &AdvancedColorInfo{Supported: false, IsHDR: false, ColorSpaceName: "nao suportado"}, nil
	}
	defer comRelease(output6)

	var desc dxgiOutputDesc1
	hr, _, _ = comCall(output6, slotOutput6GetDesc1, uintptr(unsafe.Pointer(&desc)))
	if hr != 0 {
		return &AdvancedColorInfo{Supported: false, IsHDR: false, ColorSpaceName: "GetDesc1 falhou"}, nil
	}

	info := &AdvancedColorInfo{
		Supported:             true,
		ColorSpace:            desc.ColorSpace,
		ColorSpaceName:        colorSpaceName(desc.ColorSpace),
		BitsPerColor:          desc.BitsPerColor,
		MaxLuminance:          float64(desc.MaxLuminance),
		MinLuminance:          float64(desc.MinLuminance),
		MaxFullFrameLuminance: float64(desc.MaxFullFrameLuminance),
	}
	info.IsHDR = isHDRColorSpace(desc.ColorSpace)
	if info.IsHDR {
		// O DWM compõe conteúdo SDR no nível de brilho escolhido pelo usuário.
		// Sem normalizar por ele, sRGB branco chega como 2.0 em vez de 1.0 e o
		// tone mapping clareia/lava toda a imagem.
		info.SDRWhiteLevel = querySDRWhiteLevel(syscall.UTF16ToString(desc.DeviceName[:]))
	}
	return info, nil
}

// ── Tone mapping HDR→SDR ──

// hdrToneKnee é o ponto (em luz linear já normalizada pelo branco SDR) onde
// começa a compressão de destaques. Abaixo dele o conteúdo SDR fica 1:1.
const hdrToneKnee = 0.75

// O half-float não representa todos os níveis de branco exatamente (ex.: 2400 →
// 2.40039/2.4 = 1.00016). Esse resíduo não é HDR: só ativa o ombro acima de
// 0.05% do branco SDR.
const hdrHighlightThreshold = 1.0005

// sdrWhiteScale converte o valor cru de DISPLAYCONFIG_SDR_WHITE_LEVEL para o
// multiplicador scRGB do branco SDR. A API devolve um multiplicador de 80 nits
// vezes 1000 (1000 = 80 nits; 2000 = 160 nits = scRGB 2.0). Sem valor (0),
// assume 80 nits (scRGB 1.0), o fallback seguro.
func sdrWhiteScale(level uint32) float32 {
	if level == 0 {
		return 1
	}
	return float32(level) / 1000
}

// halfToFloat converte um half-float (IEEE 754 binary16) para float32.
func halfToFloat(h uint16) float32 {
	sign := uint32(h>>15) & 1
	exp := uint32(h>>10) & 0x1F
	mant := uint32(h) & 0x3FF
	var bits uint32
	switch {
	case exp == 0:
		if mant == 0 {
			bits = sign << 31
		} else {
			// subnormal
			e := uint32(127 - 15 + 1)
			for mant&0x400 == 0 {
				mant <<= 1
				e--
			}
			mant &= 0x3FF
			bits = sign<<31 | e<<23 | mant<<13
		}
	case exp == 0x1F:
		bits = sign<<31 | 0xFF<<23 | mant<<13 // inf/nan
	default:
		bits = sign<<31 | (exp+127-15)<<23 | mant<<13
	}
	return math.Float32frombits(bits)
}

// A conversão half→float é o custo dominante do tone mapping (3 por pixel).
// A tabela de 65536 entradas (256 KiB) evita aritmética de bits por canal.
var (
	halfToFloatLUTOnce sync.Once
	halfToFloatLUT     [65536]float32
)

func initHalfToFloatLUT() {
	for i := 0; i < 65536; i++ {
		halfToFloatLUT[i] = halfToFloat(uint16(i))
	}
}

// compressHighlight é o ombro dos destaques: até hdrToneKnee o valor fica
// intacto; de hdrToneKnee a peak, comprime de forma monotônica, com derivada 1
// na junção (C1), até 1.0 (Reinhard estendido com ponto branco em peak).
func compressHighlight(x, peak float32) float32 {
	if x <= hdrToneKnee {
		return x
	}
	if x >= peak {
		return 1
	}
	headroom := float32(1 - hdrToneKnee)
	a := (x - hdrToneKnee) / headroom
	aPeak := (peak - hdrToneKnee) / headroom
	return hdrToneKnee + headroom*(a*(1+a/(aPeak*aPeak))/(1+a))
}

func maxChannel3(r, g, b float32) float32 {
	m := float32(0) // NaN não entra: comparação falsa
	if r > m {
		m = r
	}
	if g > m {
		m = g
	}
	if b > m {
		m = b
	}
	return m
}

// linearToSRGB aplica a curva de codificação sRGB (gamma 2.2).
func linearToSRGB(c float32) float32 {
	if c <= 0.0031308 {
		return 12.92 * c
	}
	return 1.055*float32(math.Pow(float64(c), 1.0/2.4)) - 0.055
}

func clampByte(v float32) byte {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 255
	}
	return byte(v*255 + 0.5)
}

// LUT de gamma sRGB (evita math.Pow por pixel — performance em tempo real).
var (
	srgbLUTOnce sync.Once
	srgbLUT     [4096]byte
)

func initSRGBLUT() {
	for i := 0; i < 4096; i++ {
		v := float32(i) / 4095.0
		srgbLUT[i] = clampByte(linearToSRGB(v))
	}
}

func linearToSRGBByte(v float32) byte {
	if !(v > 0) { // também pega NaN
		return 0
	}
	if v >= 1 {
		return 255
	}
	srgbLUTOnce.Do(initSRGBLUT)
	return srgbLUT[int(v*4095)]
}

// ToneMapHDRToSDR converte um frame scRGB (R16G16B16A16_FLOAT, 8 bytes/pixel)
// para SDR 8-bit BGRA com tone mapping. Retorna um novo Frame; o original
// não é alterado. O frame de entrada deve ter Stride = Width*8.
//
// O scRGB do Windows tem branco nominal de 80 nits (1.0), mas o DWM compõe
// conteúdo SDR no nível configurado em "Brilho do conteúdo SDR"
// (DISPLAYCONFIG_SDR_WHITE_LEVEL): com 160 nits, um #FFFFFF SDR chega como 2.0.
// Normalizar por frame.SDRWhiteLevel (÷ 1000) restaura o SDR 1:1. Se a
// consulta falhou, SDRWhiteLevel==0 ⇒ 80 nits (escala 1.0).
//
// Depois da normalização, se a cena tem conteúdo acima do branco SDR (peak>1),
// um ombro comprime por max(R,G,B) — preserva o matiz. Sem HDR na cena
// (peak<=1), a conversão é somente a OETF sRGB.
func ToneMapHDRToSDR(frame *Frame) *Frame {
	if frame == nil {
		return nil
	}
	w, h, stride := frame.Width, frame.Height, frame.Stride
	if w <= 0 || h <= 0 || stride < w*8 || len(frame.Data) < stride*h {
		return frame
	}
	halfToFloatLUTOnce.Do(initHalfToFloatLUT)
	srgbLUTOnce.Do(initSRGBLUT)
	invWhite := 1 / sdrWhiteScale(frame.SDRWhiteLevel)
	src := frame.Data

	workers := runtime.NumCPU()
	if workers > 4 {
		workers = 4
	}
	if workers < 1 || h < 240 {
		workers = 1
	}

	// Passada 1 (paralela por faixas): pico normalizado da cena.
	peak := float32(0)
	if workers == 1 {
		for y := 0; y < h; y++ {
			row := y * stride
			for x := 0; x < w; x++ {
				off := row + x*8
				r := halfToFloatLUT[uint16(src[off])|uint16(src[off+1])<<8] * invWhite
				g := halfToFloatLUT[uint16(src[off+2])|uint16(src[off+3])<<8] * invWhite
				b := halfToFloatLUT[uint16(src[off+4])|uint16(src[off+5])<<8] * invWhite
				if m := maxChannel3(r, g, b); m > peak {
					peak = m
				}
			}
		}
	} else {
		peaks := make([]float32, workers)
		var wg sync.WaitGroup
		rowsPer := (h + workers - 1) / workers
		for wi := 0; wi < workers; wi++ {
			y0 := wi * rowsPer
			if y0 >= h {
				break
			}
			y1 := y0 + rowsPer
			if y1 > h {
				y1 = h
			}
			wg.Add(1)
			go func(idx, start, end int) {
				defer wg.Done()
				localPeak := float32(0)
				for y := start; y < end; y++ {
					row := y * stride
					for x := 0; x < w; x++ {
						off := row + x*8
						r := halfToFloatLUT[uint16(src[off])|uint16(src[off+1])<<8] * invWhite
						g := halfToFloatLUT[uint16(src[off+2])|uint16(src[off+3])<<8] * invWhite
						b := halfToFloatLUT[uint16(src[off+4])|uint16(src[off+5])<<8] * invWhite
						if m := maxChannel3(r, g, b); m > localPeak {
							localPeak = m
						}
					}
				}
				peaks[idx] = localPeak
			}(wi, y0, y1)
		}
		wg.Wait()
		for _, p := range peaks {
			if p > peak {
				peak = p
			}
		}
	}

	out := GetPooledFrame(w, h, w*4)
	out.OriginX = frame.OriginX
	out.OriginY = frame.OriginY
	out.SDRWhiteLevel = frame.SDRWhiteLevel
	dst := out.Data
	compress := peak > hdrHighlightThreshold

	toneRows := func(start, end int) {
		for y := start; y < end; y++ {
			rowSrc := y * stride
			rowDst := y * w * 4
			for x := 0; x < w; x++ {
				off := rowSrc + x*8
				r := halfToFloatLUT[uint16(src[off])|uint16(src[off+1])<<8] * invWhite
				g := halfToFloatLUT[uint16(src[off+2])|uint16(src[off+3])<<8] * invWhite
				b := halfToFloatLUT[uint16(src[off+4])|uint16(src[off+5])<<8] * invWhite

				if compress {
					m := maxChannel3(r, g, b)
					if m > hdrToneKnee {
						if math.IsInf(float64(m), 1) {
							r, g, b = 1, 1, 1
						} else {
							scale := compressHighlight(m, peak) / m
							r *= scale
							g *= scale
							b *= scale
						}
					}
				}

				do := rowDst + x*4
				dst[do] = linearToSRGBByte(b)
				dst[do+1] = linearToSRGBByte(g)
				dst[do+2] = linearToSRGBByte(r)
				dst[do+3] = 0xff
			}
		}
	}

	if workers == 1 {
		toneRows(0, h)
	} else {
		var wg sync.WaitGroup
		rowsPer := (h + workers - 1) / workers
		for wi := 0; wi < workers; wi++ {
			y0 := wi * rowsPer
			if y0 >= h {
				break
			}
			y1 := y0 + rowsPer
			if y1 > h {
				y1 = h
			}
			wg.Add(1)
			go func(start, end int) {
				defer wg.Done()
				toneRows(start, end)
			}(y0, y1)
		}
		wg.Wait()
	}
	return out
}
