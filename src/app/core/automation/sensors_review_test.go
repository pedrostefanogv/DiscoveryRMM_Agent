//go:build windows

package automation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSensorWMINamespacesHaveBackslashes(t *testing.T) {
	if !strings.Contains(sensorSmartScript, `root\wmi`) {
		t.Fatalf("sensorSmartScript sem barra invertida em root\\wmi: %s", sensorSmartScript)
	}
	if !strings.Contains(sensorBitLockerScript, `root\cimv2\security\microsoftvolumeencryption`) {
		t.Fatalf("sensorBitLockerScript sem barra invertida no namespace CIM")
	}
	if !strings.Contains(sensorDefenderScript, `root\SecurityCenter2`) {
		t.Fatalf("sensorDefenderScript sem barra invertida em root\\SecurityCenter2")
	}
}

func TestIISBindingScriptPopulatesOut(t *testing.T) {
	if !strings.Contains(iisBindingScript, "$out = @(Get-WebBinding") {
		t.Fatalf("iisBindingScript nao atribui resultados a $out: %s", iisBindingScript)
	}
}

func TestBandwidthDeltaModular32Bit(t *testing.T) {
	prev := sensorInterfaceCounters{rx: 0xffffff00, tx: 100, is32Bit: true}
	curr := sensorInterfaceCounters{rx: 0x00000100, tx: 200, is32Bit: true}
	rxBps, txBps := sensorInterfaceDeltaBps(prev, curr, 1.0)
	if rxBps != 512 {
		t.Fatalf("rxBps wrap 32-bit = %v, want 512", rxBps)
	}
	if txBps != 100 {
		t.Fatalf("txBps = %v, want 100", txBps)
	}
}

func TestPhase3FileAgeAndFolderSize(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	older := filepath.Join(dir, "backup-1.bak")
	newer := filepath.Join(dir, "backup-2.bak")
	if err := os.WriteFile(older, []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("12345678"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(older, now.Add(-120*time.Minute), now.Add(-120*time.Minute))
	_ = os.Chtimes(newer, now.Add(-30*time.Minute), now.Add(-30*time.Minute))

	col := collectFileAgeSampleAt(filepath.Join(dir, "*.bak"), now)
	if col.Err != "" {
		t.Fatalf("unexpected err: %s", col.Err)
	}
	if col.Measure.FileExists == nil || !*col.Measure.FileExists {
		t.Fatal("esperava FileExists=true")
	}
	if col.Measure.FileCount == nil || *col.Measure.FileCount != 2 {
		t.Fatalf("FileCount = %v, want 2", col.Measure.FileCount)
	}
	if col.Measure.FileAgeMinutes == nil || *col.Measure.FileAgeMinutes < 29 || *col.Measure.FileAgeMinutes > 31 {
		t.Fatalf("FileAgeMinutes = %v, want ~30", col.Measure.FileAgeMinutes)
	}
	if col.Measure.FileSizeBytes == nil || *col.Measure.FileSizeBytes != 8 {
		t.Fatalf("FileSizeBytes = %v, want 8", col.Measure.FileSizeBytes)
	}

	missing := collectFileAgeSampleAt(filepath.Join(dir, "*.missing"), now)
	if missing.Measure.FileExists == nil || *missing.Measure.FileExists {
		t.Fatalf("esperava FileExists=false para arquivo ausente")
	}

	folder := collectFolderSizeSampleWith(dir, 0, 100)
	if folder.Err != "" {
		t.Fatalf("folder err: %s", folder.Err)
	}
	if folder.Measure.FolderSizeBytes == nil || *folder.Measure.FolderSizeBytes != 12 {
		t.Fatalf("FolderSizeBytes = %v, want 12", folder.Measure.FolderSizeBytes)
	}
	if folder.Measure.FileCount == nil || *folder.Measure.FileCount != 2 {
		t.Fatalf("FileCount = %v, want 2", folder.Measure.FileCount)
	}
}

func TestPhase3ScheduledTaskTargetAndParse(t *testing.T) {
	path, name, err := splitScheduledTaskTarget(`\Backups\Nightly`)
	if err != nil || path != `\Backups\` || name != "Nightly" {
		t.Fatalf("split = (%q, %q, %v)", path, name, err)
	}
	if _, _, err := splitScheduledTaskTarget(`bad'; rm -rf`); err == nil {
		t.Fatal("esperava erro para caractere de injecao")
	}

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	col, err := parseScheduledTaskJSON(`{"found":true,"state":"Ready","lastResult":0,"lastRunAt":"2026-12-21T11:00:00Z","missedRuns":1}`, now)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if col.Measure.ScheduledTaskAgeMinutes == nil || *col.Measure.ScheduledTaskAgeMinutes != 60 {
		t.Fatalf("age = %v, want 60", col.Measure.ScheduledTaskAgeMinutes)
	}
}

func TestPhase3WindowsUpdateParse(t *testing.T) {
	rep, err := parseWindowsUpdateJSON(`warning line\n{"pending":3,"critical":1,"security":2}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if rep.Pending != 3 || rep.Critical != 1 || rep.Security != 2 {
		t.Fatalf("report = %+v", rep)
	}
}
