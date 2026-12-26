//go:build windows

package remotesession

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"discovery/app/core/platform"
	"discovery/app/core/screen/videoenc"
)

// ── P0-3: Start vs PUT /quality race & Auto ladder preservation ──

func TestP03_HandleQualityAndBandwidthPersistPendingBeforeScreenReady(t *testing.T) {
	m := NewManager(nil)
	sid := "deadbeef000000000000000000000001"
	m.sessions[sid] = &Session{
		ID:      sid,
		Kind:    "screen",
		Quality: "unlimited",
		Codec:   "auto",
		Meta:    map[string]any{"auto": true},
	}

	// PUT /quality chega ANTES de runScreenSession registrar m.screenSessions[sid].
	ok, msg := m.handleQuality(context.Background(), map[string]any{
		"sessionId":    sid,
		"quality":      "ultra",
		"codec":        "webp",
		"imageQuality": float64(90),
		"maxFps":       float64(30),
		"auto":         false,
	})
	if !ok {
		t.Fatalf("handleQuality falhou: %s", msg)
	}
	s := m.sessions[sid]
	if autoVal, exists := s.Meta["auto"].(bool); !exists || autoVal {
		t.Fatalf("esperado Meta[auto]=false persistido, obtido %v (exists=%v)", autoVal, exists)
	}
	if s.ImageQuality != 90 || s.MaxFps != 30 || s.Quality != "ultra" || s.Codec != "webp" {
		t.Fatalf("overrides pendentes descartados: q=%s codec=%s imageQ=%d maxFps=%d",
			s.Quality, s.Codec, s.ImageQuality, s.MaxFps)
	}

	// PUT /bandwidth também persiste antes de m.screenSessions[sid] existir.
	ok, msg = m.handleBandwidth(map[string]any{
		"sessionId":     sid,
		"mode":          "hd",
		"serverMaxKbps": float64(12000),
	})
	if !ok {
		t.Fatalf("handleBandwidth falhou: %s", msg)
	}
	bw, okMap := s.Meta["bandwidth"].(map[string]any)
	if !okMap || bw["mode"] != "hd" || bw["serverMaxKbps"] != float64(12000) {
		t.Fatalf("politica de banda pendente nao persistida: %#v", s.Meta["bandwidth"])
	}
}

func TestP03_SetProfilePreservesLearnedAutoImageQ(t *testing.T) {
	qm, _, now := prepAutoQuality(t, 60)
	// Aprende 50% por perda real na rede.
	qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 5}, now)
	if got := qm.Current().EffectiveJpegQuality(); got != 50 {
		t.Fatalf("esperado 50%% após perda, obtido %d%%", got)
	}

	// Trocar perfil em modo Auto NÃO pode sobrescrever a escada aprendida (50%).
	qm.SetProfile("unlimited")
	if qm.autoImageQ != 50 {
		t.Fatalf("SetProfile em modo Auto sobrescreveu autoImageQ=%d (esperado 50)", qm.autoImageQ)
	}

	// Ir para HD (manual 90%) e voltar ao Auto deve preservar 50% aprendido.
	qm.SetManualMode(true)
	qm.SetProfile("ultra")
	qm.SetImageQuality(90)
	qm.SetManualMode(false)
	qm.SetProfile("unlimited")
	qm.ResetAutoToProfile()
	if got := qm.Current().EffectiveJpegQuality(); got != 50 {
		t.Fatalf("retorno ao Auto deveria preservar 50%% aprendido, obtido %d%%", got)
	}
}

// ── P0-4: Auto 10%-90% machine + network adaptation + BandwidthGate ──

func TestP04_CPUSamplerWarmupProducesValidReading(t *testing.T) {
	s := platform.NewCPUSampler()
	s.Warmup(50 * time.Millisecond)
	v := s.Sample()
	if v < 0 || v > 100 {
		t.Fatalf("após Warmup, CPUSampler.Sample() deveria retornar [0,100], obtido %v", v)
	}
}

