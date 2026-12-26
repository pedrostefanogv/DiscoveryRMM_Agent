package remotesession

import (
	"strings"
	"sync/atomic"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

// PlayoutDelayExtensionURI é a URI padrão WebRTC para controlar o jitter buffer
// do navegador (Min=0, Max=0 em LAN; 20–40ms automático quando jitter >= 15ms).
const PlayoutDelayExtensionURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

// AdaptivePlayoutDelay ajusta dinamicamente Min/Max playout-delay conforme o
// jitter observado da rede (histerese 10ms/15ms para evitar flapping).
type AdaptivePlayoutDelay struct {
	baseMaxUnits uint16
	packed       atomic.Uint32 // high 16: minUnits, low 16: maxUnits
}

// NewAdaptivePlayoutDelay cria um controlador iniciado no modo LAN (0..baseMaxMs).
func NewAdaptivePlayoutDelay(baseMaxMs int) *AdaptivePlayoutDelay {
	c := &AdaptivePlayoutDelay{
		baseMaxUnits: msToPlayoutDelayUnits(baseMaxMs),
	}
	c.setUnits(0, c.baseMaxUnits)
	return c
}

func (c *AdaptivePlayoutDelay) setUnits(minU, maxU uint16) {
	c.packed.Store(uint32(minU)<<16 | uint32(maxU))
}

func (c *AdaptivePlayoutDelay) units() (minU, maxU uint16) {
	v := c.packed.Load()
	return uint16(v >> 16), uint16(v & 0xFFFF)
}

// UpdateJitterMs adapta playout-delay por jitter com histerese:
//   - jitter < 10ms  -> LAN (Min=0ms, Max=baseMaxMs, tipicamente 0ms)
//   - jitter >= 15ms -> WAN (Min=20ms, Max=max(40ms, baseMaxMs))
//   - 10..15ms       -> zona de histerese (mantém valor corrente)
func (c *AdaptivePlayoutDelay) UpdateJitterMs(jitterMs float64) {
	if c == nil || jitterMs < 0 {
		return
	}
	if jitterMs >= 15.0 {
		minU := msToPlayoutDelayUnits(20)
		maxU := msToPlayoutDelayUnits(40)
		if c.baseMaxUnits > maxU {
			maxU = c.baseMaxUnits
		}
		c.setUnits(minU, maxU)
		return
	}
	if jitterMs < 10.0 {
		c.setUnits(0, c.baseMaxUnits)
	}
}

// PlayoutDelayInterceptorFactory cria um interceptor Pion que injeta a extensão
// RTP playout-delay em todos os pacotes de vídeo de saída.
type PlayoutDelayInterceptorFactory struct {
	MaxDelayMs int
	Controller *AdaptivePlayoutDelay
}

// NewInterceptor cria a instância por PeerConnection.
func (f *PlayoutDelayInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	ctrl := f.Controller
	if ctrl == nil {
		ctrl = NewAdaptivePlayoutDelay(f.MaxDelayMs)
	}
	return &playoutDelayInterceptor{
		ctrl: ctrl,
	}, nil
}

func msToPlayoutDelayUnits(ms int) uint16 {
	if ms <= 0 {
		return 0
	}
	// A extensão RTP playout-delay usa granularidade de 10 ms por unidade (0..4095).
	units := (ms + 9) / 10
	if units > 4095 {
		units = 4095
	}
	return uint16(units)
}

type playoutDelayInterceptor struct {
	interceptor.NoOp
	ctrl *AdaptivePlayoutDelay
}

// BindLocalStream envolve o RTPWriter de streams de vídeo para anexar a extensão
// playout-delay quando negociada no SDP.
func (p *playoutDelayInterceptor) BindLocalStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	if !strings.HasPrefix(strings.ToLower(info.MimeType), "video/") {
		return writer
	}

	var extID uint8
	for _, ext := range info.RTPHeaderExtensions {
		if ext.URI == PlayoutDelayExtensionURI && ext.ID > 0 && ext.ID <= 255 {
			extID = uint8(ext.ID)
			break
		}
	}
	if extID == 0 {
		return writer
	}

	var lastPacked uint32 = 0xFFFFFFFF
	var cachedPayload []byte

	return interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
		if header != nil && p.ctrl != nil {
			cur := p.ctrl.packed.Load()
			if cur != lastPacked || len(cachedPayload) == 0 {
				ext := rtp.PlayoutDelayExtension{
					MinDelay: uint16(cur >> 16),
					MaxDelay: uint16(cur & 0xFFFF),
				}
				if b, err := ext.Marshal(); err == nil {
					cachedPayload = b
					lastPacked = cur
				}
			}
			if len(cachedPayload) > 0 {
				_ = header.SetExtension(extID, cachedPayload)
			}
		}
		return writer.Write(header, payload, attributes)
	})
}
