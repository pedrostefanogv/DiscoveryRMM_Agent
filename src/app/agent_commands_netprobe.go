package app

import (
	"context"
	"fmt"
	"strings"
)

// isNetworkProbeDiscoverCommandType checks whether cmdType triggers a LAN
// network discovery scan on the active site probe.
func isNetworkProbeDiscoverCommandType(cmdType string) bool {
	switch strings.ToLower(strings.TrimSpace(cmdType)) {
	case "netprobe.discover", "networkprobe.discover", "network_discover":
		return true
	default:
		return false
	}
}

// handleNetworkProbeDiscoverCommand schedules a rate-limited LAN discovery
// scan on NetProbeMgr when enabled and holding the site's active lease.
func (a *App) handleNetworkProbeDiscoverCommand(parent context.Context, _ any) (bool, int, string, string) {
	if a == nil || a.NetProbeMgr == nil {
		return true, 2, "", "probe de rede desabilitado neste agente"
	}
	count, err := a.NetProbeMgr.TriggerDiscovery(parent)
	if err != nil {
		a.Logs.Append(fmt.Sprintf("[netprobe] discover falhou: %v", err))
		return true, 1, "", err.Error()
	}
	msg := fmt.Sprintf("descoberta concluida: %d candidato(s) encontrado(s)", count)
	a.Logs.Append("[netprobe] " + msg)
	return true, 0, msg, ""
}
