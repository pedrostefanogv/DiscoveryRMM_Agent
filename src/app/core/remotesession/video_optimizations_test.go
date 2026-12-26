//go:build windows

package remotesession

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/screen/videoenc"
)

type fakeBitrateVideoEnc struct {
	bitrates []int
	hw       bool
}

func (f *fakeBitrateVideoEnc) Name() string          { return "fake-hw" }
func (f *fakeBitrateVideoEnc) Codec() videoenc.Codec { return videoenc.CodecH264 }
func (f *fakeBitrateVideoEnc) IsHardware() bool      { return f.hw }
func (f *fakeBitrateVideoEnc) EncodeBGRA([]byte, int, time.Duration) (*videoenc.EncodedSample, error) {
	return nil, nil
}
func (f *fakeBitrateVideoEnc) EncodeD3D11Texture(uintptr, time.Duration) (*videoenc.EncodedSample, error) {
	return nil, nil
}
func (f *fakeBitrateVideoEnc) SetBitrate(kbps int) error {
	f.bitrates = append(f.bitrates, kbps)
	return nil
}
func (f *fakeBitrateVideoEnc) ForceKeyframe() {}
func (f *fakeBitrateVideoEnc) Close() error   { return nil }

type rejectingBitrateEnc struct{ fakeBitrateVideoEnc }

func (f *rejectingBitrateEnc) SetBitrate(int) error {
	return errors.New("MFT recusou ajuste dinâmico")
}

func TestSyncVideoBitrateFromGate_QualityAndCapsShareOneTarget(t *testing.T) {
	enc := &fakeBitrateVideoEnc{hw: true}
	q := NewQualityManager(QualityConfig{JpegQuality: 50, Fps: 30})
	q.SetManualMode(true)
	s := &SessionScreen{
		quality:       &q,
		videoRate:     NewVideoRateController(),
		bandwidthGate: NewBandwidthGate(defaultBandwidthGateConfig()),
		videoEnc:      enc,
	}
	s.videoRate.SetFrame(1920, 1080, 30, "h264")
	s.syncVideoBitrateFromGate()
	if len(enc.bitrates) == 0 || enc.bitrates[len(enc.bitrates)-1] != 4044 {
		t.Fatalf("50%% 1080p30 deveria aplicar 4044 kbps, obteve %v", enc.bitrates)
	}

	s.SetImageQuality(90)
	if got := enc.bitrates[len(enc.bitrates)-1]; got != 8087 {
		t.Fatalf("90%% HD HW deveria aplicar 8087 kbps, obteve %d", got)
	}

	// Teto manual menor que a qualidade limita, mas não redefine a qualidade.
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthManual, CeilingKbps: 5000})
	if got := enc.bitrates[len(enc.bitrates)-1]; got != 4250 {
		t.Fatalf("teto 5000 -> 4250, obteve %d", got)
	}
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthManual, CeilingKbps: 4000})
	if got := enc.bitrates[len(enc.bitrates)-1]; got != 3400 {
		t.Fatalf("teto 4000 -> 3400, obteve %d", got)
	}
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthManual, CeilingKbps: 200})
	if got := enc.bitrates[len(enc.bitrates)-1]; got != videoBitrateMinKbps {
		t.Fatalf("piso de 300 kbps, obteve %d", got)
	}

	// HD: teto zero. O alvo de qualidade precisa CONTINUAR sendo aplicado.
	s.SetImageQuality(90)
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthHD})
	if got := enc.bitrates[len(enc.bitrates)-1]; got != 8087 {
		t.Fatalf("HD não pode ficar no bitrate anterior; obteve %d", got)
	}

	// REMB baixa o efetivo; retirá-lo restaura o desejado, sem perder o HD.
	s.SetRTCPBitrateEstimate(2000)
	if got := enc.bitrates[len(enc.bitrates)-1]; got != 1800 {
		t.Fatalf("REMB 2000 -> 1800, obteve %d", got)
	}
	s.SetRTCPBitrateEstimate(0)
	if got := enc.bitrates[len(enc.bitrates)-1]; got != 8087 {
		t.Fatalf("sem REMB volta a 8087, obteve %d", got)
	}
}