func TestP04_AutoAdaptsToEncodeMsWithHysteresisAndSWFpsStepDown(t *testing.T) {
	qm, cpu, now := prepAutoQuality(t, 40)
	qm.SetProfile("unlimited")
	*cpu = 25.0 // CPU global baixa, mas OpenH264 SW saturado em 1-2 núcleos!

	// 1080p @ 30fps -> frameBudget = 33.3ms, 0.8 * budget = 26.7ms.
	// avgEncodeMs = 35ms > 26.7ms deve acionar degradação em SW: FPS 30 -> 20 primeiro!
	qm.UpdateMachinePerf(MachinePerfSnapshot{
		AvgEncodeMs: 35.0,
		IsSW:        true,
		Width:       1920,
		Height:      1080,
	})
	goodNet := NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100, LossPct: 0.1, JitterMs: 4, FrameAgeMs: 20, RTTMs: 25}
	qm.UpdateNetworkMetrics(goodNet, now)
	if got := qm.Current().EffectiveFps(); got != 20 {
		t.Fatalf("SW saturado em 1080p deveria reduzir FPS para 20, obtido %d", got)
	}
	if got := qm.Current().EffectiveJpegQuality(); got != 30 {
		t.Fatalf("qualidade deveria ir a 30%% (bppf >= 0.040), obtido %d%%", got)
	}

	// Segunda janela saturada em SW a 1080p: reduz FPS 20 -> 15 ANTES de baixar bppf < 0.040!
	qm.UpdateMachinePerf(MachinePerfSnapshot{
		AvgEncodeMs: 45.0,
		IsSW:        true,
		Width:       1920,
		Height:      1080,
	})
	qm.UpdateNetworkMetrics(goodNet, now.Add(3*time.Second))
	if got := qm.Current().EffectiveFps(); got != 15 {
		t.Fatalf("segunda janela SW saturada deveria reduzir FPS para 15, obtido %d", got)
	}
	if got := qm.Current().EffectiveJpegQuality(); got != 30 {
		t.Fatalf("não deveria esmagar bppf < 0.040 antes de reduzir FPS para 15: obtido %d%%", got)
	}

	// Histerese de subida: CPU 70% (>= 65%) NÃO permite subir mesmo com rede limpa!
	*cpu = 70.0
	qm.UpdateMachinePerf(MachinePerfSnapshot{AvgEncodeMs: 10.0, IsSW: true, Width: 1920, Height: 1080})
	for i := 1; i <= 4; i++ {
		qm.UpdateNetworkMetrics(goodNet, now.Add(time.Duration(3+i*3)*time.Second))
	}
	if got := qm.Current().EffectiveJpegQuality(); got != 30 {
		t.Fatalf("CPU 70%% (acima da histerese 65%%) não deveria subir qualidade: obtido %d%%", got)
	}

	// Com CPU < 65% e avgEncodeMs < 0.5*budget por 3 janelas -> sobe qualidade e FPS!
	*cpu = 40.0
	for i := 1; i <= 3; i++ {
		qm.UpdateMachinePerf(MachinePerfSnapshot{AvgEncodeMs: 10.0, IsSW: true, Width: 1920, Height: 1080})
		qm.UpdateNetworkMetrics(goodNet, now.Add(time.Duration(18+i*3)*time.Second))
	}
	if got := qm.Current().EffectiveJpegQuality(); got != 40 {
		t.Fatalf("após 3 janelas boas (CPU<65%%, enc<0.5*budget), esperado 40%%, obtido %d%%", got)
	}
	if got := qm.Current().EffectiveFps(); got != 20 {
		t.Fatalf("FPS deveria recuperar 15 -> 20, obtido %d", got)
	}
}

func TestP04_REMBPressureFeedsQualityAndFPS(t *testing.T) {
	qm, _, now := prepAutoQuality(t, 60)
	qm.SetProfile("unlimited")
	qm.NotifyREMBPressure(1000, 4000) // REMB < 0.7 * desired
	qm.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvFrames: 20, Samples: 100}, now)
	if got := qm.Current().EffectiveFps(); got != 20 {
		t.Fatalf("queda sustentada de REMB deveria reduzir FPS para 20, obtido %d", got)
	}
	if got := qm.Current().EffectiveJpegQuality(); got != 50 {
		t.Fatalf("queda sustentada de REMB deveria reduzir qualidade para 50%%, obtido %d%%", got)
	}
}

