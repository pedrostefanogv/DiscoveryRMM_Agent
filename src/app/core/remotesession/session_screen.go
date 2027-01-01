//go:build windows

package remotesession

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"log"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"discovery/app/core/screen"
	"discovery/app/core/screen/videoenc"
)

// SessionScreen gerencia uma sessao de screen capture remota.
// Pipeline otimizado com:
//   - Dirty rect detection (software tile diff)
//   - Frame skip em idle (0 bytes quando tela parada — maior economia)
//   - Bounded channel backpressure (capacity=2, igual ControlR)
//   - Adaptive throttle (0ms com pouca mudanca, delay proporcional com muita)
type SessionScreen struct {
	sessionID  string
	capturer   screen.Capturer
	encoder    screen.Encoder
	encoderMu  sync.RWMutex // protege troca de encoder (SetCodec)
	natsStream *NatsStreamHandler
	quality    *QualityManager
	videoRate  *VideoRateController
	codecSel   CodecSelector
	recording  *RecordingSource
	inputCtrl  *InputController
	// inputLock: bloqueio (KVM lock) da entrada da máquina remota. atomic.Pointer
	// porque o .control é assinado antes de runScreenSession anexar o manager —
	// um comando do viewer pode chegar nesse intervalo e deve ser ignorado (não
	// corromper a leitura).
	inputLock atomic.Pointer[InputLockManager]
	// annotations: overlay transparente click-through para desenhos do técnico.
	annotations atomic.Pointer[screen.AnnotationOverlay]

	// Dirty rect detection
	dirtyDetector *screen.DirtyDetector
	useDirtyRect  bool // ativado apos primeiro frame completo
	// hwDirtyRects: true quando o capturer ATIVO decide por hardware se a tela
	// mudou (DXGI go-d3d/manual). Nesse caso o diff de SOFTWARE é PULADO — o
	// capturer já bloqueou esperando uma mudança e devolveu "sem frame" quando
	// a tela estava parada. Pagar a varredura de tiles (0,4-2,0 ms @1080p,
	// medido em bench_test.go) depois de o hardware já ter respondido é custo
	// puro, e era o maior custo de CPU do caminho quente. Reavaliado a cada
	// troca de capturer (GDI↔DXGI), porque a capacidade muda com o capturer.
	hwDirtyRects bool

	// forceKeyFrame: quando true, o próximo frame capturado é enviado COMPLETO
	// (key frame), ignorando dirty rects/tiles. Usado quando o viewer volta a
	// ficar visível (troca de aba do navegador) — o canvas pode ter sido limpo
	// e o viewer precisa da tela inteira para redesenhar sem esperar mudanças.
	forceKeyFrame atomic.Bool

	// Capturer: em desktop normal, DXGI Desktop Duplication é o PRIMÁRIO
	// (captura por GPU, suporte a HDR e dirty rects). GDI é o fallback em VMs
	// sem GPU/sessões onde DXGI falha e o primário exclusivo em desktops
	// seguros (Winlogon/UAC/lock, onde DXGI é bloqueado pela sessão). Em
	// desktop normal a troca GDI↔DXGI é bidirecional.
	capturerMu            sync.Mutex
	monitorIndex          int
	drawCursor            bool
	usingDXGIFallback     bool // true = capturer atual é DXGI (fallback dinâmico GDI↔DXGI)
	captureFailures       int  // falhas consecutivas da captura GDI (fallback DXGI)
	dxgiAccessLostRetries int  // tentativas imediatas de recriação DXGI após ACCESS_LOST
	// lastSecureKeepLog: throttle do log "mantendo GDI em desktop seguro" —
	// o estado pode persistir minutos (logon aberto com GDI falhando) e sem
	// throttle o threshold (40 falhas ≈ 2s) logaria 30 linhas/minuto.
	lastSecureKeepLog time.Time

	tileMode atomic.Bool // quando true, envia apenas os tiles alterados (EncodeDirtyRects)

	// tileScratch: buffers REUTILIZÁVEIS da codificação por tiles. Vive na sessão
	// (não no worker) para sobreviver entre frames: sem ele, cada frame em tile
	// mode alocava ~900 objetos e ~16 MB (medido em BenchmarkEncodeDirtyRects,
	// Fase 0) — pressão de GC constante durante toda a sessão, competindo com a
	// captura. O encode é sequencial na sessão, então não há corrida.
	tileScratch screen.TileScratch

	// Gate da ordem de canais (R↔B): enquanto o capturer não decidiu se os
	// bytes estão em BGRA ou RGBA, os frames são DESCARTADOS (não publicados).
	// Publicar com a ordem errada mostra a tela com vermelho/azul trocados —
	// incidente de 2026-10-29 (DESKTOP-DH608V7): ~68 s de cores invertidas
	// porque o frame ia para o viewer enquanto a calibração decidia.
	// channelGateUntil limita a espera (a sessão não pode ficar preta se a
	// calibração nunca concluir — ex.: tela acromática com GDI indisponível).
	channelGateCap     screen.Capturer
	channelGateUntil   time.Time
	channelGateExpired bool // já logou/passou do deadline deste capturer
	channelGateBlocked bool // frames estão sendo segurados agora

	// bandwidthGate: teto DURO de banda que PAUSA a captura (não é qualidade).
	// Complementa a escada AUTO: a escada reduz a compressão, mas sem frear a
	// produção a fila ainda cresce. Ver bandwidth_gate.go.
	bandwidthGate *BandwidthGate

	// Cursor separado: frame não contém cursor; posição/estado via subject .cursor
	cursorSeparate bool
	cursorSender   *screen.CursorSpriteSender
	cursorStopCh   chan struct{}
	cursorStopOnce sync.Once

	frameSeq               uint64
	webrtcSendFrame        func([]byte) bool
	webrtcSendFrameNoSpill func([]byte) (sent bool, congested bool)
	webrtcOnJitter         func(float64)
	stopCh                 chan struct{}
	doneCh                 chan struct{}

	// Pipeline de vídeo HW (H.264 / AV1 via WebRTC RTP ou NATS WebCodecs "HVID").
	videoPolicy        WebRtcPolicy
	webrtcSendVideo    func(codec videoenc.Codec, data []byte, dur time.Duration) bool
	webrtcVideoCodecFn func() string
	// webrtcVideoBoundFn informa se o track RTP já está LIGADO (Bound) no pion.
	// Entregar amostra ao pion devolve nil mesmo sem bind: sem esta pergunta o
	// agent contava frame como enviado sem um único pacote sair do processo.
	webrtcVideoBoundFn   func() bool
	viewerDecodersMu     sync.Mutex
	viewerDecoders       []string
	viewerWebCodecs      atomic.Bool
	videoEncMu           sync.Mutex
	videoEnc             videoenc.VideoEncoder
	videoEncW, videoEncH int
	videoEncCodec        videoenc.Codec
	videoEncStart        time.Time
	// atomic: o worker de encode escreve (sob videoEncMu) e o produtor lê nos
	// gates/watchdog sem lock — bool simples aqui era uma corrida de dados.
	videoEncFailed        atomic.Bool
	videoEncFailedUntil   atomic.Int64 // UnixMilli: cooldown exponencial para retry automático
	videoEncFailStreak    atomic.Int32
	gpuZeroCopyDisabled   atomic.Bool
	encodeInFlight        atomic.Int32
	lastPLIKeyFrameUnixMs atomic.Int64
	lastVideoBitrateKbps  atomic.Int64
	videoRateTelemetryMu  sync.RWMutex
	videoRateTelemetry    VideoRateTelemetry
	videoRateRetry        atomic.Bool
	videoRateLogAt        atomic.Int64
	lastRecvKbps          atomic.Int64
	netProfileMu          sync.Mutex
	lowBitrateWindows     int
	highBitrateWindows    int
	preferAV1LowBitrate   atomic.Bool
	activeVideoCodec      atomic.Value
	activeVideoBackend    atomic.Value
	activeVideoPath       atomic.Value
	activeVideoHW         atomic.Bool

	// Janela móvel de desempenho de máquina (encode/capture) e histerese SW -> Dirty-Rect WebP Q90.
	perfMu          sync.Mutex
	perfEncMsSum    float64
	perfCapMsSum    float64
	perfFrames      int
	perfWidth       int
	perfHeight      int
	swBadWindows    int
	swGoodWindows   int
	swTilesFallback atomic.Bool
	lastVideoHDMode atomic.Bool

	// forceVideoIDR: intenção de IDR no PRÓXIMO sample do encoder de vídeo.
	// É separado de forceKeyFrame DE PROPÓSITO: aquele diz "o próximo frame
	// capturado vai COMPLETO" e é consumido pelo PRODUTOR (decideFrameKind,
	// CompareAndSwap). Enquanto os dois eram o MESMO flag, o pedido de keyframe
	// do viewer morria antes de chegar ao worker de encode (que fazia
	// Swap(false) e quase sempre lia false). O OpenH264 emite UM único IDR por
	// Swap(false) e quase sempre lia false). Sem este flag o pedido do viewer
	// não virava IDR novo no encoder de vídeo. (O OpenH264 deste host acabou
	// all-intra por parâmetros base; o caminho MF tem GOP e depende do pedido —
	// não se assume um nem outro.)
	forceVideoIDR atomic.Bool
	// videoDisabled: caminho de vídeo RTP suspenso (pedido do viewer por
	// video_suspend, ou watchdog de egresso sem prova de recebimento). Com true
	// o pipeline volta ao WebP/JPEG — o caminho comprovado.
	videoDisabled atomic.Bool
	// videoProofReceived: o viewer PROVOU receber/decodificar o track
	// (video_ready no .control ou RTCP Receiver Report do browser). É a única
	// evidência honesta: o envio pelo pion devolve sucesso sem prova alguma.
	videoProofReceived atomic.Bool
	// videoRPTSendStartUnixMs: instante do primeiro sample entregue ao track
	// RTP (0 = nenhum). Base do prazo do watchdog de egresso.
	videoRPTSendStartUnixMs atomic.Int64
	// videoSuspendReason: por que o caminho de vídeo foi suspenso (vazio quando
	// ativo). Publicado nas métricas para o operador ver a causa sem abrir log.
	videoSuspendReason atomic.Value
	// Contadores honestos do caminho de vídeo: amostras realmente entregues
	// depois do bind, bytes, IDRs e quadros que o encoder DESCARTOU
	// (FRAME_SKIP) — este último antes era reportado como "enviado".
	videoSkips      atomic.Int64
	videoIDRs       atomic.Int64
	videoRTPSamples atomic.Int64
	videoRTPBytes   atomic.Int64

	// Controle de fluxo fim-a-fim estilo Guacamole (backwards-compatible):
	// só ativa após o viewer enviar o primeiro frame_ack.
	ackEnabled          atomic.Bool
	lastAckedSeq        atomic.Uint32
	lastSentSeq         atomic.Uint32
	lastFrameSentUnixMs atomic.Int64

	// Viewport-aware downscaling e otimizações nativas para modo Tiles WebP.
	viewportMu        sync.RWMutex
	viewportW         int
	viewportH         int
	viewportDpr       float64
	viewportScaleMode string // "fit" (default) | "native"
	lastScaleFactor   float64
	scaledFrameBuf    *screen.Frame
	viewerMoveRects   atomic.Bool

	// Backpressure estilo MeshCentral (pausa curta sob congestão do DataChannel)
	// e refinamento nítido pós-movimento (Still-Frame Crisp Refinement).
	congestedPauseUntilMs atomic.Int64
	lastSentLowQ          atomic.Bool
	stillRefineNeeded     atomic.Bool
	dxgiSilentDead        atomic.Bool // true quando DXGI abre mas só retorna WAIT_TIMEOUT (VM/Proxmox)
	lastKeyFrameReqUnixMs atomic.Int64

	// Estatisticas para log/metrics
	lastLogTime     time.Time
	lastMetricsTime time.Time
}

// ObserveFrameAck registra a confirmação de pintura de um frame pelo viewer.
func (s *SessionScreen) ObserveFrameAck(seq uint32) {
	if s == nil {
		return
	}
	s.ackEnabled.Store(true)
	for {
		cur := s.lastAckedSeq.Load()
		if int32(seq-cur) <= 0 {
			return
		}
		if s.lastAckedSeq.CompareAndSwap(cur, seq) {
			return
		}
	}
}

// FrameHeader binario para frames (12 bytes).
//
//	seq (uint32) | ts (uint32 unix ms) | w (uint16) | h (uint16)
//
// O payload JPEG/WebP/H.264 segue apos o header.
const frameHeaderLen = 12

// Constantes de timing
const (
	idleDelay              = 50 * time.Millisecond  // delay quando tela esta parada
	afterFailureDelay      = 100 * time.Millisecond // delay apos erro de captura
	deepIdleThreshold      = 15                     // frames idle consecutivos antes de deep idle (~3s com DXGI timeout 200ms)
	rtcpKeyframeCooldownMs = 350                    // cooldown mínimo entre pedidos de keyframe via RTCP PLI/FIR
	videoCacheCopyInterval = 300 * time.Millisecond // throttle da cópia de 8MB para lastCachedFrame em vídeo ativo

	// channelGateMaxWait: tempo MÁXIMO que a publicação fica segurada esperando
	// a ordem de canais (R↔B) ser decidida. Curto de propósito: com a decisão
	// determinística (sonda do DuplicateOutput1 + cache) a ordem já chega
	// pronta; este prazo cobre só o caminho de calibração por GDI (que pode
	// falhar em VMs). Depois dele o frame é publicado com a melhor informação
	// disponível — e a calibração continua tentando corrigir.
	channelGateMaxWait = 1500 * time.Millisecond
)

// SetWebRtcSendFrame registra o envio opcional de frames pelo data channel WebRTC.
// Quando retorna false (canal ainda não aberto, buffer cheio ou acima do teto SCTP),
// o consumer cai automaticamente para PublishFrame no NATS.
func (s *SessionScreen) SetWebRtcSendFrame(fn func([]byte) bool) {
	if s == nil {
		return
	}
	s.webrtcSendFrame = fn
}

// SetWebRtcSendFrameNoSpill registra o envio pelo DataChannel "media" sem
// spillover fora de ordem para o NATS quando o buffer SCTP está congestionado.
func (s *SessionScreen) SetWebRtcSendFrameNoSpill(fn func([]byte) (sent bool, congested bool)) {
	if s == nil {
		return
	}
	s.webrtcSendFrameNoSpill = fn
}

// SetWebRtcJitterObserver registra callback para adaptar PlayoutDelayMin/Max
// no stack WebRTC conforme o jitter reportado em netstats.
func (s *SessionScreen) SetWebRtcJitterObserver(fn func(float64)) {
	if s == nil {
		return
	}
	s.webrtcOnJitter = fn
}

// isVideoStreamActive informa se o caminho de vídeo (WebRTC RTP ou NATS WebCodecs)
// está ativo e apto a codificar quadros neste instante.
// Padrão atual: Tiles WebP 100% Canvas ("" ou "tiles" nunca acionam vídeo RTP/HVID).
func (s *SessionScreen) isVideoStreamActive(rtpMime string) bool {
	if s == nil || s.isVideoEncBlocked() || s.videoDisabled.Load() || s.swTilesFallback.Load() {
		return false
	}
	if s.videoPolicy.VideoCodecMode == "" || s.videoPolicy.VideoCodecMode == "tiles" {
		return false
	}
	if rtpMime != "" {
		return true
	}
	return s.videoPolicy.NatsHardwareVideoEnabled && s.viewerWebCodecs.Load()
}

// isHDMode retorna true quando a sessão está em Modo HD (manual, q >= 90,
// sem teto de banda restritivo do modo manual).
func (s *SessionScreen) isHDMode() bool {
	if s == nil || s.quality == nil {
		return false
	}
	if !s.quality.IsManualMode() {
		return false
	}
	q := s.quality.Current()
	if q.EffectiveJpegQuality() < imageQualityMax {
		return false
	}
	if s.bandwidthGate != nil && s.bandwidthGate.Mode() != BandwidthHD {
		return false
	}
	return true
}

// markVideoEncFailed registra falha de encoder com backoff exponencial (2s..30s)
// em vez de travar o vídeo permanentemente até o fim da sessão.
func (s *SessionScreen) markVideoEncFailed() {
	streak := s.videoEncFailStreak.Add(1)
	if streak > 5 {
		streak = 5
	}
	backoff := time.Duration(2<<uint(streak-1)) * time.Second
	if backoff > 30*time.Second {
		backoff = 30 * time.Second
	}
	s.videoEncFailedUntil.Store(time.Now().Add(backoff).UnixMilli())
	s.videoEncFailed.Store(true)
}

// isVideoEncBlocked verifica se o encoder de vídeo está em cooldown de falha.
// Quando o cooldown expira, libera nova tentativa automaticamente.
func (s *SessionScreen) isVideoEncBlocked() bool {
	if !s.videoEncFailed.Load() {
		return false
	}
	until := s.videoEncFailedUntil.Load()
	if until > 0 && time.Now().UnixMilli() >= until {
		s.videoEncFailed.Store(false)
		return false
	}
	return true
}

// recordPerfSample acumula tempos de captura/encode para o QualityManager e
// detecção de saturação SW (2 janelas ruins -> Dirty-Rect WebP Q90).
func (s *SessionScreen) recordPerfSample(encMs, capMs float64, w, h int) {
	s.perfMu.Lock()
	s.perfEncMsSum += encMs
	s.perfCapMsSum += capMs
	s.perfFrames++
	if w > 0 {
		s.perfWidth = w
	}
	if h > 0 {
		s.perfHeight = h
	}
	s.perfMu.Unlock()
}

