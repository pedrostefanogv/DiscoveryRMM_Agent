//go:build !wailsui

package app

import "fmt"

func openLocalFolderInBrowser(_ string) error {
	return fmt.Errorf("navegador indisponível no modo headless")
}
