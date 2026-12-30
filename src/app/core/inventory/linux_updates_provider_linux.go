//go:build linux

package inventory

import (
	"context"
	"time"

	"discovery/app/core/inventory/native"
	"discovery/app/core/models"
)

const linuxUpdateStatusTimeout = 20 * time.Second

// collectLinuxUpdateStatus gathers Linux pending reboot and upgradable package
// status using a bounded timeout and fail-soft semantics. Returns nil when no
// relevant update status data is available so JSON payloads remain compact.
func collectLinuxUpdateStatus(ctx context.Context) *models.UpdateStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, linuxUpdateStatusTimeout)
	defer cancel()

	status := native.CollectLinuxUpdateStatus(runCtx)
	return mapNativeLinuxUpdateStatus(status)
}
