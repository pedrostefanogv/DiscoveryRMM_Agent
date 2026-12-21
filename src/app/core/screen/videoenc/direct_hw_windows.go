//go:build windows

package videoenc

import (
	"sync"

	"golang.org/x/sys/windows"
)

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

// ProbeDirectVendorBackends verifica a presença das DLLs nativas de NVENC, AMD AMF e Intel QSV/oneVPL
// exclusivamente em System32 (LOAD_LIBRARY_SEARCH_SYSTEM32) para evitar DLL Search Order Hijacking.
// Não é mais registrado no hot path de NewEncoder porque todos os vendors delegam para mf-hw-*.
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
	h, err := windows.LoadLibraryEx(name, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil || h == 0 {
		return false
	}
	_ = windows.FreeLibrary(h)
	return true
}
