//go:build linux

package automation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinuxParseProcStatCPU(t *testing.T) {
	// Indices 8 (guest=999) e 9 (guest_nice=888) nao devem entrar no total.
	raw := "cpu  100 0 50 800 50 0 0 0 999 888\ncpu0 50 0 25 400 25 0 0 0 0 0\n"
	idle, total, ok := parseProcStatCPU(raw)
	if !ok {
		t.Fatal("esperava ok=true")
	}
	if idle != 850 || total != 1000 {
		t.Fatalf("idle=%d total=%d, want 850/1000", idle, total)
	}
}

func TestLinuxParseProcMeminfo(t *testing.T) {
	raw := "MemTotal:       16384000 kB\nMemFree:         2048000 kB\nMemAvailable:    8192000 kB\n"
	total, avail, ok := parseProcMeminfo(raw)
	if !ok {
		t.Fatal("esperava ok=true")
	}
	if total != 16384000*1024 || avail != 8192000*1024 {
		t.Fatalf("total=%d avail=%d", total, avail)
	}
}

func TestLinuxParseProcUptime(t *testing.T) {
	sec, ok := parseProcUptime("12345.67 98765.43\n")
	if !ok || sec != 12345.7 {
		t.Fatalf("sec=%v ok=%v, want 12345.7", sec, ok)
	}
}

func TestLinuxParseProcMounts(t *testing.T) {
	raw := strings.Join([]string{
		"proc /proc proc rw 0 0",
		"tmpfs /run tmpfs rw 0 0",
		"/dev/sda1 / ext4 rw 0 0",
		"/dev/sda1 /bind-root ext4 rw 0 0",
		"/dev/sdb1 /mnt/data\\040disk ext4 rw 0 0",
		"/dev/sdc1 /devops ext4 rw 0 0",
		"/dev/sdd1 /runtime ext4 rw 0 0",
		"/dev/sde1 /var/lib/docker/volumes ext4 rw 0 0",
		"/dev/sdf1 /var/lib/containers/storage ext4 rw 0 0",
		"overlay /var/lib/docker/overlay2 overlay rw 0 0",
	}, "\n")
	mounts := parseProcMounts(raw)
	want := []string{"/", "/mnt/data disk", "/devops", "/runtime"}
	if len(mounts) != len(want) {
		t.Fatalf("mounts = %v, want %v", mounts, want)
	}
	for i := range want {
		if mounts[i] != want[i] {
			t.Fatalf("mounts[%d] = %q, want %q (all=%v)", i, mounts[i], want[i], mounts)
		}
	}
}

func TestLinuxParseSystemdShowOutput(t *testing.T) {
	active, load := parseSystemdShowOutput("LoadState=loaded\nActiveState=active\n")
	if active != "active" || load != "loaded" {
		t.Fatalf("got (%q, %q), want (active, loaded)", active, load)
	}
	active, load = parseSystemdShowOutput("LoadState=not-found\nActiveState=inactive\n")
	state, running := mapSystemdState(active, load)
	if state != "NotFound" || running {
		t.Fatalf("got (%q, %v), want (NotFound, false)", state, running)
	}
}

func TestLinuxProcessMatchAndZombie(t *testing.T) {
	if !matchLinuxProcessName("discovery-service", "discovery-servi", "/opt/discovery/discovery-service (deleted)", nil) {
		t.Fatal("esperava casar nome longo via exe (deleted)")
	}
	if !matchLinuxProcessName("my-long-worker-name", "my-long-worker-", "", []byte("/usr/local/bin/my-long-worker-name\x00--flag")) {
		t.Fatal("esperava casar nome longo via cmdline argv[0]")
	}
	if matchLinuxProcessName("nginx", "apache2", "/usr/sbin/apache2", []byte("/usr/sbin/apache2\x00")) {
		t.Fatal("nao deveria casar processo diferente")
	}

	rss, isZombie := parseProcStatus("Name:\tfoo\nState:\tZ (zombie)\nVmRSS:\t   1024 kB\n")
	if !isZombie || rss != 1024*1024 {
		t.Fatalf("zombie=%v rss=%d, want true / %d", isZombie, rss, 1024*1024)
	}
	rss2, isZombie2 := parseProcStatus("Name:\tfoo\nState:\tS (sleeping)\nVmRSS:\t   2048 kB\n")
	if isZombie2 || rss2 != 2048*1024 {
		t.Fatalf("zombie=%v rss=%d, want false / %d", isZombie2, rss2, 2048*1024)
	}
}

