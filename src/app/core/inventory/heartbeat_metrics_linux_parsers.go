package inventory

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// linuxDiskStatSample aggregates cumulative I/O counters across primary block
// devices parsed from /proc/diskstats.
type linuxDiskStatSample struct {
	readsCompleted  uint64
	writesCompleted uint64
	readMs          uint64
	writeMs         uint64
	ioMs            uint64
	at              time.Time
	valid           bool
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

// parseLinuxDiskStats aggregates primary block device counters from /proc/diskstats.
// Column indices (0-based, per Linux Documentation/admin-guide/iostats.rst):
//
//	2:  device name
//	3:  reads completed successfully
//	6:  time spent reading (ms)
//	7:  writes completed
//	10: time spent writing (ms)
//	12: time spent doing I/Os (ms)
func parseLinuxDiskStats(raw string) (linuxDiskStatSample, bool) {
	var sample linuxDiskStatSample
	matched := 0
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 13 {
			continue
		}
		if !isLinuxPrimaryBlockDevice(fields[2]) {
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
		sample.readsCompleted += reads
		sample.readMs += readMs
		sample.writesCompleted += writes
		sample.writeMs += writeMs
		sample.ioMs += ioMs
		matched++
	}
	if matched == 0 {
		return linuxDiskStatSample{}, false
	}
	sample.valid = true
	return sample, true
}

// computeLinuxDiskIODelta computes read/write utilization percentages (clamped
// to [0, 100]) and average I/O response time (ms, or -1 if no I/Os completed)
// between two /proc/diskstats samples separated by elapsedMs.
func computeLinuxDiskIODelta(prev, cur linuxDiskStatSample, elapsedMs float64) (readPct, writePct, avgRespMs float64, ok bool) {
	if !prev.valid || !cur.valid || !isFiniteNonNegative(elapsedMs) || elapsedMs <= 0 {
		return -1, -1, -1, false
	}
	// Guard against counter resets or device removal.
	if cur.readMs < prev.readMs || cur.writeMs < prev.writeMs || cur.readsCompleted < prev.readsCompleted || cur.writesCompleted < prev.writesCompleted {
		return -1, -1, -1, false
	}
	dReadMs := float64(cur.readMs - prev.readMs)
	dWriteMs := float64(cur.writeMs - prev.writeMs)

	readPct = clampPercent((dReadMs / elapsedMs) * 100.0)
	writePct = clampPercent((dWriteMs / elapsedMs) * 100.0)

	dIOs := (cur.readsCompleted - prev.readsCompleted) + (cur.writesCompleted - prev.writesCompleted)
	avgRespMs = -1
	if dIOs > 0 && cur.ioMs >= prev.ioMs {
		avgRespMs = math.Round((float64(cur.ioMs-prev.ioMs)/float64(dIOs))*1000) / 1000
	}
	return readPct, writePct, avgRespMs, true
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
