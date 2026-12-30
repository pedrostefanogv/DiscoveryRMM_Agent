//go:build linux

package native

import (
	"bufio"
	"bytes"
	"context"
	"math"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"discovery/app/core/models"
)

type linuxCollector struct{}

func newPlatformCollector() Collector { return linuxCollector{} }

// PrimaryLoggedInUser representa a sessão de usuário ativa no host.
type PrimaryLoggedInUser struct {
	User    string
	LogonAt time.Time
}

func CollectPrimaryLoggedInUser() string {
	return CollectPrimaryLoggedInUserSession().User
}

func CollectPrimaryLoggedInUserSession() PrimaryLoggedInUser {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "who")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return PrimaryLoggedInUser{}
	}
	now := time.Now()
	sessions := parseWhoOutput(out, now)
	if len(sessions) == 0 {
		return PrimaryLoggedInUser{}
	}
	logonAt := sessions[0].LogonAt
	if !sessions[0].HasTime {
		logonAt = now
	}
	return PrimaryLoggedInUser{User: sessions[0].User, LogonAt: logonAt}
}

func readTrimmedFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func parseOSRelease() map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[k] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	return out
}

func unameRelease() string {
	var u syscall.Utsname
	if err := syscall.Uname(&u); err != nil {
		return ""
	}
	buf := make([]byte, 0, len(u.Release))
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		buf = append(buf, byte(c))
	}
	return string(buf)
}

func readMemTotalGB() float64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseFloat(fields[1], 64); err == nil {
					return math.Round((kb/(1024.0*1024.0))*100) / 100
				}
			}
		}
	}
	return 0
}

func readCPUModelAndCores() (model string, cores int) {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "", runtime.NumCPU()
	}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "processor" {
			cores++
		} else if model == "" && (k == "model name" || k == "Hardware") {
			model = v
		}
	}
	if cores == 0 {
		cores = runtime.NumCPU()
	}
	return model, cores
}

func (linuxCollector) CollectSystemInfo(context.Context) (models.HardwareInfo, models.OperatingSystem, error) {
	osr := parseOSRelease()
	hostname, _ := os.Hostname()
	cpuModel, cpuCores := readCPUModelAndCores()
	kernel := unameRelease()

	serial := readTrimmedFile("/sys/class/dmi/id/product_serial")
	if serial == "" {
		serial = readTrimmedFile("/etc/machine-id")
	}

	classification := classifyLinuxMachine(collectLinuxMachineSignals(osr))

	hw := models.HardwareInfo{
		Hostname:        hostname,
		Manufacturer:    readTrimmedFile("/sys/class/dmi/id/sys_vendor"),
		Model:           readTrimmedFile("/sys/class/dmi/id/product_name"),
		SerialNumber:    serial,
		CPU:             cpuModel,
		Cores:           cpuCores,
		LogicalCores:    runtime.NumCPU(),
		MemoryGB:        readMemTotalGB(),
		BIOSVendor:      readTrimmedFile("/sys/class/dmi/id/bios_vendor"),
		BIOSVersion:     readTrimmedFile("/sys/class/dmi/id/bios_version"),
		BIOSReleaseDate: readTrimmedFile("/sys/class/dmi/id/bios_date"),
		MachineType:     classification.MachineType,
		IsLaptop:        classification.IsLaptop,
		HasBattery:      classification.HasBattery,
	}

	osName := osr["NAME"]
	if osName == "" {
		osName = "Linux"
	}
	productType := ProductTypeWorkstation
	if classification.IsServer {
		productType = ProductTypeServerNT
	}
	osInfo := models.OperatingSystem{
		Name:           osName,
		Edition:        osr["PRETTY_NAME"],
		Version:        osr["VERSION_ID"],
		DisplayVersion: osr["VERSION"],
		Build:          kernel,
		Architecture:   runtime.GOARCH,
		IsServer:       classification.IsServer,
		ProductType:    productType,
	}
	return hw, osInfo, nil
}

var ignoredLinuxFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true,
	"tmpfs": true, "cgroup": true, "cgroup2": true, "pstore": true,
	"securityfs": true, "debugfs": true, "tracefs": true, "overlay": true,
	"squashfs": true, "fusectl": true, "configfs": true, "mqueue": true,
	"hugetlbfs": true, "autofs": true, "binfmt_misc": true, "nsfs": true,
}

func (linuxCollector) CollectDisks(context.Context) ([]models.DiskInfo, []models.DiskInfo, error) {
	raw, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return nil, nil, err
	}
	var logical []models.DiskInfo
	seen := map[string]bool{}
	const bytesPerGB = 1024.0 * 1024.0 * 1024.0

	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		dev, mount, fsType := fields[0], fields[1], fields[2]
		if ignoredLinuxFSTypes[fsType] || seen[mount] {
			continue
		}
		if !strings.HasPrefix(dev, "/dev/") && mount != "/" {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(mount, &st); err != nil {
			continue
		}
		totalBytes := uint64(st.Blocks) * uint64(st.Bsize)
		freeBytes := uint64(st.Bavail) * uint64(st.Bsize)
		if totalBytes == 0 {
			continue
		}
		seen[mount] = true
		disk := models.DiskInfo{
			Device:        mount,
			Label:         dev,
			FileSystem:    fsType,
			Type:          "fixed",
			SizeGB:        math.Round((float64(totalBytes)/bytesPerGB)*100) / 100,
			FreeGB:        math.Round((float64(freeBytes)/bytesPerGB)*100) / 100,
			FreeKnown:     true,
			BootPartition: mount == "/" || mount == "/boot" || mount == "/boot/efi",
		}
		if st.Files > 0 {
			totalInodes := st.Files
			freeInodes := st.Ffree
			disk.InodesTotal = &totalInodes
			disk.InodesFree = &freeInodes
		}
		logical = append(logical, disk)
	}
	return nil, logical, nil
}

