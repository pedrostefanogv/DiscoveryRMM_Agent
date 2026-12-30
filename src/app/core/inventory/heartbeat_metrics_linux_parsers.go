package inventory

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// linuxDiskDeviceStat holds cumulative I/O counters for a single block device
// parsed from /proc/diskstats.
type linuxDiskDeviceStat struct {
	readsCompleted  uint64
	writesCompleted uint64
	readMs          uint64
	writeMs         uint64
	ioMs            uint64
}

// linuxDiskStatSample holds per-device cumulative I/O counters parsed from
// /proc/diskstats along with the sample timestamp.
type linuxDiskStatSample struct {
	devices map[string]linuxDiskDeviceStat
	at      time.Time
	valid   bool
}

// parseLinuxLoadAvg parses the first three load average values (1m, 5m, 15m)
// from /proc/loadavg (format: "0.42 0.37 0.31 2/512 12345").
func parseLinuxLoadAvg(raw string) (load1, load5, load15 float64, ok bool) {
	fields := strings.Fields(raw)
	if len(fields) < 3 {
		return -1, -1, -1, false
	}
	v1, err1 := strconv.ParseFloat(fields[0], 64)
	v5, err5 := strconv.ParseFloat(fields[1], 64)
	v15, err15 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err5 != nil || err15 != nil {
		return -1, -1, -1, false
	}
	if !isFiniteNonNegative(v1) || !isFiniteNonNegative(v5) || !isFiniteNonNegative(v15) {
		return -1, -1, -1, false
	}
	return math.Round(v1*100) / 100, math.Round(v5*100) / 100, math.Round(v15*100) / 100, true
}

// parseLinuxSwapUsage parses SwapTotal and SwapFree (in KiB) from /proc/meminfo
// and returns (totalKB, freeKB, usedPercent, ok). When SwapTotal is missing or
// zero (no swap configured), ok is false.
func parseLinuxSwapUsage(raw string) (totalKB, freeKB uint64, usedPercent float64, ok bool) {
	hasTotal := false
	hasFree := false
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "SwapTotal:":
			totalKB = v
			hasTotal = true
		case "SwapFree:":
			freeKB = v
			hasFree = true
		}
	}
	if !hasTotal || totalKB == 0 || !hasFree {
		return 0, 0, -1, false
	}
	if freeKB > totalKB {
		freeKB = totalKB
	}
	usedKB := totalKB - freeKB
	usedPercent = math.Round((float64(usedKB)*100.0/float64(totalKB))*10) / 10
	return totalKB, freeKB, usedPercent, true
}

