//go:build !windows

package windowsupdate

import (
	"sort"
	"strings"
)

const (
	policyScopeAU        = `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU`
	policyScopeWU        = `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`
	MaxUpdatesPerCommand = 50
)

func classify(_ []string) string {
	return ""
}

func truncate(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return strings.TrimSpace(s[:maxLen])
}

func sortReasons(reasons []string) {
	sort.Strings(reasons)
}
