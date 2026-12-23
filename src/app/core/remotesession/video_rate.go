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
)

type VideoRateDecision struct {
	TargetKbps  int    `json:"targetKbps"`
	DesiredKbps int    `json:"desiredKbps"`
	HardCapKbps int    `json:"hardCapKbps,omitempty"`
	RTCPCapKbps int    `json:"rtcpCapKbps,omitempty"`
	Limiter     string `json:"limiter"`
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
	hardCapKbps        int
	rtcpCapKbps        int
	rtcpStreak         int
	last               VideoRateDecision
}

func NewVideoRateController() *VideoRateController {
	c := &VideoRateController{quality: 50, width: 1280, height: 720, fps: 30, codec: "h264"}
	c.last = c.decisionLocked()
	return c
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
	desired := videoQualityBitrateKbps(c.quality, c.width, c.height, c.fps, c.codec)
	d := VideoRateDecision{DesiredKbps: desired, TargetKbps: desired, Limiter: "quality"}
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
	return d
}

func videoTransportCap(kbps, percent int) int {
	return clampInt(int(math.Round(float64(kbps)*float64(percent)/100.0)), videoBitrateMinKbps, videoBitrateMaxKbps)
}

// videoQualityBitrateKbps dá um alvo determinístico ao H.264. A curva vai de
// 0,010 bit/pixel/quadro em 10% a 0,080 em 90%; o H.264 é a referência e AV1
// usa 75% do orçamento. O alvo é teto de taxa — conteúdo simples pode consumir
// menos, sem que isso seja interpretado como falta de qualidade.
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
	// Topo em 0,080: em 1400×1050/30 o HD fica em 3,53 Mbps (contra 6,6 no
	// orçamento inicial). É um teto para conteúdo que exige detalhe; telas
	// estáticas continuam usando muito menos.
	bpp := 0.010 + float64(q-10)*(0.080-0.010)/80.0
	if strings.EqualFold(codec, "av1") {
		bpp *= 0.75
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