// consumePerfSnapshot lê e zera a janela móvel de máquina para a janela de 2s.
func (s *SessionScreen) consumePerfSnapshot() MachinePerfSnapshot {
	s.perfMu.Lock()
	n := s.perfFrames
	encSum := s.perfEncMsSum
	capSum := s.perfCapMsSum
	w := s.perfWidth
	h := s.perfHeight
	s.perfFrames = 0
	s.perfEncMsSum = 0
	s.perfCapMsSum = 0
	s.perfMu.Unlock()

	snap := MachinePerfSnapshot{
		IsSW:       s.hasVideoEncoder() && !s.activeVideoHW.Load(),
		Width:      w,
		Height:     h,
		VideoSkips: s.videoSkips.Swap(0),
	}
	if n > 0 {
		snap.AvgEncodeMs = encSum / float64(n)
		snap.AvgCaptureMs = capSum / float64(n)
	}
	return snap
}

// ConfigureVideoStream configura a política de vídeo acelerado por hardware (WebRTC e NATS).
func (s *SessionScreen) ConfigureVideoStream(policy WebRtcPolicy) {
	if s == nil {
		return
	}
	s.videoPolicy = policy
}

// SetWebRtcSendVideo registra o envio de amostras codificadas pelo track RTP WebRTC.
func (s *SessionScreen) SetWebRtcSendVideo(
	sendFn func(codec videoenc.Codec, data []byte, dur time.Duration) bool,
	activeCodecFn func() string,
	videoBoundFn func() bool,
) {
	if s == nil {
		return
	}
	s.webrtcSendVideo = sendFn
	s.webrtcVideoCodecFn = activeCodecFn
	s.webrtcVideoBoundFn = videoBoundFn
}

// SetViewerMoveRects habilita envio nativo de MoveRects (COPY_RECT) quando
// anunciado pelo viewer em viewer_capabilities.
func (s *SessionScreen) SetViewerMoveRects(enabled bool) {
	if s == nil {
		return
	}
	s.viewerMoveRects.Store(enabled)
}

// SetViewport atualiza as dimensões da janela do operador para viewport-aware
// downscaling no modo Auto (sem afetar modo HD ou scaleMode=="native").
func (s *SessionScreen) SetViewport(width, height int, dpr float64, scaleMode string) {
	if s == nil || width <= 0 || height <= 0 {
		return
	}
	if dpr <= 0 {
		dpr = 1.0
	}
	if dpr > 1.25 {
		dpr = 1.25
	}
	mode := "fit"
	if scaleMode == "native" {
		mode = "native"
	}
	s.viewportMu.Lock()
	changed := s.viewportW != width || s.viewportH != height || s.viewportScaleMode != mode
	s.viewportW = width
	s.viewportH = height
	s.viewportDpr = dpr
	s.viewportScaleMode = mode
	s.viewportMu.Unlock()
	if changed {
		s.forceKeyFrame.Store(true)
	}
}

// computeEffectiveScaleFactor calcula a escala de downscale para o modo Auto
// (encaixando o monitor remoto no viewport do operador, com piso legível).
func (s *SessionScreen) computeEffectiveScaleFactor(capW, capH int, baseScale float64) float64 {
	if baseScale > 0 && baseScale < 1.0 {
		return baseScale
	}
	if s == nil || capW <= 0 || capH <= 0 || s.isHDMode() || (s.quality != nil && s.quality.IsManualMode()) {
		return 1.0
	}
	s.viewportMu.RLock()
	vw, vh, dpr, mode := s.viewportW, s.viewportH, s.viewportDpr, s.viewportScaleMode
	s.viewportMu.RUnlock()
	if mode == "native" || vw <= 0 || vh <= 0 {
		return 1.0
	}
	targetW := float64(vw) * dpr
	targetH := float64(vh) * dpr
	if s.quality != nil && s.quality.IsBufferbloatActive() && s.quality.Current().EffectiveJpegQuality() <= 40 {
		targetW *= 0.75
		targetH *= 0.75
	}
	sw := targetW / float64(capW)
	sh := targetH / float64(capH)
	scale := sw
	if sh < scale {
		scale = sh
	}
	if scale >= 0.96 {
		return 1.0
	}
	// Piso legível: nunca menor que 1024px de largura (ou 1280px se nativo >= 1280 e sem bufferbloat).
	minW := 1280.0
	if s.quality != nil && s.quality.IsBufferbloatActive() {
		minW = 1024.0
	}
	if float64(capW) >= minW && float64(capW)*scale < minW {
		scale = minW / float64(capW)
	}
	if scale < 0.45 {
		scale = 0.45
	}
	if scale >= 0.96 {
		return 1.0
	}
	return scale
}

// SetViewerCapabilities registra os decoders WebCodecs suportados pelo viewer.
func (s *SessionScreen) SetViewerCapabilities(decoders []string) {
	if s == nil {
		return
	}
	normalized := make([]string, 0, len(decoders))
	for _, d := range decoders {
		switch d {
		case "h264", "av1":
			normalized = append(normalized, d)
		}
	}
	s.viewerDecodersMu.Lock()
	s.viewerDecoders = normalized
	s.viewerDecodersMu.Unlock()
	s.viewerWebCodecs.Store(len(normalized) > 0)
	if len(normalized) > 0 {
		s.RequestKeyFrame()
	}
}

// VideoTelemetry retorna codec, backend, aceleração HW e caminho ativo de vídeo.
func (s *SessionScreen) VideoTelemetry() (codec, backend string, hw bool, path string) {
	if s == nil {
		return "", "", false, ""
	}
	if v := s.activeVideoCodec.Load(); v != nil {
		codec, _ = v.(string)
	}
	if v := s.activeVideoBackend.Load(); v != nil {
		backend, _ = v.(string)
	}
	if v := s.activeVideoPath.Load(); v != nil {
		path, _ = v.(string)
	}
	hw = s.activeVideoHW.Load()
	return codec, backend, hw, path
}

// SetVideoBitrate fala diretamente com o encoder ativo. O alvo NUNCA é
// decidido aqui: quem chama deve ser o controlador de taxa. O lock cobre a
// chamada para o encoder não ser fechado/trocado durante a atualização.
func (s *SessionScreen) SetVideoBitrate(kbps int) error {
	if s == nil {
		return nil
	}
	kbps = clampInt(kbps, videoBitrateMinKbps, videoBitrateMaxKbps)
	s.videoEncMu.Lock()
	defer s.videoEncMu.Unlock()
	if s.videoEnc == nil {
		return nil // ainda nasce com o alvo corrente; não é falha
	}
	return s.videoEnc.SetBitrate(kbps)
}

// applyVideoRate aplica a decisão única do controlador ao encoder existente.
// Sem encoder, guarda o alvo para a criação; falha de SetBitrate arma uma
// única recriação, pois alguns MFTs de hardware não aceitam mudança dinâmica.
func (s *SessionScreen) applyVideoRate() {
	if s == nil || s.videoRate == nil {
		return
	}
	d := s.videoRate.Decision()
	s.videoRateTelemetryMu.Lock()
	prevTarget, prevApplied := s.videoRateTelemetry.TargetKbps, s.videoRateTelemetry.AppliedKbps
	s.videoRateTelemetry.VideoRateDecision = d
	s.videoRateTelemetry.Pending = s.videoRateRetry.Load() || prevApplied != d.TargetKbps
	s.videoRateTelemetryMu.Unlock()
	if d.TargetKbps == prevTarget && d.TargetKbps == prevApplied {
		return
	}
	if !s.hasVideoEncoder() {
		s.videoRateTelemetryMu.Lock()
		s.videoRateTelemetry.Pending = true
		s.videoRateTelemetry.AppliedKbps = 0
		s.videoRateTelemetryMu.Unlock()
		return
	}
	if err := s.SetVideoBitrate(d.TargetKbps); err != nil {
		_ = s.videoRateRetry.Swap(true)
		s.videoRateTelemetryMu.Lock()
		s.videoRateTelemetry.LastError = err.Error()
		s.videoRateTelemetry.Pending = true
		s.videoRateTelemetryMu.Unlock()
		now := time.Now().UnixMilli()
		if last := s.videoRateLogAt.Load(); now-last >= 3000 && s.videoRateLogAt.CompareAndSwap(last, now) {
			log.Printf("[remote-session-screen] SetBitrate(%d) falhou (%s): %v — encoder será recriado no próximo quadro\n", d.TargetKbps, d.Limiter, err)
		}
		return
	}
	s.videoRateRetry.Store(false)
	s.lastVideoBitrateKbps.Store(int64(d.TargetKbps))
	s.videoRateTelemetryMu.Lock()
	if s.videoRateTelemetry.TargetKbps == d.TargetKbps {
		s.videoRateTelemetry.AppliedKbps = d.TargetKbps
		s.videoRateTelemetry.LastError = ""
		s.videoRateTelemetry.Pending = false
	}
	s.videoRateTelemetryMu.Unlock()
	log.Printf("[remote-session-screen] bitrate de vídeo aplicado: %d kbps (desejado=%d, tetoDuro=%d, remb=%d, limitador=%s)\n",
		d.TargetKbps, d.DesiredKbps, d.HardCapKbps, d.RTCPCapKbps, d.Limiter)
}

func (s *SessionScreen) hasVideoEncoder() bool {
	s.videoEncMu.Lock()
	defer s.videoEncMu.Unlock()
	return s.videoEnc != nil
}

// syncVideoRateSettings relê qualidade/FPS efetivos depois de qualquer setter.
func (s *SessionScreen) syncVideoRateSettings() {
	if s == nil || s.quality == nil || s.videoRate == nil {
		return
	}
	before := s.videoRate.Decision().TargetKbps
	prevHD := s.videoRate.IsHDMode()
	q := s.quality.Current()
	isHD := s.isHDMode()
	s.videoRate.SetHDMode(isHD)
	s.videoEncMu.Lock()
	if s.videoEnc != nil {
		s.videoRate.SetHardware(s.videoEnc.IsHardware())
	}
	s.videoEncMu.Unlock()
	s.videoRate.SetQuality(q.EffectiveJpegQuality())
	s.videoRate.SetFrame(0, 0, q.EffectiveFps(), "")
	s.syncVideoBitrateFromGate()
	after := s.videoRate.Decision().TargetKbps
	hdChanged := isHD != prevHD
	if !hdChanged && after == before {
		return
	}
	// Evita tempestade de IDRs no Auto: usa SetBitrate dinâmico em degraus de
	// 10% e só recria OpenH264 em troca de modo (Auto <-> HD) ou salto >= 30%.
	s.videoEncMu.Lock()
	enc := s.videoEnc
	s.videoEncMu.Unlock()
	if enc != nil && !enc.IsHardware() {
		diff := after - before
		if diff < 0 {
			diff = -diff
		}
		largeJump := before > 0 && diff*100 >= before*30
		if hdChanged || largeJump {
			s.videoRateRetry.Store(true)
		}
	}
}

// VideoRateTelemetrySnapshot expõe o último alvo calculado e o resultado real.
func (s *SessionScreen) VideoRateTelemetrySnapshot() VideoRateTelemetry {
	if s == nil {
		return VideoRateTelemetry{}
	}
	s.videoRateTelemetryMu.RLock()
	defer s.videoRateTelemetryMu.RUnlock()
	return s.videoRateTelemetry
}

// NewSessionScreen cria uma nova sessao de screen capture.
// monitorIndex permite selecionar um monitor (0 = primário); use -1 para o padrão.
func NewSessionScreen(sessionID string, natsStream *NatsStreamHandler) (*SessionScreen, error) {
	return NewSessionScreenMonitor(sessionID, natsStream, 0)
}

