package remotesession

import (
	"strings"
	"sync"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

// PlayoutDelayExtensionURI é a URI padrão WebRTC para controlar o jitter buffer
// do navegador (Min=0, Max=0 -> renderização imediata para desktop remoto).
const PlayoutDelayExtensionURI = "http://www.webrtc.org/experiments/rtp-hdrext/playout-delay"

// PlayoutDelayInterceptorFactory cria um interceptor Pion que injeta a extensão
// RTP playout-delay em todos os pacotes de vídeo de saída.
type PlayoutDelayInterceptorFactory struct {
	MaxDelayMs int
}

// NewInterceptor cria a instância por PeerConnection.
func (f *PlayoutDelayInterceptorFactory) NewInterceptor(_ string) (interceptor.Interceptor, error) {
	maxUnits := msToPlayoutDelayUnits(f.MaxDelayMs)
	return &playoutDelayInterceptor{
		maxDelayUnits: maxUnits,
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
	maxDelayUnits uint16
	mu            sync.Mutex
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

	ext := rtp.PlayoutDelayExtension{
		MinDelay: 0,
		MaxDelay: p.maxDelayUnits,
	}
	extPayload, err := ext.Marshal()
	if err != nil {
		return writer
	}

	return interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
		if header != nil {
			_ = header.SetExtension(extID, extPayload)
		}
		return writer.Write(header, payload, attributes)
	})
}
