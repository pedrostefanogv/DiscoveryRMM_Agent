//go:build windows

package fileserver

import (
	"os"
	"syscall"
)

func isReparsePoint(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || attrs == nil {
		return false
	}
	return attrs.FileAttributes&fileAttributeReparsePoint != 0
}

func isHiddenAttribute(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || attrs == nil {
		return false
	}
	return attrs.FileAttributes&fileAttributeHidden != 0
}