// isLinuxPrimaryBlockDevice reports whether a /proc/diskstats device name
// represents a whole physical block device (excluding partitions, loop, ram,
// optical, floppy, and device-mapper/md layers to avoid double-counting).
func isLinuxPrimaryBlockDevice(name string) bool {
	if name == "" {
		return false
	}
	for _, prefix := range []string{"loop", "ram", "zram", "sr", "fd", "dm-", "md"} {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	// NVMe: keep "nvme0n1", skip partitions like "nvme0n1p1".
	if strings.HasPrefix(name, "nvme") {
		if idx := strings.IndexByte(name, 'p'); idx > 0 && idx+1 < len(name) && isAllDigits(name[idx+1:]) {
			return false
		}
		return true
	}
	// MMC/eMMC: keep "mmcblk0", skip partitions like "mmcblk0p1".
	if strings.HasPrefix(name, "mmcblk") {
		if idx := strings.IndexByte(name, 'p'); idx > 0 && idx+1 < len(name) && isAllDigits(name[idx+1:]) {
			return false
		}
		return true
	}
	// Classic disk names: sd*, vd*, xvd*, hd* — skip trailing digit partitions (e.g. sda1).
	for _, prefix := range []string{"sd", "vd", "xvd", "hd"} {
		if strings.HasPrefix(name, prefix) {
			last := name[len(name)-1]
			return last < '0' || last > '9'
		}
	}
	return false
}

// isLinuxVirtualBlockDevice reports whether a /proc/diskstats device name is a
// device-mapper (dm-*) or software RAID (md*) virtual block device. These are
// only used as a fallback when no primary physical block devices are present to
// avoid double-counting.
func isLinuxVirtualBlockDevice(name string) bool {
	if strings.HasPrefix(name, "dm-") && isAllDigits(name[len("dm-"):]) {
		return true
	}
	if strings.HasPrefix(name, "md") && isAllDigits(name[len("md"):]) {
		return true
	}
	return false
}

// preferredLinuxHwmonDrivers lists hwmon sensor names that correspond to CPU
// package/core temperatures, checked before falling back to other hwmon sensors.
var preferredLinuxHwmonDrivers = map[string]bool{
	"coretemp":    true,
	"k10temp":     true,
	"zenpower":    true,
	"cpu_thermal": true,
	"acpitz":      true,
}

// readLinuxHwmonTemperature scans <baseDir>/hwmon*/temp*_input (typically
// /sys/class/hwmon) and returns the maximum plausible CPU temperature (°C).
// Preferred CPU drivers (coretemp, k10temp, zenpower, cpu_thermal, acpitz) take
// precedence over generic hwmon sensors.
func readLinuxHwmonTemperature(baseDir string) (float64, bool) {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return -1, false
	}
	var preferredMax float64 = -1
	var fallbackMax float64 = -1

	for _, e := range entries {
		dir := filepath.Join(baseDir, e.Name())
		nameBytes, _ := os.ReadFile(filepath.Join(dir, "name"))
		driver := strings.ToLower(strings.TrimSpace(string(nameBytes)))
		isPreferred := preferredLinuxHwmonDrivers[driver]

		inputs, err := filepath.Glob(filepath.Join(dir, "temp*_input"))
		if err != nil {
			continue
		}
		for _, p := range inputs {
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			milli, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
			if err != nil || milli <= 0 {
				continue
			}
			c := milli / 1000.0
			if c <= 0 || c >= 130 {
				continue
			}
			if isPreferred {
				if c > preferredMax {
					preferredMax = c
				}
			} else if c > fallbackMax {
				fallbackMax = c
			}
		}
	}

	if preferredMax >= 0 {
		return math.Round(preferredMax*10) / 10, true
	}
	if fallbackMax >= 0 {
		return math.Round(fallbackMax*10) / 10, true
	}
	return -1, false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isFiniteNonNegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// parseLinuxDiskStats collects per-device counters for primary block devices
// from /proc/diskstats.
// Column indices (0-based, per Linux Documentation/admin-guide/iostats.rst):
//
//	2:  device name
//	3:  reads completed successfully
//	6:  time spent reading (ms) — cumulative request duration (can exceed wall clock!)
//	7:  writes completed
//	10: time spent writing (ms) — cumulative request duration (can exceed wall clock!)
//	12: time spent doing I/Os (ms) — wall-clock busy time (io_ticks, max elapsedMs/device)
func parseLinuxDiskStats(raw string) (linuxDiskStatSample, bool) {
	primary := make(map[string]linuxDiskDeviceStat)
	virtual := make(map[string]linuxDiskDeviceStat)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 13 {
			continue
		}
		name := fields[2]
		isPrimary := isLinuxPrimaryBlockDevice(name)
		isVirtual := !isPrimary && isLinuxVirtualBlockDevice(name)
		if !isPrimary && !isVirtual {
			continue
		}
		reads, errR := strconv.ParseUint(fields[3], 10, 64)
		readMs, errRM := strconv.ParseUint(fields[6], 10, 64)
		writes, errW := strconv.ParseUint(fields[7], 10, 64)
		writeMs, errWM := strconv.ParseUint(fields[10], 10, 64)
		ioMs, errIO := strconv.ParseUint(fields[12], 10, 64)
		if errR != nil || errRM != nil || errW != nil || errWM != nil || errIO != nil {
			continue
		}
		stat := linuxDiskDeviceStat{
			readsCompleted:  reads,
			writesCompleted: writes,
			readMs:          readMs,
			writeMs:         writeMs,
			ioMs:            ioMs,
		}
		if isPrimary {
			primary[name] = stat
		} else {
			virtual[name] = stat
		}
	}
	devices := primary
	if len(devices) == 0 {
		devices = virtual
	}
	if len(devices) == 0 {
		return linuxDiskStatSample{}, false
	}
	return linuxDiskStatSample{
		devices: devices,
		valid:   true,
	}, true
}

