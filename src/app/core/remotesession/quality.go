package remotesession

import (
	"runtime"
	"sync"
	"time"

	"discovery/app/core/platform"
)

// QualityConfig define parametros de qualidade por perfil.
type QualityConfig struct {
	JpegQuality int
	Fps         int
	ScaleFactor float64 // 1.0 = nativa, 0.5 = metade

	// Overrides manuais (têm precedência sobre o perfil)
	// overrideImageQ: 0 = usar perfil; 1-100 = override
	// overrideMaxFps: -1 = usar perfil; 0 = sem limite; >0 = FPS maximo
	// adaptiveMaxFps: 0 = sem teto adaptativo; >0 = teto dinâmico sob carga (ex.: 20, 15)
	overrideImageQ int
	overrideMaxFps int
	adaptiveMaxFps int
}

// EffectiveJpegQuality retorna a qualidade JPEG efetiva (override ou perfil).
// Sempre dentro do range 10-90: perfis que excedem o teto (ultra=92) são
// reportados como 90, alinhando o valor exibido/efetivo às opções da UI.
func (qc QualityConfig) EffectiveJpegQuality() int {
	q := qc.overrideImageQ
	if q <= 0 {
		q = qc.JpegQuality
	}
	if q > imageQualityMax {
		q = imageQualityMax
	}
	if q < imageQualityMin {
		q = imageQualityMin
	}
	return q
}

// EffectiveFps retorna o FPS efetivo (override ou perfil), respeitando o teto
// adaptativo (adaptiveMaxFps) quando ativo sob carga de máquina/REMB.
// 0 = SEM LIMITE (captura o mais rápido possível, sujeito ao backpressure).
func (qc QualityConfig) EffectiveFps() int {
	base := qc.Fps
	if qc.overrideMaxFps >= 0 {
		base = qc.overrideMaxFps
	}
	if qc.adaptiveMaxFps > 0 && (base <= 0 || qc.adaptiveMaxFps < base) {
		return qc.adaptiveMaxFps
	}
	return base
}

// MachinePerfSnapshot carrega os sinais locais de máquina/encode da última janela
// para que o QualityManager detecte gargalo de SW/CPU mesmo com CPU global < 85%.
type MachinePerfSnapshot struct {
	AvgEncodeMs  float64
	AvgCaptureMs float64
	VideoSkips   int64
	IsSW         bool
	Width        int
	Height       int
}

// QualityManager adapta qualidade do stream baseado em metricas.
type QualityManager struct {
	mu      sync.RWMutex
	profile string
	current QualityConfig

	// manualMode: quando true, o usuário definiu qualidade/FPS/codec manualmente
	// e a adaptação automática fica DESABILITADA. O valor definido permanece
	// fixo — a partir do momento em que o viewer envia um override explícito, o
	// agente NÃO deve rebaixar por conta própria.
	manualMode bool

	// Escada adaptativa do modo AUTO (fix 17/09): qualidade de imagem em
	// múltiplos de 10 dentro de [10, 90] — "variando de 10 em 10". A escada
	// ajusta APENAS a compressão (overrideImageQ); FPS/codec continuam do
	// perfil. Alimentada pelas evidências de congestão da versão 2 do netstats
	// (perda, jitter, fila e RTT). Sem essas evidências, NÃO adapta às cegas.
	autoImageQ int
	goodStreak int

	// Metricas para adaptacao
	frameCount     int
	bytesLastSec   int
	lastAdaptTime  time.Time
	rttMs          float64
	recvKbps       float64
	recvFrames     int
	lossPct        float64
	jitterMs       float64
	frameAgeMs     float64
	feedbackVer    int
	netstatsSeen   bool
	lastNetstatsAt time.Time

	// Sinais de máquina e pressão de transporte (REMB/bufferbloat) para adaptação real no Auto.
	machinePerf      MachinePerfSnapshot
	rembCapKbps      int
	rembDesiredKbps  int
	baselineRttMs    float64
	baselineRttAt    time.Time
	congestedDrops   int64

	// ── Recovery frame (padrão ControlR, FrameBasedCapturer.cs) ──
	// sentQuality: qualidade com que o ÚLTIMO frame foi efetivamente enviado.
	// degraded: true quando houve pelo menos um envio em qualidade MENOR que a
	// atual — ou seja, alguma região da tela do viewer está comprimida demais.
	// Quando a qualidade sobe de volta, a região degradada continua com o
	// artefato antigo até algo mudar naquele pedaço da tela. O recovery frame
	// reenvia a tela inteira UMA vez em alta qualidade para limpar o resíduo,
	// sem depender de o usuário mexer naquela área.
	sentQuality   int
	degraded      bool
	recoveryArmed bool
}

