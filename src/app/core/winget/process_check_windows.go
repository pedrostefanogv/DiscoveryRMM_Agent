//go:build windows

package winget

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// listRunningProcessNames enumerates active process executable names using the
// Win32 Toolhelp snapshot API (zero subprocess overhead).
func listRunningProcessNames() ([]string, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("snapshot de processos falhou: %w", err)
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, fmt.Errorf("Process32First falhou: %w", err)
	}

	names := make([]string, 0, 64)
	for {
		name := strings.TrimSpace(syscall.UTF16ToString(entry.ExeFile[:]))
		if name != "" {
			names = append(names, name)
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return names, nil
}