func (linuxCollector) CollectDiskMediaTypes(context.Context) map[string]string { return nil }
func (linuxCollector) CollectSmartHealth(context.Context) map[string]SmartHealth {
	return nil
}

func (linuxCollector) CollectNetworks(context.Context) ([]models.NetworkInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []models.NetworkInfo
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var ipv4, ipv6 string
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if ip4 := ipNet.IP.To4(); ip4 != nil && ipv4 == "" {
				ipv4 = ip4.String()
			} else if ip4 == nil && ipv6 == "" {
				ipv6 = ipNet.IP.String()
			}
		}
		status := "Disconnected"
		if iface.Flags&net.FlagUp != 0 {
			status = "Connected"
		}
		out = append(out, models.NetworkInfo{
			Interface:        iface.Name,
			FriendlyName:     iface.Name,
			MAC:              iface.HardwareAddr.String(),
			IPv4:             ipv4,
			IPv6:             ipv6,
			MTU:              iface.MTU,
			ConnectionStatus: status,
			Enabled:          iface.Flags&net.FlagUp != 0,
			PhysicalAdapter:  !strings.HasPrefix(iface.Name, "docker") && !strings.HasPrefix(iface.Name, "veth") && !strings.HasPrefix(iface.Name, "br-"),
		})
	}
	return out, nil
}

func (linuxCollector) CollectNetworkConnections(context.Context) ([]models.ListeningPortInfo, []models.OpenSocketInfo, error) {
	return nil, nil, nil
}

func (linuxCollector) CollectPrinters(context.Context) ([]models.PrinterInfo, error) {
	return nil, nil
}

func (linuxCollector) CollectMonitors(context.Context) ([]models.MonitorInfo, error) {
	return nil, nil
}

func (c linuxCollector) CollectHardware(ctx context.Context) (models.HardwareInfo, []models.MemoryModule, []models.GPUInfo, []models.CPUInfo, []models.CPUFeature, error) {
	hw, _, err := c.CollectSystemInfo(ctx)
	if err != nil {
		return models.HardwareInfo{}, nil, nil, nil, nil, err
	}
	cpus := []models.CPUInfo{
		{
			DeviceID:          "cpu0",
			Model:             hw.CPU,
			NumberOfCores:     hw.Cores,
			LogicalProcessors: hw.LogicalCores,
		},
	}
	return hw, nil, nil, cpus, nil, nil
}

func (linuxCollector) CollectSoftware(context.Context) ([]models.SoftwareItem, error) {
	var items []models.SoftwareItem
	if out, err := exec.Command("dpkg-query", "-W", "-f=${Package}\t${Version}\t${Maintainer}\n").Output(); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			parts := strings.Split(sc.Text(), "\t")
			if len(parts) >= 2 && parts[0] != "" {
				pub := ""
				if len(parts) >= 3 {
					pub = parts[2]
				}
				items = append(items, models.SoftwareItem{
					Name:      parts[0],
					Version:   parts[1],
					Publisher: pub,
					Source:    "dpkg",
				})
			}
		}
		return items, nil
	}
	if out, err := exec.Command("rpm", "-qa", "--qf", "%{NAME}\t%{VERSION}-%{RELEASE}\t%{VENDOR}\n").Output(); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			parts := strings.Split(sc.Text(), "\t")
			if len(parts) >= 2 && parts[0] != "" {
				pub := ""
				if len(parts) >= 3 {
					pub = parts[2]
				}
				items = append(items, models.SoftwareItem{
					Name:      parts[0],
					Version:   parts[1],
					Publisher: pub,
					Source:    "rpm",
				})
			}
		}
		return items, nil
	}
	return nil, nil
}

func (linuxCollector) CollectStartupItems(context.Context) ([]models.StartupItem, error) {
	return nil, nil
}

func (linuxCollector) CollectScheduledTasks(context.Context) ([]models.ScheduledTaskInfo, error) {
	return nil, nil
}

func (linuxCollector) CollectLoggedInUsers(ctx context.Context) ([]models.LoggedInUser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	whoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(whoCtx, "who")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, nil
	}
	now := time.Now()
	sessions := parseWhoOutput(out, now)
	if len(sessions) == 0 {
		return nil, nil
	}
	users := make([]models.LoggedInUser, 0, len(sessions))
	for _, s := range sessions {
		loginUnix := int64(0)
		if s.HasTime {
			loginUnix = s.LogonAt.Unix()
		}
		users = append(users, models.LoggedInUser{
			User: s.User,
			Type: "ssh/console",
			TTY:  s.TTY,
			Host: s.Host,
			Time: loginUnix,
		})
	}
	return users, nil
}

func (linuxCollector) CollectBitLocker(context.Context) ([]models.BitLockerInfo, error) {
	return nil, nil
}

func (linuxCollector) CollectBattery(context.Context) ([]models.BatteryInfo, error) {
	return nil, nil
}

func (linuxCollector) CollectMachineProfile(context.Context, bool) (models.MachineProfile, error) {
	classification := classifyLinuxMachine(collectLinuxMachineSignals(parseOSRelease()))
	return models.MachineProfile{
		MachineType: classification.MachineType,
		IsLaptop:    classification.IsLaptop,
		HasBattery:  classification.HasBattery,
	}, nil
}