// NewSessionScreenMonitor cria uma sessao de screen capture de um monitor específico.
func NewSessionScreenMonitor(sessionID string, natsStream *NatsStreamHandler, monitorIndex int) (*SessionScreen, error) {
	// DPI awareness: garante coordenadas FÍSICAS (GetSystemMetrics/
	// EnumDisplayMonitors/GetCursorPos/SendInput não-virtualizados) mesmo em
	// processos sem manifest PerMonitorV2 (serviço, spawns). Sem isso, com
	// escala 125%/150% as métricas lógicas se misturam com os frames físicos
	// e o input/cursor do acesso remoto desloca. Idempotente.
	screen.EnsurePerMonitorDPIAwareness()

	// Diagnóstico de formato de cor: a calibração R↔B dos capturers
	// (channel_order.go) registra a decisão no log unificado — sem isso não dá
	// para saber, olhando o log de uma sessão, qual ordem de canais foi usada.
	screen.SetDebugLogger(func(msg string) {
		log.Printf("[remote-session-screen] %s\n", msg)
	})

	// Capturer: DXGI-first em desktop normal (!IsSecureDesktop) via
	// NewCapturerMode(monitorIndex, !cursorSeparate) para hardware dirty-rects,
	// HDR e menor uso de CPU; GDI em desktop seguro (Winlogon/UAC — onde DXGI
	// congela/preto) e como fallback quando DXGI não está disponível.
	_, _ = screen.CheckDesktopSwitch()
	const defaultCursorSeparate = true
	var capturer screen.Capturer
	var err error
	if !screen.IsSecureDesktop() {
		capturer, err = screen.NewCapturerMode(monitorIndex, !defaultCursorSeparate)
		if err != nil {
			capturer, err = screen.NewGDICapturerMonitor(monitorIndex)
		}
	} else {
		capturer, err = screen.NewGDICapturerMonitor(monitorIndex)
		if err != nil {
			if _, aerr := screen.CheckDesktopSwitch(); aerr == nil {
				capturer, err = screen.NewGDICapturerMonitor(monitorIndex)
			}
			if err != nil {
				capturer, err = screen.NewCapturerMode(monitorIndex, !defaultCursorSeparate)
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("screen capture: %w", err)
	}
	usingDXGI := capturer.Name() == "dxgi"

	// Log de geometria (diagnóstico DPI/multi-monitor): região capturada
	// dentro do desktop virtual físico. Se captura ≠ desktop inteiro, o
	// InputController mapeia o mouse com origem+escala (mapFrameToAbsolute).
	gx, gy, gw, gh := capturer.Geometry()
	vx, vy, vw, vh, vok := screen.VirtualDesktopBounds()
	if vok {
		log.Printf("[remote-session-screen] geometria: captura %dx%d @(%d,%d) | desktop virtual %dx%d @(%d,%d) | dpi=%s\n",
			gw, gh, gx, gy, vw, vh, vx, vy, screen.DpiAwarenessSource())
	} else {
		log.Printf("[remote-session-screen] geometria: captura %dx%d @(%d,%d) | desktop virtual indisponível\n", gw, gh, gx, gy)
	}
	desktopName := screen.CurrentDesktopName()
	if desktopName == "" {
		desktopName = "(inacessível)"
	}
	log.Printf("[remote-session-screen] desktop ativo: %s%s\n", desktopName,
		map[bool]string{true: " (seguro — logon/UAC, captura GDI)", false: ""}[screen.IsSecureDesktop()])

	encoder := screen.NewJPEGEncoder()
	codecSel := NewCodecSelector()
	quality := NewQualityManager(QualityConfig{})
	recording := NewRecordingSource(sessionID, natsStream)
	inputCtrl := NewInputController(sessionID)

	return &SessionScreen{
		sessionID:         sessionID,
		capturer:          capturer,
		monitorIndex:      monitorIndex,
		usingDXGIFallback: usingDXGI,
		encoder:           encoder,
		natsStream:        natsStream,
		quality:           &quality,
		videoRate:         NewVideoRateController(),
		codecSel:          codecSel,
		recording:         recording,
		inputCtrl:         inputCtrl,
		// Teto de banda DESLIGADO por padrão (CeilingKbps=0): preserva o
		// comportamento atual. Ligar exige um limite explícito do operador.
		bandwidthGate:   NewBandwidthGate(defaultBandwidthGateConfig()),
		dirtyDetector:   screen.NewDirtyDetector(32),
		cursorSender:    screen.NewCursorSpriteSender(),
		cursorStopCh:    make(chan struct{}),
		stopCh:          make(chan struct{}),
		doneCh:          make(chan struct{}),
		lastLogTime:     time.Now(),
		lastMetricsTime: time.Now(),
	}, nil
}

// Start inicia o loop de captura e envio de frames com pipeline otimizado.
// Pipeline: captura → detect dirty rects → skip idle / async encode → publish
// Encode roda em goroutine separada (overlap com captura do proximo frame).
func (s *SessionScreen) Start(ctx context.Context, fps int) error {
	defer close(s.doneCh)
	// NOTA: fecha o capturer VIGENTE no fim do Start (capturado no momento
	// da execução do defer, não no registro) — se o loop trocou para o
	// fallback DXGI, o capturer original já foi fechado no swap e o vigente
	// é fechado aqui.
	defer func() {
		s.capturerMu.Lock()
		c := s.capturer
		s.capturerMu.Unlock()
		if c != nil {
			_ = c.Close()
		}
	}()

	// fps: >0 = máximo; 0 = sem limite. Se ausente, usa o perfil.
	if fps <= 0 {
		fps = s.quality.Current().EffectiveFps()
	}

	// Capacidade de dirty rects de hardware do capturer inicial (DXGI go-d3d/
	// manual = sim; GDI = não). Define se o loop paga o diff de software.
	_ = s.refreshHardwareDirtyRects(s.currentCapturer())

	log.Printf("[remote-session-screen] Start: fps=%d capturer=%s hw-dirty-rects=%v\n",
		fps, s.currentCapturer().Name(), s.hwDirtyRects)

	// ── Cursor separado (P2): publica posição/estado do cursor quando muda ──
	// Registrado APÓS o defer de capturer.Close(): em LIFO, aguarda a goroutine
	// do cursor encerrar ANTES de fechar o capturer (evita corrida com Geometry()).
	var cursorWg sync.WaitGroup
	defer func() {
		s.closeCursorStop()
		cursorWg.Wait()
	}()
	if s.cursorSeparate && s.cursorSender != nil {
		cursorWg.Add(1)
		go func() {
			defer cursorWg.Done()
			ticker := time.NewTicker(16 * time.Millisecond) // ~60Hz
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					info, err := screen.GetCursorPos()
					if err != nil {
						continue
					}
					// CORREÇÃO (cursor em monitor não-primário): GetCursorPos retorna
					// coordenadas do DESKTOP VIRTUAL, mas o viewer desenha o sprite no
					// canvas do FRAME (frame-relativo). Sem subtrair a origem da
					// captura, o cursor desloca sempre que a sessão captura um monitor
					// com origem != (0,0) — segundo monitor, monitor à esquerda, etc.
					if cap := s.currentCapturer(); cap != nil {
						gx, gy, _, _ := cap.Geometry()
						info.X = clampCursorCoord(int(info.X) - gx)
						info.Y = clampCursorCoord(int(info.Y) - gy)
					}
					if s.cursorSender.ShouldSend(info) {
						_ = s.natsStream.PublishCursor(s.sessionID, s.cursorSender.Encode(info))
					}
					// Envia o bitmap do cursor apenas quando a FORMA muda
					// (handle diferente) — evita re-encodar PNG a cada frame.
					handle := screen.GetCursorHandle()
					if s.cursorSender.ShouldSendImage(handle) {
						if img := screen.CaptureCursorImage(); img != nil {
							_ = s.natsStream.PublishCursorImage(s.sessionID, img)
						}
					}
				case <-ctx.Done():
					return
				case <-s.cursorStopCh:
					return
				}
			}
		}()
	}

	// ── Encode worker: goroutine dedicada para JPEG (overlap com captura) ──
	type encodeJob struct {
		frame       *screen.Frame
		width       int
		height      int
		seq         uint64
		rects       []screen.DirtyRect // dirty rects (modo tile); nil = frame completo
		moves       []screen.MoveRect  // DXGI MoveRects (COPY_RECT) quando suportado pelo viewer
		pooled      bool               // frame veio do pool de frames (devolver após encode)
		isKeyframe  bool               // slicing paralelo multi-core em keyframes grandes
		qualityOverride int            // >0 sobrescreve qualidade (motion-adaptive / still refinement)

		// Métricas de input: capW/capH = região coberta pela CAPTURA no desktop
		// (ANTES da eventual escala — ResizeBGRA), originX/originY = origem da
		// captura no desktop virtual físico. Alimentam o mapeamento do mouse
		// (UpdateFrameMetrics/UpdateFrameOrigin); com escala<1 o frame é menor
		// que a captura e capW/capH mantêm a cobertura real.
		capW, capH       int
		originX, originY int
	}

	type frameResult struct {
		data             []byte
		seq              uint64
		width            int
		height           int
		rawBytes         int64
		encodeMs         float64
		capW, capH       int
		originX, originY int
		// inTiles: este frame foi enviado como DELTA (tiles) e não como imagem
		// completa. Alimenta a telemetria de tiles= no log (Fase 6).
		inTiles  bool
		rtpSent  bool
		encBytes int
	}

	encodeChan := make(chan encodeJob, 1) // buffer=1: captura nunca bloqueia se encoder ocupado
	resultChan := make(chan frameResult, 2)

	// encodeFree sinaliza que o worker de encode LIBEROU o slot (o item saiu do
	// encodeChan). Substitui o polling de 1 ms do produtor.
	//
	// Por que isto existe (Fase 5 da otimização do acesso remoto, 2026-11-19):
	// o produtor fazia "if len(encodeChan) >= 1 { time.Sleep(1ms); continue }".
	// O sleep de 1 ms é busy-wait: sob carga (exatamente quando o encoder
	// satura, que é quando esta espera acontece) o produtor acorda ~1000x por
	// segundo só para checar de novo. Com o sinal, o produtor DORME até o
	// worker liberar o slot e acorda imediatamente — sem atraso de até 1 ms no
	// caminho, e sem consumo de CPU ocioso.
	//
	// Capacidade 1 + envio não-bloqueante: o sinal é um "aviso", não uma fila.
	// Se o produtor ainda não estiver esperando, o aviso fica guardado e ele
	// não dorme à toa na próxima volta.
	encodeFree := make(chan struct{}, 1)

	var encodeWg sync.WaitGroup
	encodeWg.Add(1)
	go func() {
		defer encodeWg.Done()
		defer func() {
			s.videoEncMu.Lock()
			if s.videoEnc != nil {
				_ = s.videoEnc.Close()
				s.videoEnc = nil
			}
			s.videoEncMu.Unlock()
		}()
		for job := range encodeChan {
			keepRunning := func(job encodeJob) bool {
				defer s.encodeInFlight.Add(-1)

				// O item saiu da fila: o slot está livre para a captura. Avisa o
				// produtor (não-bloqueante: um aviso pendente já basta).
				select {
				case encodeFree <- struct{}{}:
				default:
				}

				encStart := time.Now()
				rawLen := int64(len(job.frame.Data))

				// Tenta pipeline de vídeo HW (H.264/AV1) quando WebRTC RTP ou NATS WebCodecs está ativo.
				rtpMime := ""
				if s.webrtcVideoCodecFn != nil {
					rtpMime = s.webrtcVideoCodecFn()
				}
				if s.isVideoStreamActive(rtpMime) {
					hvidOrFramed, sentViaRTP, ok := s.tryEncodeVideoFrame(job.frame, job.width, job.height, job.seq, job.pooled, rtpMime)
					if ok {
						if sentViaRTP {
							encMs := float64(time.Since(encStart).Microseconds()) / 1000.0
							s.lastFrameSentUnixMs.Store(time.Now().UnixMilli())
							s.quality.RecordFrame(len(hvidOrFramed), time.Now())
							s.inputCtrl.UpdateFrameMetrics(job.width, job.height, job.capW, job.capH)
							s.inputCtrl.UpdateFrameOrigin(job.originX, job.originY)
							if len(hvidOrFramed) > 0 {
								select {
								case resultChan <- frameResult{
									seq:      job.seq,
									width:    job.width,
									height:   job.height,
									rawBytes: rawLen,
									encodeMs: encMs,
									capW:     job.capW,
									capH:     job.capH,
									originX:  job.originX,
									originY:  job.originY,
									rtpSent:  true,
									encBytes: len(hvidOrFramed),
								}:
								case <-ctx.Done():
									return false
								case <-s.stopCh:
									return false
								}
							}
							return true
						}
						encMs := float64(time.Since(encStart).Microseconds()) / 1000.0
						select {
						case resultChan <- frameResult{
							data:     hvidOrFramed,
							seq:      job.seq,
							width:    job.width,
							height:   job.height,
							rawBytes: rawLen,
							encodeMs: encMs,
							capW:     job.capW,
							capH:     job.capH,
							originX:  job.originX,
							originY:  job.originY,
							inTiles:  false,
						}:
						case <-ctx.Done():
							return false
						case <-s.stopCh:
							return false
						}
						return true
					}
				}

				// Caminho de imagem (WebP/JPEG): limpa forceVideoIDR para evitar
				// loop infinito de reenvio em tela estática quando vídeo está inativo.
				s.forceVideoIDR.Store(false)

				enc := s.getEncoder()
				quality := s.quality.Current().EffectiveJpegQuality()
				if job.qualityOverride > 0 {
					quality = job.qualityOverride
				}
				var encoded []byte
				inTiles := false
				if job.rects != nil {
					// Modo tile (com MoveRects opcionais): codifica apenas os rects alterados.
					tiles, err := screen.EncodeTilesWithMovesCodecScratch(job.frame, job.moves, job.rects, quality, enc.Name(), &s.tileScratch, job.isKeyframe)
					if err != nil {
						log.Printf("[remote-session-screen] ERRO encode tiles: %v\n", err)
						if job.pooled {
							screen.PutPooledFrame(job.frame)
						}
						return true
					}
					encoded = tiles
					inTiles = len(job.moves) > 0 || !job.isKeyframe
				} else if job.isKeyframe && job.frame.Height >= 512 && s.tileMode.Load() {
					// Otimização nativa: slicing paralelo de keyframes grandes (3-4x mais rápido).
					slices := screen.BuildKeyframeSlices(job.frame.Width, job.frame.Height, runtime.NumCPU())
					tiles, err := screen.EncodeTilesWithMovesCodecScratch(job.frame, nil, slices, quality, enc.Name(), &s.tileScratch, true)
					if err != nil {
						log.Printf("[remote-session-screen] ERRO encode keyframe sliced: %v\n", err)
						if job.pooled {
							screen.PutPooledFrame(job.frame)
						}
						return true
					}
					encoded = tiles
				} else {
					var err error
					encoded, err = enc.Encode(job.frame, quality)
					if err != nil {
						log.Printf("[remote-session-screen] ERRO encode: %v\n", err)
						if job.pooled {
							screen.PutPooledFrame(job.frame)
						}
						return true
					}
				}
				// Devolve o frame ao pool após o uso (otimização de churn de GC:
				// o buffer ~8 MB é reciclado para o próximo copy em vez de novo make).
				if job.pooled {
					screen.PutPooledFrame(job.frame)
				}
				encMs := float64(time.Since(encStart).Microseconds()) / 1000.0
				// Monta header binario (12 bytes) + payload (JPEG frame ou tiles)
				buf := make([]byte, frameHeaderLen+len(encoded))
				binary.BigEndian.PutUint32(buf[0:4], uint32(job.seq))
				binary.BigEndian.PutUint32(buf[4:8], uint32(time.Now().UnixMilli()))
				binary.BigEndian.PutUint16(buf[8:10], uint16(job.width))
				binary.BigEndian.PutUint16(buf[10:12], uint16(job.height))
				copy(buf[frameHeaderLen:], encoded)

				select {
				case resultChan <- frameResult{
					data:     buf,
					seq:      job.seq,
					width:    job.width,
					height:   job.height,
					rawBytes: rawLen,
					encodeMs: encMs,
					capW:     job.capW,
					capH:     job.capH,
					originX:  job.originX,
					originY:  job.originY,
					inTiles:  inTiles,
				}:
				case <-ctx.Done():
					return false
				case <-s.stopCh:
					return false
				}
				return true
			}(job)
			if !keepRunning {
				return
			}
		}
	}()

	// ── Consumer: publica resultados do encode ──
	type frameJob struct {
		data []byte
		seq  uint64
	}
	frameChan := make(chan frameJob, 2)

	// Contadores do caminho de envio, por janela de métricas.
	//
	// Sem eles não havia como distinguir, lendo o log, "o data channel está
	// aberto mas a tela continua no NATS" de "a tela está mesmo em P2P": era o
	// ponto cego que manteve o WebRTC inerte em produção — peer "connected",
	// canais abertos, zero frames por eles. Atômicos porque o consumer escreve e
	// o loop de métricas (outra goroutine) lê.
	var webrtcFrames, natsFrames, webrtcTooLarge, webrtcNotReady, webrtcCongestedDrops atomic.Int64
	var webrtcFirstFrame, rtpFirstFrame atomic.Bool
	// rtpVideoFrames conta SÓ o caminho do track RTP (amostras de vídeo);
	// webrtcFrames conta SÓ o data channel "media". Somar os dois no mesmo
	// balde escondia qual caminho estava de fato entregando a tela.
	var rtpVideoFrames atomic.Int64

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for job := range frameChan {
			s.lastSentSeq.Store(uint32(job.seq))
			s.lastFrameSentUnixMs.Store(time.Now().UnixMilli())
			// Quando o DataChannel "media" está aberto mas congestionado
			// (BufferedAmount > maxWebRtcMediaBufferedBytes), descarta o frame
			// intermediário em vez de furar a fila pelo NATS fora de ordem.
			if s.webrtcSendFrameNoSpill != nil {
				sentOK, congested := s.webrtcSendFrameNoSpill(job.data)
				if sentOK {
					webrtcFrames.Add(1)
					if webrtcFirstFrame.CompareAndSwap(false, true) {
						log.Printf("[remote-session-screen] primeiro frame enviado por WebRTC (data channel media) session=%s\n", s.sessionID)
					}
					continue
				}
				if congested {
					webrtcCongestedDrops.Add(1)
					// Backpressure estilo MeshCentral: pausa curta na captura para
					// o DXGI coalescer mudanças intermediárias e avisa o QualityManager.
					s.congestedPauseUntilMs.Store(time.Now().Add(45 * time.Millisecond).UnixMilli())
					if s.quality != nil {
						s.quality.NotifyCongestionDrop()
					}
					if job.seq == 1 {
						s.forceKeyFrame.Store(true)
					}
					continue
				}
				if len(job.data) > maxWebRtcMessageBytes {
					webrtcTooLarge.Add(1)
				} else {
					webrtcNotReady.Add(1)
				}
			} else if s.webrtcSendFrame != nil {
				if s.webrtcSendFrame(job.data) {
					webrtcFrames.Add(1)
					if webrtcFirstFrame.CompareAndSwap(false, true) {
						log.Printf("[remote-session-screen] primeiro frame enviado por WebRTC (data channel media) session=%s\n", s.sessionID)
					}
					continue
				}
				if len(job.data) > maxWebRtcMessageBytes {
					webrtcTooLarge.Add(1)
				} else {
					webrtcNotReady.Add(1)
				}
			}
			if err := s.natsStream.PublishFrame(s.sessionID, job.data); err != nil {
				log.Printf("[remote-session-screen] ERRO ao publicar frame: %v\n", err)
			} else {
				natsFrames.Add(1)
			}
		}
	}()

	var lastCachedFrame *screen.Frame
	var lastCachedCapW, lastCachedCapH int
	var lastCacheUpdate time.Time
	var cleanupOnce sync.Once
	cleanupWorkers := func() {
		cleanupOnce.Do(func() {
			close(encodeChan)
			encodeWg.Wait()
			close(resultChan)
			close(frameChan)
			wg.Wait()
			if lastCachedFrame != nil {
				screen.PutPooledFrame(lastCachedFrame)
				lastCachedFrame = nil
			}
		})
	}
	defer cleanupWorkers()

	// ── Producer loop (captura rapida, sem bloqueio de encode) ──
	var totalSent, totalSkipped, totalIdle int64
	// gateWaits/totalGateWaits: voltas do loop em que a captura foi PAUSADA
	// pelo teto de banda (observabilidade — distingue "rede freou" de
	// "máquina lenta"/"tela ociosa" no log de métricas).
	var gateWaits, totalGateWaits int64
	// sentInTiles / hwRectFrames: observabilidade do caminho de dirty rects de
	// hardware (Fase 6). sentInTiles conta frames enviados em TILES (delta);
	// hwRectFrames conta frames em que o capturer REPORTOU regiões. Se
	// hwRectFrames fica em 0 com um capturer DXGI, a otimização não está
	// engatando e o motivo precisa ser investigado.
	var sentInTiles, hwRectFrames int64
	// totalHwRects acumula a sessão inteira (o log zera a cada 10 s; o evento de
	// métricas precisa de um número que não reinicie para a UI mostrar tendência).
	var totalHwRects int64
	var sent, skipped int64
	var rawBytes, encBytes int64
	var encodeTimeTotal time.Duration
	// Acumuladores dedicados da janela de 5s para publishMetrics (separados
	// dos acumuladores de 10s do log para nunca reportar até o dobro).
	var mSent, mSkipped, mRawBytes, mEncBytes, mSentInTiles, mHwRectFrames int64
	var mEncodeTimeTotal time.Duration
	var captureMsTotal, dirtyMsTotal, copyMsTotal, maskMsTotal float64
	var lastActiveFrameAt time.Time
	var stillRefinementSent bool
	var lastFrameW, lastFrameH int
	consecutiveIdle := 0
	curFps := fps
	loopStart := time.Now()
	// Desacopla métricas (5s) e resumo diagnóstico (10s) do resultChan para
	// nunca ficarem mudos em 0 FPS / tela estática.
	metricsTicker := time.NewTicker(5 * time.Second)
	defer metricsTicker.Stop()
	diagTicker := time.NewTicker(10 * time.Second)
	defer diagTicker.Stop()

	flushMetrics := func(w, h int) {
		s.publishMetrics(w, h, mSent, mSkipped, mRawBytes, mEncBytes, mEncodeTimeTotal, mSentInTiles, mHwRectFrames, totalHwRects)
		s.lastMetricsTime = time.Now()
		mSent, mSkipped = 0, 0
		mRawBytes, mEncBytes = 0, 0
		mSentInTiles, mHwRectFrames = 0, 0
		mEncodeTimeTotal = 0
	}
	flushDiagLog := func() {
		compRatio := float64(0)
		avgEncMs := float64(0)
		avgCapMs := float64(0)
		avgDirtyMs := float64(0)
		avgCopyMs := float64(0)
		avgMaskMs := float64(0)
		if rawBytes > 0 && encBytes > 0 {
			compRatio = float64(rawBytes) / float64(encBytes)
		}
		if sent > 0 {
			avgEncMs = float64(encodeTimeTotal.Milliseconds()) / float64(sent)
			avgCapMs = captureMsTotal / float64(sent)
			avgDirtyMs = dirtyMsTotal / float64(sent)
			avgCopyMs = copyMsTotal / float64(sent)
			avgMaskMs = maskMsTotal / float64(sent)
		}
		wf, nf := webrtcFrames.Swap(0), natsFrames.Swap(0)
		wLarge, wNotReady := webrtcTooLarge.Swap(0), webrtcNotReady.Swap(0)
		wCong := webrtcCongestedDrops.Swap(0)
		rtf := rtpVideoFrames.Swap(0)
		log.Printf("[remote-session-screen] %d env, %d idle, %d gate | comp %.1f:1 | cap=%.1fms dirty=%.1fms copy=%.1fms mask=%.1fms enc=%.1fms | tiles=%d hwrects=%d | tx rtp=%d webrtc=%d nats=%d grande=%d semcanal=%d cong=%d | fps=%d\n",
			sent, totalIdle, gateWaits, compRatio, avgCapMs, avgDirtyMs, avgCopyMs, avgMaskMs, avgEncMs,
			sentInTiles, hwRectFrames, rtf, wf, nf, wLarge, wNotReady, wCong, curFps)
		s.lastLogTime = time.Now()
		sent, skipped = 0, 0
		sentInTiles, hwRectFrames = 0, 0
		gateWaits = 0
		rawBytes, encBytes = 0, 0
		encodeTimeTotal = 0
		captureMsTotal, dirtyMsTotal, copyMsTotal, maskMsTotal = 0, 0, 0, 0
	}

	for {
		select {
		case <-ctx.Done():
			log.Printf("[remote-session-screen] ctx cancelado: %d env, %d skip, %d idle, %d gate\n",
				totalSent, totalSkipped, totalIdle, totalGateWaits)
			s.natsStream.PublishEvent(s.sessionID, "screen_stopped",
				map[string]string{"reason": "context_cancelled"})
			cleanupWorkers()
			return ctx.Err()

		case <-s.stopCh:
			log.Printf("[remote-session-screen] stop: %d env, %d skip, %d idle, %d gate\n",
				totalSent, totalSkipped, totalIdle, totalGateWaits)
			s.natsStream.PublishEvent(s.sessionID, "screen_stopped",
				map[string]string{"reason": "stopped"})
			cleanupWorkers()
			return nil

		case <-metricsTicker.C:
			flushMetrics(lastFrameW, lastFrameH)
			continue

		case <-diagTicker.C:
			flushDiagLog()
			continue

		// Resultado do encode worker — publica e atualiza metricas
		case result := <-resultChan:
			lastFrameW, lastFrameH = result.width, result.height
			if result.rtpSent {
				rtpVideoFrames.Add(1)
				if rtpFirstFrame.CompareAndSwap(false, true) {
					log.Printf("[remote-session-screen] primeiro frame de vídeo enviado por WebRTC RTP (bytes=%d) session=%s\n", result.encBytes, s.sessionID)
				}
				rawBytes += result.rawBytes
				encBytes += int64(result.encBytes)
				encodeTimeTotal += time.Duration(result.encodeMs * float64(time.Millisecond))
				sent++
				totalSent++
				mRawBytes += result.rawBytes
				mEncBytes += int64(result.encBytes)
				mEncodeTimeTotal += time.Duration(result.encodeMs * float64(time.Millisecond))
				mSent++
				s.recordPerfSample(result.encodeMs, 0, result.width, result.height)
			} else {
				select {
				case frameChan <- frameJob{data: result.data, seq: result.seq}:
				case <-ctx.Done():
					return ctx.Err()
				case <-s.stopCh:
					return nil
				}

				// Métricas do mapeamento do mouse: frame codificado (width/height),
				// cobertura real da captura (capW/capH, difere com escala) e a
				// origem da captura no desktop virtual físico (troca GDI→DXGI muda
				// origem/dimensão — atualiza a cada frame).
				s.inputCtrl.UpdateFrameMetrics(result.width, result.height, result.capW, result.capH)
				s.inputCtrl.UpdateFrameOrigin(result.originX, result.originY)
				s.recording.CaptureFrame(result.data)
				if result.inTiles {
					sentInTiles++
					mSentInTiles++
				}
				s.quality.RecordFrame(len(result.data), time.Now())

				frameEncBytes := int64(len(result.data) - frameHeaderLen)
				rawBytes += result.rawBytes
				encBytes += frameEncBytes
				encodeTimeTotal += time.Duration(result.encodeMs * float64(time.Millisecond))
				sent++
				totalSent++
				mRawBytes += result.rawBytes
				mEncBytes += frameEncBytes
				mEncodeTimeTotal += time.Duration(result.encodeMs * float64(time.Millisecond))
				mSent++
				s.recordPerfSample(result.encodeMs, 0, result.width, result.height)
			}

			// Metricas a cada 5s (também disparadas pelo ticker se resultChan ocioso)
			if time.Since(s.lastMetricsTime) >= 5*time.Second {
				flushMetrics(result.width, result.height)
			}

			// Log detalhado a cada 10s (também disparado pelo ticker se ocioso)
			if time.Since(s.lastLogTime) >= 10*time.Second {
				flushDiagLog()
			}
			continue

		default:
		}

		q := s.quality.Current()
		curFps = q.EffectiveFps()
		// Watchdog do caminho de vídeo: mantém o RTP ativo SÓ com prova positiva
		// do viewer. Sem prova, volta ao pipeline de frames — antes o agent
		// mandava centenas de frames "com sucesso" com a tela congelada.
		s.checkVideoEgress()

		// ── Desktop switch (base: MeshAgent CheckDesktopSwitch) ──
		// Anexa o thread ao input desktop ativo e detecta troca (logon screen,
		// lock screen, UAC/secure desktop). Sem isso, a captura continua no
		// desktop antigo (tela congelada) e o SendInput falha no secure desktop.
		if switched, derr := screen.CheckDesktopSwitch(); derr == nil && switched {
			log.Printf("[remote-session-screen] troca de desktop detectada (%s) — forçando key frame\n", screen.CurrentDesktopName())
			// Força key frame: reseta o dirty detector e desativa tile-mode
			// temporariamente para o próximo frame ir COMPLETO ao viewer.
			s.dirtyDetector.Reset()
			s.useDirtyRect = false
			s.forceKeyFrame.Store(true)
			s.capturerMu.Lock()
			usingDXGI := s.usingDXGIFallback
			s.capturerMu.Unlock()
			if screen.IsSecureDesktop() && usingDXGI {
				s.swapCapturer("gdi", "troca imediata para desktop seguro (UAC/Winlogon)")
			} else if !screen.IsSecureDesktop() && !usingDXGI && !s.dxgiSilentDead.Load() {
				s.swapCapturer("dxgi", "retorno do desktop seguro para Default")
			}
		}

		// Recovery frame: depois de a qualidade voltar ao topo, envia UM frame
		// completo para limpar o artefato de compressão que ficou na tela do
		// viewer. Reseta o dirty detector (o próximo frame é integral) sem
		// desligar o tile-mode de forma permanente.
		if s.consumeRecoveryFrame() {
			s.dirtyDetector.Reset()
			s.forceKeyFrame.Store(true)
			s.useDirtyRect = false
			log.Printf("[remote-session-screen] recovery frame: qualidade recuperada, reenviando tela completa\n")
		}

		// Backpressure: nao captura se encoder estiver ocupado (buffer=1 cheio).
		//
		// Espera por SINAL (encodeFree), não polling: o worker avisa quando
		// retira o job da fila. O select com ctx/stop mantém o encerramento
		// responsivo — dormir aqui nunca pode atrasar o Stop da sessão.
		if len(encodeChan) >= 1 {
			select {
			case <-encodeFree:
				// Slot liberado: segue para capturar imediatamente.
			case <-ctx.Done():
				return ctx.Err()
			case <-s.stopCh:
				return nil
			}
			continue
		}

		// ── Teto de banda: PAUSA a produção de frames (não é qualidade) ──
		// Complementa o backpressure do encoder acima. Aquele protege contra a
		// CPU (encoder ocupado); este protege contra a REDE (link não escoa).
		// Sem ele, baixar a qualidade não impede a fila de crescer: o frame
		// entregue fica cada vez mais velho.
		// A espera é limitada por idleDelay e reeavaliada a cada volta — o
		// gate reabre sozinho quando o viewer reporta banda recuperada.
		if s.bandwidthGate != nil && s.bandwidthGate.Paused() {
			gateWaits++
			totalGateWaits++
			if !sleepOrStop(ctx, s.stopCh, idleDelay) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			continue
		}

		// Backpressure estilo MeshCentral: pausa curta sob congestão do DataChannel
		// permitindo que o driver DXGI acumule e coalesce frames nativamente.
		if pauseUntil := s.congestedPauseUntilMs.Load(); pauseUntil > 0 {
			rem := pauseUntil - time.Now().UnixMilli()
			if rem > 0 {
				gateWaits++
				totalGateWaits++
				if !sleepOrStop(ctx, s.stopCh, time.Duration(rem)*time.Millisecond) {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return nil
				}
				continue
			}
			s.congestedPauseUntilMs.Store(0)
		}

		// Backpressure fim-a-fim (FRAME_ACK estilo Guacamole/MeshCentral):
		// limita a 2 frames em voo (1 quando RTT >= 100 ms), timeout 1200ms.
		rtpVideoActive := !s.isVideoEncBlocked() && !s.videoDisabled.Load() && !s.swTilesFallback.Load() &&
			s.videoPolicy.VideoCodecMode != "" && s.videoPolicy.VideoCodecMode != "tiles" &&
			s.webrtcVideoCodecFn != nil && s.webrtcVideoCodecFn() != ""
		if !rtpVideoActive && s.ackEnabled.Load() && !s.forceKeyFrame.Load() {
			maxInFlight := int32(2)
			if s.quality != nil && s.quality.CurrentRTTMs() >= 100.0 {
				maxInFlight = 1
			}
			inFlight := int32(s.lastSentSeq.Load() - s.lastAckedSeq.Load())
			lastSentMs := s.lastFrameSentUnixMs.Load()
			if inFlight >= maxInFlight && lastSentMs > 0 && time.Now().UnixMilli()-lastSentMs < 1200 {
				if !sleepOrStop(ctx, s.stopCh, 10*time.Millisecond) {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return nil
				}
				continue
			}
		}

		// ── Capture (timing) ──
		cap := s.currentCapturer()
		if cap == nil {
			// Capturer anterior foi fechado e a recriação falhou: tenta recriar limpamente.
			if screen.IsSecureDesktop() || s.dxgiSilentDead.Load() {
				s.swapCapturer("gdi", "recriação após capturer nil em desktop seguro/VM")
			} else {
				s.swapCapturer("dxgi", "recriação após capturer nil")
			}
			if !sleepOrStop(ctx, s.stopCh, idleDelay) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			continue
		}
		if s.canUseGPUZeroCopy(cap, q.ScaleFactor) {
			rtpMime := ""
			if s.webrtcVideoCodecFn != nil {
				rtpMime = s.webrtcVideoCodecFn()
			}
			useNatsWebCodecs := rtpMime == "" && s.videoPolicy.NatsHardwareVideoEnabled && s.viewerWebCodecs.Load()
			if rtpMime != "" || useNatsWebCodecs {
				gfc := cap.(screen.GPUFrameCapturer)
				gpuStart := time.Now()
				texPtr, gw, gh, gx, gy, gerr := gfc.AcquireNextGPUFrame()
				gpuCapMs := float64(time.Since(gpuStart).Microseconds()) / 1000.0
				if gerr != nil {
					if errors.Is(gerr, screen.ErrNoNewFrame) || gerr.Error() == "timeout" {
						totalIdle++
						consecutiveIdle++
						// P1-1 Fase 1 (HD Still-Frame Refinement): após 400ms de tela
						// estática em modo HD com vídeo ativo, emite 1 frame de refinamento nítido (IDR).
						if !stillRefinementSent && !lastActiveFrameAt.IsZero() && s.isHDMode() && s.isVideoStreamActive(rtpMime) && time.Since(lastActiveFrameAt) >= 400*time.Millisecond {
							stillRefinementSent = true
							s.forceVideoIDR.Store(true)
						}
						if s.forceKeyFrame.Load() || s.forceVideoIDR.Load() {
							// Tela parada no modo zero-copy: re-encoda imediatamente a última
							// textura GPU válida com IDR ou cai para o caminho CPU/cache abaixo
							// para que o decoder do browser recupere sem esperar mudança na tela.
							if lfg, ok := cap.(interface {
								LastGPUFrame() (uintptr, int, int, int, int, bool)
							}); ok {
								if lastTex, lw, lh, lx, ly, hasLast := lfg.LastGPUFrame(); hasLast && lastTex != 0 {
									s.forceKeyFrame.Store(false)
									s.forceVideoIDR.Store(true)
									encStart := time.Now()
									s.frameSeq++
									seq := s.frameSeq
									framedOrSample, sentViaRTP, okEnc, _, _ := s.tryEncodeGPUFrame(lastTex, lw, lh, seq, rtpMime)
									if okEnc {
										encMs := float64(time.Since(encStart).Microseconds()) / 1000.0
										encodeTimeTotal += time.Duration(encMs * float64(time.Millisecond))
										if sentViaRTP {
											if len(framedOrSample) > 0 {
												rtpVideoFrames.Add(1)
												if rtpFirstFrame.CompareAndSwap(false, true) {
													log.Printf("[remote-session-screen] primeiro frame de vídeo enviado por WebRTC RTP zero-copy (bytes=%d) session=%s\n", len(framedOrSample), s.sessionID)
												}
												s.quality.RecordFrame(len(framedOrSample), time.Now())
												s.inputCtrl.UpdateFrameMetrics(lw, lh, lw, lh)
												s.inputCtrl.UpdateFrameOrigin(lx, ly)
												s.lastFrameSentUnixMs.Store(time.Now().UnixMilli())
												rawBytes += int64(lw * lh * 4)
												encBytes += int64(len(framedOrSample))
												sent++
												totalSent++
											}
											continue
										}
										select {
										case resultChan <- frameResult{
											data:     framedOrSample,
											seq:      seq,
											width:    lw,
											height:   lh,
											rawBytes: int64(lw * lh * 4),
											encodeMs: encMs,
											capW:     lw,
											capH:     lh,
											originX:  lx,
											originY:  ly,
											inTiles:  false,
										}:
										case <-ctx.Done():
											return ctx.Err()
										case <-s.stopCh:
											return nil
										}
										continue
									}
								}
							}
							s.videoEncMu.Lock()
							if s.videoEnc != nil {
								s.videoEnc.ForceKeyframe()
							}
							s.videoEncMu.Unlock()
							// Cai para o caminho CPU/lastCachedFrame abaixo em vez de continue infinito.
						} else {
							continue
						}
					} else {
						skipped++
						mSkipped++
						totalSkipped++
						s.maybeFallbackToDXGI(gerr)
						if !sleepOrStop(ctx, s.stopCh, idleDelay) {
							if ctx.Err() != nil {
								return ctx.Err()
							}
							return nil
						}
						continue
					}
				} else {
					captureMsTotal += gpuCapMs
					lastActiveFrameAt = time.Now()
					stillRefinementSent = false
					encStart := time.Now()
					s.frameSeq++
					seq := s.frameSeq
					framedOrSample, sentViaRTP, ok, warmUpSkip, fatalZeroCopyErr := s.tryEncodeGPUFrame(texPtr, gw, gh, seq, rtpMime)
					gfc.ReleaseGPUFrame()
					if ok {
						s.captureFailures = 0
						s.dxgiAccessLostRetries = 0
						encMs := float64(time.Since(encStart).Microseconds()) / 1000.0
						encodeTimeTotal += time.Duration(encMs * float64(time.Millisecond))
						if sentViaRTP {
							if len(framedOrSample) > 0 {
								rtpVideoFrames.Add(1)
								if rtpFirstFrame.CompareAndSwap(false, true) {
									log.Printf("[remote-session-screen] primeiro frame de vídeo enviado por WebRTC RTP zero-copy (bytes=%d) session=%s\n", len(framedOrSample), s.sessionID)
								}
								s.quality.RecordFrame(len(framedOrSample), time.Now())
								s.inputCtrl.UpdateFrameMetrics(gw, gh, gw, gh)
								s.inputCtrl.UpdateFrameOrigin(gx, gy)
								s.lastFrameSentUnixMs.Store(time.Now().UnixMilli())
								rawBytes += int64(gw * gh * 4)
								encBytes += int64(len(framedOrSample))
								sent++
								totalSent++
								mRawBytes += int64(gw * gh * 4)
								mEncBytes += int64(len(framedOrSample))
								mEncodeTimeTotal += time.Duration(encMs * float64(time.Millisecond))
								mSent++
								s.recordPerfSample(encMs, gpuCapMs, gw, gh)
							}
							continue
						}
						select {
						case resultChan <- frameResult{
							data:     framedOrSample,
							seq:      seq,
							width:    gw,
							height:   gh,
							rawBytes: int64(gw * gh * 4),
							encodeMs: encMs,
							capW:     gw,
							capH:     gh,
							originX:  gx,
							originY:  gy,
							inTiles:  false,
						}:
						case <-ctx.Done():
							return ctx.Err()
						case <-s.stopCh:
							return nil
						}
						continue
					}
					// Warm-up do MFT assíncrono (sample==nil): não desativa zero-copy e
					// continua imediatamente sem travar 200ms em cap.AcquireNextFrame().
					if warmUpSkip {
						continue
					}
					// Só desativa zero-copy quando EncodeD3D11Texture realmente retornou erro.
					if fatalZeroCopyErr && !s.videoDisabled.Load() {
						s.gpuZeroCopyDisabled.Store(true)
					}
				}
			}
		}

		capStart := time.Now()
		frame, err := cap.AcquireNextFrame()
		capMs := float64(time.Since(capStart).Microseconds()) / 1000.0
		if err != nil {
			if errors.Is(err, screen.ErrNoNewFrame) || err.Error() == "timeout" {
				totalIdle++
				consecutiveIdle++
				// Detecta DXGI "mudo" (VM Proxmox/VirtIO/QXL): só alterna para GDI
				// quando uma sonda GDI rápida (~2ms) PROVA que a tela realmente mudou
				// enquanto o DXGI retornou WAIT_TIMEOUT com 0 frames reais — evitando
				// qualquer falso positivo em PCs físicos com tela parada.
				if hr, ok := cap.(screen.DXGIHealthReporter); ok {
					realFrames, timeouts := hr.DXGIHealth()
					if realFrames == 0 && timeouts >= 5 && timeouts%5 == 0 && lastCachedFrame != nil {
						if hr.ProbeGDIChanged(lastCachedFrame) {
							s.dxgiSilentDead.Store(true)
							s.swapCapturer("gdi", "DXGI mudo confirmado por sonda GDI (VM/display virtual) — alternando para GDI + tiles")
							continue
						}
					}
				}
				curRtpMime := ""
				if s.webrtcVideoCodecFn != nil {
					curRtpMime = s.webrtcVideoCodecFn()
				}
				videoActive := s.isVideoStreamActive(curRtpMime)
				// Still-Frame Crisp Refinement (Tiles WebP): se o último frame saiu
				// com qualidade reduzida (motion-adaptive), após 350ms parado emite
				// 1 atualização nítida q=85 para texto cristalino.
				if !stillRefinementSent && !lastActiveFrameAt.IsZero() && !videoActive &&
					s.lastSentLowQ.Load() && lastCachedFrame != nil &&
					time.Since(lastActiveFrameAt) >= 350*time.Millisecond {
					stillRefinementSent = true
					s.lastSentLowQ.Store(false)
					kf := screen.GetPooledFrame(lastCachedFrame.Width, lastCachedFrame.Height, lastCachedFrame.Stride)
					if len(kf.Data) != len(lastCachedFrame.Data) {
						kf.Data = kf.Data[:len(lastCachedFrame.Data)]
					}
					copy(kf.Data, lastCachedFrame.Data)
					kf.Width = lastCachedFrame.Width
					kf.Height = lastCachedFrame.Height
					kf.Stride = lastCachedFrame.Stride
					kf.OriginX = lastCachedFrame.OriginX
					kf.OriginY = lastCachedFrame.OriginY
					s.frameSeq++
					seq := s.frameSeq
					s.encodeInFlight.Add(1)
					capW := lastCachedCapW
					capH := lastCachedCapH
					if capW <= 0 || capH <= 0 {
						capW, capH = kf.Width, kf.Height
					}
					select {
					case encodeChan <- encodeJob{
						frame:           kf,
						width:           kf.Width,
						height:          kf.Height,
						seq:             seq,
						rects:           nil,
						pooled:          true,
						isKeyframe:      true,
						qualityOverride: 85,
						capW:            capW,
						capH:            capH,
						originX:         kf.OriginX,
						originY:         kf.OriginY,
					}:
					default:
						s.encodeInFlight.Add(-1)
						screen.PutPooledFrame(kf)
					}
				}
				// P1-1 Fase 1 (HD Still-Frame Refinement): após 400ms de tela
				// parada em modo HD com vídeo ativo, emite 1 frame de refinamento nítido (IDR).
				if !stillRefinementSent && !lastActiveFrameAt.IsZero() && s.isHDMode() && videoActive && time.Since(lastActiveFrameAt) >= 400*time.Millisecond {
					stillRefinementSent = true
					s.forceVideoIDR.Store(true)
				}
				// Se o viewer pediu keyframe com a tela estática no DXGI, reenvia
				// imediatamente o último frame em cache como frame completo.
				if (s.forceKeyFrame.Load() || (videoActive && s.forceVideoIDR.Load())) && lastCachedFrame != nil {
					kf := screen.GetPooledFrame(lastCachedFrame.Width, lastCachedFrame.Height, lastCachedFrame.Stride)
					if len(kf.Data) != len(lastCachedFrame.Data) {
						kf.Data = kf.Data[:len(lastCachedFrame.Data)]
					}
					copy(kf.Data, lastCachedFrame.Data)
					kf.Width = lastCachedFrame.Width
					kf.Height = lastCachedFrame.Height
					kf.Stride = lastCachedFrame.Stride
					kf.OriginX = lastCachedFrame.OriginX
					kf.OriginY = lastCachedFrame.OriginY
					s.frameSeq++
					seq := s.frameSeq
					s.encodeInFlight.Add(1)
					capW := lastCachedCapW
					capH := lastCachedCapH
					if capW <= 0 || capH <= 0 {
						capW, capH = kf.Width, kf.Height
					}
					select {
					case encodeChan <- encodeJob{
						frame:      kf,
						width:      kf.Width,
						height:     kf.Height,
						seq:        seq,
						rects:      nil,
						pooled:     true,
						isKeyframe: true,
						capW:       capW,
						capH:       capH,
						originX:    kf.OriginX,
						originY:    kf.OriginY,
					}:
						s.forceKeyFrame.Store(false)
						// Só arma IDR de vídeo quando o pipeline de vídeo está ativo;
						// no caminho WebP/JPEG não pode ficar preso em true.
						if videoActive {
							s.forceVideoIDR.Store(true)
						} else {
							s.forceVideoIDR.Store(false)
						}
					default:
						s.encodeInFlight.Add(-1)
						screen.PutPooledFrame(kf)
					}
				}
				continue
			}
			skipped++
			mSkipped++
			totalSkipped++
			// Fallback bidirecional DXGI↔GDI em erros reais (não em timeout idle).
			s.maybeFallbackToDXGI(err)
			if !sleepOrStop(ctx, s.stopCh, idleDelay) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			continue
		}
		s.captureFailures = 0
		s.dxgiAccessLostRetries = 0
		captureMsTotal += capMs
		lastActiveFrameAt = time.Now()
		stillRefinementSent = false

		// ── Gate da ordem de canais (R↔B) ──
		// Não publica o frame antes de o capturer saber se os bytes estão em
		// BGRA (contrato do pipeline) ou RGBA (precisa swap). Publicar com a
		// ordem errada = tela com vermelho/azul trocados até a calibração
		// concluir (incidente de 2026-10-29, ~68 s).
		if s.channelOrderGate(cap) {
			cap.ReleaseFrame()
			// Ao sair do gate o próximo frame precisa ir COMPLETO.
			s.forceKeyFrame.Store(true)
			skipped++
			mSkipped++
			totalSkipped++
			if !sleepOrStop(ctx, s.stopCh, idleDelay) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			continue
		}

		// Métricas de input capturadas ANTES do tone mapping/escala: a
		// cobertura real da captura no desktop virtual e a origem dela. O
		// tone mapping/ResizeBGRA recriam o Frame (OriginX/OriginY zerados
		// nos frames gerados), então guardamos os valores do frame original.
		inputCapW, inputCapH := frame.Width, frame.Height
		inputOriginX, inputOriginY := frame.OriginX, frame.OriginY

		// ownsFrame indica se o frame atual é um buffer alocado por nós
		// (tone mapping/escala) e não pertence mais ao capturer.
		ownsFrame := false

		// ── Tone mapping HDR→SDR (ANTES da escala) ──
		// Quando o monitor é HDR, o capturador DXGI manual entrega o frame em
		// scRGB (R16G16B16A16_FLOAT, ColorSpace != 0). Converte para SDR 8-bit
		// BGRA com tone mapping (preserva destaques HDR sem aspecto lavado).
		// Deve ocorrer ANTES da escala, pois ResizeBGRA espera BGRA 4 bytes/px.
		if frame.ColorSpace != 0 {
			tonemapped := screen.ToneMapHDRToSDR(frame)
			if !ownsFrame {
				cap.ReleaseFrame()
			} else {
				screen.PutPooledFrame(frame)
			}
			frame = tonemapped
			ownsFrame = true
		}

		// ── Aplica escala (Viewport-Aware + Congestion-Aware em Auto) ──
		scaleFactor := s.computeEffectiveScaleFactor(frame.Width, frame.Height, q.ScaleFactor)
		if math.Abs(scaleFactor-s.lastScaleFactor) > 0.02 {
			s.lastScaleFactor = scaleFactor
			s.forceKeyFrame.Store(true)
			s.scaledFrameBuf = nil
		}
		var preScaledRects []screen.DirtyRect
		var hwMoves []screen.MoveRect
		if s.hwDirtyRects {
			if hw, ok := cap.(screen.DirtyRectsReporter); ok {
				preScaledRects = hw.HardwareDirtyRects()
			}
			if mr, ok := cap.(screen.MoveRectsReporter); ok && s.viewerMoveRects.Load() && scaleFactor >= 1.0 {
				hwMoves = mr.HardwareMoveRects()
			}
		}
		if scaleFactor > 0 && scaleFactor < 1.0 {
			if !ownsFrame && screen.RegionMaskAvailable() {
				frameCopy := screen.GetPooledFrame(frame.Width, frame.Height, frame.Stride)
				if len(frameCopy.Data) != len(frame.Data) {
					frameCopy.Data = frameCopy.Data[:len(frame.Data)]
				}
				copy(frameCopy.Data, frame.Data)
				frameCopy.Width = frame.Width
				frameCopy.Height = frame.Height
				frameCopy.Stride = frame.Stride
				cap.ReleaseFrame()
				frame = frameCopy
				ownsFrame = true
			}
			maskStart := time.Now()
			screen.PatchFrameBannerIfNeededAt(cap, frame, inputOriginX, inputOriginY)
			maskMsTotal += float64(time.Since(maskStart).Microseconds()) / 1000.0

			var scaledDst *screen.Frame
			var scaledRects []screen.DirtyRect
			if len(preScaledRects) > 0 && !s.forceKeyFrame.Load() && s.useDirtyRect && s.scaledFrameBuf != nil {
				scaledRects = scaleDirtyRects(preScaledRects, scaleFactor, int(float64(frame.Width)*scaleFactor), int(float64(frame.Height)*scaleFactor))
				scaledDst = screen.ResizeBGRABoxDirtyRectsInto(s.scaledFrameBuf, frame, scaleFactor, scaledRects)
			} else {
				scaledDst = screen.ResizeBGRABoxInto(s.scaledFrameBuf, frame, scaleFactor)
			}
			s.scaledFrameBuf = scaledDst
			// Copia o frame escalado para buffer poolado antes de enviar ao worker
			resizedCopy := screen.GetPooledFrame(scaledDst.Width, scaledDst.Height, scaledDst.Stride)
			if len(resizedCopy.Data) != len(scaledDst.Data) {
				resizedCopy.Data = resizedCopy.Data[:len(scaledDst.Data)]
			}
			copy(resizedCopy.Data, scaledDst.Data)
			resizedCopy.Width = scaledDst.Width
			resizedCopy.Height = scaledDst.Height
			resizedCopy.Stride = scaledDst.Stride
			resizedCopy.OriginX = scaledDst.OriginX
			resizedCopy.OriginY = scaledDst.OriginY
			if !ownsFrame {
				cap.ReleaseFrame()
			} else {
				screen.PutPooledFrame(frame)
			}
			frame = resizedCopy
			ownsFrame = true
		}

		// ── Dirty rect detection (timing) ──
		// Quando o capturer decide por HARDWARE se a tela mudou (DXGI go-d3d e
		// manual), o diff de software é PULADO: o capturer já bloqueou esperando
		// uma mudança e devolveu "sem frame" quando nada mudou (tratado no
		// caminho de erro acima). Refazer a varredura de tiles aqui era custo
		// puro — medido em 0,4 ms (tudo mudou) a 2,0 ms (tela ociosa, o regime
		// mais comum) por frame a 1080p, segundo bench_test.go.
		//
		// O detector é MANTIDO nos fallbacks (GDI, e DXGI que não reporte a
		// capacidade): lá a decisão de "mudou" só existe por software.
		//
		// `rects` nil com hwDirtyRects=true significa "não sei as regiões, mas a
		// tela mudou" — o frame vai COMPLETO (decideFrameKind devolve jobRects
		// nil), que é o comportamento correto e seguro.
		//
		// ATUALIZAÇÃO Fase 6 (2026-11-20): quando o capturer implementa
		// DirtyRectsReporter (DXGI manual e go-d3d), rects JÁ VEM preenchido
		// pelo hardware e o tile-mode passa a valer neste caminho. Antes desta
		// mudança o comentário acima descrevia um tile-mode permanentemente
		// inerte no caminho de produção.
		dirtyStart := time.Now()
		var rects []screen.DirtyRect
		if !s.hwDirtyRects {
			rects = s.dirtyDetector.Detect(frame)
		} else if hw, ok := cap.(screen.DirtyRectsReporter); ok {
			// Fase 6 (2026-11-20): o capturer sabe ONDE a tela mudou, de graça.
			// Sem isto o tile-mode ficava inerte no caminho DXGI (rects=nil),
			// e todo frame saía como JPEG da tela inteira — medido em produção
			// a 3440x1440, ~5 MP recomprimidos por quadro mesmo com a tela
			// quase parada. Ver DirtyRectsReporter em core/screen.
			rects = hw.HardwareDirtyRects()
			if len(rects) > 0 {
				hwRectFrames++
				mHwRectFrames++
				totalHwRects++
				if scaleFactor > 0 && scaleFactor < 1.0 {
					rects = scaleDirtyRects(rects, scaleFactor, frame.Width, frame.Height)
				}
			}
		}
		dirtyMs := float64(time.Since(dirtyStart).Microseconds()) / 1000.0
		dirtyMsTotal += dirtyMs

		// Keyframe solicitado (viewer voltou a ficar visível): NÃO pula o frame
		// mesmo com dirty rects vazio — se a tela remota estiver parada, é o
		// único jeito de redesenhar o canvas do viewer (que pode ter sido
		// descartado pelo browser). O flag é consumido mais abaixo, ao montar
		// o job de encode como frame completo.
		keyframePending := s.forceKeyFrame.Load()

		// Otimização #1: se a única região alterada no hardware é o próprio
		// relógio do banner local, suprime o frame como idle (0 FPS / 0 KB/s).
		if s.hwDirtyRects && s.useDirtyRect && !keyframePending && len(rects) > 0 &&
			screen.BannerDirtyRectsOnly(rects, inputOriginX, inputOriginY, frame.Width, frame.Height) {
			if !ownsFrame {
				cap.ReleaseFrame()
			} else {
				screen.PutPooledFrame(frame)
			}
			totalIdle++
			consecutiveIdle++
			continue
		}

		if frameIsIdle(s.hwDirtyRects, rects, s.useDirtyRect, keyframePending) {
			// Idle: nada mudou (ver frameIsIdle — com hwDirtyRects isto NUNCA
			// dispara: um frame RETORNADO pelo capturer já é uma mudança).
			if !ownsFrame {
				cap.ReleaseFrame()
			} else {
				screen.PutPooledFrame(frame)
			}
			totalIdle++
			consecutiveIdle++
			idleSleep := 33 * time.Millisecond
			if consecutiveIdle > deepIdleThreshold {
				idleSleep = idleDelay * 2
			}
			if !sleepOrStop(ctx, s.stopCh, idleSleep) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			continue
		}
		consecutiveIdle = 0

		// Decide se o frame vai COMPLETO ou em TILES ANTES de copiar do capturer:
		// em tile-mode copiamos apenas os dirty rects (~KB em vez de ~20 MB).
		fullFrame, jobRects := s.decideFrameKind(frame, rects)
		videoStreamActive := !s.isVideoEncBlocked() && !s.videoDisabled.Load() && !s.swTilesFallback.Load() &&
			s.videoPolicy.VideoCodecMode != "" && s.videoPolicy.VideoCodecMode != "tiles" &&
			((s.webrtcVideoCodecFn != nil && s.webrtcVideoCodecFn() != "") ||
				(s.videoPolicy.NatsHardwareVideoEnabled && s.viewerWebCodecs.Load()))
		if videoStreamActive {
			fullFrame = true
			jobRects = nil
		}
		var jobMoves []screen.MoveRect
		if !fullFrame && !videoStreamActive && len(hwMoves) > 0 && scaleFactor >= 1.0 {
			jobMoves = append([]screen.MoveRect(nil), hwMoves...)
			// Usa apenas os dirty rects de pixels novos (sem re-codificar a
			// área já copiada pelo MoveRect GPU-to-GPU no <canvas>).
			if mr, ok := cap.(screen.MoveRectsReporter); ok {
				jobRects = mr.HardwareDirtyRectsWithoutMoves()
				if jobRects == nil {
					jobRects = []screen.DirtyRect{}
				}
			}
		}
		// Motion-Adaptive WebP em modo Auto: em movimento amplo (>35% sujo ou
		// full frame após a base), reduz qualidade temporariamente para manter
		// fluidez e payload leve; ao parar, o Still-Frame Refinement restaura q=85.
		qualityOverride := 0
		if !videoStreamActive && !s.quality.IsManualMode() && !s.isHDMode() {
			baseQ := q.EffectiveJpegQuality()
			coverage := 0.0
			if fullFrame && s.useDirtyRect {
				coverage = 1.0
			} else if len(jobRects) > 0 {
				coverage = screen.DirtyRectsCoverage(jobRects, frame.Width, frame.Height)
			}
			if coverage > 0.35 && baseQ > 40 {
				mq := baseQ - 20
				if mq < 40 {
					mq = 40
				}
				qualityOverride = mq
				s.lastSentLowQ.Store(true)
			} else {
				s.lastSentLowQ.Store(baseQ < 75)
			}
		}

		// ── Copia frame do GPU (timing) ──
		// NOTA: go-d3d/dxgi reutilizam o buffer interno entre chamadas.
		// Precisamos copiar ANTES de enviar ao encode worker, pois o próximo
		// AcquireNextFrame() sobrescreve o buffer.
		copyStart := time.Now()
		// Both paths yield a pooled frame: ToneMapHDRToSDR/ResizeBGRA allocate
		// from framePool (ownsFrame=true) and !ownsFrame copies into framePool.
		jobPooled := true
		if !ownsFrame {
			// Pool de frames (otimização de churn de GC): o encode worker devolve
			// o frame ao pool após o encode.
			frameCopy := screen.GetPooledFrame(frame.Width, frame.Height, frame.Stride)
			if len(frameCopy.Data) != len(frame.Data) {
				frameCopy.Data = frameCopy.Data[:len(frame.Data)]
			}
			if !fullFrame && len(jobRects) > 0 {
				screen.CopyFrameRects(frameCopy, frame, jobRects)
			} else {
				copy(frameCopy.Data, frame.Data)
			}
			frameCopy.Width = frame.Width
			frameCopy.Height = frame.Height
			frameCopy.Stride = frame.Stride
			cap.ReleaseFrame()
			frame = frameCopy
			ownsFrame = true
		}
		copyMs := float64(time.Since(copyStart).Microseconds()) / 1000.0
		copyMsTotal += copyMs

		// Aplica a máscara do banner APÓS copiar para o frame do pool (nunca
		// mutando o buffer interno do capturer DXGI) quando não houve ResizeBGRA
		// e algum tile realmente cruza a área do banner.
		if !(scaleFactor > 0 && scaleFactor < 1.0) &&
			(fullFrame || len(jobRects) == 0 || screen.BannerIntersectsRects(jobRects, inputOriginX, inputOriginY, frame.Width, frame.Height)) {
			maskStart := time.Now()
			screen.PatchFrameBannerIfNeededAt(cap, frame, inputOriginX, inputOriginY)
			maskMsTotal += float64(time.Since(maskStart).Microseconds()) / 1000.0
		}

		// Mantém snapshot do último frame completo para atender RequestKeyFrame()
		// mesmo se a tela estiver estática no DXGI. Em modo de vídeo ativo, aplica
		// throttle de 300ms na cópia de ~8MB para evitar copiar 240MB/s em 30fps.
		if fullFrame && jobPooled {
			dimChanged := lastCachedFrame == nil || lastCachedFrame.Width != frame.Width || lastCachedFrame.Height != frame.Height || lastCachedFrame.Stride != frame.Stride
			if dimChanged || !videoStreamActive || time.Since(lastCacheUpdate) >= videoCacheCopyInterval {
				if dimChanged {
					if lastCachedFrame != nil {
						screen.PutPooledFrame(lastCachedFrame)
					}
					lastCachedFrame = screen.GetPooledFrame(frame.Width, frame.Height, frame.Stride)
				}
				if len(lastCachedFrame.Data) != len(frame.Data) {
					lastCachedFrame.Data = lastCachedFrame.Data[:len(frame.Data)]
				}
				copy(lastCachedFrame.Data, frame.Data)
				lastCachedFrame.Width = frame.Width
				lastCachedFrame.Height = frame.Height
				lastCachedFrame.Stride = frame.Stride
				lastCachedFrame.OriginX = inputOriginX
				lastCachedFrame.OriginY = inputOriginY
				lastCachedCapW = inputCapW
				lastCachedCapH = inputCapH
				lastCacheUpdate = time.Now()
			}
		} else if !fullFrame && len(jobRects) > 0 && lastCachedFrame != nil &&
			lastCachedFrame.Width == frame.Width && lastCachedFrame.Height == frame.Height && lastCachedFrame.Stride == frame.Stride {
			screen.CopyFrameRects(lastCachedFrame, frame, jobRects)
		}

		// Envia para encode worker (nao bloqueante com buffer=1).
		s.frameSeq++
		seq := s.frameSeq
		s.encodeInFlight.Add(1)
		select {
		case encodeChan <- encodeJob{
			frame:           frame,
			width:           frame.Width,
			height:          frame.Height,
			seq:             seq,
			rects:           jobRects,
			moves:           jobMoves,
			pooled:          jobPooled,
			isKeyframe:      fullFrame,
			qualityOverride: qualityOverride,
			capW:            inputCapW,
			capH:            inputCapH,
			originX:         inputOriginX,
			originY:         inputOriginY,
		}:
		case <-ctx.Done():
			s.encodeInFlight.Add(-1)
			// Frame poolado não entregue: devolve ao pool.
			if jobPooled {
				screen.PutPooledFrame(frame)
			}
			return ctx.Err()
		case <-s.stopCh:
			s.encodeInFlight.Add(-1)
			if jobPooled {
				screen.PutPooledFrame(frame)
			}
			return nil
		}

		// ── Throttle real por FPS ──
		// curFps vem de q.EffectiveFps(): >0 = FPS máximo; 0 = sem limite.
		// Em GDI (!hwDirtyRects), BitBlt não bloqueia como DXGI: quando curFps==0,
		// aplicamos teto suave de 25 FPS para manter fluidez sem saturar CPU.
		effectiveLoopFps := curFps
		if effectiveLoopFps <= 0 && !s.hwDirtyRects {
			effectiveLoopFps = 25
		}
		if effectiveLoopFps > 0 {
			frameInterval := time.Second / time.Duration(effectiveLoopFps)
			elapsed := time.Since(loopStart)
			if elapsed < frameInterval {
				select {
				case <-time.After(frameInterval - elapsed):
				case <-ctx.Done():
					return ctx.Err()
				case <-s.stopCh:
					return nil
				}
			}
		}
		loopStart = time.Now()
	}
}

