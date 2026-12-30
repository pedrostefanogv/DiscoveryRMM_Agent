package inventory

import (
	"discovery/app/core/inventory/native"
	"discovery/app/core/models"
)

// mapNativeLinuxUpdateStatus converts native.LinuxUpdateStatus to
// *models.UpdateStatus, returning nil when there is no reboot flag, source, or
// update list to report.
func mapNativeLinuxUpdateStatus(status native.LinuxUpdateStatus) *models.UpdateStatus {
	if !status.PendingReboot && status.RebootReason == "" && status.Source == "" && len(status.Updates) == 0 {
		return nil
	}
	out := &models.UpdateStatus{
		PendingReboot: status.PendingReboot,
		RebootReason:  status.RebootReason,
		Source:        status.Source,
	}
	if len(status.Updates) > 0 {
		out.Updates = make([]models.PendingUpdate, 0, len(status.Updates))
		for _, u := range status.Updates {
			out.Updates = append(out.Updates, models.PendingUpdate{
				Name:             u.Name,
				CurrentVersion:   u.CurrentVersion,
				AvailableVersion: u.AvailableVersion,
				Repository:       u.Repository,
				Source:           u.Source,
			})
		}
	}
	return out
}