// Profiles padrao — alinhados com QualityProfileMapping.cs do backend.
// ScaleFactor SEMPRE 1.0: a resolução é a nativa do monitor (o viewer
// redimensiona via CSS para caber na janela). Reduzir a resolução aqui
// causava tela minúscula no viewer.
// "fast": FPS 20 (fluido com banda moderada).
// "unlimited": SEM LIMITE de FPS (captura o mais rápido possível).
// Qualidades na grade da escada automática: 10 a 90, de 10 em 10.
// (92/75/25 fora da grade não existem mais — o card nunca exibe 75%.)
var defaultProfiles = map[string]QualityConfig{
	"ultra":     {JpegQuality: 90, Fps: 30, ScaleFactor: 1.0},
	"fast":      {JpegQuality: 80, Fps: 20, ScaleFactor: 1.0},
	"high":      {JpegQuality: 70, Fps: 15, ScaleFactor: 1.0},
	"medium":    {JpegQuality: 60, Fps: 12, ScaleFactor: 1.0},
	"low":       {JpegQuality: 40, Fps: 5, ScaleFactor: 1.0},
	"ultralow":  {JpegQuality: 30, Fps: 2, ScaleFactor: 1.0},
	"unlimited": {JpegQuality: 80, Fps: 0, ScaleFactor: 1.0}, // 0 = sem limite
}

// NewQualityManager cria um gerenciador de qualidade.
// A escada automática é SEMEADA pela POTÊNCIA DA MÁQUINA (SeedAutoFromHost),
// não pelo perfil: no modo auto o ponto de partida reflete o hardware/uso
// local, e a rede (netstats do viewer) refinA de 10 em 10 em runtime.
func NewQualityManager(cfg QualityConfig) QualityManager {
	if cfg.JpegQuality == 0 {
		cfg = defaultProfiles["high"]
	}
	cfg.overrideMaxFps = -1 // -1 = usar perfil (não setado); 0 = sem limite; >0 = max
	return QualityManager{
		profile:       "high",
		current:       cfg,
		autoImageQ:    clampQualityLadder(SeedAutoImageQuality()),
		lastAdaptTime: time.Now(),
	}
}

// SeedAutoImageQuality calcula a qualidade inicial do modo AUTO pelo PODER DA
// MÁQUINA: uso de CPU no momento + memória disponível + nº de núcleos.
// Chamado no start da sessão (fix card 75%: antes a sessão nascia em modo
// manual com o override do perfil, ex. unlimited=75, e a escada 10-90 de 10
// em 10 nunca rodava). O piso da semente é 30%; 10/20% exigem congestão.
func SeedAutoImageQuality() int {
	return SeedAutoImageQualityFrom(runtime.NumCPU(), sampleCPUPercent(), platform.SampleMemoryPercent())
}

// Seam de teste: a política não deve depender da carga acidental do host de CI.
var sampleCPUPercent = platform.SampleCPUPercent

// SeedAutoImageQualityFrom é a versão testável do cálculo da semente.
// cores: nº de núcleos (proxy do poder de processamento) · cpu: uso atual
// 0-100 (-1 desconhecido) · mem: uso de memória 0-100 (-1 desconhecido).
// Ajusta a qualidade pela CARGA NO MOMENTO: máquina ocupada começa mais leve.
func SeedAutoImageQualityFrom(cores int, cpu, mem float64) int {
	base := 50 // default conservador
	switch {
	case cores <= 2:
		base = 30 // máquina fraca: começa leve
	case cores <= 4:
		base = 40
	case cores <= 8:
		base = 50
	case cores > 8:
		base = 60 // máquina forte
	}
	score := base
	if cpu >= 0 {
		switch {
		case cpu >= 85:
			score = base - 20
		case cpu >= 60:
			score = base - 10
		case cpu <= 15:
			score = base + 10
		}
	}
	if mem >= 0 {
		switch {
		case mem >= 90:
			score -= 10
		case mem <= 40:
			score += 10
		}
	}
	// 10/20% são reservados para congestão comprovada (ou escolha manual).
	// Uma máquina ocupada não deve já nascer no mínimo da escada.
	if score < 30 {
		score = 30
	}
	return clampQualityLadder(score)
}