func scaleDirtyRects(rects []screen.DirtyRect, scale float64, maxW, maxH int) []screen.DirtyRect {
	out := make([]screen.DirtyRect, 0, len(rects))
	for _, r := range rects {
		x := int(float64(r.X) * scale)
		y := int(float64(r.Y) * scale)
		w := int(float64(r.Width)*scale) + 2
		h := int(float64(r.Height)*scale) + 2
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		if x+w > maxW {
			w = maxW - x
		}
		if y+h > maxH {
			h = maxH - y
		}
		if w > 0 && h > 0 {
			out = append(out, screen.DirtyRect{X: x, Y: y, Width: w, Height: h})
		}
	}
	return out
}

// frameIsIdle decide se o frame recém-capturado deve ser DESCARTADO por não
// haver mudança (tela ociosa). Função PURA, extraída do loop para ser testável:
// o bug que ela já escondeu (revisão 2, 2026-11-19) justifica a cerimônia.
//
// Semântica dos parâmetros:
//   - hwDirtyRects: o capturer ativo decide por HARDWARE se a tela mudou. Nesse
//     caso um frame RETORNADO significa "o hardware viu mudança" — o caso de
//     tela ociosa chega como ERRO de timeout no AcquireNextFrame, nunca como
//     frame. Retornar true aqui descartaria TODOS os frames após o primeiro e
//     congelaria o stream na primeira imagem (foi exatamente o bug que esta
//     função veio matar: o gate antigo via rects==nil do caminho HW e lia
//     "idle", contradizendo o comentário que prometia frame completo).
//   - rects: saída do diff de software (nil no caminho HW).
//   - useDirtyRect: false no primeiro frame (ainda não há base comparativa).
//   - keyframePending: pedido de redesenho completo do viewer — nunca idle.
func frameIsIdle(hwDirtyRects bool, rects []screen.DirtyRect, useDirtyRect, keyframePending bool) bool {
	if hwDirtyRects {
		return false
	}
	return len(rects) == 0 && useDirtyRect && !keyframePending
}

