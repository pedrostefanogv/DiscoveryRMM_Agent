package remotesession

import (
	"testing"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

func TestPlayoutDelayInterceptor_InjectsHeaderOnVideoStream(t *testing.T) {
	factory := &PlayoutDelayInterceptorFactory{MaxDelayMs: 0}
	ic, err := factory.NewInterceptor("test-pc")
	if err != nil {
		t.Fatalf("NewInterceptor falhou: %v", err)
	}

	var capturedHeader *rtp.Header
	baseWriter := interceptor.RTPWriterFunc(func(h *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		capturedHeader = h
		return len(payload), nil
	})

	streamInfo := &interceptor.StreamInfo{
		MimeType: "video/H264",
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{
			{ID: 3, URI: PlayoutDelayExtensionURI},
		},
	}

	wrapped := ic.BindLocalStream(streamInfo, baseWriter)
	hdr := &rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: 1}
	if _, err := wrapped.Write(hdr, []byte{0x65}, nil); err != nil {
		t.Fatalf("Write falhou: %v", err)
	}

	if capturedHeader == nil {
		t.Fatal("header não capturado")
	}
	rawExt := capturedHeader.GetExtension(3)
	if len(rawExt) == 0 {
		t.Fatal("extensão playout-delay não foi injetada no pacote RTP")
	}

	var decoded rtp.PlayoutDelayExtension
	if err := decoded.Unmarshal(rawExt); err != nil {
		t.Fatalf("Unmarshal playout-delay falhou: %v", err)
	}
	if decoded.MinDelay != 0 || decoded.MaxDelay != 0 {
		t.Fatalf("esperado (0,0), obtido (%d,%d)", decoded.MinDelay, decoded.MaxDelay)
	}
}

func TestMsToPlayoutDelayUnits(t *testing.T) {
	if got := msToPlayoutDelayUnits(0); got != 0 {
		t.Fatalf("0ms -> %d, esperado 0", got)
	}
	if got := msToPlayoutDelayUnits(25); got != 3 {
		t.Fatalf("25ms -> %d, esperado 3", got)
	}
}
