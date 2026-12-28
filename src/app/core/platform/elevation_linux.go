//go:build linux

package platform

import (
	"fmt"
	"os"
)

// IntegrityLevel representa o nível de privilégio do processo.
type IntegrityLevel string

const (
	IntegrityUntrusted IntegrityLevel = "Untrusted"
	IntegrityLow       IntegrityLevel = "Low"
	IntegrityMedium    IntegrityLevel = "Medium"
	IntegrityHigh      IntegrityLevel = "High"
	IntegritySystem    IntegrityLevel = "System"
	IntegrityUnknown   IntegrityLevel = "Unknown"
)

// IsRunningElevated retorna true quando o processo roda como root (euid == 0).
func IsRunningElevated() bool {
	return os.Geteuid() == 0
}

// ProcessIntegrityLevel retorna System para root e Medium para usuários comuns.
func ProcessIntegrityLevel() IntegrityLevel {
	if os.Geteuid() == 0 {
		return IntegritySystem
	}
	return IntegrityMedium
}

// IntegritySupportsUipiInjection é específico de UIPI Windows.
func IntegritySupportsUipiInjection(level IntegrityLevel) bool {
	return level == IntegrityHigh || level == IntegritySystem
}

// ElevationReport descreve o contexto de privilégio POSIX para logs e diagnóstico.
func ElevationReport() string {
	return fmt.Sprintf("elevated=%t euid=%d integrity=%s", IsRunningElevated(), os.Geteuid(), ProcessIntegrityLevel())
}
