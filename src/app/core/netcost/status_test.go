package netcost

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMapRawCost(t *testing.T) {
	cases := []struct {
		name        string
		raw         uint32
		wantKnown   bool
		wantType    string
		wantMetered bool
		wantSev     string
		wantRoaming bool
		wantOver    bool
		wantAppr    bool
	}{
		{
			name:        "unknown",
			raw:         CostUnknown,
			wantKnown:   false,
			wantType:    CostTypeUnknown,
			wantMetered: false,
			wantSev:     SeverityNone,
		},
		{
			name:        "unrestricted",
			raw:         CostUnrestricted,
			wantKnown:   true,
			wantType:    CostTypeUnrestricted,
			wantMetered: false,
			wantSev:     SeverityNone,
		},
		{
			name:        "fixed",
			raw:         CostFixed,
			wantKnown:   true,
			wantType:    CostTypeFixed,
			wantMetered: true,
			wantSev:     SeverityMetered,
		},
		{
			name:        "variable",
			raw:         CostVariable,
			wantKnown:   true,
			wantType:    CostTypeVariable,
			wantMetered: true,
			wantSev:     SeverityHigh,
		},
		{
			name:        "fixed approaching limit",
			raw:         CostFixed | CostApproachingDataLimit,
			wantKnown:   true,
			wantType:    CostTypeFixed,
			wantMetered: true,
			wantSev:     SeverityHigh,
			wantAppr:    true,
		},
		{
			name:        "variable roaming",
			raw:         CostVariable | CostRoaming,
			wantKnown:   true,
			wantType:    CostTypeVariable,
			wantMetered: true,
			wantSev:     SeverityCritical,
			wantRoaming: true,
		},
		{
			name:        "fixed over limit",
			raw:         CostFixed | CostOverDataLimit,
			wantKnown:   true,
			wantType:    CostTypeFixed,
			wantMetered: true,
			wantSev:     SeverityCritical,
			wantOver:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := MapRawCost(tc.raw)
			if st.Known != tc.wantKnown {
				t.Fatalf("Known=%v want %v", st.Known, tc.wantKnown)
			}
			if st.CostType != tc.wantType {
				t.Fatalf("CostType=%q want %q", st.CostType, tc.wantType)
			}
			if st.Metered != tc.wantMetered {
				t.Fatalf("Metered=%v want %v", st.Metered, tc.wantMetered)
			}
			if st.Severity != tc.wantSev {
				t.Fatalf("Severity=%q want %q", st.Severity, tc.wantSev)
			}
			if st.Roaming != tc.wantRoaming {
				t.Fatalf("Roaming=%v want %v", st.Roaming, tc.wantRoaming)
			}
			if st.OverDataLimit != tc.wantOver {
				t.Fatalf("OverDataLimit=%v want %v", st.OverDataLimit, tc.wantOver)
			}
			if st.ApproachingDataLimit != tc.wantAppr {
				t.Fatalf("ApproachingDataLimit=%v want %v", st.ApproachingDataLimit, tc.wantAppr)
			}
			if tc.wantMetered && st.Reason == "" {
				t.Fatalf("expected non-empty Reason for metered state")
			}
			if !tc.wantMetered && st.Reason != "" {
				t.Fatalf("expected empty Reason for unmetered state, got %q", st.Reason)
			}
		})
	}
}

func TestReadCacheAndFailOpen(t *testing.T) {
	t.Setenv(EnvOverride, "")
	InvalidateCache()

	origRead := readRawCostFn
	origNow := nowFn
	origTTL := cacheTTL
	t.Cleanup(func() {
		readRawCostFn = origRead
		nowFn = origNow
		cacheTTL = origTTL
		InvalidateCache()
	})

	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	nowFn = func() time.Time { return now }
	cacheTTL = 10 * time.Second

	calls := 0
	currentRaw := CostFixed
	currentOK := true
	readRawCostFn = func() (uint32, bool) {
		calls++
		return currentRaw, currentOK
	}

	st, ok := Read()
	if !ok || !st.Metered || calls != 1 {
		t.Fatalf("first Read got ok=%v metered=%v calls=%d", ok, st.Metered, calls)
	}

	// Dentro do TTL: não chama readRawCostFn novamente.
	currentRaw = CostUnrestricted
	now = now.Add(5 * time.Second)
	st, ok = Read()
	if !ok || !st.Metered || calls != 1 {
		t.Fatalf("cached Read got ok=%v metered=%v calls=%d", ok, st.Metered, calls)
	}

	// Após TTL expirar: re-lê.
	now = now.Add(10 * time.Second)
	st, ok = Read()
	if !ok || st.Metered || calls != 2 {
		t.Fatalf("expired Read got ok=%v metered=%v calls=%d", ok, st.Metered, calls)
	}

	// Fail-open quando API do SO falha.
	InvalidateCache()
	currentOK = false
	metered, st := IsMetered()
	if metered || st.Known {
		t.Fatalf("expected fail-open when OS read fails, got metered=%v known=%v", metered, st.Known)
	}
}

func TestEnvOverride(t *testing.T) {
	t.Setenv(EnvOverride, "roaming")
	metered, st := IsMetered()
	if !metered || !st.Roaming || st.Severity != SeverityCritical {
		t.Fatalf("unexpected override result: metered=%v st=%+v", metered, st)
	}

	t.Setenv(EnvOverride, "unrestricted")
	metered, st = IsMetered()
	if metered || !st.Known || st.CostType != CostTypeUnrestricted {
		t.Fatalf("unexpected unrestricted override result: metered=%v st=%+v", metered, st)
	}
}

func TestWatcherTransitionsAndDedupe(t *testing.T) {
	w := NewWatcher(15 * time.Millisecond)

	var mu sync.Mutex
	seq := []Status{
		MapRawCost(CostFixed),        // inicial
		MapRawCost(CostFixed),        // repetido (não dispara)
		MapRawCost(CostFixed),        // repetido (não dispara)
		MapRawCost(CostUnrestricted), // transição metered -> unrestricted
		MapRawCost(CostUnrestricted), // repetido (não dispara)
	}
	idx := 0
	w.readFn = func() (Status, bool) {
		mu.Lock()
		defer mu.Unlock()
		if idx >= len(seq) {
			return seq[len(seq)-1], true
		}
		s := seq[idx]
		idx++
		return s, s.Known
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type transition struct {
		prev, curr Status
	}
	ch := make(chan transition, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx, func(prev, curr Status) {
			ch <- transition{prev: prev, curr: curr}
		})
	}()

	select {
	case tr := <-ch:
		if !tr.prev.Metered || tr.curr.Metered {
			t.Fatalf("expected metered->unrestricted transition, got prev=%v curr=%v", tr.prev.Metered, tr.curr.Metered)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timeout waiting for transition")
	}

	// Aguarda mais alguns ticks para garantir que não há eventos duplicados.
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done

	if len(ch) != 0 {
		t.Fatalf("expected no duplicate transitions, got %d extra", len(ch))
	}
}
