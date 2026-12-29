package native

import (
	"os"
	"path/filepath"
	"strings"

	"discovery/app/core/models"
)

// LinuxMachineSignals agrupa sinais de sistema operacional e hardware coletados
// em hosts Linux para classificar de forma determinística se a máquina é
// servidor, desktop/workstation, notebook ou tablet.
type LinuxMachineSignals struct {
	OSRelease           map[string]string
	ChassisType         string // /sys/class/dmi/id/chassis_type
	HasPhysicalBattery  bool   // /sys/class/power_supply/* com type=Battery, scope!=Device, present=1
	HasServerAppliance  bool   // /etc/pve, /usr/bin/pveversion, esxcli, truenas, etc.
	HasDisplayManager   bool   // /etc/systemd/system/display-manager.service ou unit ativa
	HasGraphicalSession bool   // Sessões em /usr/share/{xsessions,wayland-sessions}/*.desktop
	ActiveGraphical     bool   // Sessão X11/Wayland ativa (DetectGraphicalSession)
	DefaultTarget       string // systemd default.target (ex.: graphical.target / multi-user.target)
}

// LinuxMachineClassification é o resultado da heurística determinística Linux.
type LinuxMachineClassification struct {
	MachineType string
	IsServer    bool
	IsLaptop    *bool
	HasBattery  *bool
}

var linuxDesktopDistroIDs = map[string]bool{
	"zorin":        true,
	"pop":          true,
	"popos":        true,
	"linuxmint":    true,
	"mint":         true,
	"elementary":   true,
	"manjaro":      true,
	"endeavouros":  true,
	"garuda":       true,
	"nobara":       true,
	"bazzite":      true,
	"cachyos":      true,
	"solus":        true,
	"deepin":       true,
	"kubuntu":      true,
	"xubuntu":      true,
	"lubuntu":      true,
}

var linuxServerAppliancePaths = []string{
	"/etc/pve",
	"/usr/bin/pveversion",
	"/etc/vmware",
	"/usr/sbin/esxcli",
	"/etc/truenas-version",
	"/etc/unraid-version",
	"/etc/synoinfo.conf",
}

func linuxBoolPtr(v bool) *bool { return &v }