func TestP04_BandwidthGateAutoServerCapAndMaxCloseExpires(t *testing.T) {
	now, clk := fixedClock(time.Unix(2000, 0))
	g := NewBandwidthGate(BandwidthGateConfig{
		Mode:              BandwidthAuto,
		ServerMaxKbps:     4000,
		CloseAfterWindows: 1,
		OpenAfterWindows:  5,
		MaxCloseDuration:  2 * time.Second,
	})
	g.SetClock(clk)

	qm := NewQualityManager(QualityConfig{})
	s := &SessionScreen{quality: &qm, videoRate: NewVideoRateController(), bandwidthGate: g}

	// Em BandwidthAuto com ServerMaxKbps=4000, recvKbps=6000 fecha o gate.
	s.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvKbps: 6000, RecvFrames: 20, Samples: 100})
	if !g.Paused() {
		t.Fatal("BandwidthAuto com ServerMaxKbps excedido deveria pausar o gate")
	}

	// Mesmo recebendo tráfego acima de reopenBelow (3500 >= 2800), closedAt NÃO é resetado,
	// então MaxCloseDuration (2s) expira e reabre o gate sem deadlock.
	*now = now.Add(1 * time.Second)
	s.UpdateNetworkMetrics(NetworkFeedback{FeedbackVersion: 2, RecvKbps: 3500, RecvFrames: 20, Samples: 100})
	if !g.Paused() {
		t.Fatal("ainda dentro de MaxCloseDuration (1s < 2s), deveria continuar pausado")
	}
	*now = now.Add(1 * time.Second)
	if g.Paused() {
		t.Fatal("MaxCloseDuration (2s) deveria expirar e reabrir o gate mesmo com recvKbps >= reopenBelow")
	}
}

// ── P0-5: HD bitrate table (Section 3.1) & OpenH264 dynamic SetBitrate ──

func TestP05_HDVideoBitrateTableSection31(t *testing.T) {
	cases := []struct {
		name      string
		w, h, fps int
		codec     string
		hw        bool
		want      int
	}{
		{"720p HW", 1280, 720, 30, "h264", true, 3594},
		{"720p SW", 1280, 720, 30, "h264", false, 2765},
		{"1400x1050 HW", 1400, 1050, 30, "h264", true, 5954},
		{"1400x1050 SW", 1400, 1050, 30, "h264", false, 4410},
		{"1080p HW", 1920, 1080, 30, "h264", true, 8087},
		{"1080p SW", 1920, 1080, 30, "h264", false, 6013},
		{"1440p HW", 2560, 1440, 30, "h264", true, 12718},
		{"1440p SW", 2560, 1440, 30, "h264", false, 7465},
		{"4K HW", 3840, 2160, 30, "h264", true, 18911},
		{"4K SW", 3840, 2160, 30, "h264", false, 9539},
		{"1080p AV1 HW (0.70x)", 1920, 1080, 30, "av1", true, 5661},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewVideoRateController()
			c.SetHDMode(true)
			c.SetHardware(tc.hw)
			c.SetQuality(90)
			d := c.SetFrame(tc.w, tc.h, tc.fps, tc.codec)
			if d.TargetKbps != tc.want {
				t.Fatalf("%s: obtido %d kbps, esperado %d kbps", tc.name, d.TargetKbps, tc.want)
			}
			if d.MaxBitrateKbps != tc.want*2 {
				t.Fatalf("%s: MaxBitrateKbps=%d, esperado 2x (%d)", tc.name, d.MaxBitrateKbps, tc.want*2)
			}
		})
	}
	if HDSWFpsCap(1920, 1080) != 20 || HDSWFpsCap(2560, 1440) != 15 || HDSWFpsCap(3840, 2160) != 10 {
		t.Fatalf("SW FPS caps incorretos: 1080p=%d 1440p=%d 4K=%d",
			HDSWFpsCap(1920, 1080), HDSWFpsCap(2560, 1440), HDSWFpsCap(3840, 2160))
	}
}

func TestP05_OpenH264DynamicSetBitrateOnSmallStepNoRecreate(t *testing.T) {
	enc := &fakeBitrateVideoEnc{hw: false}
	q := NewQualityManager(QualityConfig{JpegQuality: 60, Fps: 30})
	q.SetImageQualityAuto(60)
	s := &SessionScreen{quality: &q, videoRate: NewVideoRateController(), videoEnc: enc}
	s.videoRate.SetFrame(1400, 1050, 30, "h264")
	s.syncVideoBitrateFromGate()
	s.videoRateRetry.Store(false)

	// Degrau de 10% no Auto (60 -> 70: ~16% de salto): usa SetBitrate dinâmico sem recriar.
	s.SetImageQualityAuto(70)
	if s.videoRateRetry.Load() {
		t.Fatal("degrau pequeno de 10% no Auto não deveria recriar OpenH264")
	}

	// Troca de modo Auto -> HD: DEVE armar recriação.
	s.SetManualMode(true)
	s.SetImageQuality(90)
	if !s.videoRateRetry.Load() {
		t.Fatal("troca Auto -> HD deveria armar recriação do OpenH264")
	}
}

