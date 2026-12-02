//go:build windows

package platform

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestDecideWatchdogAction(t *testing.T) {
	cases := []struct {
		name             string
		currentState     uint32
		startType        uint32
		updateInProgress bool
		want             ServiceWatchdogDecision
	}{
		{
			name:         "stopped e auto start deve iniciar",
			currentState: windows.SERVICE_STOPPED,
			startType:    windows.SERVICE_AUTO_START,
			want:         WatchdogStartService,
		},
		{
			name:         "ja em execucao nao faz nada",
			currentState: windows.SERVICE_RUNNING,
			startType:    windows.SERVICE_AUTO_START,
			want:         WatchdogNoopAlreadyRunning,
		},
		{
			name:         "start pending nao faz nada",
			currentState: windows.SERVICE_START_PENDING,
			startType:    windows.SERVICE_AUTO_START,
			want:         WatchdogNoopStartPending,
		},
		{
			name:         "continue pending nao faz nada",
			currentState: windows.SERVICE_CONTINUE_PENDING,
			startType:    windows.SERVICE_AUTO_START,
			want:         WatchdogNoopStartPending,
		},
		{
			name:         "stop pending nao faz nada",
			currentState: windows.SERVICE_STOP_PENDING,
			startType:    windows.SERVICE_AUTO_START,
			want:         WatchdogNoopStopPending,
		},
		{
			name:         "servico desativado nao inicia",
			currentState: windows.SERVICE_STOPPED,
			startType:    windows.SERVICE_DISABLED,
			want:         WatchdogNoopDisabled,
		},
		{
			name:         "servico manual nao inicia",
			currentState: windows.SERVICE_STOPPED,
			startType:    windows.SERVICE_DEMAND_START,
			want:         WatchdogNoopManualOrOther,
		},
		{
			name:             "update em andamento nao interfere",
			currentState:     windows.SERVICE_STOPPED,
			startType:        windows.SERVICE_AUTO_START,
			updateInProgress: true,
			want:             WatchdogNoopUpdateInProgress,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideWatchdogAction(tc.currentState, tc.startType, tc.updateInProgress)
			if got != tc.want {
				t.Fatalf("DecideWatchdogAction(%d, %d, %v) = %s, want %s",
					tc.currentState, tc.startType, tc.updateInProgress, got, tc.want)
			}
		})
	}
}

func TestIsUpdateInProgress(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "discovery-service.exe")
	bakPath := exePath + ".bak_update"

	now := time.Now()
	if isUpdateInProgress(exePath, now) {
		t.Fatal("esperava false quando .bak_update não existe")
	}

	if err := os.WriteFile(bakPath, []byte("bak"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if !isUpdateInProgress(exePath, now) {
		t.Fatal("esperava true quando .bak_update é recente")
	}

	old := now.Add(-20 * time.Minute)
	if err := os.Chtimes(bakPath, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if isUpdateInProgress(exePath, now) {
		t.Fatal("esperava false quando .bak_update é antigo (>15m)")
	}
}

func TestBuildWatchdogTaskXML(t *testing.T) {
	if _, err := BuildWatchdogTaskXML("", 10); err == nil {
		t.Fatal("esperava erro para exePath vazio")
	}

	exePath := `C:\Program Files\Discovery & RMM\discovery-service.exe`
	xmlStr, err := BuildWatchdogTaskXML(exePath, 0)
	if err != nil {
		t.Fatalf("BuildWatchdogTaskXML falhou: %v", err)
	}

	var parsed any
	if err := xml.Unmarshal([]byte(xmlStr), &parsed); err != nil {
		t.Fatalf("XML inválido: %v\n%s", err, xmlStr)
	}

	requiredSnippets := []string{
		"<Interval>PT10M</Interval>",
		"<UserId>S-1-5-18</UserId>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		"Microsoft-Windows-Power-Troubleshooter",
		"<BootTrigger>",
		"<LogonTrigger>",
		"<EventTrigger>",
		"<Arguments>--ensure-service-running</Arguments>",
		`C:\Program Files\Discovery &amp; RMM\discovery-service.exe`,
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(xmlStr, snippet) {
			t.Errorf("XML não contém %q", snippet)
		}
	}
}
