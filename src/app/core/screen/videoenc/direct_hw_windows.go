//go:build windows

package videoenc

import (
	"fmt"
	"sync"
	"syscall"
)

func init() {
	directHWFactory = newDirectHWEncoder
}

// DirectVendorAvailability indica quais SDKs diretos de GPU estão presentes no host.
type DirectVendorAvailability struct {
	NVENC bool
	AMF   bool
	QSV   bool
}

var (
	directProbeOnce sync.Once
	directAvail     DirectVendorAvailability
)

// ProbeDirectVendorBackends verifica a presença das DLLs nativas de NVENC, AMD AMF e Intel QSV/oneVPL.
func ProbeDirectVendorBackends() DirectVendorAvailability {
	directProbeOnce.Do(func() {
		directAvail = DirectVendorAvailability{
			NVENC: probeDLL("nvEncodeAPI64.dll"),
			AMF:   probeDLL("amfrt64.dll"),
			QSV:   probeDLL("libvpl.dll") || probeDLL("libmfxhw64.dll"),
		}
	})
	return directAvail
}

func probeDLL(name string) bool {
	h, err := syscall.LoadLibrary(name)
	if err != nil || h == 0 {
		return false
	}
	_ = syscall.FreeLibrary(h)
	return true
}

func newDirectHWEncoder(cfg Config) (VideoEncoder, error) {
	avail := ProbeDirectVendorBackends()
	if avail.NVENC {
		if enc, err := newNVENCEncoder(cfg); err == nil && enc != nil {
			return enc, nil
		}
	}
	if avail.AMF {
		if enc, err := newAMFEncoder(cfg); err == nil && enc != nil {
			return enc, nil
		}
	}
	if avail.QSV {
		if enc, err := newQSVEncoder(cfg); err == nil && enc != nil {
			return enc, nil
		}
	}
	return nil, fmt.Errorf("nenhum backend HW direto inicializado (nvenc=%v amf=%v qsv=%v)", avail.NVENC, avail.AMF, avail.QSV)
}