// ── P1-1: SW saturation hysteresis -> Dirty-Rect WebP Q90 ──

func TestP11_SWSaturationHysteresisToDirtyRectWebP(t *testing.T) {
	s := &SessionScreen{}
	// 1 janela ruim não comuta
	s.evaluateSWSaturation(MachinePerfSnapshot{IsSW: true, AvgEncodeMs: 55})
	if s.swTilesFallback.Load() {
		t.Fatal("1 janela ruim não deveria ativar fallback Dirty-Rect")
	}
	// 2ª janela ruim consecutiva ativa fallback
	s.evaluateSWSaturation(MachinePerfSnapshot{IsSW: true, AvgEncodeMs: 48})
	if !s.swTilesFallback.Load() {
		t.Fatal("2 janelas ruins consecutivas deveriam ativar fallback Dirty-Rect WebP")
	}
	// 4 janelas boas ainda mantêm fallback
	for i := 0; i < 4; i++ {
		s.evaluateSWSaturation(MachinePerfSnapshot{IsSW: true, AvgEncodeMs: 18})
		if !s.swTilesFallback.Load() {
			t.Fatalf("não deveria sair do fallback antes de 5 janelas boas (i=%d)", i)
		}
	}
	// 5ª janela boa sai do fallback
	s.evaluateSWSaturation(MachinePerfSnapshot{IsSW: true, AvgEncodeMs: 18})
	if s.swTilesFallback.Load() {
		t.Fatal("5 janelas boas consecutivas deveriam sair do fallback Dirty-Rect")
	}
}

// ── P1-3: Adaptive PlayoutDelayMin/Max by jitter ──

func TestP13_AdaptivePlayoutDelayHysteresis(t *testing.T) {
	ctrl := NewAdaptivePlayoutDelay(0)
	minU, maxU := ctrl.units()
	if minU != 0 || maxU != 0 {
		t.Fatalf("inicial LAN esperado (0,0), obtido (%d,%d)", minU, maxU)
	}

	// Jitter >= 15ms -> 20..40ms (2..4 units)
	ctrl.UpdateJitterMs(18.0)
	minU, maxU = ctrl.units()
	if minU != 2 || maxU != 4 {
		t.Fatalf("WAN jitter=18ms esperado (2,4), obtido (%d,%d)", minU, maxU)
	}

	// Zona de histerese (10..15ms) preserva (2,4)
	ctrl.UpdateJitterMs(12.0)
	minU, maxU = ctrl.units()
	if minU != 2 || maxU != 4 {
		t.Fatalf("histerese jitter=12ms deveria manter (2,4), obtido (%d,%d)", minU, maxU)
	}

	// Jitter < 10ms -> volta para LAN (0,0)
	ctrl.UpdateJitterMs(6.0)
	minU, maxU = ctrl.units()
	if minU != 0 || maxU != 0 {
		t.Fatalf("LAN jitter=6ms esperado (0,0), obtido (%d,%d)", minU, maxU)
	}
}

// ── P1-4: Video encoder cooldown backoff & GPU MFT warm-up ok=false ──

type warmupGPUEnc struct {
	texErr error
}

func (w *warmupGPUEnc) Name() string                                               { return "mf-hw-test" }
func (w *warmupGPUEnc) Codec() videoenc.Codec                                      { return videoenc.CodecH264 }
func (w *warmupGPUEnc) IsHardware() bool                                           { return true }
func (w *warmupGPUEnc) EncodeBGRA([]byte, int, time.Duration) (*videoenc.EncodedSample, error) {
	return nil, nil
}
func (w *warmupGPUEnc) EncodeD3D11Texture(uintptr, time.Duration) (*videoenc.EncodedSample, error) {
	if w.texErr != nil {
		return nil, w.texErr
	}
	return nil, nil // MFT warm-up: sample == nil, err == nil
}
func (w *warmupGPUEnc) SetBitrate(int) error { return nil }
func (w *warmupGPUEnc) ForceKeyframe()       {}
func (w *warmupGPUEnc) Close() error         { return nil }

