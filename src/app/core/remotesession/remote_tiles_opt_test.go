//go:build windows

package remotesession

import (
	"testing"
	"time"
)

func TestBufferbloatDetectionReducesQualityAndFps(t *testing.T) {
	qm, cpu, now := prepAutoQuality(t, 70)
	*cpu = 20.0
	qm.SetProfile("unlimited")

	// Baseline saudável: RTT 15ms
	base := NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 0.0, JitterMs: 2, FrameAgeMs: 10, RTTMs: 15}
	qm.UpdateNetworkMetrics(base, now)
	if qm.IsBufferbloatActive() {
		t.Fatalf("não deveria detectar bufferbloat no baseline 15ms")
	}

	// Latência carregada 135ms (mesmo com 0% perda e abaixo de 250ms fixos)
	bloated := NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 0.0, JitterMs: 10, FrameAgeMs: 20, RTTMs: 135}
	qm.UpdateNetworkMetrics(bloated, now.Add(3*time.Second))
	if !qm.IsBufferbloatActive() {
		t.Fatalf("esperava detectar bufferbloat em 135ms sobre baseline 15ms")
	}
	if got := qm.Current().EffectiveJpegQuality(); got >= 70 {
		t.Fatalf("esperava redução de qualidade sob bufferbloat, obtido %d", got)
	}
	if got := qm.Current().EffectiveFps(); got != 20 {
		t.Fatalf("esperava step-down de FPS para 20 sob bufferbloat, obtido %d", got)
	}
}

func TestViewportDownscaleCalculation(t *testing.T) {
	qm := NewQualityManager(defaultProfiles["unlimited"])
	s := &SessionScreen{
		quality: &qm,
	}
	s.SetViewport(1600, 900, 1.0, "fit")
	scale := s.computeEffectiveScaleFactor(3440, 1440, 1.0)
	if scale >= 1.0 || scale < 0.45 {
		t.Fatalf("escala inesperada para 3440x1440 em 1600x900: %v", scale)
	}
	scaledW := int(3440 * scale)
	if scaledW < 1580 || scaledW > 1620 {
		t.Fatalf("largura escalada esperada ~1600px, obtido %d (scale=%v)", scaledW, scale)
	}

	// Modo native deve manter 100%
	s.SetViewport(1600, 900, 1.0, "native")
	if got := s.computeEffectiveScaleFactor(3440, 1440, 1.0); got != 1.0 {
		t.Fatalf("modo native deveria retornar 1.0, obtido %v", got)
	}
}

func TestTilesModeDisablesVideoStream(t *testing.T) {
	s := &SessionScreen{}
	s.ConfigureVideoStream(WebRtcPolicy{VideoCodecMode: "tiles", NatsHardwareVideoEnabled: true})
	s.viewerWebCodecs.Store(true)
	if s.isVideoStreamActive("video/H264") {
		t.Fatalf("modo tiles nunca deve ativar vídeo RTP/HVID")
	}
}
