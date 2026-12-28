//go:build wailsui

package app

import (
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func openLocalFolderInBrowser(dir string) error {
	if inst := application.Get(); inst != nil && inst.Browser != nil {
		return inst.Browser.OpenURL("file://" + dir)
	}
	return fmt.Errorf("navegador indisponível para abrir pasta")
}
