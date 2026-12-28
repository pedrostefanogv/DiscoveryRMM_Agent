//go:build linux

package sysctrl

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const systemctlTimeout = 15 * time.Second

// ServiceInfo representa uma unit systemd no Linux.
type ServiceInfo struct {
	Name        string  `json:"name"`
	DisplayName string  `json:"displayName"`
	State       string  `json:"state"`     // running, stopped, failed, activating, ...
	StartType   string  `json:"startType"` // enabled, disabled, static, masked, ...
	BinaryPath  string  `json:"binaryPath,omitempty"`
	PID         uint32  `json:"pid,omitempty"`
	CpuPercent  float64 `json:"cpuPercent"`
	MemoryBytes uint64  `json:"memoryBytes"`
	IoReadBps   float64 `json:"ioReadBps"`
	IoWriteBps  float64 `json:"ioWriteBps"`
	Connections uint32  `json:"connections"`
}

func normalizeSystemdState(activeState string) string {
	switch strings.ToLower(strings.TrimSpace(activeState)) {
	case "active":
		return "running"
	case "inactive":
		return "stopped"
	case "failed":
		return "failed"
	case "activating":
		return "start_pending"
	case "deactivating":
		return "stop_pending"
	case "reloading":
		return "reloading"
	default:
		return strings.ToLower(strings.TrimSpace(activeState))
	}
}

func ensureServiceSuffix(name string) string {
	n := strings.TrimSpace(name)
	if n != "" && !strings.Contains(n, ".") {
		return n + ".service"
	}
	return n
}

type dbusUnitInfo struct {
	Name        string
	Description string
	LoadState   string
	ActiveState string
	SubState    string
	Following   string
	Path        dbus.ObjectPath
	JobID       uint32
	JobType     string
	JobPath     dbus.ObjectPath
}

// ListServices enumera as units .service do systemd via D-Bus, com fallback para systemctl.
func ListServices() ([]ServiceInfo, error) {
	services, err := listServicesDBus()
	if err == nil {
		return services, nil
	}
	return listServicesSystemctl()
}

func listServicesDBus() ([]ServiceInfo, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	obj := conn.Object("org.freedesktop.systemd1", dbus.ObjectPath("/org/freedesktop/systemd1"))
	var units []dbusUnitInfo
	if err := obj.Call("org.freedesktop.systemd1.Manager.ListUnitsByPatterns", 0, []string{}, []string{"*.service"}).Store(&units); err != nil {
		return nil, err
	}

	out := make([]ServiceInfo, 0, len(units))
	for _, u := range units {
		si := ServiceInfo{
			Name:        strings.TrimSuffix(u.Name, ".service"),
			DisplayName: u.Description,
			State:       normalizeSystemdState(u.ActiveState),
		}
		if u.Path != "" {
			uObj := conn.Object("org.freedesktop.systemd1", u.Path)
			if v, propErr := uObj.GetProperty("org.freedesktop.systemd1.Service.MainPID"); propErr == nil {
				if pid, ok := v.Value().(uint32); ok {
					si.PID = pid
				}
			}
			if v, propErr := uObj.GetProperty("org.freedesktop.systemd1.Unit.UnitFileState"); propErr == nil {
				if st, ok := v.Value().(string); ok {
					si.StartType = st
				}
			}
		}
		out = append(out, si)
	}
	return out, nil
}

func listServicesSystemctl() ([]ServiceInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), systemctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", "list-units", "--type=service", "--all", "--no-pager", "--no-legend", "--plain")
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("systemctl list-units: %w", err)
	}

	var out []ServiceInfo
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		name := strings.TrimSuffix(fields[0], ".service")
		active := fields[2]
		desc := ""
		if len(fields) > 4 {
			desc = strings.Join(fields[4:], " ")
		}
		out = append(out, ServiceInfo{
			Name:        name,
			DisplayName: desc,
			State:       normalizeSystemdState(active),
		})
	}
	return out, nil
}

func validateUnitName(name string) (string, error) {
	unit := ensureServiceSuffix(name)
	if unit == "" {
		return "", fmt.Errorf("nome da unit systemd vazio")
	}
	if strings.HasPrefix(unit, "-") {
		return "", fmt.Errorf("nome de unit systemd inválido: %q", name)
	}
	return unit, nil
}

func runSystemctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), systemctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func StartService(name string) error {
	unit, err := validateUnitName(name)
	if err != nil {
		return err
	}
	return runSystemctl("start", "--", unit)
}

func StopService(name string) error {
	unit, err := validateUnitName(name)
	if err != nil {
		return err
	}
	return runSystemctl("stop", "--", unit)
}

func RestartService(name string) error {
	unit, err := validateUnitName(name)
	if err != nil {
		return err
	}
	return runSystemctl("restart", "--", unit)
}

func EnableService(name string) error {
	unit, err := validateUnitName(name)
	if err != nil {
		return err
	}
	return runSystemctl("enable", "--", unit)
}

func DisableService(name string) error {
	unit, err := validateUnitName(name)
	if err != nil {
		return err
	}
	return runSystemctl("disable", "--", unit)
}

// GetServicePID consulta o MainPID via systemctl show (usado em diagnóstico/métricas).
func GetServicePID(name string) uint32 {
	unit, err := validateUnitName(name)
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), systemctlTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "show", "--property=MainPID", "--value", "--", unit).Output()
	if err != nil {
		return 0
	}
	pid, _ := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 32)
	return uint32(pid)
}
