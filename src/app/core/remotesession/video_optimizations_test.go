//go:build windows

package remotesession

import (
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

func TestSyncVideoBitrateFromGate_HeadroomClampAndHysteresis(t *testing.T) {
	enc := &fakeBitrateVideoEnc{hw: true}
	q := NewQualityManager(QualityConfig{})
	s := &SessionScreen{
		quality:       &q,
		bandwidthGate: NewBandwidthGate(defaultBandwidthGateConfig()),
		videoEnc:      enc,
	}

	// Teto manual 10000 kbps -> alvo 8500 kbps (85%)
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthManual, CeilingKbps: 10000})
	if len(enc.bitrates) != 1 || enc.bitrates[0] != 8500 {
		t.Fatalf("esperado [8500], obteve %v", enc.bitrates)
	}

	// Mudança < 10% (9500 * 0.85 = 8075, diff=425 < 850) -> não reconfigura
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthManual, CeilingKbps: 9500})
	if len(enc.bitrates) != 1 {
		t.Fatalf("histerese de 10%% deveria evitar ajuste; bitrates=%v", enc.bitrates)
	}

	// Teto muito baixo (200 * 0.85 = 170) -> clampado em 400 kbps
	s.ConfigureBandwidth(BandwidthGateConfig{Mode: BandwidthManual, CeilingKbps: 200})
	if len(enc.bitrates) != 2 || enc.bitrates[1] != 400 {
		t.Fatalf("esperado clamp em 400, obteve %v", enc.bitrates)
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
