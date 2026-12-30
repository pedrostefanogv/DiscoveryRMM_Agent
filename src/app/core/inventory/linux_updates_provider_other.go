//go:build !linux

package inventory

import (
	"context"

	"discovery/app/core/models"
)

func collectLinuxUpdateStatus(context.Context) *models.UpdateStatus {
	return nil
}