// decideFrameKind decide COMO o frame capturado será enviado ao viewer:
// frame COMPLETO (JPEG da tela inteira, jobRects == nil) ou em TILES
// (dirty rects). Devolve (fullFrame, jobRects).
//
// Regras, em ordem:
//  1. PRIMEIRO frame publicado por esta sessão/capturer é sempre COMPLETO —
//     é a base sobre a qual o viewer desenha os deltas seguintes. Sem isso o
//     viewer não tem onde aplicar os tiles e mostra tela preta/em pedaços.
//  2. forceKeyFrame armado (viewer voltou à aba, saída do gate de canais,
//     recovery frame, troca de desktop) força COMPLETO e descarta os tiles
//     pendentes. O flag é consumido aqui (CompareAndSwap).
//  3. Em tile-mode, se os rects cobrirem ~100% da tela sai mais barato
//     mandar o frame inteiro do que N tiles grandes.
//  4. Caso contrário, tile-mode manda só os rects alterados.
//
// ORDEM IMPORTA (bug corrigido em 2026-11-07): a flag useDirtyRect PRECISA ser
// lida para decidir o frame CORRENTE e só então virar true. O código anterior
// fazia "s.useDirtyRect = true" e depois "fullFrame := !s.useDirtyRect" — a
// expressão era sempre false, o comentário "primeiro frame = key frame" era
// código morto, e o primeiro frame só saía completo por acidente (flag de
// keyframe armada ou rects cobrindo >=90%). Sintoma relatado pelo operador:
// ao conectar, a tela remota chegava com faixas pretas e só ia "carregando"
// conforme o mouse gerava novos dirty rects. Ver
// session_screen_firstframe_test.go (regressão).
func (s *SessionScreen) decideFrameKind(frame *screen.Frame, rects []screen.DirtyRect) (bool, []screen.DirtyRect) {
	var jobRects []screen.DirtyRect
	firstFrame := !s.useDirtyRect // primeira publicação desta sessão/capturer
	fullFrame := firstFrame
	// A partir daqui o diff pode ser usado — o frame atual já é a base.
	s.useDirtyRect = true

	if s.forceKeyFrame.CompareAndSwap(true, false) {
		fullFrame = true
		// Remove tiles/dirty rects pendentes — o frame vai inteiro.
		jobRects = nil
	}

	tileMode := s.tileMode.Load()
	if tileMode && len(rects) > 0 && !fullFrame {
		// Tile-mode: envia apenas os rects alterados (economia de banda).
		// Se o rect cobre ~100% da tela, envia como frame completo também
		// (mais eficiente que N tiles grandes).
		covered := 0
		for _, r := range rects {
			covered += r.Width * r.Height
		}
		totalPx := frame.Width * frame.Height
		if totalPx > 0 && covered >= totalPx*90/100 {
			fullFrame = true
		}
	}
	if tileMode && len(rects) > 0 && !fullFrame {
		jobRects = rects
	}

	return fullFrame, jobRects
}