// Current retorna a configuracao atual.
func (qm *QualityManager) Current() QualityConfig {
	qm.mu.RLock()
	defer qm.mu.RUnlock()
	return qm.current
}

// SetProfile atualiza para um perfil pre-definido, preservando overrides e a
// escada automática aprendida (não sobrescreve autoImageQ quando já existe
// escada ativa/aprendida ou no modo auto).
func (qm *QualityManager) SetProfile(profile string) {
	qm.mu.Lock()
	defer qm.mu.Unlock()

	if cfg, ok := defaultProfiles[profile]; ok {
		qm.profile = profile
		// Preserva overrides manuais e teto adaptativo ao trocar de perfil.
		oldOverrideQ := qm.current.overrideImageQ
		oldOverrideFps := qm.current.overrideMaxFps
		oldAdaptiveFps := qm.current.adaptiveMaxFps
		qm.current = cfg
		qm.current.overrideImageQ = oldOverrideQ
		qm.current.overrideMaxFps = oldOverrideFps
		qm.current.adaptiveMaxFps = oldAdaptiveFps
		// Só semeia autoImageQ se ainda não houver valor válido (nunca apaga
		// a escada aprendida/semeada quando em autoMode ou com netstatsSeen).
		if qm.autoImageQ <= 0 && !qm.netstatsSeen && qm.manualMode {
			qm.autoImageQ = clampQualityLadder(cfg.JpegQuality)
		}
		if qm.manualMode {
			qm.goodStreak = 0
		}
	}
}

// Profile retorna o nome do perfil atual.
func (qm *QualityManager) Profile() string {
	qm.mu.RLock()
	defer qm.mu.RUnlock()
	return qm.profile
}

// imageQualityMin/imageQualityMax definem o range aceito para o override
// MANUAL de qualidade de imagem (via UI do viewer) e para a escada AUTOMÁTICA
// (10→90, de 10 em 10). Fora desse range o valor é rejeitado — evita JPEG 1%
// (inútil) e 100% (banda explosiva).
const (
	imageQualityMin = 10
	imageQualityMax = 90
)

// ── Parâmetros da escada adaptativa (modo auto) ──
// Somente evidência de congestão (versão 2 do netstats) move a escada.
// Bitrate recebido baixo é consequência de conteúdo leve e não prova nada.
const (
	adaptiveLossDownPct    = 3.0
	adaptiveJitterDownMs   = 40.0
	adaptiveFrameAgeDownMs = 250.0
	adaptiveRTTDownMs      = 250.0
	adaptiveLossGoodPct    = 1.0
	adaptiveJitterGoodMs   = 20.0
	adaptiveFrameAgeGoodMs = 120.0
	adaptiveRTTGoodMs      = 180.0
	adaptiveGoodWindows    = 3
	netstatsStaleAfter     = 8 * time.Second
)

// clampQualityLadder aproxima q para a grade da escada (múltiplos de 10) e
// clampa em [10, 90] — ex.: 75→80, 92→90, 25→30, 40→40, 7→10, 500→90.
func clampQualityLadder(q int) int {
	if q <= 0 {
		return imageQualityMin
	}
	// arredonda para o múltiplo de 10 mais próximo
	rounded := ((q + 5) / 10) * 10
	if rounded < imageQualityMin {
		rounded = imageQualityMin
	}
	if rounded > imageQualityMax {
		rounded = imageQualityMax
	}
	return rounded
}

// SetImageQuality define override de compressão MANUAL (viewer). Aceita
// 10-90 — valores fora do range são clampeados (evita JPEG 1% inútil e
// 100% com banda explosiva). 0/negativo = limpar override (voltar ao perfil).
// NÃO use para aplicar valores de perfil no modo automático: use
// SetImageQualityAuto, que não clampa (perfis vão de 25 a 92).
func (qm *QualityManager) SetImageQuality(q int) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if q <= 0 {
		// 0/negativo = limpar override (voltar ao perfil)
		qm.current.overrideImageQ = 0
		return
	}
	if q < imageQualityMin {
		q = imageQualityMin
	}
	if q > imageQualityMax {
		q = imageQualityMax
	}
	qm.current.overrideImageQ = q
}

