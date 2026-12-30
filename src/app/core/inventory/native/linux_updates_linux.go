//go:build linux

package native

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	linuxRebootCheckTimeout    = 5 * time.Second
	linuxPendingUpdatesTimeout = 15 * time.Second
)

// DetectLinuxPendingReboot checks whether the Linux host requires a reboot:
//   - Debian/Ubuntu: existence of /var/run/reboot-required (with optional package list)
//   - RHEL/Rocky/Alma: `needs-restarting -r` (exit code 1 = reboot required)
//
// Fail-soft: missing files/binaries or command timeouts return (false, "").
func DetectLinuxPendingReboot(ctx context.Context) (pending bool, reason string) {
	if _, err := os.Stat("/var/run/reboot-required"); err == nil {
		if pkgsRaw, pkgErr := os.ReadFile("/var/run/reboot-required.pkgs"); pkgErr == nil {
			pkgs := strings.Join(strings.Fields(string(pkgsRaw)), ", ")
			if pkgs != "" {
				return true, "/var/run/reboot-required (" + pkgs + ")"
			}
		}
		return true, "/var/run/reboot-required"
	}

	needsRestarting, err := exec.LookPath("needs-restarting")
	if err != nil {
		return false, ""
	}
	runCtx, cancel := context.WithTimeout(ctx, linuxRebootCheckTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, needsRestarting, "-r")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return true, "needs-restarting -r"
		}
	}
	return false, ""
}

// CollectLinuxPendingUpdates lists upgradable packages using apt (Debian/Ubuntu)
// or dnf (RHEL/Rocky/Alma). It is fail-soft with a bounded timeout so it never
// blocks inventory/heartbeat collection.
func CollectLinuxPendingUpdates(ctx context.Context) ([]LinuxPendingUpdate, string) {
	if aptBin, err := exec.LookPath("apt"); err == nil {
		runCtx, cancel := context.WithTimeout(ctx, linuxPendingUpdatesTimeout)
		defer cancel()

		cmd := exec.CommandContext(runCtx, aptBin, "list", "--upgradable")
		cmd.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive")
		out, runErr := cmd.Output()
		if runErr == nil {
			return parseAptUpgradable(string(out)), "apt"
		}
		return nil, ""
	}

	if dnfBin, err := exec.LookPath("dnf"); err == nil {
		runCtx, cancel := context.WithTimeout(ctx, linuxPendingUpdatesTimeout)
		defer cancel()

		cmd := exec.CommandContext(runCtx, dnfBin, "check-update", "-q")
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, runErr := cmd.Output()
		if runErr == nil {
			// Exit code 0: no updates available.
			return nil, "dnf"
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 100 {
			// Exit code 100: updates are available.
			return parseDnfCheckUpdate(string(out)), "dnf"
		}
		return nil, ""
	}

	if yumBin, err := exec.LookPath("yum"); err == nil {
		runCtx, cancel := context.WithTimeout(ctx, linuxPendingUpdatesTimeout)
		defer cancel()

		cmd := exec.CommandContext(runCtx, yumBin, "check-update", "-q")
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, runErr := cmd.Output()
		if runErr == nil {
			return nil, "yum"
		}
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 100 {
			return parseYumCheckUpdate(string(out)), "yum"
		}
		return nil, ""
	}

	if zypperBin, err := exec.LookPath("zypper"); err == nil {
		runCtx, cancel := context.WithTimeout(ctx, linuxPendingUpdatesTimeout)
		defer cancel()

		cmd := exec.CommandContext(runCtx, zypperBin, "--non-interactive", "list-updates")
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, runErr := cmd.Output()
		if runErr == nil {
			return parseZypperListUpdates(string(out)), "zypper"
		}
		return nil, ""
	}

	return nil, ""
}

// CollectLinuxUpdateStatus gathers both pending reboot status and pending
// package updates on Linux hosts.
func CollectLinuxUpdateStatus(ctx context.Context) LinuxUpdateStatus {
	pending, reason := DetectLinuxPendingReboot(ctx)
	updates, source := CollectLinuxPendingUpdates(ctx)
	return LinuxUpdateStatus{
		PendingReboot: pending,
		RebootReason:  reason,
		Updates:       updates,
		Source:        source,
	}
}
