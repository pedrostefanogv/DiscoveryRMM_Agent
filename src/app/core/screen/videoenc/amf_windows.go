//go:build windows

package videoenc

import (
	"fmt"
	"syscall"
)

// newAMFEncoder sonda o runtime AMD Advanced Media Framework (amfrt64.dll)
// para codificação H.264/AV1 de baixa latência.
func newAMFEncoder(cfg Config) (VideoEncoder, error) {
	h, err := syscall.LoadLibrary("amfrt64.dll")
	if err != nil || h == 0 {
		return nil, fmt.Errorf("amfrt64.dll indisponível: %w", err)
	}
	proc, err := syscall.GetProcAddress(h, "AMFInit")
	if err != nil || proc == 0 {
		_ = syscall.FreeLibrary(h)
		return nil, fmt.Errorf("AMFInit ausente")
	}
	_ = syscall.FreeLibrary(h)
	return nil, fmt.Errorf("amf delegado ao mf-hw-amf")
}