// SetImageQualityAuto semeia a ESCADA automática com o valor informado
// (aproximado à grade de 10 e clampado em [10,90]) e aplica como override
// corrente. É o ponto de partida da adaptação — o adapt() refinA de 10 em 10.
// NÃO altera o modo manual — o caller controla isso via SetManualMode.
func (qm *QualityManager) SetImageQualityAuto(q int) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if q <= 0 {
		qm.current.overrideImageQ = 0
		return
	}
	qm.autoImageQ = clampQualityLadder(q)
	qm.current.overrideImageQ = qm.autoImageQ
	qm.goodStreak = 0
}

// ResetAutoToProfile limpa overrides manuais e reativa a escada automática
// (chamado quando o viewer volta ao modo auto). Se a sessão já tem histórico
// de adaptação (netstats do viewer), a escada APRENDIDA é preservada; sem
// histórico, a semente é a POTÊNCIA DA MÁQUINA — nunca o valor do perfil
// (75% do "unlimited" era o card travado).
func (qm *QualityManager) ResetAutoToProfile() {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if !qm.netstatsSeen {
		if seed := SeedAutoImageQuality(); seed > 0 {
			qm.autoImageQ = clampQualityLadder(seed)
		}
	}
	if qm.autoImageQ > 0 {
		qm.current.overrideImageQ = qm.autoImageQ
	} else {
		qm.current.overrideImageQ = 0
	}
	qm.current.adaptiveMaxFps = 0
	qm.goodStreak = 0
}

// ClearImageQuality remove o override de qualidade de imagem (volta ao perfil).
func (qm *QualityManager) ClearImageQuality() {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.current.overrideImageQ = 0
}

// SetMaxFps define override de FPS. 0 = sem limite (captura o mais rápido
// possível); -1 = limpar override (voltar ao perfil).
func (qm *QualityManager) SetMaxFps(fps int) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if fps < 0 {
		qm.current.overrideMaxFps = -1
		return
	}
	qm.current.overrideMaxFps = fps
}

// ClearMaxFps remove o override de FPS (volta ao perfil).
func (qm *QualityManager) ClearMaxFps() {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.current.overrideMaxFps = -1
}

// SetManualMode liga/desliga o modo manual. Quando manual, a adaptação
// automática (adapt/downgrade) fica desabilitada e o valor definido
// permanece fixo. É a fonte da verdade para o flag `auto` enviado pelo
// viewer — separado dos overrides de qualidade/FPS, que podem ser aplicados
// no start (defaults) sem desligar a adaptação automática.
func (qm *QualityManager) SetManualMode(mode bool) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.manualMode = mode
	if mode {
		qm.current.adaptiveMaxFps = 0
	}
}

// IsManualMode retorna se o gerenciador está em modo manual (auto desabilitado).
func (qm *QualityManager) IsManualMode() bool {
	qm.mu.RLock()
	defer qm.mu.RUnlock()
	return qm.manualMode
}

// UpdateMachinePerf alimenta o QualityManager com métricas locais de captura e
// encode da janela corrente (avgEncodeMs, avgCaptureMs, videoSkips, isSW, res).
func (qm *QualityManager) UpdateMachinePerf(perf MachinePerfSnapshot) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.machinePerf = perf
}

// NotifyREMBPressure informa o teto REMB corrente e o bitrate desejado para
// que quedas sustentadas de REMB retroalimentem FPS e escada no modo Auto.
func (qm *QualityManager) NotifyREMBPressure(rembKbps, desiredKbps int) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.rembCapKbps = rembKbps
	qm.rembDesiredKbps = desiredKbps
}

// SetAdaptiveMaxFps permite ao SessionScreen aplicar um teto adaptativo de FPS
// (ex.: proteção de carga de máquina/link em modo HD). 0 remove o teto.
func (qm *QualityManager) SetAdaptiveMaxFps(fps int) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if fps < 0 {
		fps = 0
	}
	qm.current.adaptiveMaxFps = fps
}

// RecordFrame registra metricas de um frame para adaptacao.
func (qm *QualityManager) RecordFrame(bytes int, ts time.Time) {
	qm.mu.Lock()
	defer qm.mu.Unlock()

	qm.frameCount++
	qm.bytesLastSec += bytes

	// Marca se este envio saiu em qualidade degradada. A comparação é com a
	// qualidade EFETIVA corrente; se já houve envio em qualidade menor que a
	// máxima observada, alguma região pode ter ficado com artefato.
	if q := qm.current.EffectiveJpegQuality(); q < imageQualityMax {
		// Nova degradação REARMA o recovery: o próximo retorno ao topo da
		// escada deve limpar o novo artefato.
		if !qm.degraded {
			qm.recoveryArmed = false
		}
		qm.degraded = true
	}
	qm.sentQuality = qm.current.EffectiveJpegQuality()

}

