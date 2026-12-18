//go:build windows

package videoenc

import (
	"fmt"
	"syscall"
)

// newQSVEncoder sonda Intel oneVPL (libvpl.dll) ou Media SDK (libmfxhw64.dll).
func newQSVEncoder(cfg Config) (VideoEncoder, error) {
	for _, dll := range []string{"libvpl.dll", "libmfxhw64.dll"} {
		h, err := syscall.LoadLibrary(dll)
		if err == nil && h != 0 {
			_ = syscall.FreeLibrary(h)
			return nil, fmt.Errorf("qsv (%s) delegado ao mf-hw-qsv", dll)
		}
	}
	return nil, fmt.Errorf("runtime Intel QSV/oneVPL indisponível")
}
