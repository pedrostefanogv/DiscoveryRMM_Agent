package inventory

import "testing"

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