// clampCursorCoord limita uma coordenada de cursor (desktop - origem) ao
// range int16 usado no Encode do sprite. Valores negativos (cursor fora da
// região capturada, ex.: no outro monitor) são preservados — o viewer
// simplesmente não desenha fora do canvas.
func clampCursorCoord(v int) int16 {
	const minI16 = -32768
	const maxI16 = 32767
	if v < minI16 {
		return minI16
	}
	if v > maxI16 {
		return maxI16
	}
	return int16(v)
}

// channelOrderGate decide se o frame recém-capturado deve ser DESCARTADO
// porque a ordem dos canais de cor (R↔B) ainda não foi decidida. Enquanto o
// capturer não sabe se os bytes estão em BGRA ou RGBA, publicar significa
// mostrar a tela com vermelho/azul trocados (incidente de 2026-10-29: ~68 s de
// cores invertidas até a calibração concluir).
//
// A espera é limitada por channelGateMaxWait e reiniciada a cada troca de
// capturer (GDI↔DXGI), porque o capturer novo recomeça a decisão.
func (s *SessionScreen) channelOrderGate(cap screen.Capturer) bool {
	reporter, hasReporter := cap.(screen.ChannelOrderReporter)
	pending := hasReporter && reporter.ChannelOrderPending()

	// Capturer trocado (ou primeiro frame): reabre a janela de espera.
	if s.channelGateCap != cap {
		s.channelGateCap = cap
		s.channelGateExpired = false
		s.channelGateBlocked = false // estado do capturer ANTERIOR não se aplica
		s.channelGateUntil = time.Now().Add(channelGateMaxWait)
		if pending {
			log.Printf("[remote-session-screen] ordem de canais (R↔B) pendente no capturer %s — segurando a publicação por até %s\n",
				cap.Name(), channelGateMaxWait)
		}
	}

	if !pending {
		if s.channelGateBlocked || s.channelGateExpired {
			s.channelGateBlocked = false
			s.channelGateExpired = false
			order := "n/a"
			if hasReporter {
				order = reporter.ChannelOrderName()
			}
			log.Printf("[remote-session-screen] ordem de canais resolvida (%s) — retomando a publicação\n", order)
			// O primeiro frame publicado depois do gate precisa ser COMPLETO
			// (o viewer pode ter sido criado sem base de tela).
			s.forceKeyFrame.Store(true)
		}
		return false
	}

	if time.Now().After(s.channelGateUntil) {
		if !s.channelGateExpired {
			s.channelGateExpired = true
			log.Printf("[remote-session-screen] ordem de canais (R↔B) ainda pendente após %s — publicando com %s; a calibração corrige em seguida se estiver errada\n",
				channelGateMaxWait, reporter.ChannelOrderName())
		}
		return false
	}

	s.channelGateBlocked = true
	return true
}

// maybeFallbackToDXGI troca o capturer após falhas consecutivas de captura
// (threshold ~2s com idleDelay 50ms). A partir da correção de auto-ajuste de
// geometria, a lógica é BIDIRECIONAL: se o capturer ATIVO for DXGI e passar a
// falhar consecutivamente (ex.: DXGI_ERROR_ACCESS_LOST após troca de
// resolução/DPI/monitor com a sessão ativa — a duplicação não sobrevive a
// mode change), recria o GDI com a geometria ATUAL, recuperando a sessão sem
// reinício manual. Se o ambiente não suportar GDI, as falhas acumulam de novo
// e ele volta a tentar DXGI — recuperação alternada, sem ping-pong rápido
// (40 falhas ≈ 2s de carência a cada troca).
func (s *SessionScreen) maybeFallbackToDXGI(lastErr error) {
	s.capturerMu.Lock()
	usingDXGI := s.usingDXGIFallback
	s.capturerMu.Unlock()

	// DXGI_ERROR_ACCESS_LOST / DEVICE_REMOVED / DEVICE_RESET: recria DXGI
	// imediatamente (até 2 tentativas) em vez de esperar 40 falhas (~2s) e ficar
	// preso em GDI após troca de resolução/modo de vídeo.
	if usingDXGI && errors.Is(lastErr, screen.ErrDXGIAccessLost) {
		s.captureFailures = 0
		if s.dxgiAccessLostRetries < 2 {
			s.dxgiAccessLostRetries++
			log.Printf("[remote-session-screen] DXGI access lost (%v) — recriando DXGI imediatamente (tentativa %d/2)\n", lastErr, s.dxgiAccessLostRetries)
			s.swapCapturer("dxgi", "DXGI_ERROR_ACCESS_LOST (recriação imediata)")
			return
		}
		s.dxgiAccessLostRetries = 0
		log.Printf("[remote-session-screen] DXGI access lost persistente (%v) — fallback para GDI\n", lastErr)
		s.swapCapturer("gdi", "DXGI_ERROR_ACCESS_LOST persistente")
		return
	}

	s.captureFailures++
	if s.captureFailures < 40 {
		return
	}
	count := s.captureFailures
	s.captureFailures = 0
	if usingDXGI {
		log.Printf("[remote-session-screen] %d falhas consecutivas de captura dxgi (%v) — recriando GDI com geometria atual\n", count, lastErr)
		s.swapCapturer("gdi", "falhas consecutivas da captura DXGI (possível mudança de resolução/DPI)")
		return
	}

	// GDI → DXGI: NÃO trocar em desktop seguro (tela de logon, lock screen,
	// UAC). A Desktop Duplication API (DXGI) não entrega conteúdo confiável
	// nesses desktops (frames congelados/preto — ver screen.IsSecureDesktop);
	// o caminho que funciona lá é GDI BitBlt com o thread anexado via
	// SetThreadDesktop (padrão MeshAgent). Falhas de GDI aqui são tipicamente
	// transitórias (troca de desktop) — mantém o GDI tentando e loga com
	// throttle (o estado pode persistir minutos; log a cada 2s inundaria o
	// agent-service.log).
	if screen.IsSecureDesktop() {
		if time.Since(s.lastSecureKeepLog) >= 30*time.Second {
			s.lastSecureKeepLog = time.Now()
			log.Printf("[remote-session-screen] %d falhas de captura GDI em desktop seguro (%s) — mantendo GDI (DXGI não captura logon/UAC)\n",
				count, screen.CurrentDesktopName())
		}
		return
	}
	log.Printf("[remote-session-screen] %d falhas consecutivas de captura GDI (%v) — fallback para DXGI\n", count, lastErr)
	s.swapCapturer("dxgi", "falhas consecutivas da captura GDI")
}

// swapCapturer troca o capturer ativo fechando o anterior. O novo capturer
// é criado no thread atual (já anexado ao desktop alvo pelo
// CheckDesktopSwitch) — LockOSThread dos construtores respeita isso.
func (s *SessionScreen) swapCapturer(kind, reason string) {
	s.capturerMu.Lock()
	old := s.capturer
	oldUsingDXGI := s.usingDXGIFallback
	s.capturerMu.Unlock()

	var oldRect image.Rectangle
	if old != nil {
		ox, oy, ow, oh := old.Geometry()
		oldRect = image.Rect(ox, oy, ox+ow, oy+oh)
	}

	// Fecha o videoEnc antes de liberar o capturer antigo (que pode ser dono
	// do ID3D11Device compartilhado) e reabilita zero-copy para o novo device.
	closeVideoEnc := func() {
		s.videoEncMu.Lock()
		if s.videoEnc != nil {
			_ = s.videoEnc.Close()
			s.videoEnc = nil
		}
		s.videoEncW, s.videoEncH = 0, 0
		s.videoEncMu.Unlock()
		s.gpuZeroCopyDisabled.Store(false)
	}

	// Ao trocar DXGI→DXGI (ex.: troca de monitor/recuperação), fecha o capturer
	// antigo ANTES de criar o novo para evitar DXGI_ERROR_NOT_CURRENTLY_AVAILABLE.
	oldClosed := false
	if kind != "gdi" && oldUsingDXGI && old != nil {
		closeVideoEnc()
		_ = old.Close()
		oldClosed = true
	}

	var newCap screen.Capturer
	var err error
	if kind == "gdi" {
		newCap, err = screen.NewGDICapturerMonitor(s.monitorIndex)
	} else {
		newCap, err = screen.NewCapturerMode(s.monitorIndex, false)
	}
	if err != nil {
		if oldClosed {
			// Fallback seguro para GDI para não ficar sem capturer após fechar old.
			if gdiCap, gerr := screen.NewGDICapturerMonitor(s.monitorIndex); gerr == nil {
				newCap = gdiCap
				kind = "gdi"
				err = nil
			}
		}
		if err != nil {
			if oldClosed {
				// Nunca deixar um capturer já fechado em s.capturer.
				s.capturerMu.Lock()
				if s.capturer == old {
					s.capturer = nil
					s.usingDXGIFallback = false
				}
				s.capturerMu.Unlock()
			}
			log.Printf("[remote-session-screen] falha ao trocar capturer para %s (%s): %v\n", kind, reason, err)
			return
		}
	}

	if old != nil && !oldClosed {
		closeVideoEnc()
		_ = old.Close()
	} else if old == nil {
		closeVideoEnc()
	}

	s.capturerMu.Lock()
	s.capturer = newCap
	s.usingDXGIFallback = kind == "dxgi"
	s.capturerMu.Unlock()

	if ov := s.annotations.Load(); ov != nil && newCap != nil {
		gx, gy, gw, gh := newCap.Geometry()
		newRect := image.Rect(gx, gy, gx+gw, gy+gh)
		if newRect != oldRect {
			ov.SetBounds(newRect)
		}
	}

	// A capacidade de dirty rects de hardware muda com o capturer (GDI não tem;
	// DXGI tem). Reavaliar ANTES de resetar o detector: se o novo capturer
	// decide por hardware, o diff de software deixa de ser necessário.
	s.refreshHardwareDirtyRects(newCap)

	// Troca de capturer ⇒ possível mudança de resolução/formato: força key
	// frame completo para o viewer re-sincronizar.
	s.dirtyDetector.Reset()
	s.useDirtyRect = false

	log.Printf("[remote-session-screen] capturer trocado para %s (%s) | hw-dirty-rects=%v\n", newCap.Name(), reason, s.hwDirtyRects)
}

