package p2p

import (
	"os"
	"strings"

	"discovery/app/core/netcost"
)

// isMeteredNetworkDeferred informa se o P2P deve evitar tráfego WAN/seeding
// por estar em uma rede limitada (respeitando política e env override).
func (c *Coordinator) isMeteredNetworkDeferred() (bool, string) {
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv("DISCOVERY_DEFER_METERED_DOWNLOADS"))); raw != "" {
		switch raw {
		case "0", "false", "no", "off":
			return false, ""
		case "1", "true", "yes", "on":
			metered, st := netcost.IsMetered()
			if !metered {
				return false, ""
			}
			return true, st.Reason
		}
	}
	if c != nil && c.deps != nil {
		cfg := c.deps.GetAgentConfiguration()
		if cfg.DeferDownloadsOnMeteredNetwork != nil && !*cfg.DeferDownloadsOnMeteredNetwork {
			return false, ""
		}
	}
	metered, st := netcost.IsMetered()
	if !metered {
		return false, ""
	}
	if strings.TrimSpace(st.Reason) == "" {
		return true, "rede limitada ativa"
	}
	return true, st.Reason
}
