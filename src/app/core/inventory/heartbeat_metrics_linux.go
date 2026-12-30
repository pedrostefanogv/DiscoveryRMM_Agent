//go:build linux

package inventory

import (
	"bufio"
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"discovery/app/core/agentconn"
)

type linuxCPUSample struct {
	idle  uint64
	total uint64
	valid bool
}

var (
	linuxCPUMu    sync.Mutex
	linuxCPUPrev  linuxCPUSample
	linuxDiskMu   sync.Mutex
	linuxDiskPrev linuxDiskStatSample
)

func readLinuxCPUSample() (linuxCPUSample, bool) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return linuxCPUSample{}, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return linuxCPUSample{}, false
		}
		var total, idle uint64
		limit := len(fields)
		if limit > 9 {
			limit = 9 // user..steal (fields[1..8]); exclui guest (9) e guest_nice (10)
		}
		for i := 1; i < limit; i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				continue
			}
			total += v
			if i == 4 || i == 5 { // idle + iowait
				idle += v
			}
		}
		return linuxCPUSample{idle: idle, total: total, valid: true}, true
	}
	return linuxCPUSample{}, false
}

func collectLinuxCPUPercent() (float64, bool) {
	cur, ok := readLinuxCPUSample()
	if !ok {
		return -1, false
	}
	linuxCPUMu.Lock()
	prev := linuxCPUPrev
	linuxCPUPrev = cur
	linuxCPUMu.Unlock()

	if !prev.valid || cur.total <= prev.total {
		// 1ª amostra após boot: faz mini-delta de 150ms para não enviar -1 no 1º heartbeat
		time.Sleep(150 * time.Millisecond)
		cur2, ok2 := readLinuxCPUSample()
		if !ok2 || cur2.total <= cur.total {
			return -1, false
		}
		linuxCPUMu.Lock()
		linuxCPUPrev = cur2
		linuxCPUMu.Unlock()
		prev = cur
		cur = cur2
	}
	dTotal := float64(cur.total - prev.total)
	dIdle := float64(0)
	if cur.idle > prev.idle {
		dIdle = float64(cur.idle - prev.idle)
	}
	pct := (1.0 - dIdle/dTotal) * 100.0
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return math.Round(pct*10) / 10, true
}

func collectLinuxMemory() (totalGB, usedGB, percent float64, ok bool) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1, -1, -1, false
	}
	var memTotalKB, memAvailKB, memFreeKB, buffersKB, cachedKB uint64
	hasAvail := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			memTotalKB = v
		case "MemAvailable:":
			memAvailKB = v
			hasAvail = true
		case "MemFree:":
			memFreeKB = v
		case "Buffers:":
			buffersKB = v
		case "Cached:":
			cachedKB = v
		}
	}
	if memTotalKB == 0 {
		return -1, -1, -1, false
	}
	if !hasAvail {
		memAvailKB = memFreeKB + buffersKB + cachedKB
	}
	if memAvailKB > memTotalKB {
		memAvailKB = memTotalKB
	}
	usedKB := memTotalKB - memAvailKB
	const kbPerGB = 1024.0 * 1024.0
	totalGB = math.Round((float64(memTotalKB)/kbPerGB)*100) / 100
	usedGB = math.Round((float64(usedKB)/kbPerGB)*100) / 100
	percent = math.Round((float64(usedKB)*100.0/float64(memTotalKB))*10) / 10
	return totalGB, usedGB, percent, true
}

func collectLinuxRootDisk() (totalGB, usedGB, percent float64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err != nil {
		return -1, -1, -1, false
	}
	if st.Bsize <= 0 {
		return -1, -1, -1, false
	}
	bsize := uint64(st.Bsize)
	totalBytes := st.Blocks * bsize
	// Use st.Bavail (blocks available to unprivileged users) instead of st.Bfree
	// (which includes ext4/xfs root-reserved blocks, typically 5%). This matches
	// `df`'s "Avail" column so disk-full alerts fire before non-root services hit ENOSPC.
	availBytes := st.Bavail * bsize
	if totalBytes == 0 {
		return -1, -1, -1, false
	}
	usedBytes := uint64(0)
	if totalBytes > availBytes {
		usedBytes = totalBytes - availBytes
	}
	const bytesPerGB = 1024.0 * 1024.0 * 1024.0
	totalGB = math.Round((float64(totalBytes)/bytesPerGB)*100) / 100
	usedGB = math.Round((float64(usedBytes)/bytesPerGB)*100) / 100
	percent = math.Round((float64(usedBytes)*100.0/float64(totalBytes))*10) / 10
	return totalGB, usedGB, percent, true
}

// CollectLinuxLoadAverage reads 1m, 5m, and 15m load averages from /proc/loadavg.
func CollectLinuxLoadAverage() (load1, load5, load15 float64, ok bool) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return -1, -1, -1, false
	}
	return parseLinuxLoadAvg(string(raw))
}

