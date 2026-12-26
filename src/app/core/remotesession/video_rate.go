package remotesession

import (
	"math"
	"strings"
	"sync"
)

// O bitrate do vídeo não pode ser comandado por dois caminhos independentes.
// Este controlador é a única fonte do alvo: qualidade efetiva, limite explícito
// de banda e estimativa do receptor são entradas, nunca chamadas diretas ao
// encoder.
const (
	videoBitrateMinKbps    = 300
	videoBitrateMaxKbps    = 25000
	rtcpRaiseConfirmations = 3
	autoBppMin             = 0.015
	autoBppMax             = 0.115
	av1BitrateFactor       = 0.70
)

type VideoRateDecision struct {
	TargetKbps     int    `json:"targetKbps"`
	MaxBitrateKbps int    `json:"maxBitrateKbps,omitempty"`
	DesiredKbps    int    `json:"desiredKbps"`
	HardCapKbps    int    `json:"hardCapKbps,omitempty"`
	RTCPCapKbps    int    `json:"rtcpCapKbps,omitempty"`
	Limiter        string `json:"limiter"`
	HDMode         bool   `json:"hdMode,omitempty"`
}

// VideoRateTelemetry mostra o alvo calculado e o que o encoder confirmou.
type VideoRateTelemetry struct {
	VideoRateDecision
	AppliedKbps int    `json:"appliedKbps"`
	LastError   string `json:"lastError,omitempty"`
	Pending     bool   `json:"pending"`
}

type VideoRateController struct {
	mu                 sync.Mutex
	quality            int
	width, height, fps int
	codec              string
	hdMode             bool
	isHW               bool
	hardCapKbps        int
	rtcpCapKbps        int
	rtcpStreak         int
	last               VideoRateDecision
}

func NewVideoRateController() *VideoRateController {
	c := &VideoRateController{quality: 50, width: 1280, height: 720, fps: 30, codec: "h264", isHW: true}
	c.last = c.decisionLocked()
	return c
}

// SetHDMode informa se a sessão está em modo HD (qualidade 90 fixa, ScaleFactor=1.0,
// Capped VBR com teto 2x alvo e tabela de orçamento calibrada por resolução).
func (c *VideoRateController) SetHDMode(hd bool) VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hdMode = hd
	return c.storeLocked()
}

// SetHardware informa se o encoder ativo é hardware (MF HW) ou software (OpenH264).
func (c *VideoRateController) SetHardware(hw bool) VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isHW = hw
	return c.storeLocked()
}

// IsHDMode retorna se o controlador está em modo HD.
func (c *VideoRateController) IsHDMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hdMode
}

// SetQuality informa a qualidade EFETIVA (10–90) — inclusive a escada Auto.
func (c *VideoRateController) SetQuality(q int) VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quality = clampInt(q, imageQualityMin, imageQualityMax)
	return c.storeLocked()
}

// SetFrame atualiza a geometria/FPS/codec que definem o custo por quadro.
func (c *VideoRateController) SetFrame(width, height, fps int, codec string) VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	if width > 0 {
		c.width = width
	}
	if height > 0 {
		c.height = height
	}
	// fps == 0 é o perfil "sem limite": o planejador usa 30 como nominal,
	// nunca o FPS anterior (ex.: 15) que ficou de outro perfil.
	if fps <= 0 {
		fps = 30
	}
	c.fps = fps
	if codec = strings.ToLower(strings.TrimSpace(codec)); codec != "" {
		c.codec = codec
	}
	return c.storeLocked()
}

// SetHardCap recebe 0 para “sem limite explícito”. Nunca confundir zero com
// “não recalcular”: o alvo desejado pela qualidade continua valendo.
func (c *VideoRateController) SetHardCap(kbps int) VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kbps < 0 {
		kbps = 0
	}
	c.hardCapKbps = kbps
	return c.storeLocked()
}

// SetRTCPEstimate aceita quedas imediatamente e só libera aumentos depois de
// confirmações consecutivas. A estimativa é um teto de transporte, não um
// comando de qualidade.
func (c *VideoRateController) SetRTCPEstimate(kbps int) VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	if kbps <= 0 {
		c.rtcpCapKbps = 0
		c.rtcpStreak = 0
		return c.storeLocked()
	}
	if c.rtcpCapKbps == 0 || kbps < c.rtcpCapKbps {
		c.rtcpCapKbps = kbps
		c.rtcpStreak = 0
	} else if kbps > c.rtcpCapKbps {
		c.rtcpStreak++
		if c.rtcpStreak >= rtcpRaiseConfirmations {
			c.rtcpCapKbps = kbps
			c.rtcpStreak = 0
		}
	}
	return c.storeLocked()
}

func (c *VideoRateController) Decision() VideoRateDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

func (c *VideoRateController) storeLocked() VideoRateDecision {
	c.last = c.decisionLocked()
	return c.last
}