// RequestKeyFrame força o próximo frame a ser enviado completo (key frame).
// Chamado quando o viewer volta a ficar visível (ex.: usuário retorna à aba
// do navegador) — o canvas pode ter sido descartado pelo browser e sem isso
// a tela ficaria preta até a próxima mudança de pixels na máquina remota.
func (s *SessionScreen) RequestKeyFrame() {
	now := time.Now().UnixMilli()
	prev := s.lastKeyFrameReqUnixMs.Load()
	if prev > 0 && now-prev < 250 && s.forceKeyFrame.Load() {
		return // coalesca rajadas de keyframes em <250ms (ex.: +OK + connected + media open)
	}
	s.lastKeyFrameReqUnixMs.Store(now)
	if cap := s.currentCapturer(); cap != nil {
		if ff, ok := cap.(screen.FullFrameForcer); ok {
			ff.ForceFullFrame()
		}
	}
	s.forceKeyFrame.Store(true)
	s.forceVideoIDR.Store(true)
	log.Printf("[remote-session-screen] keyframe solicitado pelo viewer (sessionId=%s)\n", s.sessionID)
}

// RequestKeyFrameFromRTCP coalesca/limita pedidos de keyframe oriundos de
// RTCP PLI/FIR com cooldown de 350ms para evitar tempestades de IDRs.
func (s *SessionScreen) RequestKeyFrameFromRTCP() bool {
	if s == nil {
		return false
	}
	now := time.Now().UnixMilli()
	for {
		last := s.lastPLIKeyFrameUnixMs.Load()
		if last > 0 && now-last < rtcpKeyframeCooldownMs {
			return false
		}
		if s.lastPLIKeyFrameUnixMs.CompareAndSwap(last, now) {
			break
		}
	}
	s.RequestKeyFrame()
	return true
}

func (s *SessionScreen) closeCursorStop() {
	if s == nil || s.cursorStopCh == nil {
		return
	}
	s.cursorStopOnce.Do(func() {
		close(s.cursorStopCh)
	})
}

func sleepOrStop(ctx context.Context, stopCh <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	case <-stopCh:
		return false
	}
}

// currentCapturer retorna o capturer ativo (thread-safe).
func (s *SessionScreen) currentCapturer() screen.Capturer {
	s.capturerMu.Lock()
	defer s.capturerMu.Unlock()
	return s.capturer
}

// refreshHardwareDirtyRects recalcula se o capturer ATIVO decide por hardware
// que a tela mudou (ver HardwareDirtyRectsReporter em core/screen). Chamado
// quando a capacidade pode ter mudado: início da sessão e em toda troca de
// capturer (swapCapturer). É barato e roda no loop de captura, então não pode
// alocar nem chamar o Windows — só uma consulta à interface.
//
// Devolve se houve MUDANÇA, para o chamador logar uma única vez por transição
// (o loop roda a 30 fps; logar por frame inundaria o agent-service.log).
func (s *SessionScreen) refreshHardwareDirtyRects(cap screen.Capturer) bool {
	hw := false
	if cap != nil {
		if r, ok := cap.(screen.HardwareDirtyRectsReporter); ok {
			hw = r.HasHardwareDirtyRects()
		}
	}
	if hw == s.hwDirtyRects {
		return false
	}
	s.hwDirtyRects = hw
	return true
}

// SetInputLock anexa o gerenciador de bloqueio de entrada da sessão.
func (s *SessionScreen) SetInputLock(m *InputLockManager) {
	s.inputLock.Store(m)
}

// InputLock devolve o gerenciador de bloqueio (nil quando ainda não anexado).
func (s *SessionScreen) InputLock() *InputLockManager {
	return s.inputLock.Load()
}

// SetAnnotationOverlay anexa o overlay de anotações visuais da sessão.
func (s *SessionScreen) SetAnnotationOverlay(ov *screen.AnnotationOverlay) {
	s.annotations.Store(ov)
}

// AnnotationOverlay devolve o overlay de anotações (nil quando não anexado).
func (s *SessionScreen) AnnotationOverlay() *screen.AnnotationOverlay {
	return s.annotations.Load()
}

// Geometry devolve a geometria física (x, y, w, h) do monitor capturado.
func (s *SessionScreen) Geometry() (int, int, int, int) {
	cap := s.currentCapturer()
	if cap == nil {
		return 0, 0, 0, 0
	}
	return cap.Geometry()
}

// Stop encerra o loop de captura.
func (s *SessionScreen) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	s.closeCursorStop()
	<-s.doneCh // aguarda loop terminar

	// FAIL-SAFE do KVM lock: a sessão está encerrando por QUALQUER motivo
	// (stop, liveness, erro) — devolve teclado/mouse ao usuário da máquina
	// remota ANTES de qualquer outra limpeza, para o intervalo sem controle
	// ser o menor possível. Idempotente.
	if lk := s.inputLock.Load(); lk != nil {
		lk.Close()
	}

	if ov := s.annotations.Load(); ov != nil {
		ov.Close()
	}

	// Libera teclas/modificadores que tenham ficado "presas" no remoto
	// (viewer fechou com a tecla segurada e o keyup nunca chegou) e encerra
	// o watchdog do input controller. Idempotente.
	if s.inputCtrl != nil {
		s.inputCtrl.Close()
	}
}

// getEncoder retorna o encoder atual thread-safe.
func (s *SessionScreen) getEncoder() screen.Encoder {
	s.encoderMu.RLock()
	defer s.encoderMu.RUnlock()
	return s.encoder
}

// SetQuality atualiza o perfil de qualidade.
func (s *SessionScreen) SetQuality(profile string) {
	s.quality.SetProfile(profile)
	s.syncVideoRateSettings()
}

// SetCodec configura o codec preferencial (auto/jpeg/webp/h264).
//
// Fase 6 (2026-11-20): quando o codec pedido não está disponível, o erro é
// PUBLICADO no log e o encoder de fallback (JPEG) é aplicado. Antes a troca era
// silenciosa: o log de start dizia "codec=webp" e o operador não tinha como
// saber se o pedido foi honrado — exatamente o antipadrão do H.264.
func (s *SessionScreen) SetCodec(codec string) {
	s.codecSel.SetPreferred(codec)
	encoder, err := s.codecSel.SelectChecked(codec)
	if err != nil {
		log.Printf("[remote-session-screen] codec solicitado não aplicado: %v (sessionId=%s)\n", err, s.sessionID)
	}
	if encoder != nil {
		s.encoderMu.Lock()
		s.encoder = encoder
		s.encoderMu.Unlock()
	}
}

// SetTileMode ativa/desativa o modo tile-based (apenas tiles alterados).
// Requer viewer compatível; desligado por padrão (backward compatible).
func (s *SessionScreen) SetTileMode(enabled bool) {
	s.tileMode.Store(enabled)
}

// SetCursorSeparate ativa/desativa o envio do cursor separado do frame.
// Quando ativo, o capturer não desenha o cursor no frame e a posição é
// publicada via subject .cursor (economia de banda em interações de mouse).
func (s *SessionScreen) SetCursorSeparate(enabled bool) {
	s.cursorSeparate = enabled
}

// SetImageQuality define a compressão da imagem manualmente (viewer).
// Aceita 10-90 (clampeado); sobrescreve o perfil e desliga a adaptação
// automática enquanto o modo manual estiver ativo.
func (s *SessionScreen) SetImageQuality(q int) {
	if q >= 1 && q <= 100 {
		s.quality.SetImageQuality(q)
		s.syncVideoRateSettings()
	}
}

// SetImageQualityAuto aplica a qualidade do perfil em modo automático,
// sem o clamp manual de 10-90 (perfis legítimos: ultralow=25 … ultra=92).
func (s *SessionScreen) SetImageQualityAuto(q int) {
	if q >= 1 && q <= 100 {
		s.quality.SetImageQualityAuto(q)
		s.syncVideoRateSettings()
	}
}

// ClearImageQuality remove o override de imagem (volta ao perfil).
func (s *SessionScreen) ClearImageQuality() {
	s.quality.ClearImageQuality()
	s.syncVideoRateSettings()
}

// SetMaxFps define a taxa máxima de quadros por segundo. Sobrescreve o perfil.
func (s *SessionScreen) SetMaxFps(fps int) {
	if fps >= 1 && fps <= 60 {
		s.quality.SetMaxFps(fps)
		s.syncVideoRateSettings()
	}
}

// ClearMaxFps remove o override de FPS (volta ao perfil).
func (s *SessionScreen) ClearMaxFps() {
	s.quality.ClearMaxFps()
	s.syncVideoRateSettings()
}

// SetManualMode liga/desliga o modo manual (desabilita a adaptação automática).
// Reflete o flag de modo enviado pelo viewer (auto/manual).
func (s *SessionScreen) SetManualMode(manual bool) {
	s.quality.SetManualMode(manual)
}

// UpdateNetworkMetrics recebe o feedback do VIEWER, combina com sinais locais
// de máquina (encodeMs/captureMs/videoSkips/isSW), adapta PlayoutDelay por
// jitter, aplica histerese SW -> Dirty-Rect WebP Q90 e aciona BandwidthGate
// (inclusive ServerMaxKbps em BandwidthAuto).
func (s *SessionScreen) UpdateNetworkMetrics(fb NetworkFeedback) {
	perf := s.consumePerfSnapshot()
	if s.quality != nil {
		s.quality.UpdateMachinePerf(perf)
		s.quality.UpdateNetworkMetrics(fb, time.Now())
	}
	if s.webrtcOnJitter != nil && fb.HasCongestionEvidence() {
		s.webrtcOnJitter(fb.JitterMs)
	}
	// P1-1: histerese de saturação SW (!videoHW && avgEncodeMs > 40ms por 2
	// janelas -> Dirty-Rect WebP Q90; 5 janelas boas para voltar ao vídeo).
	s.evaluateSWSaturation(perf)

	if s.bandwidthGate != nil {
		if s.bandwidthGate.Mode() != BandwidthAuto {
			s.bandwidthGate.Observe(fb.RecvKbps, fb.RecvFrames)
		} else if s.bandwidthGate.HardCapKbps() > 0 {
			s.bandwidthGate.ObserveHardCap(fb.RecvKbps, fb.RecvFrames)
		}
	}
	s.observeNetworkProfile(fb.RecvKbps, fb.RecvFrames)
	s.syncVideoBitrateFromGate()
}

// evaluateSWSaturation comuta entre vídeo OpenH264 SW e Dirty-Rect WebP Q90
// com histerese (2 janelas ruins para entrar, 5 janelas boas para sair).
func (s *SessionScreen) evaluateSWSaturation(perf MachinePerfSnapshot) {
	s.perfMu.Lock()
	defer s.perfMu.Unlock()
	if !s.swTilesFallback.Load() {
		if perf.IsSW && perf.AvgEncodeMs > 40.0 {
			s.swBadWindows++
			s.swGoodWindows = 0
			if s.swBadWindows >= 2 {
				s.swTilesFallback.Store(true)
				s.swBadWindows = 0
				log.Printf("[remote-session-screen] SW saturado (avgEncode=%.1fms): alternando para Dirty-Rect WebP\n", perf.AvgEncodeMs)
			}
		} else {
			s.swBadWindows = 0
		}
		return
	}
	// Em fallback Dirty-Rect WebP: exige 5 janelas boas consecutivas para voltar.
	if perf.AvgEncodeMs <= 30.0 {
		s.swGoodWindows++
		if s.swGoodWindows >= 5 {
			s.swTilesFallback.Store(false)
			s.swGoodWindows = 0
			log.Printf("[remote-session-screen] carga SW estabilizada (avgEncode=%.1fms): retomando vídeo\n", perf.AvgEncodeMs)
		}
	} else {
		s.swGoodWindows = 0
	}
}

// SetRTCPBitrateEstimate é a única entrada do REMB: um teto de transporte
// entra no controlador e retroalimenta o QualityManager em quedas sustentadas.
func (s *SessionScreen) SetRTCPBitrateEstimate(kbps int) {
	if s == nil || s.videoRate == nil {
		return
	}
	d := s.videoRate.SetRTCPEstimate(kbps)
	if s.quality != nil {
		s.quality.NotifyREMBPressure(d.RTCPCapKbps, d.DesiredKbps)
	}
	s.applyVideoRate()
}

// ResetAutoToProfile volta à qualidade do perfil e re-semeia a escada
// automática (usado quando o viewer retorna ao modo auto sem override).
func (s *SessionScreen) ResetAutoToProfile() {
	s.quality.ResetAutoToProfile()
	s.syncVideoRateSettings()
}

// ConfigureBandwidth aplica a política de teto de banda em runtime (comando
// "bandwidth" do canal .control). Os limites (AutoMin/Max/Step/ServerMax) são
// atualizados ANTES do modo, porque a troca de modo já os consulta para
// clampar o teto. Campo numérico <= 0 significa "preservar o corrente".
func (s *SessionScreen) ConfigureBandwidth(cfg BandwidthGateConfig) {
	if s.bandwidthGate == nil {
		return
	}
	if cfg.AutoMinKbps > 0 || cfg.AutoMaxKbps > 0 || cfg.AutoStepKbps > 0 || cfg.ServerMaxKbps >= 0 {
		s.bandwidthGate.SetLimits(cfg.AutoMinKbps, cfg.AutoMaxKbps, cfg.AutoStepKbps, cfg.ServerMaxKbps)
	}
	if cfg.UserAutoCapKbps >= 0 {
		s.bandwidthGate.SetUserAutoCapKbps(cfg.UserAutoCapKbps)
	}
	ceiling := cfg.CeilingKbps
	if ceiling < 0 {
		ceiling = 0
	}
	s.bandwidthGate.SetMode(cfg.Mode, ceiling)
	s.syncVideoRateSettings()
}

// syncVideoBitrateFromGate recalcula o alvo ÚNICO. Teto zero agora significa
// “sem limite”, não retorno antecipado: em HD o alvo de qualidade continua
// valendo. O controlador aplica a folga de transporte e combina com o REMB.
func (s *SessionScreen) syncVideoBitrateFromGate() {
	if s == nil || s.videoRate == nil || s.quality == nil {
		return
	}
	q := s.quality.Current()
	s.videoRate.SetHDMode(s.isHDMode())
	s.videoEncMu.Lock()
	if s.videoEnc != nil {
		s.videoRate.SetHardware(s.videoEnc.IsHardware())
	}
	s.videoEncMu.Unlock()
	s.videoRate.SetQuality(q.EffectiveJpegQuality())
	s.videoRate.SetFrame(0, 0, q.EffectiveFps(), "")
	hard := 0
	if s.bandwidthGate != nil {
		hard = s.bandwidthGate.HardCapKbps()
	}
	s.videoRate.SetHardCap(hard)
	s.applyVideoRate()
}

// observeNetworkProfile detecta links lentos (< 1,5 Mbps) com histerese para
// priorizar AV1 HW (maior nitidez de texto pequeno em baixo bitrate).
func (s *SessionScreen) observeNetworkProfile(recvKbps float64, recvFrames int) {
	if s == nil || recvFrames <= 0 {
		return
	}
	s.lastRecvKbps.Store(int64(recvKbps))
	snap := s.BandwidthSnapshot()

	s.netProfileMu.Lock()
	defer s.netProfileMu.Unlock()

	isLow := recvKbps < 1500 || (snap.CeilingKbps > 0 && snap.CeilingKbps < 1500)
	isHigh := recvKbps >= 2200 && (snap.CeilingKbps <= 0 || snap.CeilingKbps >= 2200)

	if isLow {
		s.lowBitrateWindows++
		s.highBitrateWindows = 0
		if s.lowBitrateWindows >= 3 {
			s.preferAV1LowBitrate.Store(true)
		}
	} else if isHigh {
		s.highBitrateWindows++
		s.lowBitrateWindows = 0
		if s.highBitrateWindows >= 3 {
			s.preferAV1LowBitrate.Store(false)
		}
	} else {
		// Zona neutra (1500..2200 kbps): não zera bruscamente, evita flapping.
	}
}

// BandwidthSnapshot devolve o estado atual do gate de banda (log/UI).
func (s *SessionScreen) BandwidthSnapshot() BandwidthSnapshot {
	if s.bandwidthGate == nil {
		return BandwidthSnapshot{}
	}
	return s.bandwidthGate.Snapshot()
}

// consumeRecoveryFrame decide se este frame deve ser um RECOVERY FRAME: um
// frame COMPLETO em alta qualidade, enviado uma vez após a qualidade voltar ao
// topo, para limpar o artefato que ficou na tela do viewer enquanto esteve
// degradada (padrão ControlR, FrameBasedCapturer.cs). Sem isso, uma região
// degradada permanece borrada até algo mudar naquele pedaço da tela.
func (s *SessionScreen) consumeRecoveryFrame() bool {
	if s.quality == nil {
		return false
	}
	return s.quality.ConsumeRecoveryFrame()
}

