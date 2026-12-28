package native

import "strings"

// LinuxPendingUpdate represents a package with an available upgrade reported by
// apt or dnf on Linux hosts.
type LinuxPendingUpdate struct {
	Name             string `json:"name"`
	CurrentVersion   string `json:"currentVersion,omitempty"`
	AvailableVersion string `json:"availableVersion"`
	Repository       string `json:"repository,omitempty"`
	Source           string `json:"source"` // "apt" or "dnf"
}

// LinuxUpdateStatus summarizes pending reboot state and upgradable packages.
type LinuxUpdateStatus struct {
	PendingReboot bool                 `json:"pendingReboot"`
	RebootReason  string               `json:"rebootReason,omitempty"`
	Updates       []LinuxPendingUpdate `json:"updates,omitempty"`
	Source        string               `json:"source,omitempty"`
}

// parseAptUpgradable parses output from `apt list --upgradable`.
// Example line:
//
//	openssl/noble-updates,noble-security 3.0.13-0ubuntu3.4 amd64 [upgradable from: 3.0.13-0ubuntu3.1]
func parseAptUpgradable(output string) []LinuxPendingUpdate {
	var out []LinuxPendingUpdate
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Listing...") || strings.HasPrefix(line, "WARNING:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name, repo, hasSlash := strings.Cut(fields[0], "/")
		if !hasSlash || name == "" {
			continue
		}
		current := ""
		if idx := strings.Index(line, "[upgradable from:"); idx >= 0 {
			rest := strings.TrimSpace(line[idx+len("[upgradable from:"):])
			rest = strings.TrimSuffix(rest, "]")
			current = strings.TrimSpace(rest)
		}
		out = append(out, LinuxPendingUpdate{
			Name:             name,
			CurrentVersion:   current,
			AvailableVersion: fields[1],
			Repository:       repo,
			Source:           "apt",
		})
	}
	return out
}

// parseDnfCheckUpdate parses output from `dnf check-update`.
// Example line:
//
//	openssl.x86_64           1:3.0.7-27.el9_4       baseos
//
// Header lines and the trailing "Obsoleting Packages" section are skipped.
func parseDnfCheckUpdate(output string) []LinuxPendingUpdate {
	var out []LinuxPendingUpdate
	for _, rawLine := range strings.Split(output, "\n") {
		// Indented lines are continuations (e.g. obsoleted package details).
		if strings.HasPrefix(rawLine, " ") || strings.HasPrefix(rawLine, "\t") {
			continue
		}
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "obsoleting packages") || strings.HasPrefix(lower, "security:") {
			break
		}
		if strings.HasPrefix(lower, "last metadata expiration check:") ||
			strings.HasPrefix(lower, "updating and loading repositories") ||
			strings.HasPrefix(lower, "repositories loaded") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		out = append(out, LinuxPendingUpdate{
			Name:             fields[0],
			AvailableVersion: fields[1],
			Repository:       fields[2],
			Source:           "dnf",
		})
	}
	return out
}