// ConsumeRecoveryFrame informa se um frame de RECUPERAÇÃO deve ser enviado
// AGORA. Consome o sinal (retorna true uma única vez por recuperação).
//
// Quando devolve true, o chamador deve enviar um frame COMPLETO em qualidade
// alta, ignorando dirty rects/tiles — exatamente como um key frame. O objetivo
// NÃO é corrigir perda de pacote (isso é papel do key frame por reconexão), e
// sim limpar o artefato de compressão que ficou na tela do viewer quando a
// qualidade esteve baixa: sem isso, a área degradada permanece borrada até que
// algo mude naquele pedaço da tela.
//
// Dispara apenas quando: (a) houve degradação real, (b) a qualidade voltou ao
// topo da escada, e (c) não há outro recovery pendente (anti-repetição).
func (qm *QualityManager) ConsumeRecoveryFrame() bool {
	qm.mu.Lock()
	defer qm.mu.Unlock()

	if !qm.degraded {
		return false
	}
	// Só recupera quando a qualidade está de volta ao TOPO da escada: recuperar
	// no meio do caminho reintroduziria o artefato logo em seguida.
	if qm.current.EffectiveJpegQuality() < imageQualityMax {
		return false
	}
	// Anti-repetição: arma o disparo uma vez e só rearma após nova degradação.
	if qm.recoveryArmed {
		return false
	}
	qm.recoveryArmed = true
	qm.degraded = false
	return true
}

// UpdateNetworkMetrics recebe o feedback do VIEWER (netstats a cada 2s).
func (qm *QualityManager) UpdateNetworkMetrics(fb NetworkFeedback, now time.Time) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if fb.RTTMs > 0 {
		qm.rttMs = fb.RTTMs
		// Atualiza baseline deslizante (mínimo em 60s) para detectar bufferbloat.
		if qm.baselineRttMs <= 0 || fb.RTTMs < qm.baselineRttMs || now.Sub(qm.baselineRttAt) > 60*time.Second {
			qm.baselineRttMs = fb.RTTMs
			qm.baselineRttAt = now
		}
	}
	qm.recvKbps = fb.RecvKbps
	qm.recvFrames = fb.RecvFrames
	qm.lossPct = fb.LossPct
	qm.jitterMs = fb.JitterMs
	qm.frameAgeMs = fb.FrameAgeMs
	qm.feedbackVer = fb.FeedbackVersion
	qm.netstatsSeen = true
	qm.lastNetstatsAt = now
	if now.Sub(qm.lastAdaptTime) >= 2*time.Second {
		qm.adaptLocked(fb)
		qm.frameCount = 0
		qm.bytesLastSec = 0
		qm.lastAdaptTime = now
	}
}

// NotifyCongestionDrop sinaliza descarte de frame no DataChannel/transporte
// para que o Auto reduza qualidade e FPS mesmo sem esperar o próximo netstats.
func (qm *QualityManager) NotifyCongestionDrop() {
	qm.mu.Lock()
	qm.congestedDrops++
	qm.mu.Unlock()
}

// CurrentRTTMs retorna o último RTT medido (ms) para ajuste dinâmico de backpressure.
func (qm *QualityManager) CurrentRTTMs() float64 {
	qm.mu.RLock()
	defer qm.mu.RUnlock()
	return qm.rttMs
}

// IsBufferbloatActive indica inflação significativa de latência (bufferbloat).
func (qm *QualityManager) IsBufferbloatActive() bool {
	qm.mu.RLock()
	defer qm.mu.RUnlock()
	return qm.isBufferbloatLocked(qm.rttMs)
}

func (qm *QualityManager) isBufferbloatLocked(rttMs float64) bool {
	if rttMs <= 0 || qm.baselineRttMs <= 0 {
		return false
	}
	threshold := qm.baselineRttMs * 1.8
	if qm.baselineRttMs+45.0 > threshold {
		threshold = qm.baselineRttMs + 45.0
	}
	return rttMs > threshold
}

