//go:build windows

package remotesession

import "testing"

func TestBandwidthGate_HardCapSeparatesAutoFromExplicitCaps(t *testing.T) {
	g := NewBandwidthGate(defaultBandwidthGateConfig())
	if got := g.HardCapKbps(); got != 0 {
		t.Fatalf("HD default sem servidor deve ser 0, obteve %d", got)
	}
	g.SetMode(BandwidthAuto, 0)
	if g.CeilingKbps() <= 0 {
		t.Fatal("o teto legado do Auto existe, mas não deve ser um limite duro")
	}
	if got := g.HardCapKbps(); got != 0 {
		t.Fatalf("Auto sem ServerMax não pode capar pelo teto legado, obteve %d", got)
	}
	g.SetLimits(1000, 30000, 2000, 6000)
	if got := g.HardCapKbps(); got != 6000 {
		t.Fatalf("Auto deve respeitar ServerMax=6000, obteve %d", got)
	}

	g2 := NewBandwidthGate(defaultBandwidthGateConfig())
	g2.SetLimits(1000, 30000, 2000, 8000)
	g2.SetMode(BandwidthManual, 10000)
	if got := g2.HardCapKbps(); got != 8000 {
		t.Fatalf("manual não pode superar o servidor: %d", got)
	}
	g2.SetMode(BandwidthHD, 0)
	if got := g2.HardCapKbps(); got != 8000 {
		t.Fatalf("HD continua sujeito ao ServerMax: %d", got)
	}
	g2.SetLimits(1000, 30000, 2000, 0) // SetLimits não zera serverMax (preserva) — não é uma entrada pública de reset
}

func TestUpdateNetworkMetrics_LowBitrateDoesNotMoveAutoGateCeiling(t *testing.T) {
	qm := NewQualityManager(QualityConfig{})
	g := NewBandwidthGate(defaultBandwidthGateConfig())
	g.SetMode(BandwidthAuto, 0)
	before := g.CeilingKbps()
	s := &SessionScreen{quality: &qm, videoRate: NewVideoRateController(), bandwidthGate: g}
	for i := 0; i < 5; i++ {
		s.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvKbps: 50, RecvFrames: 20, Samples: 120})
	}
	if got := g.CeilingKbps(); got != before {
		t.Fatalf("bitrate baixo de conteúdo leve moveu o teto Auto: %v -> %v", before, got)
	}
}