func TestObserveNetworkProfile_Hysteresis(t *testing.T) {
	q := NewQualityManager(QualityConfig{})
	s := &SessionScreen{
		quality:       &q,
		bandwidthGate: NewBandwidthGate(defaultBandwidthGateConfig()),
	}

	// 2 janelas < 1500 ainda não ativam AV1
	s.observeNetworkProfile(1200, 15)
	s.observeNetworkProfile(1100, 15)
	if s.preferAV1LowBitrate.Load() {
		t.Fatal("não deveria ativar preferAV1LowBitrate antes de 3 janelas")
	}

	// 3ª janela < 1500 ativa
	s.observeNetworkProfile(1000, 15)
	if !s.preferAV1LowBitrate.Load() {
		t.Fatal("esperava preferAV1LowBitrate=true após 3 janelas < 1500 kbps")
	}

	// Zona neutra (1800 kbps) não desativa
	s.observeNetworkProfile(1800, 15)
	s.observeNetworkProfile(1800, 15)
	s.observeNetworkProfile(1800, 15)
	if !s.preferAV1LowBitrate.Load() {
		t.Fatal("zona neutra 1500..2200 não deveria desativar preferAV1LowBitrate")
	}

	// 3 janelas >= 2200 desativam
	s.observeNetworkProfile(2500, 15)
	s.observeNetworkProfile(2600, 15)
	s.observeNetworkProfile(2800, 15)
	if s.preferAV1LowBitrate.Load() {
		t.Fatal("esperava preferAV1LowBitrate=false após 3 janelas >= 2200 kbps")
	}
}

func TestSelectTargetVideoCodec_ModesAndRTP(t *testing.T) {
	s := &SessionScreen{
		videoPolicy: WebRtcPolicy{VideoCodecMode: "auto"},
	}
	s.SetViewerCapabilities([]string{"h264", "av1"})

	if got := s.selectTargetVideoCodec("video/AV1"); got != videoenc.CodecAV1 {
		t.Fatalf("RTP AV1 esperado av1, obteve %q", got)
	}
	if got := s.selectTargetVideoCodec("video/H264"); got != videoenc.CodecH264 {
		t.Fatalf("RTP H264 esperado h264, obteve %q", got)
	}
	if got := s.selectTargetVideoCodec(""); got != videoenc.CodecH264 {
		t.Fatalf("NATS auto sem baixa banda esperado h264, obteve %q", got)
	}

	// Sem nenhum decoder anunciado e sem RTP, retorna vazio
	s.viewerDecodersMu.Lock()
	s.viewerDecoders = nil
	s.viewerDecodersMu.Unlock()
	s.viewerWebCodecs = atomic.Bool{}
	if got := s.selectTargetVideoCodec(""); got != "" {
		t.Fatalf("sem decoders esperava vazio, obteve %q", got)
	}
}

func TestApplyVideoRate_BackendFailureIsVisibleAndRequestsReinit(t *testing.T) {
	enc := &rejectingBitrateEnc{}
	q := NewQualityManager(QualityConfig{JpegQuality: 50, Fps: 30})
	q.SetManualMode(true)
	s := &SessionScreen{quality: &q, videoRate: NewVideoRateController(), videoEnc: enc}
	s.videoRate.SetFrame(1920, 1080, 30, "h264")
	s.syncVideoBitrateFromGate()
	tel := s.VideoRateTelemetrySnapshot()
	if tel.AppliedKbps != 0 || tel.LastError == "" || !tel.Pending {
		t.Fatalf("falha de SetBitrate deve ser visível e pendente: %+v", tel)
	}
	if !s.videoRateRetry.Load() {
		t.Fatal("próximo quadro deve recriar o encoder com o alvo novo")
	}
}

func TestSyncVideoRateSettings_SoftwareRecreatesOnExplicitQualityJump(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hw        bool
		wantRetry bool
	}{{"software", false, true}, {"hardware", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			enc := &fakeBitrateVideoEnc{hw: tc.hw}
			q := NewQualityManager(QualityConfig{JpegQuality: 50, Fps: 30})
			q.SetManualMode(true)
			s := &SessionScreen{quality: &q, videoRate: NewVideoRateController(), videoEnc: enc}
			s.videoRate.SetFrame(1400, 1050, 30, "h264")
			s.syncVideoBitrateFromGate()
			s.SetImageQuality(90)
			if got := s.videoRateRetry.Load(); got != tc.wantRetry {
				t.Fatalf("retry=%v, esperado %v", got, tc.wantRetry)
			}
			if tc.wantRetry && s.VideoRateTelemetrySnapshot().TargetKbps != 4410 {
				t.Fatalf("HD SW 1400x1050 deveria ser 4410 kbps, obteve %+v", s.VideoRateTelemetrySnapshot())
			}
		})
	}
}
