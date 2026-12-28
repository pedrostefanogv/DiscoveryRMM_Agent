//go:build windows

package app

import (
	"os/exec"

	"discovery/app/core/processutil"
)

func openURLInBrowser(url string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	processutil.HideWindow(cmd)
	return cmd.Start()
}
