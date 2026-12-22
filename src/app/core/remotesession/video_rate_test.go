package remotesession

import "testing"

func TestVideoQualityBitrate_H264CurveIsSubstantialAndClamped(t *testing.T) {
	if got := videoQualityBitrateKbps(10, 1920, 1080, 30, "h264"); got != 622 {
		t.Fatalf("10%% 1080p30 = %d, esperado 622", got)
	}
	if got := videoQualityBitrateKbps(90, 1920, 1080, 30, "h264"); got != 9331 {
		t.Fatalf("90%% 1080p30 = %d, esperado 9331", got)
	}
	if got := videoQualityBitrateKbps(90, 1920, 1080, 30, "av1"); got != 6998 {
		t.Fatalf("AV1 deveria usar 75%% do orçamento, obteve %d", got)
	}
	if got := videoQualityBitrateKbps(10, 320, 180, 2, "h264"); got != videoBitrateMinKbps {
		t.Fatalf("piso não aplicado: %d", got)
	}
	if got := videoQualityBitrateKbps(90, 7680, 4320, 60, "h264"); got != videoBitrateMaxKbps {
		t.Fatalf("teto não aplicado: %d", got)
	}
	prev := 0
	for q := 10; q <= 90; q += 10 {
		got := videoQualityBitrateKbps(q, 1920, 1080, 30, "h264")
		if got < prev {
			t.Fatalf("curva não monotônica em %d: %d < %d", q, got, prev)
		}
		prev = got
	}
}

func TestVideoRateController_QualityWinsAndCapsOnlyReduce(t *testing.T) {
	c := NewVideoRateController()
	c.SetFrame(1920, 1080, 30, "h264")
	d := c.SetQuality(10)
	if d.TargetKbps != 622 || d.Limiter != "quality" {
		t.Fatalf("10%%: %+v", d)
	}
	d = c.SetQuality(90)
	if d.TargetKbps != 9331 || d.Limiter != "quality" {
		t.Fatalf("90%%: %+v", d)
	}

	// Teto zero = sem limite. Deve continuar valendo o desejado, não retornar.
	d = c.SetHardCap(0)
	if d.TargetKbps != 9331 {
		t.Fatalf("HD sem teto deveria manter o alvo de 90%%: %+v", d)
	}
	d = c.SetHardCap(10000)
	if d.TargetKbps != 8500 || d.Limiter != "bandwidth" {
		t.Fatalf("85%% do teto: %+v", d)
	}
	d = c.SetRTCPEstimate(5000)
	if d.TargetKbps != 4500 || d.Limiter != "remb" {
		t.Fatalf("90%% do REMB: %+v", d)
	}

	// Queda do REMB é imediata; aumento só depois de três confirmações.
	d = c.SetRTCPEstimate(2000)
	if d.TargetKbps != 1800 {
		t.Fatalf("queda REMB: %+v", d)
	}
	d = c.SetRTCPEstimate(7000)
	if d.TargetKbps != 1800 {
		t.Fatalf("subida sem confirmação: %+v", d)
	}
	d = c.SetRTCPEstimate(7000)
	if d.TargetKbps != 1800 {
		t.Fatalf("segunda confirmação não deve subir: %+v", d)
	}
	d = c.SetRTCPEstimate(7000)
	if d.TargetKbps != 6300 {
		t.Fatalf("terceira confirmação deveria subir para 6300: %+v", d)
	}
	d = c.SetRTCPEstimate(0)
	if d.TargetKbps != 8500 {
		t.Fatalf("sem REMB o teto manual volta a mandar: %+v", d)
	}
	d = c.SetHardCap(0)
	if d.TargetKbps != 9331 {
		t.Fatalf("sem cap algum volta ao desejado: %+v", d)
	}
}

func TestVideoRateController_FrameChangeRecalculates(t *testing.T) {
	c := NewVideoRateController()
	c.SetQuality(90)
	if got := c.SetFrame(1280, 720, 30, "h264").TargetKbps; got != 4147 {
		t.Fatalf("720p=%d", got)
	}
	if got := c.SetFrame(0, 0, 15, "").TargetKbps; got != 2074 {
		t.Fatalf("metade do FPS=%d", got)
	}
	if got := c.SetFrame(0, 0, 15, "av1").TargetKbps; got != 1555 {
		t.Fatalf("AV1=%d", got)
	}
	if got := c.SetFrame(0, 0, 0, "h264").TargetKbps; got != 4147 {
		t.Fatalf("FPS ilimitado deve usar nominal de 30, não o FPS anterior: %d", got)
	}
}
