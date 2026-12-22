package remotesession

import (
	"testing"
	"time"
)

func prepAutoQuality(t *testing.T, start int) (*QualityManager, *float64, time.Time) {
	t.Helper()
	qm := NewQualityManager(QualityConfig{})
	qm.autoImageQ = start
	qm.current.overrideImageQ = start
	qm.lastAdaptTime = time.Now().Add(-3 * time.Second)
	qm.netstatsSeen = false
	old := sampleCPUPercent
	cpu := 5.0
	sampleCPUPercent = func() float64 { return cpu }
	t.Cleanup(func() { sampleCPUPercent = old })
	return &qm, &cpu, time.Now()
}

func TestAutoQuality_LowBitrateOfLightContentDoesNotLowerQuality(t *testing.T) {
	qm, _, now := prepAutoQuality(t, 50)
	qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvKbps: 50, RecvFrames: 20, Samples: 120}, now)
	if got := qm.current.overrideImageQ; got != 50 {
		t.Fatalf("bitrate baixo não é congestão; qualidade mudou para %d", got)
	}
}

func TestAutoQuality_OldFeedbackNeverAdapts(t *testing.T) {
	qm, _, now := prepAutoQuality(t, 50)
	qm.UpdateNetworkMetrics(NetworkFeedback{RTTMs: 5000, RecvKbps: 10, RecvFrames: 20}, now)
	if got := qm.current.overrideImageQ; got != 50 {
		t.Fatalf("viewer antigo não tem evidência; qualidade mudou para %d", got)
	}
}

func TestAutoQuality_LossLowersAndThreeGoodWindowsRecover(t *testing.T) {
	qm, _, now := prepAutoQuality(t, 50)
	qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 5}, now)
	if got := qm.current.overrideImageQ; got != 40 {
		t.Fatalf("perda de 5%% deveria descer para 40, obteve %d", got)
	}
	good := NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 0.2, JitterMs: 5, FrameAgeMs: 30, RTTMs: 50}
	for i := 1; i <= 2; i++ {
		qm.UpdateNetworkMetrics(good, now.Add(time.Duration(i)*3*time.Second))
		if got := qm.current.overrideImageQ; got != 40 {
			t.Fatalf("subida antes de 3 janelas boas (i=%d): %d", i, got)
		}
	}
	qm.UpdateNetworkMetrics(good, now.Add(9*time.Second))
	if got := qm.current.overrideImageQ; got != 50 {
		t.Fatalf("três janelas boas deveriam recuperar para 50, obteve %d", got)
	}
}

func TestAutoQuality_JitterQueueAndHostLoadAreEvidence(t *testing.T) {
	cases := []struct {
		name                   string
		loss, jitter, age, rtt float64
	}{
		{"perda", 4, 0, 0, 0}, {"jitter", 0, 45, 0, 0},
		{"fila", 0, 0, 300, 0}, {"rtt", 0, 0, 0, 300},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qm, _, now := prepAutoQuality(t, 50)
			qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: tc.loss, JitterMs: tc.jitter, FrameAgeMs: tc.age, RTTMs: tc.rtt}, now)
			if got := qm.current.overrideImageQ; got != 40 {
				t.Fatalf("evidência %s deveria descer, obteve %d", tc.name, got)
			}
		})
	}
	qm, cpu, now := prepAutoQuality(t, 50)
	*cpu = 90
	qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100}, now)
	if got := qm.current.overrideImageQ; got != 40 {
		t.Fatalf("CPU 90%% deveria descer, obteve %d", got)
	}
}

func TestAutoQuality_StartsWithAtLeastThirtyAndManualNeverAdapts(t *testing.T) {
	if got := SeedAutoImageQualityFrom(2, 100, 100); got != 30 {
		t.Fatalf("máquina fraca deve iniciar em 30%%, não em 10/20: %d", got)
	}
	qm, _, now := prepAutoQuality(t, 50)
	qm.SetManualMode(true)
	qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 90}, now)
	if got := qm.current.overrideImageQ; got != 50 {
		t.Fatalf("manual não pode adaptar: %d", got)
	}
}
