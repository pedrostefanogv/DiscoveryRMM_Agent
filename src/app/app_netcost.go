package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"discovery/app/core/netcost"
)

const (
	envDeferMeteredDownloads = "DISCOVERY_DEFER_METERED_DOWNLOADS"
	netCostWatchInterval     = 20 * time.Second
)

// meteredNetworkDeferEnabled informa se o adiamento de downloads em rede
// limitada está ativo. Precedência: env var > AgentConfiguration > true (default).
func (a *App) meteredNetworkDeferEnabled() bool {
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv(envDeferMeteredDownloads))); raw != "" {
		switch raw {
		case "0", "false", "no", "off":
			return false
		case "1", "true", "yes", "on":
			return true
		}
	}
	if a == nil {
		return true
	}
	cfg := a.GetAgentConfiguration()
	if cfg.DeferDownloadsOnMeteredNetwork != nil {
		return *cfg.DeferDownloadsOnMeteredNetwork
	}
	return true
}

// currentNetworkCost devolve o último estado de custo de rede observado pelo
// watcher (ou lê sob demanda se o watcher ainda não iniciou).
func (a *App) currentNetworkCost() netcost.Status {
	if a != nil && a.netCostWatcher != nil {
		return a.netCostWatcher.Current()
	}
	st, _ := netcost.Read()
	return st
}

// shouldDeferForMeteredNetwork retorna true quando a política de economia em
// rede limitada está ativa e o Windows reporta conexão limitada.
func (a *App) shouldDeferForMeteredNetwork() (bool, netcost.Status) {
	st := a.currentNetworkCost()
	if !a.meteredNetworkDeferEnabled() {
		return false, st
	}
	if !st.Known || !st.Metered {
		return false, st
	}
	return true, st
}

// meteredNetworkCheckFn é o callback padrão injetado nos subsistemas do core.
func (a *App) meteredNetworkCheckFn() (bool, string) {
	deferNow, st := a.shouldDeferForMeteredNetwork()
	if !deferNow {
		return false, ""
	}
	if st.Reason != "" {
		return true, st.Reason
	}
	return true, "rede limitada ativa"
}

// startNetCostWatcher inicia o monitoramento contínuo de custo de rede no
// processo do serviço. Ao sair de rede limitada para ilimitada, acorda os
// subsistemas com trabalho adiado.
func (a *App) startNetCostWatcher(ctx context.Context) {
	if a == nil {
		return
	}
	if a.netCostWatcher == nil {
		a.netCostWatcher = netcost.NewWatcher(netCostWatchInterval)
	}
	w := a.netCostWatcher
	a.safeGo(func() {
		w.Run(ctx, func(prev, curr netcost.Status) {
			a.Logs.Append(fmt.Sprintf(
				"[netcost] transição de rede: metered=%t->%t tipo=%s severidade=%s motivo=%q",
				prev.Metered, curr.Metered, curr.CostType, curr.Severity, curr.Reason,
			))

			deferredCount := 0
			if a.AutomationSvc != nil {
				deferredCount = a.AutomationSvc.MeteredDeferredCount()
			}
			a.EmitEvent("agent:netcost", map[string]any{
				"networkMetered":       curr.Metered,
				"networkCostType":      curr.CostType,
				"networkCostSeverity":  curr.Severity,
				"networkCostReason":    curr.Reason,
				"meteredDeferredCount": deferredCount,
			})
			a.updateTrayTooltip()

			if prev.Metered && !curr.Metered {
				a.resumeMeteredDeferredWork()
			}
		})
	})
}

func (a *App) meteredDeferredCount() int {
	if a == nil {
		return 0
	}
	total := 0
	if a.AutomationSvc != nil {
		total += a.AutomationSvc.MeteredDeferredCount()
	}
	if a.SelfUpdater != nil && a.SelfUpdater.IsDeferredByMetered() {
		total++
	}
	if a.AutoUpdateSvc != nil && a.AutoUpdateSvc.IsDeferredByMetered() {
		total++
	}
	return total
}

func (a *App) enrichAgentStatusWithNetCost(st AgentStatus) AgentStatus {
	if a == nil {
		return st
	}
	nc := a.currentNetworkCost()
	if nc.Known {
		st.NetworkMetered = nc.Metered
		st.NetworkCostType = nc.CostType
		st.NetworkCostSeverity = nc.Severity
		st.NetworkCostReason = nc.Reason
	}
	st.MeteredDeferredCount = a.meteredDeferredCount()
	return st
}

func (a *App) resumeMeteredDeferredWork() {
	if a == nil {
		return
	}
	a.Logs.Append("[netcost] rede ilimitada restaurada — retomando downloads/tarefas adiadas")

	if a.SelfUpdater != nil && a.SelfUpdater.IsDeferredByMetered() && a.SelfUpdaterCh != nil {
		select {
		case a.SelfUpdaterCh <- false:
		default:
		}
	}
	if a.AutoUpdateSvc != nil {
		a.AutoUpdateSvc.NotifyNetworkUnmetered()
	}
	if a.AutomationSvc != nil {
		a.AutomationSvc.ResumeMeteredDeferredTasks()
	}
}
