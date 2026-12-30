//go:build windows

package inventory

import (
	"syscall"
	"unsafe"
)

// memoryStatusEx mirrors the Windows MEMORYSTATUSEX struct.
type memoryStatusEx struct {
	cbSize                  uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

// readWindowsMemoryStatusEx invokes GlobalMemoryStatusEx and returns the
// populated memoryStatusEx struct.
func readWindowsMemoryStatusEx() (memoryStatusEx, bool) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	globalMemoryStatusEx := kernel32.NewProc("GlobalMemoryStatusEx")

	var ms memoryStatusEx
	ms.cbSize = uint32(unsafe.Sizeof(ms))

	r, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 {
		return memoryStatusEx{}, false
	}
	return ms, true
}

// collectWindowsMemoryNative reads physical memory metrics from GlobalMemoryStatusEx.
func collectWindowsMemoryNative() (float64, float64, float64, bool) {
	ms, ok := readWindowsMemoryStatusEx()
	if !ok || ms.ullTotalPhys == 0 {
		return -1, -1, -1, false
	}

	totalBytes := float64(ms.ullTotalPhys)
	freeBytes := float64(ms.ullAvailPhys)
	usedBytes := totalBytes - freeBytes
	if usedBytes < 0 {
		usedBytes = 0
	}

	totalGB := totalBytes / (1024.0 * 1024.0 * 1024.0)
	usedGB := usedBytes / (1024.0 * 1024.0 * 1024.0)
	percent := (usedBytes * 100.0) / totalBytes

	return normalizeHeartbeatGigabytes(totalGB), normalizeHeartbeatGigabytes(usedGB), normalizeHeartbeatPercent(percent), true
}

// collectWindowsPageFileNative reads commit/pagefile usage (ullTotalPageFile /
// ullAvailPageFile) from GlobalMemoryStatusEx without altering the signature of
// collectWindowsMemoryNative. Returns (totalGB, usedGB, percent, ok).
func collectWindowsPageFileNative() (float64, float64, float64, bool) {
	ms, ok := readWindowsMemoryStatusEx()
	if !ok || ms.ullTotalPageFile == 0 {
		return -1, -1, -1, false
	}

	totalBytes := float64(ms.ullTotalPageFile)
	availBytes := float64(ms.ullAvailPageFile)
	if availBytes > totalBytes {
		availBytes = totalBytes
	}
	usedBytes := totalBytes - availBytes

	totalGB := totalBytes / (1024.0 * 1024.0 * 1024.0)
	usedGB := usedBytes / (1024.0 * 1024.0 * 1024.0)
	percent := (usedBytes * 100.0) / totalBytes

	return normalizeHeartbeatGigabytes(totalGB), normalizeHeartbeatGigabytes(usedGB), normalizeHeartbeatPercent(percent), true
}
