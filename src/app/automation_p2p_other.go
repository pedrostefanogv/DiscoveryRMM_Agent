//go:build !windows

package app

import "fmt"

// launchInstallerViaUAC não se aplica fora do Windows.
func launchInstallerViaUAC(_ string, _ []string) (string, error) {
	return "", fmt.Errorf("elevação UAC não suportada nesta plataforma")
}
