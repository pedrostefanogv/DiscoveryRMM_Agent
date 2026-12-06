package app

import (
	"testing"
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
	if got := clampRecordingMaxSeconds(0); got != 120 {
		t.Fatalf("expected default 120s, got %d", got)
	}
	if got := clampRecordingMaxSeconds(2); got != 5 {
		t.Fatalf("expected min 5s, got %d", got)
	}
	if got := clampRecordingMaxSeconds(300); got != 120 {
		t.Fatalf("expected max 120s, got %d", got)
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
	if err := a.StartScreenRecording("invalid-dest", 60); err == nil {
		t.Fatalf("expected error for invalid destination")
	}

	a.screenRecMu.Lock()
	a.screenRecActive = true
	a.screenRecMu.Unlock()
	if err := a.StartScreenRecording("chat", 60); err == nil {
		t.Fatalf("expected error starting concurrent recording")
	}
}