// classifyLinuxMachine aplica a heurística em camadas para hosts Linux.
// Quando os sinais forem insuficientes ou conflitantes, assume desktop por padrão
// (nunca força ícone de servidor sem evidência positiva).
func classifyLinuxMachine(s LinuxMachineSignals) LinuxMachineClassification {
	chassis := strings.TrimSpace(s.ChassisType)
	id := strings.ToLower(strings.TrimSpace(s.OSRelease["ID"]))
	variantID := strings.ToLower(strings.TrimSpace(s.OSRelease["VARIANT_ID"]))
	prettyName := strings.ToLower(strings.TrimSpace(s.OSRelease["PRETTY_NAME"]))
	defaultTarget := strings.ToLower(strings.TrimSpace(s.DefaultTarget))

	hasGuiCapability := s.HasDisplayManager ||
		s.HasGraphicalSession ||
		s.ActiveGraphical ||
		strings.Contains(defaultTarget, "graphical.target")

	var hasBatteryPtr *bool
	if s.HasPhysicalBattery {
		hasBatteryPtr = linuxBoolPtr(true)
	}

	// 1. Marcadores inequívocos de hipervisor/appliance (Proxmox, ESXi, TrueNAS, etc.).
	if s.HasServerAppliance {
		return LinuxMachineClassification{
			MachineType: models.MachineTypeServer,
			IsServer:    true,
			IsLaptop:    linuxBoolPtr(false),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 2. DMI chassis_type de servidor/rack/blade.
	switch chassis {
	case "17", "23", "25", "28", "29":
		return LinuxMachineClassification{
			MachineType: models.MachineTypeServer,
			IsServer:    true,
			IsLaptop:    linuxBoolPtr(false),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 3. os-release indicando explicitamente servidor sem ambiente gráfico instalado.
	if (variantID == "server" || strings.Contains(prettyName, "server")) && !hasGuiCapability {
		return LinuxMachineClassification{
			MachineType: models.MachineTypeServer,
			IsServer:    true,
			IsLaptop:    linuxBoolPtr(false),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 4. Tablet via DMI.
	switch chassis {
	case "30", "31", "32":
		return LinuxMachineClassification{
			MachineType: models.MachineTypeTablet,
			IsServer:    false,
			IsLaptop:    linuxBoolPtr(true),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 5. Notebook/portátil via bateria física real ou DMI portátil.
	if s.HasPhysicalBattery || chassis == "8" || chassis == "9" || chassis == "10" || chassis == "11" || chassis == "14" {
		return LinuxMachineClassification{
			MachineType: models.MachineTypeNotebook,
			IsServer:    false,
			IsLaptop:    linuxBoolPtr(true),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 6. Ambiente gráfico instalado/ativo ou distro tipicamente desktop (ex.: Zorin OS, Mint, Pop!_OS).
	if hasGuiCapability || variantID == "workstation" || linuxDesktopDistroIDs[id] {
		return LinuxMachineClassification{
			MachineType: models.MachineTypeDesktop,
			IsServer:    false,
			IsLaptop:    linuxBoolPtr(false),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 7. Headless explícito (multi-user.target sem GUI e sem bateria).
	if strings.Contains(defaultTarget, "multi-user.target") {
		return LinuxMachineClassification{
			MachineType: models.MachineTypeServer,
			IsServer:    true,
			IsLaptop:    linuxBoolPtr(false),
			HasBattery:  hasBatteryPtr,
		}
	}

	// 8. Fallback: quando não estiver claro, assume desktop por padrão.
	return LinuxMachineClassification{
		MachineType: models.MachineTypeDesktop,
		IsServer:    false,
		IsLaptop:    linuxBoolPtr(false),
		HasBattery:  hasBatteryPtr,
	}
}

func detectLinuxHasServerAppliance() bool {
	for _, p := range linuxServerAppliancePaths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func detectLinuxHasPhysicalBattery() bool {
	entries, err := os.ReadDir("/sys/class/power_supply")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		base := filepath.Join("/sys/class/power_supply", entry.Name())
		psType := strings.ToLower(strings.TrimSpace(readFileTrimmedSafe(filepath.Join(base, "type"))))
		if psType != "battery" {
			continue
		}
		scope := strings.ToLower(strings.TrimSpace(readFileTrimmedSafe(filepath.Join(base, "scope"))))
		if scope == "device" {
			continue // Ignora bateria de periféricos (mouse/teclado/UPS USB).
		}
		present := strings.TrimSpace(readFileTrimmedSafe(filepath.Join(base, "present")))
		if present == "" || present == "1" {
			return true
		}
	}
	return false
}

func detectLinuxHasDisplayManager() bool {
	if _, err := os.Stat("/etc/systemd/system/display-manager.service"); err == nil {
		return true
	}
	return false
}

func detectLinuxHasInstalledGraphicalSessions() bool {
	for _, dir := range []string{"/usr/share/xsessions", "/usr/share/wayland-sessions"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".desktop") {
				return true
			}
		}
	}
	return false
}

func detectLinuxDefaultTarget() string {
	candidates := []string{
		"/etc/systemd/system/default.target",
		"/run/systemd/system/default.target",
		"/usr/lib/systemd/system/default.target",
		"/lib/systemd/system/default.target",
	}
	for _, candidate := range candidates {
		if target, err := os.Readlink(candidate); err == nil && target != "" {
			return filepath.Base(target)
		}
	}
	return ""
}

func detectLinuxActiveGraphicalSocket() bool {
	if matches, err := filepath.Glob("/tmp/.X11-unix/X*"); err == nil && len(matches) > 0 {
		return true
	}
	if matches, err := filepath.Glob("/run/user/*/wayland-*"); err == nil && len(matches) > 0 {
		return true
	}
	return false
}

func readFileTrimmedSafe(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func collectLinuxMachineSignals(osr map[string]string) LinuxMachineSignals {
	return LinuxMachineSignals{
		OSRelease:           osr,
		ChassisType:         readFileTrimmedSafe("/sys/class/dmi/id/chassis_type"),
		HasPhysicalBattery:  detectLinuxHasPhysicalBattery(),
		HasServerAppliance:  detectLinuxHasServerAppliance(),
		HasDisplayManager:   detectLinuxHasDisplayManager(),
		HasGraphicalSession: detectLinuxHasInstalledGraphicalSessions(),
		ActiveGraphical:     detectLinuxActiveGraphicalSocket(),
		DefaultTarget:       detectLinuxDefaultTarget(),
	}
}
