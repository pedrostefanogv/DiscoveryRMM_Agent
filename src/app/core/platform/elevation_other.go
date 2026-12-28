//go:build !windows && !linux

package platform

import (
	"fmt"
	"os"
)

type IntegrityLevel string

const (
	IntegrityUntrusted IntegrityLevel = "Untrusted"
	IntegrityLow       IntegrityLevel = "Low"
	IntegrityMedium    IntegrityLevel = "Medium"
	IntegrityHigh      IntegrityLevel = "High"
	IntegritySystem    IntegrityLevel = "System"
	IntegrityUnknown   IntegrityLevel = "Unknown"
)

func IsRunningElevated() bool {
	return os.Geteuid() == 0
}

func ProcessIntegrityLevel() IntegrityLevel {
	if os.Geteuid() == 0 {
		return IntegritySystem
	}
	return IntegrityMedium
}

func IntegritySupportsUipiInjection(level IntegrityLevel) bool {
	return level == IntegrityHigh || level == IntegritySystem
}

func ElevationReport() string {
	return fmt.Sprintf("elevated=%t euid=%d integrity=%s", IsRunningElevated(), os.Geteuid(), ProcessIntegrityLevel())
}
