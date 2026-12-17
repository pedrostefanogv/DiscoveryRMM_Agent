package app

import (
	"context"
	"os"
	"testing"

	"discovery/app/core/screenshot"
)

func TestNormalizeRecordingDestination(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"new-ticket", "new-ticket", false},
		{"new_ticket", "new-ticket", false},
		{"comment", "comment", false},
		{"chat", "chat", false},
		{"unknown", "", true},
		{"", "", true},
	}
	for _, tc := range cases {
		got, err := normalizeRecordingDestination(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("normalizeRecordingDestination(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Fatalf("normalizeRecordingDestination(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestClampRecordingMaxSeconds(t *testing.T) {
	if got := clampRecordingMaxSeconds(0); got != 0 {
		t.Fatalf("expected 0 (unlimited) when sec<=0, got %d", got)
	}
	if got := clampRecordingMaxSeconds(2); got != 5 {
		t.Fatalf("expected min 5s, got %d", got)
	}
	if got := clampRecordingMaxSeconds(300); got != 300 {
		t.Fatalf("expected 300s, got %d", got)
	}
	if got := clampRecordingMaxSeconds(45); got != 45 {
		t.Fatalf("expected 45s, got %d", got)
	}
}

func TestScreenRecording_RejectsConcurrentStartAndNoActiveStop(t *testing.T) {
	a := &App{}
	if err := a.StopScreenRecording(); err == nil {
		t.Fatalf("expected error stopping when no recording is active")
	}
	if err := a.CancelScreenRecording(); err == nil {
		t.Fatalf("expected error cancelling when no recording is active")
	}
	if err := a.BeginScreenRecording(); err == nil {
		t.Fatalf("expected error beginning when not in ready state")
	}
	if err := a.PauseScreenRecording(); err == nil {
		t.Fatalf("expected error pausing when not recording")
	}
	if err := a.ResumeScreenRecording(); err == nil {
		t.Fatalf("expected error resuming when not paused")
	}
	if err := a.StartScreenRecording("invalid-dest", 60); err == nil {
		t.Fatalf("expected error for invalid destination")
	}

	a.screenRecMu.Lock()
	a.screenRecActive = true
	a.screenRecState = recStateReady
	a.screenRecMu.Unlock()
	if err := a.StartScreenRecording("chat", 60); err == nil {
		t.Fatalf("expected error starting concurrent recording")
	}
}

func TestScreenRecording_ReadyCancelAndPauseResumeTransitions(t *testing.T) {
	a := &App{}

	if err := a.StartScreenRecording("chat", 0); err != nil {
		t.Fatalf("StartScreenRecording failed: %v", err)
	}
	st := a.GetScreenRecordingState()
	if st["active"] != true || st["state"] != recStateReady || st["maxSec"] != 0 {
		t.Fatalf("unexpected ready state: %+v", st)
	}

	if err := a.SetScreenRecordingMonitor(0); err != nil {
		t.Fatalf("SetScreenRecordingMonitor(0) failed: %v", err)
	}
	if err := a.SetScreenRecordingMonitor(99); err == nil {
		t.Fatalf("expected SetScreenRecordingMonitor(99) to fail")
	}

	// Em ready, Stop/Pause/Resume devem falhar; Cancel deve voltar para idle.
	if err := a.StopScreenRecording(); err == nil {
		t.Fatalf("expected StopScreenRecording to fail in ready state")
	}
	if err := a.PauseScreenRecording(); err == nil {
		t.Fatalf("expected PauseScreenRecording to fail in ready state")
	}
	if err := a.CancelScreenRecording(); err != nil {
		t.Fatalf("CancelScreenRecording from ready failed: %v", err)
	}
	st = a.GetScreenRecordingState()
	if st["active"] != false || st["state"] != recStateIdle {
		t.Fatalf("expected idle state after cancel from ready, got %+v", st)
	}

	// Simula estado recording para validar Pause <-> Resume e Stop.
	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.screenRecMu.Lock()
	a.screenRecActive = true
	a.screenRecState = recStateRecording
	a.screenRecDest = "comment"
	a.screenRecMaxSec = 0
	a.screenRecCancel = cancel
	a.screenRecMu.Unlock()

	if err := a.PauseScreenRecording(); err != nil {
		t.Fatalf("PauseScreenRecording failed: %v", err)
	}
	if got := a.GetScreenRecordingState()["state"]; got != recStatePaused {
		t.Fatalf("expected paused state, got %v", got)
	}
	if err := a.PauseScreenRecording(); err == nil {
		t.Fatalf("expected PauseScreenRecording to fail when already paused")
	}

	if err := a.ResumeScreenRecording(); err != nil {
		t.Fatalf("ResumeScreenRecording failed: %v", err)
	}
	if got := a.GetScreenRecordingState()["state"]; got != recStateRecording {
		t.Fatalf("expected recording state after resume, got %v", got)
	}

	if err := a.StopScreenRecording(); err != nil {
		t.Fatalf("StopScreenRecording failed: %v", err)
	}
	if got := a.GetScreenRecordingState()["state"]; got != recStateProcessing {
		t.Fatalf("expected processing state after stop, got %v", got)
	}
}

func TestScreenRecording_StoreAndDiscardFile(t *testing.T) {
	tmp, err := os.CreateTemp("", "discovery-rec-test-*.mp4")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	path := tmp.Name()
	_, _ = tmp.WriteString("fake-mp4")
	_ = tmp.Close()

	a := &App{}
	id := a.storeRecordedFile(&screenshot.RecordResult{
		FileName:  "gravacao-test.mp4",
		MimeType:  "video/mp4",
		FilePath:  path,
		SizeBytes: 8,
	})
	if id == "" {
		t.Fatalf("expected non-empty recordingId")
	}
	if _, ok := a.peekRecordedFile(id); !ok {
		t.Fatalf("expected stored file to be peekable")
	}
	if err := a.DiscardScreenRecordingFile(id); err != nil {
		t.Fatalf("DiscardScreenRecordingFile: %v", err)
	}
	if _, ok := a.peekRecordedFile(id); ok {
		t.Fatalf("expected stored file to be removed after discard")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		_ = os.Remove(path)
		t.Fatalf("expected temp file to be deleted from disk")
	}
}