func TestLinuxPingTimePatternLocales(t *testing.T) {
	samples := []string{
		"64 bytes from 1.1.1.1: icmp_seq=1 ttl=57 time=12.3 ms",
		"64 bytes de 1.1.1.1: icmp_seq=1 ttl=57 tempo=4,5 ms",
		"64 bytes de 1.1.1.1: icmp_seq=1 ttl=57 tiempo<1 ms",
	}
	for _, s := range samples {
		m := linuxICMPTimePattern.FindStringSubmatch(s)
		if len(m) < 2 {
			t.Fatalf("nao casou RTT em %q", s)
		}
	}
}

func TestLinuxMapSystemdState(t *testing.T) {
	cases := []struct {
		active, load string
		wantState    string
		wantRun      bool
	}{
		{"active", "loaded", "Running", true},
		{"activating", "loaded", "StartPending", false},
		{"inactive", "loaded", "Stopped", false},
		{"failed", "loaded", "Stopped", false},
		{"inactive", "not-found", "NotFound", false},
	}
	for _, tc := range cases {
		s, r := mapSystemdState(tc.active, tc.load)
		if s != tc.wantState || r != tc.wantRun {
			t.Fatalf("(%q,%q) => (%q,%v), want (%q,%v)", tc.active, tc.load, s, r, tc.wantState, tc.wantRun)
		}
	}
}

func TestLinuxWindowsOnlySensorsReturnErrUnsupportedOS(t *testing.T) {
	winOnly := []SensorType{
		SensorTypeADConsistency,
		SensorTypeDefenderStatus,
		SensorTypeBitLocker,
		SensorTypeWindowsUpdateStatus,
		SensorTypeScheduledTaskStatus,
		SensorTypeEventLogRate,
	}
	for _, st := range winOnly {
		cfg := &SensorConfig{Policy: SensorPolicy{SensorType: st}}
		cols := collectSensor(context.Background(), cfg)
		if len(cols) != 1 || cols[0].Err == "" {
			t.Fatalf("sensor %s: esperava erro", st)
		}
		if !strings.Contains(cols[0].Err, ErrUnsupportedOS.Error()) {
			t.Fatalf("sensor %s: erro %q nao contem ErrUnsupportedOS", st, cols[0].Err)
		}
	}
}

func TestLinuxFileAgeAndFolderSize(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "backup.tar.gz")
	if err := os.WriteFile(file, []byte("1234567890"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	now := time.Now().Add(5 * time.Minute)
	ageCol := collectLinuxFileAgeSampleAt(file, now)
	if ageCol.Err != "" || ageCol.Measure.FileExists == nil || !*ageCol.Measure.FileExists {
		t.Fatalf("fileAge = %+v", ageCol)
	}
	if ageCol.Measure.FileSizeBytes == nil || *ageCol.Measure.FileSizeBytes != 10 {
		t.Fatalf("fileSizeBytes = %v, want 10", ageCol.Measure.FileSizeBytes)
	}
	folderCol := collectLinuxFolderSizeSampleWith(context.Background(), dir, 0, 100)
	if folderCol.Err != "" || folderCol.Measure.FolderSizeBytes == nil || *folderCol.Measure.FolderSizeBytes != 10 {
		t.Fatalf("folderSize = %+v", folderCol)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledCol := collectLinuxFolderSizeSampleWith(canceledCtx, dir, 0, 100)
	if !canceledCol.Measure.TimedOut || canceledCol.Err == "" {
		t.Fatalf("esperava timeout no WalkDir com contexto cancelado, got %+v", canceledCol)
	}
}
