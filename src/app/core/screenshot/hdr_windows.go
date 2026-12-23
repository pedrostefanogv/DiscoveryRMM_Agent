//go:build windows

package screenshot

import (
	"os"

	"discovery/app/core/screen"
)

// selfPID é o PID do processo do agente (usado para marcar IsSelf).
func selfPID() int { return os.Getpid() }

// toneMapIfHDR aplica tone mapping quando o capturador devolveu float16
// (monitor HDR/Advanced Color). Fora do caminho DXGI o frame já é SDR e a
// função é no-op.
func toneMapIfHDR(f *screen.Frame) *screen.Frame {
	if f == nil || f.ColorSpace == 0 {
		return f
	}
	// O ColorSpace do output descreve o sinal do monitor (ex.: HDR10/PQ =
	// G2084_NONE_P2020), não a codificação dos bytes: com DuplicateOutput1 em
	// R16G16B16A16_FLOAT o desktop chega em scRGB linear (CCCS) tanto em HDR10
	// quanto em scRGB. A evidência do formato é o stride de 8 bytes/px.
	if f.Width <= 0 || f.Height <= 0 || f.Stride < f.Width*8 || len(f.Data) < f.Stride*f.Height {
		return f
	}
	return screen.ToneMapHDRToSDR(f)
}
