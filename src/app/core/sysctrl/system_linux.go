//go:build linux

package sysctrl

import (
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
)

// SystemInfo resume o uso do host (RAM + CPU totais).
type SystemInfo struct {
	TotalMemoryBytes uint64  `json:"totalMemoryBytes"`
	UsedMemoryBytes  uint64  `json:"usedMemoryBytes"`
	MemoryPercent    float64 `json:"memoryPercent"`
	CpuPercent       float64 `json:"cpuPercent"`
}

var (
	sysCPUMu   sync.Mutex
	sysPrevTot uint64
	sysPrevIdl uint64
	sysHasPrev bool
)

func readLinuxMemBytes() (total, used uint64, pct float64) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	var totalKB, availKB, freeKB, buffersKB, cachedKB uint64
	hasAvail := false
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
			hasAvail = true
		case "MemFree:":
			freeKB = v
		case "Buffers:":
			buffersKB = v
		case "Cached:":
			cachedKB = v
		}
	}
	if totalKB == 0 {
		return 0, 0, 0
	}
	if !hasAvail {
		availKB = freeKB + buffersKB + cachedKB
	}
	if availKB > totalKB {
		availKB = totalKB
	}
	usedKB := totalKB - availKB
	pct = math.Round((float64(usedKB)*100.0/float64(totalKB))*10) / 10
	return totalKB * 1024, usedKB * 1024, pct
}

func readLinuxCPUPct() float64 {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		var tot, idl uint64
		for i := 1; i < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				continue
			}
			tot += v
			if i == 4 || i == 5 {
				idl += v
			}
		}
		sysCPUMu.Lock()
		prevTot, prevIdl, had := sysPrevTot, sysPrevIdl, sysHasPrev
		sysPrevTot, sysPrevIdl, sysHasPrev = tot, idl, true
		sysCPUMu.Unlock()
		if !had || tot <= prevTot {
			return 0
		}
		dt := float64(tot - prevTot)
		di := float64(0)
		if idl > prevIdl {
			di = float64(idl - prevIdl)
		}
		p := (1.0 - di/dt) * 100.0
		if p < 0 {
			p = 0
		}
		if p > 100 {
			p = 100
		}
		return math.Round(p*10) / 10
	}
	return 0
}

// GetSystemInfo retorna o resumo de RAM e CPU do host Linux.
func GetSystemInfo() SystemInfo {
	t, u, p := readLinuxMemBytes()
	return SystemInfo{
		TotalMemoryBytes: t,
		UsedMemoryBytes:  u,
		MemoryPercent:    p,
		CpuPercent:       readLinuxCPUPct(),
	}
}