func (c *VideoRateController) decisionLocked() VideoRateDecision {
	var desired int
	if c.hdMode && c.quality >= imageQualityMax {
		desired = hdVideoBitrateKbps(c.width, c.height, c.fps, c.codec, c.isHW)
	} else {
		desired = videoQualityBitrateKbps(c.quality, c.width, c.height, c.fps, c.codec)
	}
	d := VideoRateDecision{
		DesiredKbps: desired,
		TargetKbps:  desired,
		Limiter:     "quality",
		HDMode:      c.hdMode,
	}
	if c.hardCapKbps > 0 {
		d.HardCapKbps = videoTransportCap(c.hardCapKbps, 85)
		if d.HardCapKbps < d.TargetKbps {
			d.TargetKbps = d.HardCapKbps
			d.Limiter = "bandwidth"
		}
	}
	if c.rtcpCapKbps > 0 {
		d.RTCPCapKbps = videoTransportCap(c.rtcpCapKbps, 90)
		if d.RTCPCapKbps < d.TargetKbps {
			d.TargetKbps = d.RTCPCapKbps
			d.Limiter = "remb"
		}
	}
	d.TargetKbps = clampInt(d.TargetKbps, videoBitrateMinKbps, videoBitrateMaxKbps)
	if c.hdMode {
		d.MaxBitrateKbps = clampInt(d.TargetKbps*2, d.TargetKbps, videoBitrateMaxKbps*2)
	} else {
		d.MaxBitrateKbps = clampInt(int(math.Round(float64(d.TargetKbps)*1.5)), d.TargetKbps, videoBitrateMaxKbps*2)
	}
	return d
}

func videoTransportCap(kbps, percent int) int {
	return clampInt(int(math.Round(float64(kbps)*float64(percent)/100.0)), videoBitrateMinKbps, videoBitrateMaxKbps)
}

// autoQualityBpp retorna os bits/pixel/quadro da curva Auto (0,015 em 10% até 0,115 em 90%).
func autoQualityBpp(q int) float64 {
	q = clampInt(q, imageQualityMin, imageQualityMax)
	return autoBppMin + float64(q-imageQualityMin)*(autoBppMax-autoBppMin)/float64(imageQualityMax-imageQualityMin)
}

// hdTier descreve o ponto de equilíbrio HD por faixa de resolução (Seção 3.1).
type hdTier struct {
	maxPixels int
	hwFpsCap  int
	hwBpp     float64
	swFpsCap  int
	swBpp     float64
	minKbps   int
	maxKbps   int
}

var hdResolutionTiers = []hdTier{
	{maxPixels: 1280 * 720, hwFpsCap: 30, hwBpp: 0.130, swFpsCap: 20, swBpp: 0.150, minKbps: 1500, maxKbps: 5000},
	{maxPixels: 1400 * 1050, hwFpsCap: 30, hwBpp: 0.135, swFpsCap: 20, swBpp: 0.150, minKbps: 2500, maxKbps: 8000},
	{maxPixels: 1920 * 1080, hwFpsCap: 30, hwBpp: 0.130, swFpsCap: 20, swBpp: 0.145, minKbps: 3500, maxKbps: 11000},
	{maxPixels: 2560 * 1440, hwFpsCap: 30, hwBpp: 0.115, swFpsCap: 15, swBpp: 0.135, minKbps: 5000, maxKbps: 15000},
	{maxPixels: 1<<31 - 1, hwFpsCap: 24, hwBpp: 0.095, swFpsCap: 10, swBpp: 0.115, minKbps: 7000, maxKbps: 22000},
}

func selectHDTier(width, height int) hdTier {
	px := width * height
	for _, t := range hdResolutionTiers {
		if px <= t.maxPixels {
			return t
		}
	}
	return hdResolutionTiers[len(hdResolutionTiers)-1]
}

// HDSWFpsCap retorna o teto de FPS recomendado para OpenH264 SW em modo HD
// conforme a resolução (20 FPS até 1080p, 15 FPS em 1440p, 10 FPS em 4K).
func HDSWFpsCap(width, height int) int {
	return selectHDTier(width, height).swFpsCap
}

// hdVideoBitrateKbps calcula o orçamento calibrado do Modo HD (Quality=90)
// respeitando piso/teto da faixa de resolução, backend HW vs SW e AV1=0.70x H.264.
func hdVideoBitrateKbps(width, height, fps int, codec string, isHW bool) int {
	if width < 2 {
		width = 1280
	}
	if height < 2 {
		height = 720
	}
	if fps <= 0 {
		fps = 30
	}
	tier := selectHDTier(width, height)
	fpsCap := tier.hwFpsCap
	bpp := tier.hwBpp
	if !isHW {
		fpsCap = tier.swFpsCap
		bpp = tier.swBpp
	}
	effFps := fps
	if effFps > fpsCap {
		effFps = fpsCap
	}
	minKbps := tier.minKbps
	maxKbps := tier.maxKbps
	if strings.EqualFold(codec, "av1") {
		bpp *= av1BitrateFactor
		minKbps = int(math.Round(float64(minKbps) * av1BitrateFactor))
		maxKbps = int(math.Round(float64(maxKbps) * av1BitrateFactor))
	}
	kbps := int(math.Round(bpp * float64(width) * float64(height) * float64(effFps) / 1000.0))
	return clampInt(kbps, minKbps, maxKbps)
}

// videoQualityBitrateKbps dá um alvo determinístico ao H.264 no modo Auto/Manual.
// A curva vai de 0,015 bit/pixel/quadro em 10% a 0,115 em 90%; o H.264 é a
// referência e AV1 usa 70% do orçamento.
func videoQualityBitrateKbps(q, width, height, fps int, codec string) int {
	q = clampInt(q, imageQualityMin, imageQualityMax)
	if width < 2 {
		width = 1280
	}
	if height < 2 {
		height = 720
	}
	if fps <= 0 {
		fps = 30
	}
	bpp := autoQualityBpp(q)
	if strings.EqualFold(codec, "av1") {
		bpp *= av1BitrateFactor
	}
	kbps := int(math.Round(bpp * float64(width) * float64(height) * float64(fps) / 1000.0))
	return clampInt(kbps, videoBitrateMinKbps, videoBitrateMaxKbps)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
