//go:build linux

// discovery-service — binário daemon headless Linux do Discovery RMM Agent.
// Executado pelo systemd (Type=notify, WatchdogSec=60s) em /usr/bin/discovery-agent.
// Não inicializa UI Wails, GTK nem WebView.
package main

import (
	"fmt"
	"log"
	"os"
	"strings"
	_ "time/tzdata"

	appkg "discovery/app"
	"discovery/app/core/buildinfo"
	"discovery/app/core/memlimit"
	"discovery/app/core/platform"
	"discovery/app/core/screen"
)

func hasArg(arg string) bool {
	for _, value := range os.Args[1:] {
		if strings.EqualFold(strings.TrimSpace(value), arg) {
			return true
		}
	}
	return false
}

func main() {
	if hasArg("--wayland-portal-worker") {
		os.Exit(screen.RunWaylandPortalWorker())
	}

	log.SetFlags(log.LstdFlags | log.LUTC)

	if hasArg("--version") || hasArg("-version") || hasArg("-v") {
		fmt.Printf("discovery-agent %s (%s) linux\n", appkg.Version, buildinfo.Revision())
		return
	}

	if hasArg("--health") {
		fmt.Printf("status=ok version=%s rev=%s dataDir=%s configDir=%s %s\n",
			appkg.Version, buildinfo.Revision(), platform.DataDir(), platform.ConfigDir(), platform.ElevationReport())
		return
	}

	if handled, exitCode := appkg.HandleEnrollmentActivation(os.Args[1:]); handled {
		os.Exit(exitCode)
	}

	if mib := memlimit.Apply(192); mib > 0 {
		log.Printf("[startup] teto de memória do runtime: %d MiB", mib)
	}

	appkg.RunServiceMode()
}