// computeLinuxDiskIODelta computes read/write utilization percentages (bounded
// to [0, 100] with readPct+writePct <= 100) and average I/O response time (ms,
// or -1 if no I/Os completed) between two /proc/diskstats samples separated by
// elapsedMs.
//
// In Linux /proc/diskstats, fields 6 (read_ticks) and 10 (write_ticks) are
// cumulative request durations across ALL concurrent in-flight requests (queue
// depth * elapsedMs), NOT wall-clock busy time. Only field 12 (io_ticks) is
// wall-clock busy time per device. Using read_ticks/elapsedMs directly or
// summing across multiple disks pins utilization at 100% under light concurrent
// I/O or multi-disk/NVMe/ZFS hosts.
//
// Instead, we compute each device's true wall-clock utilization from io_ticks,
// select the busiest device (matching Windows/iostat %util semantics without
// multiplying by N disks), and split that utilization proportionally between
// read and write using the request-duration delta (falling back to I/O count
// share when duration deltas are zero).
func computeLinuxDiskIODelta(prev, cur linuxDiskStatSample, elapsedMs float64) (readPct, writePct, avgRespMs float64, ok bool) {
	if !prev.valid || !cur.valid || len(prev.devices) == 0 || len(cur.devices) == 0 || !isFiniteNonNegative(elapsedMs) || elapsedMs <= 0 {
		return -1, -1, -1, false
	}

	var (
		matched      int
		bestName     string
		maxUtilPct   float64
		busiestRead  float64
		busiestWrite float64
		totalIOs     uint64
		totalReqMs   uint64
	)

	for name, c := range cur.devices {
		p, exists := prev.devices[name]
		if !exists {
			continue
		}
		// Guard against counter resets or device hot-swap.
		if c.ioMs < p.ioMs || c.readMs < p.readMs || c.writeMs < p.writeMs || c.readsCompleted < p.readsCompleted || c.writesCompleted < p.writesCompleted {
			continue
		}
		matched++

		dIoMs := float64(c.ioMs - p.ioMs)
		dReadMs := float64(c.readMs - p.readMs)
		dWriteMs := float64(c.writeMs - p.writeMs)
		dReads := c.readsCompleted - p.readsCompleted
		dWrites := c.writesCompleted - p.writesCompleted

		totalIOs += dReads + dWrites
		totalReqMs += (c.readMs - p.readMs) + (c.writeMs - p.writeMs)

		utilPct := clampPercent((dIoMs / elapsedMs) * 100.0)
		if bestName == "" || utilPct > maxUtilPct || (utilPct == maxUtilPct && name < bestName) {
			bestName = name
			maxUtilPct = utilPct
			var rPct, wPct float64
			if utilPct > 0 {
				if sumMs := dReadMs + dWriteMs; sumMs > 0 {
					rPct = utilPct * (dReadMs / sumMs)
					wPct = utilPct * (dWriteMs / sumMs)
				} else if sumIOs := float64(dReads + dWrites); sumIOs > 0 {
					rPct = utilPct * (float64(dReads) / sumIOs)
					wPct = utilPct * (float64(dWrites) / sumIOs)
				}
			}
			busiestRead = clampPercent(rPct)
			busiestWrite = clampPercent(wPct)
		}
	}

	if matched == 0 {
		return -1, -1, -1, false
	}

	avgRespMs = -1
	if totalIOs > 0 {
		avgRespMs = math.Round((float64(totalReqMs)/float64(totalIOs))*1000) / 1000
	}
	return busiestRead, busiestWrite, avgRespMs, true
}

func clampPercent(pct float64) float64 {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return math.Round(pct*10) / 10
}
