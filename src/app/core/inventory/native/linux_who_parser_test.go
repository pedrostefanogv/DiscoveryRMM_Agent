package native

import (
	"testing"
	"time"
)

func TestParseWhoOutputISO(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	sample := []byte(
		"alice    pts/0        2026-12-29 14:30 (192.168.1.10)\n" +
			"bob      tty1         2026-12-30 08:15:20\n",
	)
	sessions := parseWhoOutput(sample, now)
	if len(sessions) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(sessions), sessions)
	}
	want0 := time.Date(2026, 12, 29, 14, 30, 0, 0, time.UTC)
	if sessions[0].User != "alice" || sessions[0].TTY != "pts/0" || sessions[0].Host != "192.168.1.10" || !sessions[0].HasTime || !sessions[0].LogonAt.Equal(want0) {
		t.Fatalf("unexpected session[0]: %+v", sessions[0])
	}
	want1 := time.Date(2026, 12, 30, 8, 15, 20, 0, time.UTC)
	if sessions[1].User != "bob" || sessions[1].TTY != "tty1" || sessions[1].Host != "" || !sessions[1].HasTime || !sessions[1].LogonAt.Equal(want1) {
		t.Fatalf("unexpected session[1]: %+v", sessions[1])
	}
}

func TestParseWhoOutputShortMonthAndYearWrap(t *testing.T) {
	// Early January: a Dec 31 login belongs to the previous year.
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	sample := []byte("charlie  pts/1        Dec 31 23:45 (10.0.0.5)\n")
	sessions := parseWhoOutput(sample, now)
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
	want := time.Date(2025, 12, 31, 23, 45, 0, 0, time.UTC)
	if !sessions[0].HasTime || !sessions[0].LogonAt.Equal(want) {
		t.Fatalf("got time %v (hasTime=%v), want %v", sessions[0].LogonAt, sessions[0].HasTime, want)
	}
	if sessions[0].Host != "10.0.0.5" {
		t.Fatalf("got host %q, want 10.0.0.5", sessions[0].Host)
	}
}

func TestParseWhoOutputFallbackWithoutTimestamp(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	sample := []byte("dave     pts/2        (:0)\n")
	sessions := parseWhoOutput(sample, now)
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
	if sessions[0].User != "dave" || sessions[0].TTY != "pts/2" || sessions[0].HasTime || sessions[0].Host != ":0" {
		t.Fatalf("unexpected session: %+v", sessions[0])
	}
}
