package inventory

import (
	"os"
	"path/filepath"
	"testing"

	"discovery/app/core/inventory/native"
)

func TestParseLinuxLoadAvg(t *testing.T) {
	l1, l5, l15, ok := parseLinuxLoadAvg("0.42 0.37 0.31 2/512 12345\n")
	if !ok {
		t.Fatal("expected ok=true for valid loadavg")
	}
	if l1 != 0.42 || l5 != 0.37 || l15 != 0.31 {
		t.Fatalf("unexpected values: got (%v, %v, %v), want (0.42, 0.37, 0.31)", l1, l5, l15)
	}

	if _, _, _, ok := parseLinuxLoadAvg("0.10 0.20"); ok {
		t.Fatal("expected ok=false for truncated loadavg")
	}
	if _, _, _, ok := parseLinuxLoadAvg("-1.0 0.20 0.30 1/2 3"); ok {
		t.Fatal("expected ok=false for negative loadavg")
	}
	if _, _, _, ok := parseLinuxLoadAvg("NaN 0.20 0.30 1/2 3"); ok {
		t.Fatal("expected ok=false for NaN loadavg")
	}
}

func TestParseLinuxSwapUsage(t *testing.T) {
	meminfo := `MemTotal:       16384000 kB
MemFree:         2048000 kB
SwapCached:        12345 kB
SwapTotal:       4194304 kB
SwapFree:        3145728 kB
`
	total, free, pct, ok := parseLinuxSwapUsage(meminfo)
	if !ok {
		t.Fatal("expected ok=true for valid swap meminfo")
	}
	if total != 4194304 || free != 3145728 || pct != 25.0 {
		t.Fatalf("unexpected swap values: total=%d free=%d pct=%v", total, free, pct)
	}

	// No swap configured.
	if _, _, _, ok := parseLinuxSwapUsage("SwapTotal: 0 kB\nSwapFree: 0 kB\n"); ok {
		t.Fatal("expected ok=false when SwapTotal is 0")
	}
	// Missing SwapFree.
	if _, _, _, ok := parseLinuxSwapUsage("SwapTotal: 1024 kB\n"); ok {
		t.Fatal("expected ok=false when SwapFree is missing")
	}
	// Clamp SwapFree > SwapTotal.
	_, free, pct, ok = parseLinuxSwapUsage("SwapTotal: 1000 kB\nSwapFree: 1200 kB\n")
	if !ok || free != 1000 || pct != 0 {
		t.Fatalf("expected clamped free=1000 pct=0 ok=true, got free=%d pct=%v ok=%v", free, pct, ok)
	}
}