// publishMetrics publica metricas de streaming no subject .event para o viewer.
func (s *SessionScreen) publishMetrics(width, height int, framesSent, framesSkipped int64, rawBytes, encBytes int64, encodeTimeTotal time.Duration, tilesFrames, hwRects, totalHwRects int64) {
	q := s.quality.Current()
	compressionRatio := float64(0)
	avgEncodeMs := float64(0)
	if rawBytes > 0 && encBytes > 0 {
		compressionRatio = float64(rawBytes) / float64(encBytes)
	}
	if framesSent > 0 {
		avgEncodeMs = float64(encodeTimeTotal.Milliseconds()) / float64(framesSent)
	}

	// Estado do teto de banda (kbps): no modo AUTO o teto se move sozinho, e o
	// viewer mostra o valor corrente. Vai junto das métricas (mesmo evento) para
	// não criar um subject novo por um dado que já é periódico.
	bandwidth := s.BandwidthSnapshot()

	// Identificação do pipeline ativo (codec/backend/HW/caminho/captura).
	videoCodec, videoBackend, videoHW, videoPath := s.VideoTelemetry()
	capturerName := ""
	if cap := s.currentCapturer(); cap != nil {
		capturerName = cap.Name()
	}

	metrics := map[string]any{
		"eventType":        "metrics",
		"bandwidth":        bandwidth,
		"effectiveFps":     q.EffectiveFps(),
		"profileFps":       q.Fps,
		"quality":          s.quality.Profile(),
		"imageQuality":     q.EffectiveJpegQuality(),
		"resolution":       fmt.Sprintf("%dx%d", width, height),
		"compressionRatio": compressionRatio,
		"avgEncodeMs":      avgEncodeMs,
		"frameBytesAvg":    int64(0),
		"framesSent5s":     framesSent,
		"framesSkipped5s":  framesSkipped,
		"totalFrames":      s.frameSeq,
		// tiles5s / hwDirtyRects5s (Fase 6, 2026-11-20): prova, no próprio
		// evento de métricas, que o delta por hardware está engatando. Sem
		// isso a única evidência seria o log do agente — e a ausência da
		// otimização passou meses despercebida justamente por não haver número.
		"tilesFrames5s":     tilesFrames,
		"hwDirtyRects5s":    hwRects,
		"hwDirtyRectsTotal": totalHwRects,
		// Telemetria honesta do caminho de vídeo RTP (2026-12-18): antes o log
		// somava RTP e data channel em "tx webrtc" e contava frame descartado
		// como enviado, o que escondeu um stream que não decodificava no browser.
		"rtpBound": s.videoBound(),
		// rtpSamples é o número de AMOSTRAS de vídeo entregues ao track (não de
		// pacotes RTP — o pion fragmenta cada amostra). Nome honesto; "rtpPackets"
		// fica mantido só para viewers antigos.
		"rtpSamples":          s.videoRTPSamples.Load(),
		"rtpPackets":          s.videoRTPSamples.Load(),
		"rtpBytes":            s.videoRTPBytes.Load(),
		"videoSkips":          s.videoSkips.Load(),
		"videoIdr":            s.videoIDRs.Load(),
		"videoDisabled":       s.videoDisabled.Load(),
		"videoProof":          s.videoProofReceived.Load(),
		"videoFallbackReason": s.videoFallbackReason(),
		// Identificação do pipeline (o operador precisa saber O QUE está vendo:
		// codec nativo, aceleração por hardware e tipo de captura). Sem estes
		// campos o HUD só sabia "0 FPS" e o operador não tinha como distinguir
		// um decode por hardware de um software lento.
		"videoCodec":      videoCodec,
		"videoBackend":    videoBackend,
		"videoHW":         videoHW,
		"videoStreamPath": videoPath,
		"capturer":        capturerName,
		"capturerHW":      s.hwDirtyRects,
		"tileMode":        s.tileMode.Load(),
	}
	// O percentual imageQuality é do encoder de imagem/fallback. O vídeo tem
	// alvo e valor aplicado próprios; a UI não deve chamar um de outro.
	videoRate := s.VideoRateTelemetrySnapshot()
	metrics["videoRate"] = videoRate
	metrics["videoBitrateTargetKbps"] = videoRate.TargetKbps
	metrics["videoBitrateAppliedKbps"] = videoRate.AppliedKbps
	metrics["videoRateLimiter"] = videoRate.Limiter
	metrics["videoRateError"] = videoRate.LastError
	if framesSent > 0 {
		metrics["frameBytesAvg"] = encBytes / framesSent
	}

	s.natsStream.PublishEvent(s.sessionID, "metrics", metrics)
}

func (s *SessionScreen) selectTargetVideoCodec(rtpMime string) videoenc.Codec {
	if rtpMime != "" {
		if strings.Contains(strings.ToLower(rtpMime), "av1") {
			return videoenc.CodecAV1
		}
		return videoenc.CodecH264
	}

	s.viewerDecodersMu.Lock()
	decs := append([]string(nil), s.viewerDecoders...)
	s.viewerDecodersMu.Unlock()

	mode := strings.ToLower(strings.TrimSpace(s.videoPolicy.VideoCodecMode))
	hasDec := func(target string) bool {
		for _, d := range decs {
			if d == target {
				return true
			}
		}
		return false
	}
	switch mode {
	case "av1":
		if hasDec("av1") {
			return videoenc.CodecAV1
		}
	case "h264":
		if hasDec("h264") {
			return videoenc.CodecH264
		}
	default: // "auto": prioriza AV1 HW em links lentos (< 1,5 Mbps) para nitidez de texto pequeno
		caps := videoenc.ProbeCapabilities()
		if s.preferAV1LowBitrate.Load() && caps.AV1HW && hasDec("av1") {
			return videoenc.CodecAV1
		}
		if hasDec("h264") {
			return videoenc.CodecH264
		}
		if caps.AV1HW && hasDec("av1") {
			return videoenc.CodecAV1
		}
	}
	return ""
}

func (s *SessionScreen) canUseGPUZeroCopy(cap screen.Capturer, scaleFactor float64) bool {
	if s == nil || cap == nil || s.isVideoEncBlocked() || s.videoDisabled.Load() || s.swTilesFallback.Load() || s.gpuZeroCopyDisabled.Load() {
		return false
	}
	// Evita corrida entre o produtor (zero-copy) e o worker de encode usando s.videoEnc.
	if s.encodeInFlight.Load() > 0 {
		return false
	}
	if s.videoPolicy.VideoCodecMode == "tiles" || !s.videoPolicy.HardwareEncodeEnabled {
		return false
	}
	if scaleFactor > 0 && scaleFactor < 1.0 {
		return false
	}
	// A máscara do banner agora é aplicada diretamente em gpuTex via
	// UpdateSubresource (capturer_dxgi.go), mantendo zero-copy GPU ativo.
	gfc, ok := cap.(screen.GPUFrameCapturer)
	if !ok || !gfc.CanZeroCopyGPU() {
		return false
	}
	s.videoEncMu.Lock()
	enc := s.videoEnc
	s.videoEncMu.Unlock()
	if enc == nil || !enc.IsHardware() {
		return false
	}
	// Encoder de hardware que teve de criar um device D3D11 próprio (ex.: MF
	// quando o device do capturer não expõe ID3D11VideoDevice) não pode
	// receber a TEXTURA do capturer: recurso D3D11 de outro device → o
	// EncodeD3D11Texture falharia e o flag gpuZeroCopyDisabled ficaria ligado.
	// Nesse caso o pipeline usa o caminho BGRA (UpdateSubresource), que
	// funciona no device próprio.
	if ts, ok := any(enc).(interface{ SharesCapturerDevice() bool }); ok && !ts.SharesCapturerDevice() {
		return false
	}
	return true
}

func (s *SessionScreen) tryEncodeGPUFrame(
	texPtr uintptr,
	width, height int,
	seq uint64,
	rtpMime string,
) (hvidPayload []byte, sentViaRTP bool, ok bool, warmUpSkip bool, fatalZeroCopyErr bool) {
	targetCodec := s.selectTargetVideoCodec(rtpMime)
	if targetCodec == "" || texPtr == 0 {
		return nil, false, false, false, false
	}
	if s.videoDisabled.Load() {
		return nil, false, false, false, false
	}

	ew, eh := videoenc.AlignEvenDimensions(width, height)
	s.videoEncMu.Lock()
	enc := s.videoEnc
	ptsStart := s.videoEncStart
	s.videoEncMu.Unlock()
	if enc == nil || !enc.IsHardware() || s.videoEncW != ew || s.videoEncH != eh || s.videoEncCodec != targetCodec {
		return nil, false, false, false, false
	}
	if s.videoRateRetry.Load() {
		return nil, false, false, false, false // o caminho BGRA recria com o alvo novo
	}

	if s.forceVideoIDR.Swap(false) {
		enc.ForceKeyframe()
	}

	pts := time.Since(ptsStart)
	sample, err := enc.EncodeD3D11Texture(texPtr, pts)
	if err == nil && sample != nil && sample.IsKeyframe {
		// Mesma contagem do caminho BGRA: sem isto a métrica videoIdr subconta
		// em host com encoder de hardware real (zero-copy).
		s.videoIDRs.Add(1)
	}
	if err != nil {
		log.Printf("[remote-session-screen] EncodeD3D11Texture (%s) falhou, voltando para EncodeBGRA: %v\n", enc.Name(), err)
		return nil, false, false, false, true
	}
	if sample == nil || len(sample.Data) == 0 {
		// Warm-up de MFT assíncrono: sinaliza warmUpSkip=true para não desativar
		// zero-copy nem travar 200ms em cap.AcquireNextFrame().
		s.videoSkips.Add(1)
		return nil, false, false, true, false
	}

	if rtpMime != "" && s.webrtcSendVideo != nil {
		s.activeVideoPath.Store("webrtc-rtp-zerocopy")
		if s.webrtcSendVideo(enc.Codec(), sample.Data, sample.Duration) {
			s.noteVideoRTPSent(sample.Data)
			return sample.Data, true, true, false, false
		}
	}

	if s.videoPolicy.NatsHardwareVideoEnabled && s.viewerWebCodecs.Load() {
		s.activeVideoPath.Store("nats-webcodecs-zerocopy")
		codecID := HvidCodecH264
		if enc.Codec() == videoenc.CodecAV1 {
			codecID = HvidCodecAV1
		}
		return EncodeFramedHvid(uint32(seq), uint32(time.Now().UnixMilli()), uint16(width), uint16(height), codecID, sample.IsKeyframe, enc.IsHardware(), sample.Data), false, true, false, false
	}

	return nil, false, false, false, false
}

func (s *SessionScreen) tryEncodeVideoFrame(
	frame *screen.Frame,
	width, height int,
	seq uint64,
	pooled bool,
	rtpMime string,
) (hvidPayload []byte, sentViaRTP bool, ok bool) {
	targetCodec := s.selectTargetVideoCodec(rtpMime)
	if targetCodec == "" {
		return nil, false, false
	}

	ew, eh := videoenc.AlignEvenDimensions(width, height)
	s.videoEncMu.Lock()
	enc := s.videoEnc
	needInit := enc == nil || s.videoEncW != ew || s.videoEncH != eh || s.videoEncCodec != targetCodec || s.videoRateRetry.Load()
	if needInit {
		// SuspendVideo pode ter rodado entre o gate do produtor e aqui: não criar
		// encoder depois de suspenso (o caminho GPU zero-copy voltaria a mandar
		// vídeo mesmo com videoDisabled=true).
		if s.videoDisabled.Load() {
			s.videoEncMu.Unlock()
			return nil, false, false
		}
		if enc != nil {
			_ = enc.Close()
			s.videoEnc = nil
			enc = nil
		}
		var d3dPtr uintptr
		if cap := s.currentCapturer(); cap != nil {
			if gfc, ok := cap.(interface{ D3D11Device() uintptr }); ok {
				d3dPtr = gfc.D3D11Device()
			}
		}
		fps := s.quality.Current().EffectiveFps()
		if fps <= 0 {
			fps = 30
		}
		isHD := s.isHDMode()
		s.videoRate.SetHDMode(isHD)
		// A qualidade efetiva (inclusive a escada Auto) e os limites de transporte
		// entram pelo MESMO controlador; o teto bruto do gate não é bitrate.
		decision := s.videoRate.SetFrame(ew, eh, fps, string(targetCodec))
		bitrateKbps := decision.TargetKbps
		created, err := videoenc.NewEncoder(videoenc.Config{
			Codec:          targetCodec,
			Width:          ew,
			Height:         eh,
			FPS:            fps,
			BitrateKbps:    bitrateKbps,
			LowLatency:     true,
			HDMode:         isHD,
			D3D11DevicePtr: d3dPtr,
		}, videoenc.SelectOptions{
			Mode:                    s.videoPolicy.VideoCodecMode,
			HardwareEncodeEnabled:   s.videoPolicy.HardwareEncodeEnabled,
			OpenH264FallbackEnabled: s.videoPolicy.OpenH264FallbackEnabled,
		})
		if err != nil {
			s.markVideoEncFailed()
			s.videoEncMu.Unlock()
			log.Printf("[remote-session-screen] videoenc indisponível (%s), usando Dirty-Rect WebP/JPEG: %v\n", targetCodec, err)
			return nil, false, false
		}
		enc = created
		s.videoEnc = enc
		s.videoEncFailed.Store(false)
		s.videoEncFailStreak.Store(0)
		s.videoEncFailedUntil.Store(0)
		s.lastVideoHDMode.Store(isHD)
		s.videoRate.SetHardware(enc.IsHardware())
		if !enc.IsHardware() && isHD {
			// Em HD com OpenH264 SW, aplica teto de FPS calibrado por resolução
			// (20/15/10 FPS) e recalcula o bitrate alvo SW imediatamente.
			swCap := HDSWFpsCap(ew, eh)
			s.quality.SetAdaptiveMaxFps(swCap)
			decision = s.videoRate.SetFrame(ew, eh, swCap, string(targetCodec))
			bitrateKbps = decision.TargetKbps
			_ = enc.SetBitrate(bitrateKbps)
		}
		s.videoEncW = ew
		s.videoEncH = eh
		s.videoEncCodec = targetCodec
		s.videoEncStart = time.Now()
		s.videoRateRetry.Store(false)
		s.lastVideoBitrateKbps.Store(int64(bitrateKbps))
		s.videoRateTelemetryMu.Lock()
		s.videoRateTelemetry.VideoRateDecision = decision
		s.videoRateTelemetry.AppliedKbps = bitrateKbps
		s.videoRateTelemetry.LastError = ""
		s.videoRateTelemetry.Pending = false
		s.videoRateTelemetryMu.Unlock()
		enc.ForceKeyframe()

		s.activeVideoCodec.Store(string(enc.Codec()))
		s.activeVideoBackend.Store(enc.Name())
		s.activeVideoHW.Store(enc.IsHardware())
		if rtpMime != "" {
			s.activeVideoPath.Store("webrtc-rtp")
		} else {
			s.activeVideoPath.Store("nats-webcodecs")
		}
		log.Printf("[remote-session-screen] videoenc ativo: codec=%s backend=%s hw=%v %dx%d bitrate=%dkbps\n",
			enc.Codec(), enc.Name(), enc.IsHardware(), ew, eh, bitrateKbps)
		// Divergência EXPLÍCITA com o codec pedido pelo operador: o pipeline de
		// frames (WebP/JPEG) continua sendo o fallback e o codec pedido volta a
		// valer quando o vídeo é suspenso. Antes o log dizia "codec=webp" no
		// start e o operador não tinha como saber que a tela saía em H.264.
		log.Printf("[remote-session-screen] caminho de vídeo ativo; codec de frames reservado=%q (sessionId=%s)\n",
			s.codecSel.preferredCodec, s.sessionID)
	}
	ptsStart := s.videoEncStart
	s.videoEncMu.Unlock()

	if s.videoDisabled.Load() {
		// Suspensão chegou no meio do caminho: não mandar este quadro pelo track.
		return nil, false, false
	}

	if s.forceVideoIDR.Swap(false) {
		enc.ForceKeyframe()
	}

	pts := time.Since(ptsStart)
	sample, err := enc.EncodeBGRA(frame.Data, frame.Stride, pts)
	if err == nil && sample != nil && sample.IsKeyframe {
		s.videoIDRs.Add(1)
	}
	if err != nil {
		log.Printf("[remote-session-screen] erro EncodeBGRA (%s), fallback para tiles: %v\n", enc.Name(), err)
		s.videoEncMu.Lock()
		current := s.videoEnc == enc
		if current {
			_ = enc.Close()
			s.videoEnc = nil
		}
		if current {
			// Só marca falha quando este ainda é o encoder ATIVO. Usa cooldown
			// exponencial (markVideoEncFailed) para recuperação automática.
			s.markVideoEncFailed()
		}
		s.videoEncMu.Unlock()
		// Não devolve frame ao pool aqui: caller cairá no pipeline JPEG/WebP e devolverá após encode.
		return nil, false, false
	}
	if sample == nil || len(sample.Data) == 0 {
		// Frame descartado pelo encoder (FRAME_SKIP do OpenH264 com
		// bEnableFrameSkip, ou warm-up do MFT). ANTES isto era reportado como
		// "enviado" e o frame voltava ao pool: nada chegava ao viewer, nenhum
		// fallback rodava e o log não dizia nada. Agora conta como skip e devolve
		// ok=false para o frame seguir no pipeline WebP/JPEG — por isso ele NÃO
		// é devolvido ao pool aqui (o caller ainda vai usá-lo).
		s.videoSkips.Add(1)
		return nil, false, false
	}

	if rtpMime != "" && s.webrtcSendVideo != nil {
		s.activeVideoPath.Store("webrtc-rtp")
		if s.webrtcSendVideo(enc.Codec(), sample.Data, sample.Duration) {
			s.noteVideoRTPSent(sample.Data)
			if pooled {
				screen.PutPooledFrame(frame)
			}
			return sample.Data, true, true
		}
	}

	// Caminho NATS WebCodecs ("HVID")
	if s.videoPolicy.NatsHardwareVideoEnabled && s.viewerWebCodecs.Load() {
		s.activeVideoPath.Store("nats-webcodecs")
		codecID := HvidCodecH264
		if enc.Codec() == videoenc.CodecAV1 {
			codecID = HvidCodecAV1
		}
		out := EncodeFramedHvid(uint32(seq), uint32(time.Now().UnixMilli()), uint16(width), uint16(height), codecID, sample.IsKeyframe, enc.IsHardware(), sample.Data)
		if pooled {
			screen.PutPooledFrame(frame)
		}
		return out, false, true
	}

	return nil, false, false
}