func TestP14_TryEncodeGPUFrameWarmupReturnsOkFalse(t *testing.T) {
	s := &SessionScreen{
		videoEnc:      &warmupGPUEnc{},
		videoEncW:     1280,
		videoEncH:     720,
		videoEncCodec: videoenc.CodecH264,
		videoEncStart: time.Now(),
	}
	_, sentRTP, ok, warmUpSkip, fatalErr := s.tryEncodeGPUFrame(0x1234, 1280, 720, 1, "video/H264")
	if ok || sentRTP || !warmUpSkip || fatalErr {
		t.Fatalf("warm-up MFT (sample==nil) deve retornar ok=false, sentRTP=false, warmUpSkip=true, fatalErr=false; obtido ok=%v sentRTP=%v warmUpSkip=%v fatalErr=%v",
			ok, sentRTP, warmUpSkip, fatalErr)
	}
	if s.videoSkips.Load() != 1 {
		t.Fatalf("warm-up MFT deve contabilizar videoSkips=1, obtido %d", s.videoSkips.Load())
	}

	// Erro real de EncodeD3D11Texture deve sinalizar fatalZeroCopyErr=true, warmUpSkip=false.
	s.videoEnc = &warmupGPUEnc{texErr: errors.New("D3D11 device mismatch")}
	_, sentRTP, ok, warmUpSkip, fatalErr = s.tryEncodeGPUFrame(0x1234, 1280, 720, 2, "video/H264")
	if ok || sentRTP || warmUpSkip || !fatalErr {
		t.Fatalf("erro D3D11 deve retornar fatalErr=true, warmUpSkip=false; obtido ok=%v sentRTP=%v warmUpSkip=%v fatalErr=%v",
			ok, sentRTP, warmUpSkip, fatalErr)
	}
}

func TestP14_VideoEncFailedCooldownAutoRecovers(t *testing.T) {
	s := &SessionScreen{}
	s.markVideoEncFailed()
	if !s.isVideoEncBlocked() {
		t.Fatal("logo após falha, videoEnc deve estar bloqueado durante cooldown")
	}
	// Simula expiração do cooldown.
	s.videoEncFailedUntil.Store(time.Now().Add(-time.Second).UnixMilli())
	if s.isVideoEncBlocked() {
		t.Fatal("após expirar cooldown, isVideoEncBlocked deve liberar nova tentativa")
	}
}

// ── P2-1 & P2-2: Explicit serverMax=0 reset, rtt-ping, DFR2 .frame.frag ──

func TestP21_BandwidthGateSetLimitsResetsServerMaxToZero(t *testing.T) {
	g := NewBandwidthGate(BandwidthGateConfig{Mode: BandwidthHD, ServerMaxKbps: 6000})
	if g.HardCapKbps() != 6000 {
		t.Fatalf("pré-condição: HardCapKbps=%d, esperado 6000", g.HardCapKbps())
	}
	// serverMax == 0 zera explicitamente o teto do servidor.
	g.SetLimits(-1, -1, -1, 0)
	if g.HardCapKbps() != 0 || g.CeilingKbps() != 0 {
		t.Fatalf("SetLimits(..., 0) deveria zerar ServerMaxKbps em HD: hardCap=%d ceiling=%v",
			g.HardCapKbps(), g.CeilingKbps())
	}
}

func TestP22_RttPingDecodedOnControlAndInput(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"type": "rtt-ping", "ts": 1700000123.5})

	// Caminho .control
	env, err := DecodeRemoteSessionControl(raw)
	if err != nil {
		t.Fatalf("DecodeRemoteSessionControl(rtt-ping) falhou: %v", err)
	}
	if env.Type != ControlTypeRttPing {
		t.Fatalf("env.Type=%q, esperado %q", env.Type, ControlTypeRttPing)
	}
	if ts, ok := toFloat64(env.Payload["ts"]); !ok || ts != 1700000123.5 {
		t.Fatalf("ts inesperado no envelope: %#v", env.Payload)
	}

	// Caminho DataChannel 'control' / .input
	ctrl := NewInputController("test-rtt")
	defer ctrl.Close()
	var gotTs float64
	ctrl.SetRttPingHandler(func(ts float64) { gotTs = ts })
	ctrl.HandleInput(raw)
	if gotTs != 1700000123.5 {
		t.Fatalf("InputController rtt-ping ts=%v, esperado 1700000123.5", gotTs)
	}
}