// CollectLinuxSwapUsage reads SwapTotal and SwapFree from /proc/meminfo and
// returns (totalKB, freeKB, usedPercent, ok). ok is false when swap is disabled.
func CollectLinuxSwapUsage() (totalKB, freeKB uint64, usedPercent float64, ok bool) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, -1, false
	}
	return parseLinuxSwapUsage(string(raw))
}

// collectLinuxDiskIO computes read/write utilization (%) and avg I/O latency (ms)
// from consecutive /proc/diskstats samples. The first call seeds the baseline and
// returns ok=false without blocking.
func collectLinuxDiskIO() (readPct, writePct, avgRespMs float64, ok bool) {
	raw, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return -1, -1, -1, false
	}
	cur, parsed := parseLinuxDiskStats(string(raw))
	if !parsed {
		return -1, -1, -1, false
	}
	cur.at = time.Now()

	linuxDiskMu.Lock()
	prev := linuxDiskPrev
	linuxDiskPrev = cur
	linuxDiskMu.Unlock()

	if !prev.valid || prev.at.IsZero() {
		return -1, -1, -1, false
	}
	elapsedMs := cur.at.Sub(prev.at).Seconds() * 1000.0
	return computeLinuxDiskIODelta(prev, cur, elapsedMs)
}

func collectLinuxUptimeSeconds() int64 {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return -1
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return -1
	}
	sec, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || sec < 0 {
		return -1
	}
	return int64(sec)
}

func collectLinuxProcessCount() int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return -1
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(e.Name()); err == nil {
			count++
		}
	}
	return count
}

func collectLinuxCPUTemperature() (float64, bool) {
	zones, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	var maxC float64 = -1
	if err == nil {
		for _, z := range zones {
			raw, err := os.ReadFile(z)
			if err != nil {
				continue
			}
			milli, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
			if err != nil || milli <= 0 {
				continue
			}
			c := milli / 1000.0
			if c > 0 && c < 130 && c > maxC {
				maxC = c
			}
		}
	}
	if maxC >= 0 {
		return math.Round(maxC*10) / 10, true
	}
	return readLinuxHwmonTemperature("/sys/class/hwmon")
}

func collectLinuxLoggedUser(ctx context.Context) string {
	if ctx == nil {
		ctx = context.Background()
	}
	whoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(whoCtx, "who").Output()
	if err != nil {
		return ""
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) > 0 && fields[0] != "" {
			return fields[0]
		}
	}
	return ""
}

func collectHeartbeatMetricsLinux(ctx context.Context, metrics *agentconn.AgentHeartbeatMetrics) {
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		metrics.Hostname = strings.TrimSpace(host)
	}
	if cpu, ok := collectLinuxCPUPercent(); ok {
		metrics.CpuPercent = cpu
	}
	if totalGB, usedGB, pct, ok := collectLinuxMemory(); ok && totalGB > 0 {
		metrics.MemoryTotalGb = totalGB
		metrics.MemoryUsedGb = usedGB
		metrics.MemoryPercent = pct
	}
	if totalGB, usedGB, pct, ok := collectLinuxRootDisk(); ok && totalGB > 0 {
		metrics.DiskTotalGb = totalGB
		metrics.DiskUsedGb = usedGB
		metrics.DiskPercent = pct
	}
	if readPct, writePct, avgRespMs, ok := collectLinuxDiskIO(); ok {
		metrics.DiskReadPercent = readPct
		metrics.DiskWritePercent = writePct
		if avgRespMs >= 0 {
			metrics.DiskResponseMs = avgRespMs
		}
	}
	if up := collectLinuxUptimeSeconds(); up > 0 {
		metrics.UptimeSeconds = up
	}
	if count := collectLinuxProcessCount(); count >= 0 {
		metrics.ProcessCount = count
	}
	if temp, ok := collectLinuxCPUTemperature(); ok {
		metrics.CpuTemperatureCelsius = temp
	}
	if user := collectLinuxLoggedUser(ctx); user != "" {
		metrics.LoggedUser = user
	}
	if l1, l5, l15, ok := CollectLinuxLoadAverage(); ok {
		metrics.Load1m = &l1
		metrics.Load5m = &l5
		metrics.Load15m = &l15
	}
	if _, _, swapPct, ok := CollectLinuxSwapUsage(); ok {
		metrics.SwapUsedPercent = &swapPct
	}
	gs := DetectGraphicalSession(ctx)
	hasGS := gs.Active && (gs.DisplayServer == "x11" || gs.DisplayServer == "wayland")
	metrics.HasGraphicalSession = &hasGS
	metrics.DisplayServer = gs.DisplayServer
}
