//go:build !linux

package inventory

import (
	"context"

	"discovery/app/core/agentconn"
)

func collectHeartbeatMetricsLinux(_ context.Context, _ *agentconn.AgentHeartbeatMetrics) {}
