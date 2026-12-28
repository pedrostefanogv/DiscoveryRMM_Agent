//go:build !windows

package fileserver

import (
	"os"
	"strings"
)

func isReparsePoint(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

func isHiddenAttribute(info os.FileInfo) bool {
	name := info.Name()
	return strings.HasPrefix(name, ".") && name != "." && name != ".."
}
