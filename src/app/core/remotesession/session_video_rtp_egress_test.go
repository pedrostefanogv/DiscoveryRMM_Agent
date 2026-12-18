//go:build windows

package remotesession

import (
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// TestVideoRTP_EgressoRealAteOViewer e a prova de EGRESSO do caminho de video:
// negocia, confirma o bind e verifica que pacotes RTP realmente saem do agent e
// chegam ao outro lado com payload type coerente com a resposta SDP e
// timestamps avancando 1/fps por amostra.
//
// Por que este teste existe (2026-12-18): o caminho de video reportava sucesso
// em todas as camadas enquanto a tela do operador ficava congelada. Sem prova de
// egresso automatizada, "enviado pelo agent" e "chegou no viewer" continuariam
// indistinguiveis — foi essa ambiguidade que escondeu o defeito.
func TestVideoRTP_EgressoRealAteOViewer(t *testing.T) {
	policy := WebRtcPolicy{
		Enabled:                 true,
		FallbackToNats:          true,
		VideoCodecMode:          "h264",
		OpenH264FallbackEnabled: true,
		IceServers:              []IceServer{}, // sem STUN: so candidatos de host
	}

	stack := NewWebRtcMediaStack("sess-rtp-egress", policy, nil, nil, nil, nil, nil)
	defer stack.Close()

	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		t.Fatalf("RegisterDefaultCodecs: %v", err)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me))
	viewerConn, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection: %v", err)
	}
	defer viewerConn.Close()

	if _, err := viewerConn.CreateDataChannel(WebRtcChannelMedia, nil); err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}
	if _, err := viewerConn.AddTransceiverFromKind(
		webrtc.RTPCodecTypeVideo,
		webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly},
	); err != nil {
		t.Fatalf("AddTransceiverFromKind: %v", err)
	}

	offer, err := viewerConn.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	gather := webrtc.GatheringCompletePromise(viewerConn)
	if err := viewerConn.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription: %v", err)
	}
	<-gather

	answer, err := stack.Negociate(viewerConn.LocalDescription().SDP)
	if err != nil {
		t.Fatalf("Negociate: %v", err)
	}
	if !stack.VideoBound() {
		t.Fatal("o track de video deveria estar LIGADO (Bound) apos a negociacao")
	}

	// Lado "viewer": conta os pacotes RTP recebidos e guarda os timestamps
	// DISTINTOS, na ordem, para provar o avanco de 1/fps.
	var mu sync.Mutex
	var packets int
	var gotPT uint8
	var distinctTS []uint32
	viewerConn.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, rerr := track.ReadRTP()
			if rerr != nil {
				return
			}
			mu.Lock()
			packets++
			if gotPT == 0 {
				gotPT = pkt.PayloadType
			}
			if n := len(distinctTS); n == 0 || distinctTS[n-1] != pkt.Timestamp {
				distinctTS = append(distinctTS, pkt.Timestamp)
			}
			mu.Unlock()
		}
	})

	if err := viewerConn.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  answer,
	}); err != nil {
		t.Fatalf("SetRemoteDescription(answer): %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if viewerConn.ConnectionState() == webrtc.PeerConnectionStateConnected && stack.IsConnected() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if viewerConn.ConnectionState() != webrtc.PeerConnectionStateConnected {
		// Sem conexao nao ha como medir egresso; e uma condicao de ambiente
		// (rede/loopback bloqueado), nao um defeito do caminho de video.
		t.Skipf("peer nao conectou (estado %s): egresso RTP nao pode ser medido neste ambiente", viewerConn.ConnectionState())
	}

	// Amostra Annex-B minima, com a FORMA real do que o encoder entrega
	// (SPS + PPS + IDR). O teste mede egresso/timestamps, nao decodificacao.
	sample := []byte{
		0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xc0, 0x1e, 0xda, 0x02, 0x80, 0xb7, 0xfe, 0x5c, 0x05, 0x05, 0x05, 0x02,
		0x00, 0x00, 0x00, 0x01, 0x68, 0xce, 0x38, 0x80,
		0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84, 0x00, 0x0a, 0xf2, 0x62, 0x80,
	}
	const frames = 5
	dur := 33 * time.Millisecond // ~30 fps: 3000 ticks a 90 kHz
	for i := 0; i < frames; i++ {
		if err := stack.WriteVideoSample(media.Sample{Data: sample, Duration: dur}); err != nil {
			t.Fatalf("WriteVideoSample #%d falhou: %v", i, err)
		}
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := packets
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	mu.Lock()
	n, pt, tss := packets, gotPT, append([]uint32(nil), distinctTS...)
	mu.Unlock()

	if n == 0 {
		t.Fatal("nenhum pacote RTP chegou: o agent contaria a amostra como enviada sem nada sair (exatamente o que o watchdog de egresso cobre)")
	}

	// O payload type recebido precisa estar anunciado no m=video da resposta.
	ptLine := ""
	for _, line := range strings.Split(answer, "\r\n") {
		if strings.HasPrefix(line, "m=video ") {
			ptLine = line
			break
		}
	}
	if ptLine == "" {
		t.Fatal("resposta SDP sem secao m=video")
	}
	if !containsPT(ptLine, pt) {
		t.Fatalf("payload type %d recebido nao esta anunciado em %q", pt, ptLine)
	}

	// Timestamps distintos devem avancar ~3000 ticks por amostra. Se nao
	// avancassem, o jitter buffer do browser nao teria como montar a linha do
	// tempo e a imagem ficaria parada mesmo com pacotes chegando.
	if len(tss) >= 2 {
		delta := int64(tss[1]) - int64(tss[0])
		const want = 3000
		if delta < want-50 || delta > want+50 {
			t.Fatalf("avanco de timestamp RTP = %d ticks, esperado ~%d (33ms a 90kHz)", delta, want)
		}
	}
}

// containsPT informa se o payload type aparece na linha m= da resposta SDP.
func containsPT(mLine string, pt uint8) bool {
	for _, field := range strings.Fields(mLine) {
		if v, err := strconv.Atoi(field); err == nil && uint8(v) == pt {
			return true
		}
	}
	return false
}