func TestIsLinuxPrimaryBlockDevice(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"sda", true},
		{"sda1", false},
		{"vda", true},
		{"vda2", false},
		{"xvda", true},
		{"xvda1", false},
		{"nvme0n1", true},
		{"nvme0n1p1", false},
		{"nvme0n1p12", false},
		{"mmcblk0", true},
		{"mmcblk0p2", false},
		{"loop0", false},
		{"ram0", false},
		{"zram0", false},
		{"dm-0", false},
		{"md0", false},
		{"sr0", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isLinuxPrimaryBlockDevice(tc.name); got != tc.want {
			t.Errorf("isLinuxPrimaryBlockDevice(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestParseAndComputeLinuxDiskStatsDelta(t *testing.T) {
	raw1 := `   7       0 loop0 100 0 800 50 0 0 0 0 0 50 50
   8       0 sda 100 10 2000 500 200 20 4000 1000 0 1200 1500
   8       1 sda1 90 10 1800 450 180 20 3600 900 0 1100 1350
 259       0 nvme0n1 50 0 1000 200 50 0 1000 100 0 250 300
 259       1 nvme0n1p1 50 0 1000 200 50 0 1000 100 0 250 300
`
	raw2 := `   7       0 loop0 200 0 1600 100 0 0 0 0 0 100 100
   8       0 sda 150 10 3000 900 250 20 5000 1600 0 2000 2500
   8       1 sda1 140 10 2800 850 230 20 4600 1500 0 1900 2350
 259       0 nvme0n1 100 0 2000 300 100 0 2000 500 0 650 800
 259       1 nvme0n1p1 100 0 2000 300 100 0 2000 500 0 650 800
`
	s1, ok := parseLinuxDiskStats(raw1)
	if !ok {
		t.Fatal("expected ok=true parsing raw1")
	}
	s2, ok := parseLinuxDiskStats(raw2)
	if !ok {
		t.Fatal("expected ok=true parsing raw2")
	}
	// Per-device deltas (partitions & loop0 excluded):
	// sda:     dRead=400, dWrite=600, dIOs=100, dIoMs=800 -> util=800/2000=40.0% (read 40% of util = 16.0%, write 60% = 24.0%)
	// nvme0n1: dRead=100, dWrite=400, dIOs=100, dIoMs=400 -> util=400/2000=20.0%
	// Busiest device is sda (40.0%): readPct=16.0, writePct=24.0
	// Total avgReqMs across both: (400+600+100+400) / (100+100) = 1500/200 = 7.5 ms
	readPct, writePct, respMs, ok := computeLinuxDiskIODelta(s1, s2, 2000)
	if !ok {
		t.Fatal("expected ok=true for valid delta")
	}
	if readPct != 16.0 || writePct != 24.0 || respMs != 7.5 {
		t.Fatalf("unexpected delta: readPct=%v writePct=%v respMs=%v", readPct, writePct, respMs)
	}

	// High queue-depth concurrency: read_ticks/write_ticks far exceed elapsedMs
	// (e.g. 16 concurrent requests), but wall-clock io_ticks is only 500ms/2000ms = 25%.
	q1, _ := parseLinuxDiskStats("   8       0 sda 0 0 0 0 0 0 0 0 0 0 0\n")
	q2, _ := parseLinuxDiskStats("   8       0 sda 100 0 0 8000 100 0 0 24000 0 500 32000\n")
	qr, qw, qresp, qok := computeLinuxDiskIODelta(q1, q2, 2000)
	if !qok || qr != 6.3 || qw != 18.8 || qresp != 160.0 {
		t.Fatalf("unexpected queue-depth delta: readPct=%v writePct=%v respMs=%v ok=%v", qr, qw, qresp, qok)
	}

	// Counter reset guard.
	if _, _, _, ok := computeLinuxDiskIODelta(s2, s1, 2000); ok {
		t.Fatal("expected ok=false on counter decrease")
	}
	// Zero elapsed guard.
	if _, _, _, ok := computeLinuxDiskIODelta(s1, s2, 0); ok {
		t.Fatal("expected ok=false on zero elapsed")
	}
	// Invalid previous sample guard.
	if _, _, _, ok := computeLinuxDiskIODelta(linuxDiskStatSample{}, s2, 2000); ok {
		t.Fatal("expected ok=false on invalid prev sample")
	}
}

func TestIsLinuxVirtualBlockDevice(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"dm-0", true},
		{"dm-12", true},
		{"dm-", false},
		{"dm-abc", false},
		{"md0", true},
		{"md127", true},
		{"md", false},
		{"sda", false},
		{"loop0", false},
	}
	for _, tc := range cases {
		if got := isLinuxVirtualBlockDevice(tc.name); got != tc.want {
			t.Errorf("isLinuxVirtualBlockDevice(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestParseLinuxDiskStatsVirtualFallback(t *testing.T) {
	// When only dm-*/md* exist, parseLinuxDiskStats uses them.
	onlyVirtual := ` 253       0 dm-0 100 0 2000 400 50 0 1000 600 0 500 1000
   9       0 md0 20 0 400 50 10 0 200 50 0 100 100
`
	s, ok := parseLinuxDiskStats(onlyVirtual)
	if !ok {
		t.Fatal("expected ok=true when only dm-/md devices exist")
	}
	if len(s.devices) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(s.devices), s.devices)
	}
	if _, hasDM := s.devices["dm-0"]; !hasDM {
		t.Fatal("expected dm-0 in fallback devices")
	}
	if _, hasMD := s.devices["md0"]; !hasMD {
		t.Fatal("expected md0 in fallback devices")
	}

	// When physical primary disks are also present, dm-/md are excluded to avoid double-counting.
	mixed := `   8       0 sda 100 0 2000 400 50 0 1000 600 0 500 1000
 253       0 dm-0 100 0 2000 400 50 0 1000 600 0 500 1000
   9       0 md0 20 0 400 50 10 0 200 50 0 100 100
`
	sm, ok := parseLinuxDiskStats(mixed)
	if !ok {
		t.Fatal("expected ok=true for mixed diskstats")
	}
	if len(sm.devices) != 1 {
		t.Fatalf("expected only primary device sda, got %+v", sm.devices)
	}
	if _, hasSDA := sm.devices["sda"]; !hasSDA {
		t.Fatal("expected sda in mixed devices")
	}
}

func TestReadLinuxHwmonTemperature(t *testing.T) {
	base := t.TempDir()

	writeSensor := func(dirName, driver string, temps map[string]string) {
		t.Helper()
		dir := filepath.Join(base, dirName)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if driver != "" {
			if err := os.WriteFile(filepath.Join(dir, "name"), []byte(driver+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for file, val := range temps {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(val+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Generic sensor is hotter, but preferred CPU driver (coretemp) wins.
	writeSensor("hwmon0", "nvme", map[string]string{"temp1_input": "72000"})
	writeSensor("hwmon1", "coretemp", map[string]string{
		"temp1_input": "54000",
		"temp2_input": "61500",
		"temp3_input": "200000", // out of range, ignored
	})

	temp, ok := readLinuxHwmonTemperature(base)
	if !ok || temp != 61.5 {
		t.Fatalf("got (%v, %v), want (61.5, true)", temp, ok)
	}

	// When no preferred driver exists, falls back to generic hwmon.
	fallbackDir := t.TempDir()
	h0 := filepath.Join(fallbackDir, "hwmon0")
	if err := os.MkdirAll(h0, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h0, "name"), []byte("pch_cannonlake\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h0, "temp1_input"), []byte("48250\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	temp, ok = readLinuxHwmonTemperature(fallbackDir)
	if !ok || temp != 48.3 {
		t.Fatalf("got (%v, %v), want (48.3, true)", temp, ok)
	}

	// Missing directory is fail-soft.
	if _, ok := readLinuxHwmonTemperature(filepath.Join(base, "does-not-exist")); ok {
		t.Fatal("expected ok=false for missing hwmon directory")
	}
}

func TestMapNativeLinuxUpdateStatus(t *testing.T) {
	if got := mapNativeLinuxUpdateStatus(native.LinuxUpdateStatus{}); got != nil {
		t.Fatalf("expected nil for empty status, got %+v", got)
	}
	mapped := mapNativeLinuxUpdateStatus(native.LinuxUpdateStatus{
		PendingReboot: true,
		RebootReason:  "/var/run/reboot-required",
		Source:        "apt",
		Updates: []native.LinuxPendingUpdate{
			{
				Name:             "openssl",
				CurrentVersion:   "3.0.1",
				AvailableVersion: "3.0.2",
				Repository:       "noble-updates",
				Source:           "apt",
			},
		},
	})
	if mapped == nil || !mapped.PendingReboot || mapped.Source != "apt" || len(mapped.Updates) != 1 || mapped.Updates[0].Name != "openssl" {
		t.Fatalf("unexpected mapped status: %+v", mapped)
	}
}