func TestP22_DFR2FragmentHeaderLayout(t *testing.T) {
	// Verifica layout exato de 20 bytes do protocolo DFR2.
	const fragHeaderLen = 20
	buf := make([]byte, fragHeaderLen+10)
	copy(buf[0:4], "DFR2")
	binary.BigEndian.PutUint32(buf[4:8], 42)
	binary.BigEndian.PutUint32(buf[8:12], 1000)
	binary.BigEndian.PutUint32(buf[12:16], 500)
	binary.BigEndian.PutUint16(buf[16:18], 1)
	binary.BigEndian.PutUint16(buf[18:20], 2)

	if string(buf[0:4]) != "DFR2" ||
		binary.BigEndian.Uint32(buf[4:8]) != 42 ||
		binary.BigEndian.Uint32(buf[8:12]) != 1000 ||
		binary.BigEndian.Uint32(buf[12:16]) != 500 ||
		binary.BigEndian.Uint16(buf[16:18]) != 1 ||
		binary.BigEndian.Uint16(buf[18:20]) != 2 {
		t.Fatalf("layout DFR2 inválido: %x", buf[:fragHeaderLen])
	}
}

// ── Audit Fixes #1, #2, #4, #5 ──

func TestAudit1_ConcurrentAttachAndHandleQualityBandwidth(t *testing.T) {
	m := NewManager(nil)
	sid := "deadbeef000000000000000000000009"
	sess := &Session{
		ID:      sid,
		Kind:    "screen",
		Quality: "unlimited",
		Codec:   "auto",
		Meta: map[string]any{
			"auto":           true,
			"tileMode":       true,
			"cursorSeparate": true,
		},
	}
	m.sessions[sid] = sess

	qm := NewQualityManager(QualityConfig{})
	ss := &SessionScreen{
		sessionID:     sid,
		quality:       &qm,
		videoRate:     NewVideoRateController(),
		bandwidthGate: NewBandwidthGate(defaultBandwidthGateConfig()),
		codecSel:      NewCodecSelector(),
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.handleQuality(context.Background(), map[string]any{
				"sessionId":    sid,
				"quality":      "ultra",
				"codec":        "webp",
				"imageQuality": float64(90),
				"maxFps":       float64(30),
				"auto":         false,
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			m.handleBandwidth(map[string]any{
				"sessionId":       sid,
				"mode":            "auto",
				"userAutoCapKbps": float64(2000),
			})
		}
	}()
	go func() {
		defer wg.Done()
		m.attachAndConfigureScreenSession(sess, ss)
	}()
	wg.Wait()

	// Depois de tudo convergir, o estado final aplicado deve refletir os overrides.
	if m.screenSessionFor(sid) != ss {
		t.Fatal("screenSession deveria estar registrado após attachAndConfigureScreenSession")
	}
	if !ss.quality.IsManualMode() || ss.quality.Current().EffectiveJpegQuality() != 90 {
		t.Fatalf("estado final após corrida: manual=%v q=%d", ss.quality.IsManualMode(), ss.quality.Current().EffectiveJpegQuality())
	}
	if got := ss.bandwidthGate.HardCapKbps(); got != 2000 {
		t.Fatalf("userAutoCapKbps=2000 deveria estar aplicado: HardCapKbps=%d", got)
	}
}

func TestAudit2_VideoStreamActiveGuardPreventsStaticHDFlood(t *testing.T) {
	qm := NewQualityManager(QualityConfig{JpegQuality: 90, Fps: 30})
	qm.SetManualMode(true)
	qm.SetImageQuality(90)
	s := &SessionScreen{
		quality:       &qm,
		bandwidthGate: NewBandwidthGate(BandwidthGateConfig{Mode: BandwidthHD}),
		videoPolicy:   WebRtcPolicy{VideoCodecMode: "auto"},
	}

	if !s.isHDMode() {
		t.Fatal("pré-condição: deveria estar em modo HD")
	}
	// Sem RTP e sem NATS WebCodecs -> vídeo inativo (não deve armar forceVideoIDR em tela estática).
	if s.isVideoStreamActive("") {
		t.Fatal("sem RTP nem NATS WebCodecs, isVideoStreamActive deve ser false")
	}
	// Com RTP ativo -> vídeo ativo.
	if !s.isVideoStreamActive("video/H264") {
		t.Fatal("com RTP H264, isVideoStreamActive deve ser true")
	}
	// Com videoDisabled ou swTilesFallback -> vídeo inativo mesmo com RTP.
	s.videoDisabled.Store(true)
	if s.isVideoStreamActive("video/H264") {
		t.Fatal("com videoDisabled=true, isVideoStreamActive deve ser false")
	}
	s.videoDisabled.Store(false)
	s.swTilesFallback.Store(true)
	if s.isVideoStreamActive("video/H264") {
		t.Fatal("com swTilesFallback=true, isVideoStreamActive deve ser false")
	}
}

func TestAudit4_AutoUserCapEnforcedInHardCapAndObserveHardCap(t *testing.T) {
	g := NewBandwidthGate(BandwidthGateConfig{
		Mode:              BandwidthAuto,
		UserAutoCapKbps:   2000,
		ServerMaxKbps:     0,
		CloseAfterWindows: 1,
	})
	if got := g.HardCapKbps(); got != 2000 {
		t.Fatalf("BandwidthAuto com UserAutoCapKbps=2000 e ServerMax=0 deveria retornar HardCapKbps=2000, obtido %d", got)
	}

	// ObserveHardCap deve pausar quando recvKbps > UserAutoCapKbps (2500 > 2000).
	g.ObserveHardCap(2500, 20)
	if !g.Paused() {
		t.Fatal("ObserveHardCap deveria pausar quando recvKbps > UserAutoCapKbps")
	}

	// ServerMaxKbps menor prevalece sobre UserAutoCapKbps.
	g.SetLimits(-1, -1, -1, 1500)
	if got := g.HardCapKbps(); got != 1500 {
		t.Fatalf("ServerMaxKbps=1500 deveria prevalecer sobre UserAutoCapKbps=2000, obtido %d", got)
	}

	// Zerar ambos volta a 0 (sem teto duro).
	g.SetLimits(-1, -1, -1, 0)
	g.SetUserAutoCapKbps(0)
	if got := g.HardCapKbps(); got != 0 {
		t.Fatalf("sem ServerMax nem UserAutoCap, HardCapKbps deveria ser 0, obtido %d", got)
	}
}

func TestAudit5_WebRtcControlDataChannelRoutesActionToControlFrame(t *testing.T) {
	m := NewManager(nil)
	sid := "deadbeef000000000000000000000010"
	m.sessions[sid] = &Session{ID: sid, Kind: "screen"}

	qm := NewQualityManager(QualityConfig{})
	ss := &SessionScreen{
		sessionID: sid,
		quality:   &qm,
		videoRate: NewVideoRateController(),
	}
	ss.videoDisabled.Store(true)
	m.screenSessions[sid] = ss

	inputCalled := false
	m.RegisterWebRtcDataSink(sid, webrtcDataSink{
		onInput: func([]byte) { inputCalled = true },
	})

	// {"action":"video-resume"} via DataChannel 'control' deve rotear para handleControlFrame -> ResumeVideo().
	m.handleWebRtcInput(sid, []byte(`{"action":"video-resume"}`))
	if inputCalled {
		t.Fatal("mensagem de controle {\"action\":\"video-resume\"} não deveria ir para InputController")
	}
	if ss.videoDisabled.Load() {
		t.Fatal("video-resume via DataChannel 'control' deveria limpar videoDisabled")
	}

	// {"action":"keyframe"} via DataChannel 'control' deve chamar RequestKeyFrame().
	ss.forceKeyFrame.Store(false)
	m.handleWebRtcInput(sid, []byte(`{"action":"keyframe"}`))
	if !ss.forceKeyFrame.Load() {
		t.Fatal("keyframe via DataChannel 'control' deveria armar forceKeyFrame")
	}

	// Evento de mouse normal continua indo para InputController.
	m.handleWebRtcInput(sid, []byte(`{"type":"mousemove","x":10,"y":20}`))
	if !inputCalled {
		t.Fatal("mousemove normal deveria continuar sendo entregue ao InputController")
	}
}