// adapt roda a cada 2s e move a escada de qualidade do modo AUTO em passos de
// 10, combinando evidências de rede (perda/jitter/fila/RTT/bufferbloat/REMB),
// drops locais de congestão e carga real da máquina.
func (qm *QualityManager) adaptLocked(fb NetworkFeedback) {
	if qm.manualMode || !qm.netstatsSeen || time.Since(qm.lastNetstatsAt) > netstatsStaleAfter {
		return
	}
	drops := qm.congestedDrops
	qm.congestedDrops = 0
	if qm.recvFrames <= 0 && drops <= 0 {
		return // tela ociosa sem congestão: manter
	}
	if !fb.HasCongestionEvidence() && drops <= 0 {
		return
	}

	nominalFps := qm.current.EffectiveFps()
	if nominalFps <= 0 {
		nominalFps = 30
	}
	frameBudgetMs := 1000.0 / float64(nominalFps)

	cpu := sampleCPUPercent()
	cpuHeavy := cpu >= 85.0
	encodeHeavy := qm.machinePerf.AvgEncodeMs > 0 && qm.machinePerf.AvgEncodeMs > 0.8*frameBudgetMs
	skipsHeavy := qm.machinePerf.VideoSkips > 0
	hostHeavy := cpuHeavy || encodeHeavy || skipsHeavy

	rembHeavy := qm.rembCapKbps > 0 && qm.rembDesiredKbps > 0 &&
		float64(qm.rembCapKbps) < 0.7*float64(qm.rembDesiredKbps)
	bufferbloat := qm.isBufferbloatLocked(fb.RTTMs)

	cpuGood := cpu < 0 || cpu < 65.0
	encodeGood := qm.machinePerf.AvgEncodeMs <= 0 || qm.machinePerf.AvgEncodeMs < 0.5*frameBudgetMs
	hostGood := cpuGood && encodeGood && !skipsHeavy

	netDown := fb.LossPct >= adaptiveLossDownPct || fb.JitterMs >= adaptiveJitterDownMs ||
		fb.FrameAgeMs >= adaptiveFrameAgeDownMs || fb.RTTMs >= adaptiveRTTDownMs ||
		rembHeavy || bufferbloat || drops > 0
	down := netDown || hostHeavy
	good := hostGood && !rembHeavy && !bufferbloat && drops == 0 &&
		fb.LossPct < adaptiveLossGoodPct && fb.JitterMs < adaptiveJitterGoodMs &&
		fb.FrameAgeMs < adaptiveFrameAgeGoodMs && fb.RTTMs < adaptiveRTTGoodMs

	switch {
	case down:
		steppedFps := false
		if netDown || (qm.machinePerf.IsSW && hostHeavy) {
			switch {
			case qm.current.adaptiveMaxFps == 0 || qm.current.adaptiveMaxFps > 20:
				qm.current.adaptiveMaxFps = 20
				steppedFps = true
			case qm.current.adaptiveMaxFps > 15:
				qm.current.adaptiveMaxFps = 15
				steppedFps = true
			case qm.current.adaptiveMaxFps > 12:
				qm.current.adaptiveMaxFps = 12
				steppedFps = true
			case qm.current.adaptiveMaxFps > 8:
				qm.current.adaptiveMaxFps = 8
				steppedFps = true
			}
		}
		isHighRes := qm.machinePerf.Width*qm.machinePerf.Height >= 1920*1080
		nextQ := qm.autoImageQ - 10
		protectBpp := steppedFps && isHighRes && autoQualityBpp(nextQ) < 0.040
		if !protectBpp && qm.autoImageQ > imageQualityMin {
			qm.autoImageQ -= 10
		}
		qm.goodStreak = 0
	case good:
		qm.goodStreak++
		if qm.goodStreak >= adaptiveGoodWindows {
			if qm.autoImageQ < imageQualityMax {
				qm.autoImageQ += 10
			}
			if qm.current.adaptiveMaxFps > 0 {
				switch {
				case qm.current.adaptiveMaxFps < 12:
					qm.current.adaptiveMaxFps = 12
				case qm.current.adaptiveMaxFps < 15:
					qm.current.adaptiveMaxFps = 15
				case qm.current.adaptiveMaxFps < 20:
					qm.current.adaptiveMaxFps = 20
				case qm.baselineRttMs > 0 && qm.baselineRttMs < 20:
					qm.current.adaptiveMaxFps = 0
				}
			}
			qm.goodStreak = 0
		}
	default:
		qm.goodStreak = 0
	}
	qm.machinePerf.VideoSkips = 0
	qm.current.overrideImageQ = qm.autoImageQ
}
