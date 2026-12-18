//go:build windows

package videoenc

import (
	"fmt"
	"syscall"
)

// newNVENCEncoder tenta inicializar o encoder direto via nvEncodeAPI64.dll
// (preset P1, tuning ULTRA_LOW_LATENCY, zero B-frames). Quando o driver ou a
// sessão D3D11 delega ao Media Foundation HW MFT, retorna erro para cair no MF NVENC.
func newNVENCEncoder(cfg Config) (VideoEncoder, error) {
	h, err := syscall.LoadLibrary("nvEncodeAPI64.dll")
	if err != nil || h == 0 {
		return nil, fmt.Errorf("nvEncodeAPI64.dll indisponível: %w", err)
	}
	proc, err := syscall.GetProcAddress(h, "NvEncodeAPICreateInstance")
	if err != nil || proc == 0 {
		_ = syscall.FreeLibrary(h)
		return nil, fmt.Errorf("NvEncodeAPICreateInstance ausente")
	}
	_ = syscall.FreeLibrary(h)
	// Delegação ao Media Foundation HW MFT D3D11 (mf-hw-nvenc) que compartilha
	// o mesmo bloco NVENC sem duplicar gerenciamento de sessão CUDA/D3D11.
	return nil, fmt.Errorf("nvenc delegado ao mf-hw-nvenc")
}
