package remotesession

import (
	"encoding/binary"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"discovery/app/core/screen/videoenc"
)

// Stack de mídia WebRTC (pion).
//
// Este arquivo é o que faz os BYTES saírem por P2P. Antes dele, a negociação
// existia mas recusava explicitamente — o indicador mostrava "NATS" com o motivo
// "stack de mídia não inicializado", em vez de mentir dizendo "WebRTC".
//
// ── Por que data channel e não track de vídeo ──────────────────────────────
//
// Os frames desta plataforma já são JPEG/WebP comprimidos pelo agente, com dirty
// rects e escada de qualidade adaptativa próprias (session_screen.go, quality.go).
// Um track de vídeo exigiria RECODIFICAR tudo em VP8/VP9, jogando fora:
//   - o dirty-rect (que só envia a região que mudou),
//   - a escada adaptativa já calibrada por netstats,
//   - o tile mode, que agrupa regiões sujas num JPEG só.
//
// O data channel transporta o MESMO payload que já vai pelo NATS, sem tocar no
// pipeline de captura. É também o que o MeshCentral tentou (agent-redir-ws-0.1.1.js)
// e o que o Breeze faz para o túnel/controle. O ganho do WebRTC aqui é o CAMINHO
// (P2P, sem broker), não o codec.
//
// ── Timeouts ──────────────────────────────────────────────────────────────
//
// Os defaults do pion (25 s de "failed") são calibrados para videochamada. Suporte
// remoto precisa detectar a falha e cair para NATS RÁPIDO — o operador está
// olhando a tela esperando.

// Data channels criados por sessão. Os LABELS são o contrato com o viewer.
const (
	// WebRtcChannelMedia carrega os frames de tela (mesmo payload do .frame).
	WebRtcChannelMedia = "media"
	// WebRtcChannelControl carrega input (mouse/teclado) viewer→agente.
	WebRtcChannelControl = "control"
	// WebRtcChannelTunnel carrega os bytes do túnel TCP/RDP (framing de 6 B).
	WebRtcChannelTunnel = "tunnel"
	// WebRtcChannelFiles carrega os chunks do servidor de arquivos.
	WebRtcChannelFiles = "files"
	// WebRtcChannelRdp carrega o protocolo RDCleanPath (DER + RDP cru),
	// separado de "tunnel" para não misturar com o framing de 6 B do proxy LAN.
	WebRtcChannelRdp = "rdp-cleanpath"
	// WebRtcChannelTerminal carrega o protocolo do terminal: saída do shell
	// (agente→viewer) e stdin/resize/hello (viewer→agente), no MESMO formato
	// JSON do .term.out/.term.in.
	//
	// O replay por seq NÃO depende do transporte: o seq vai no payload, então o
	// handshake hello/lastSeq continua funcionando igual quando a saída chega
	// pelo data channel. É por isso que o canal é seguro aqui.
	WebRtcChannelTerminal = "terminal"
	// WebRtcChannelProcesses carrega o request/response de processos/serviços.
	//
	// O data channel SCTP é orientado a MENSAGEM, então cada Send preserva uma
	// requisição ou resposta inteira — o mesmo contrato do .proc.req/.proc.resp,
	// sem precisar do framing de 6 B do túnel. O pareamento é por requestId.
	WebRtcChannelProcesses = "processes"
)

// boundVideoTrack embrulha o TrackLocalStaticSample para saber se o pion JÁ
// ligou (Bind) o track. Entregar amostra ANTES do bind devolve nil — sucesso
// sem um único pacote sair do processo — e era exatamente isso que fazia o
// agent contar 282 frames "enviados" enquanto a tela do operador não recebia
// nada. Com o bind explícito aqui, o enviar passa a poder FALHAR e o pipeline
// cai para o caminho de frames em vez de mentir sucesso.
type boundVideoTrack struct {
	*webrtc.TrackLocalStaticSample
	bound       atomic.Bool
	payloadType atomic.Uint32
}

func (t *boundVideoTrack) Bind(ctx webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	params, err := t.TrackLocalStaticSample.Bind(ctx)
	if err != nil {
		return params, err
	}
	t.payloadType.Store(uint32(params.PayloadType))
	t.bound.Store(true)
	return params, nil
}

func (t *boundVideoTrack) Unbind(ctx webrtc.TrackLocalContext) error {
	t.bound.Store(false)
	return t.TrackLocalStaticSample.Unbind(ctx)
}

func (t *boundVideoTrack) isBound() bool { return t != nil && t.bound.Load() }

// WebRtcMediaStack é o peer connection vivo de uma sessão.
//
// Uma instância por sessão. O mutex serializa a negociação — duas ofertas
// concorrentes com o mesmo sessionId orfanavam o estado no Breeze (bug real,
// registrado no comentário de StartSession de lá).
type WebRtcMediaStack struct {
	sessionID string
	policy    WebRtcPolicy

	mu                  sync.Mutex
	peerConn            *webrtc.PeerConnection
	channels            map[string]*webrtc.DataChannel
	videoTrack          *boundVideoTrack
	negotiatedVideoMime string
	closed              bool
	closeCh             chan struct{}
	generation          int

	// onMedia entrega um frame recebido no data channel de mídia.
	onMedia func([]byte)
	// onControl entrega input do viewer.
	onControl func([]byte)
	// onTunnel entrega bytes do túnel TCP/RDP.
	onTunnel func([]byte)
	// onFiles entrega um chunk de arquivo.
	onFiles func([]byte)
	// onRdp entrega bytes do canal dedicado RDCleanPath (WebRDP).
	onRdp func([]byte)
	// onTerminal entrega uma mensagem do canal do terminal (stdin/resize/hello
	// do viewer).
	onTerminal func([]byte)
	// onProcesses entrega uma requisição de processos/serviços do viewer.
	onProcesses func([]byte)
	// onStateChange reporta mudança de estado (para o indicador).
	onStateChange func(state string)
	// onMediaOpen é disparado quando o data channel "media" abre (solicita keyframe).
	onMediaOpen func()
	// Callbacks do stream de vídeo RTP (RTCP PLI/FIR e REMB).
	onKeyframeRequest func()
	onBitrateEstimate func(kbps int)
	// onVideoRR é a prova de RECEBIMENTO: o browser só manda RTCP Receiver
	// Report se estiver recebendo os pacotes do track.
	onVideoRR func()
	// playoutDelay ajusta dinamicamente Min/Max playout-delay conforme jitter.
	playoutDelay *AdaptivePlayoutDelay
	// onLocalCandidate opcional para Trickle ICE (envio incremental de candidatos).
	onLocalCandidate func(candidate string)
}

// UpdatePlayoutDelayForJitter atualiza o playout-delay adaptativo conforme o
// jitter reportado pelo viewer (< 10ms -> LAN 0ms; >= 15ms -> 20–40ms).
func (s *WebRtcMediaStack) UpdatePlayoutDelayForJitter(jitterMs float64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	ctrl := s.playoutDelay
	s.mu.Unlock()
	if ctrl != nil {
		ctrl.UpdateJitterMs(jitterMs)
	}
}

// SetOnLocalCandidate registra callback opcional para Trickle ICE.
func (s *WebRtcMediaStack) SetOnLocalCandidate(fn func(candidate string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onLocalCandidate = fn
}

// SetOnMediaOpen registra callback disparado quando o canal "media" abre.
func (s *WebRtcMediaStack) SetOnMediaOpen(fn func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onMediaOpen = fn
}

// SetRdpHandler registra o callback para o canal dedicado de WebRDP.
func (s *WebRtcMediaStack) SetRdpHandler(fn func([]byte)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onRdp = fn
}

// SetTerminalHandler registra o callback do canal do terminal.
//
// Segue o precedente de SetRdpHandler: um canal adicionado DEPOIS da criação do
// stack não pode depender do construtor, senão toda nova rota obrigaria a mudar
// a assinatura de NewWebRtcMediaStack (e todos os seus chamadores e testes).
func (s *WebRtcMediaStack) SetTerminalHandler(fn func([]byte)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onTerminal = fn
}

// SetProcessesHandler registra o callback do canal de processos/serviços.
func (s *WebRtcMediaStack) SetProcessesHandler(fn func([]byte)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onProcesses = fn
}

// SetVideoCallbacks registra callbacks de controle RTCP para o track de vídeo RTP.
func (s *WebRtcMediaStack) SetVideoCallbacks(onKeyframe func(), onBitrate func(kbps int)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onKeyframeRequest = onKeyframe
	s.onBitrateEstimate = onBitrate
}

// NewWebRtcMediaStack cria o stack de mídia de uma sessão.
func NewWebRtcMediaStack(
	sessionID string,
	policy WebRtcPolicy,
	onMedia, onControl, onTunnel, onFiles func([]byte),
	onStateChange func(string),
) *WebRtcMediaStack {
	return &WebRtcMediaStack{
		sessionID:     sessionID,
		policy:        policy,
		channels:      make(map[string]*webrtc.DataChannel),
		closeCh:       make(chan struct{}),
		onMedia:       onMedia,
		onControl:     onControl,
		onTunnel:      onTunnel,
		onFiles:       onFiles,
		onStateChange: onStateChange,
	}
}

// buildConfiguration converte a política em webrtc.Configuration.
//
// relayOnly é FAIL-CLOSED, como no value object: com ICETransportPolicyRelay e
// sem TURN, a sessão nunca estabeleceria — então erramos ANTES de criar o peer
// connection, para o motivo ficar claro no indicador.
func (s *WebRtcMediaStack) buildConfiguration() (webrtc.Configuration, error) {
	config := webrtc.Configuration{}

	servers := make([]webrtc.ICEServer, 0, len(s.policy.IceServers))
	for _, server := range s.policy.IceServers {
		ice := webrtc.ICEServer{URLs: server.Urls}
		if server.Username != "" {
			ice.Username = server.Username
			ice.Credential = server.Credential
			ice.CredentialType = webrtc.ICECredentialTypePassword
		}
		servers = append(servers, ice)
	}

	if s.policy.RelayOnly {
		// Filtra SÓ turn/turns: um STUN que escapasse faria o ICE tentar caminho
		// direto, furando o modo relay.
		relay := make([]webrtc.ICEServer, 0, len(servers))
		for _, server := range servers {
			urls := make([]string, 0, len(server.URLs))
			for _, url := range server.URLs {
				lower := strings.ToLower(url)
				if strings.HasPrefix(lower, "turn:") || strings.HasPrefix(lower, "turns:") {
					urls = append(urls, url)
				}
			}
			if len(urls) > 0 {
				server.URLs = urls
				relay = append(relay, server)
			}
		}
		if len(relay) == 0 {
			return webrtc.Configuration{}, fmt.Errorf(
				"relayOnly exige servidor TURN, e nenhum foi configurado")
		}
		config.ICETransportPolicy = webrtc.ICETransportPolicyRelay
		servers = relay
	}

	config.ICEServers = servers
	return config, nil
}

func resolveIceTimeouts(policy WebRtcPolicy) (disconnected, failed, keepAlive time.Duration) {
	disconnected = time.Duration(policy.DisconnectedTimeoutSeconds) * time.Second
	if disconnected <= 0 {
		disconnected = defaultWebRtcDisconnectedTimeoutSeconds * time.Second
	}
	failed = time.Duration(policy.FailedTimeoutSeconds) * time.Second
	if failed <= 0 {
		failed = defaultWebRtcFailedTimeoutSeconds * time.Second
	}
	keepAlive = time.Duration(policy.KeepAliveIntervalSeconds) * time.Second
	if keepAlive <= 0 {
		keepAlive = defaultWebRtcKeepAliveIntervalSeconds * time.Second
	}
	return disconnected, failed, keepAlive
}

// newSettingEngine aplica os timeouts afinados para suporte remoto.
//
// Sem isto, o pion usa 25 s de failedTimeout — o operador ficaria 25 segundos
// olhando uma tela preta antes de o fallback para NATS entrar.
func newSettingEngine(policy WebRtcPolicy) webrtc.SettingEngine {
	disconnected, failed, keepAlive := resolveIceTimeouts(policy)
	se := webrtc.SettingEngine{}
	se.SetICETimeouts(disconnected, failed, keepAlive)
	// Teto de mensagem SCTP ANUNCIADO ao viewer.
	//
	// O default do pion e 64 KB (sctpMaxMessageSizeUnsetValue = MaxUint16), e o
	// negociado e o MENOR entre o nosso anuncio e o do navegador. Com o default,
	// um keyframe de tela (3440x1440 WebP) ficava acima do teto e NUNCA passava
	// pelo data channel: caia para o NATS sem que nada no log explicasse por que.
	// 256 KB e o limite tipico de recepcao dos navegadores, entao anunciar isso
	// nao arrisca mensagem que o viewer nao saiba receber — o min() negocia.
	se.SetSCTPMaxMessageSize(sctpMaxMessageBytes)
	return se
}

// Negociate processa a oferta SDP do viewer e devolve a resposta.
//
// É o coração: cria o peer connection, registra os data channels que o AGENTE
// abre (media/control/tunnel/files), aceita a oferta e espera o ICE gathering.
//
// Esperar o gathering COMPLETO (em vez de só devolver a resposta imediata) é
// deliberado: sem trickle implementado do lado do viewer, uma resposta sem
// candidatos faria o ICE falhar por timeout. A coleta completa é mais lenta,
// porém determinística.
func newMediaEngineAndInterceptors(policy WebRtcPolicy, playoutCtrl *AdaptivePlayoutDelay) (*webrtc.MediaEngine, *interceptor.Registry, error) {
	me := &webrtc.MediaEngine{}

	// Registra AV1 e H.264 (High/Main CABAC + Constrained Baseline/Baseline fallback) para negociação SDP.
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeAV1,
			ClockRate: 90000,
		},
		PayloadType: 96,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, nil, err
	}

	for _, entry := range []struct {
		pt   webrtc.PayloadType
		fmtp string
	}{
		{102, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64002a"},
		{104, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=4d002a"},
		{98, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f"},
		{100, "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f"},
	} {
		if err := me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:    webrtc.MimeTypeH264,
				ClockRate:   90000,
				SDPFmtpLine: entry.fmtp,
			},
			PayloadType: entry.pt,
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, nil, err
		}
	}

	if err := me.RegisterHeaderExtension(
		webrtc.RTPHeaderExtensionCapability{URI: PlayoutDelayExtensionURI},
		webrtc.RTPCodecTypeVideo,
	); err != nil {
		return nil, nil, err
	}

	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(me, ir); err != nil {
		return nil, nil, err
	}
	if playoutCtrl == nil {
		playoutCtrl = NewAdaptivePlayoutDelay(policy.PlayoutDelayMaxMs)
	}
	ir.Add(&PlayoutDelayInterceptorFactory{
		MaxDelayMs: policy.PlayoutDelayMaxMs,
		Controller: playoutCtrl,
	})
	return me, ir, nil
}

func selectOfferedVideoMime(offerSDP string, mode string, caps videoenc.Capabilities, openH264Enabled bool) string {
	if strings.EqualFold(mode, "tiles") || !strings.Contains(offerSDP, "m=video ") {
		return ""
	}
	lower := strings.ToLower(offerSDP)
	hasAV1 := strings.Contains(lower, "av1/90000")
	hasH264 := strings.Contains(lower, "h264/90000")
	canH264 := caps.H264HW || openH264Enabled

	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "h264":
		if hasH264 && canH264 {
			return webrtc.MimeTypeH264
		}
	case "av1":
		if hasAV1 && caps.AV1HW {
			return webrtc.MimeTypeAV1
		}
	default: // "auto"
		if hasAV1 && caps.AV1HW {
			return webrtc.MimeTypeAV1
		}
		if hasH264 && canH264 {
			return webrtc.MimeTypeH264
		}
	}
	return ""
}

func (s *WebRtcMediaStack) Negociate(offerSDP string) (string, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", fmt.Errorf("sessão WebRTC já encerrada")
	}
	s.generation++
	generation := s.generation
	closeCh := s.closeCh
	s.mu.Unlock()

	config, err := s.buildConfiguration()
	if err != nil {
		return "", err
	}

	playoutCtrl := NewAdaptivePlayoutDelay(s.policy.PlayoutDelayMaxMs)
	me, ir, err := newMediaEngineAndInterceptors(s.policy, playoutCtrl)
	if err != nil {
		return "", fmt.Errorf("configurar media engine: %w", err)
	}

	api := webrtc.NewAPI(
		webrtc.WithSettingEngine(newSettingEngine(s.policy)),
		webrtc.WithMediaEngine(me),
		webrtc.WithInterceptorRegistry(ir),
	)
	peerConn, err := api.NewPeerConnection(config)
	if err != nil {
		return "", fmt.Errorf("criar peer connection: %w", err)
	}

	// Registra o handler único de data channels ANTES de aplicar a oferta: o
	// viewer abre os canais dele e o casamento por label precisa estar pronto.
	s.registerDataChannels(peerConn)

	// Se a oferta do viewer inclui m=video e a política permite vídeo RTP,
	// anexamos um TrackLocalStaticSample antes de SetRemoteDescription/CreateAnswer.
	var videoTrack *boundVideoTrack
	var negotiatedMime string
	if strings.Contains(offerSDP, "m=video ") && !strings.EqualFold(s.policy.VideoCodecMode, "tiles") {
		negotiatedMime = selectOfferedVideoMime(offerSDP, s.policy.VideoCodecMode, videoenc.ProbeCapabilities(), s.policy.OpenH264FallbackEnabled)
	}
	if negotiatedMime != "" {
		st, vtErr := webrtc.NewTrackLocalStaticSample(
			webrtc.RTPCodecCapability{MimeType: negotiatedMime, ClockRate: 90000},
			"screen",
			"discovery-screen-"+s.sessionID,
		)
		var vt *boundVideoTrack
		if vtErr == nil {
			vt = &boundVideoTrack{TrackLocalStaticSample: st}
		}
		if vtErr != nil {
			log.Printf("[remote-session-webrtc] falha ao criar track de vídeo (%s): session=%s err=%v\n",
				negotiatedMime, s.sessionID, vtErr)
			negotiatedMime = ""
		} else if rtpSender, addErr := peerConn.AddTrack(vt); addErr != nil {
			log.Printf("[remote-session-webrtc] falha ao anexar track de vídeo: session=%s err=%v\n",
				s.sessionID, addErr)
			negotiatedMime = ""
		} else {
			videoTrack = vt
			go s.readVideoRTCP(rtpSender, closeCh)
		}
	}

	peerConn.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		log.Printf("[remote-session-webrtc] estado do peer connection: session=%s state=%s\n",
			s.sessionID, state.String())
		if s.onStateChange != nil {
			s.onStateChange(state.String())
		}
	})

	if err := peerConn.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerSDP,
	}); err != nil {
		_ = peerConn.Close()
		return "", fmt.Errorf("aplicar oferta SDP: %w", err)
	}

	answer, err := peerConn.CreateAnswer(nil)
	if err != nil {
		_ = peerConn.Close()
		return "", fmt.Errorf("criar resposta SDP: %w", err)
	}

	// Canal de coleta: fechado quando o gathering termina (ou falha).
	gatherComplete := webrtc.GatheringCompletePromise(peerConn)

	// Trickle ICE: se callback onLocalCandidate estiver registrado, encaminha
	// candidatos assim que surgem sem bloquear a sinalização por até 8s.
	s.mu.Lock()
	trickleCb := s.onLocalCandidate
	s.mu.Unlock()
	if trickleCb != nil {
		peerConn.OnICECandidate(func(c *webrtc.ICECandidate) {
			if c == nil {
				return
			}
			trickleCb(c.ToJSON().Candidate)
		})
	}

	if err := peerConn.SetLocalDescription(answer); err != nil {
		_ = peerConn.Close()
		return "", fmt.Errorf("aplicar resposta local: %w", err)
	}

	// Espera breve pelo ICE gathering (ou retorna mais cedo com Trickle ICE):
	// evita travar runWebRtcSignaling por 8s quando STUN/TURN demora.
	gatherWait := iceGatheringTimeout
	if trickleCb != nil && gatherWait > 400*time.Millisecond {
		gatherWait = 400 * time.Millisecond
	}
	select {
	case <-gatherComplete:
	case <-closeCh:
		_ = peerConn.Close()
		return "", fmt.Errorf("sessão WebRTC encerrada durante negociação")
	case <-time.After(gatherWait):
		log.Printf("[remote-session-webrtc] gathering ICE incompleto após %s; devolvendo resposta parcial: session=%s\n",
			gatherWait, s.sessionID)
	}

	local := peerConn.LocalDescription()
	if local == nil {
		_ = peerConn.Close()
		return "", fmt.Errorf("descrição local indisponível após o gathering")
	}

	s.mu.Lock()
	if s.closed || generation != s.generation {
		s.mu.Unlock()
		_ = peerConn.Close()
		return "", fmt.Errorf("negociação obsoleta ou sessão encerrada")
	}
	prev := s.peerConn
	s.peerConn = peerConn
	s.videoTrack = videoTrack
	s.negotiatedVideoMime = negotiatedMime
	s.playoutDelay = playoutCtrl
	s.mu.Unlock()

	if prev != nil {
		_ = prev.Close()
	}

	log.Printf("[remote-session-webrtc] negociação concluída: session=%s generation=%d video=%s candidates=%d\n",
		s.sessionID, generation, negotiatedMime, strings.Count(local.SDP, "a=candidate:"))

	return local.SDP, nil
}

func (s *WebRtcMediaStack) readVideoRTCP(sender *webrtc.RTPSender, closeCh <-chan struct{}) {
	if sender == nil {
		return
	}
	buf := make([]byte, 1500)
	for {
		select {
		case <-closeCh:
			return
		default:
		}
		n, _, err := sender.Read(buf)
		if err != nil {
			return
		}
		pkts, err := rtcp.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		for _, pkt := range pkts {
			switch p := pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				s.mu.Lock()
				cb := s.onKeyframeRequest
				s.mu.Unlock()
				if cb != nil {
					cb()
				}
			case *rtcp.ReceiverReport:
				// Receiver Report com ReceptionReport efetivo (LastSequenceNumber > 0):
				// prova que o browser está de fato recebendo pacotes RTP deste track.
				if hasValidReceptionReport(p.Reports) {
					s.mu.Lock()
					rrCb := s.onVideoRR
					s.mu.Unlock()
					if rrCb != nil {
						rrCb()
					}
				}
			case *rtcp.SenderReport:
				if hasValidReceptionReport(p.Reports) {
					s.mu.Lock()
					rrCb := s.onVideoRR
					s.mu.Unlock()
					if rrCb != nil {
						rrCb()
					}
				}
			case *rtcp.ReceiverEstimatedMaximumBitrate:
				kbps := int(p.Bitrate / 1000)
				if kbps > 0 {
					s.mu.Lock()
					cb := s.onBitrateEstimate
					s.mu.Unlock()
					if cb != nil {
						cb(kbps)
					}
				}
			}
		}
	}
}

// hasValidReceptionReport confirma que pelo menos um ReceptionReport RTCP
// reporta pacotes efetivamente recebidos (LastSequenceNumber > 0).
func hasValidReceptionReport(reports []rtcp.ReceptionReport) bool {
	for _, r := range reports {
		if r.LastSequenceNumber > 0 {
			return true
		}
	}
	return false
}

// HasVideoTrack indica se o peer connection negociou um track RTP de vídeo.
func (s *WebRtcMediaStack) HasVideoTrack() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// NEGOCIADO não basta: sem bind o pion aceita a amostra e não envia nada.
	return !s.closed && s.videoTrack != nil && s.videoTrack.isBound()
}

// VideoBound informa se o track RTP de vídeo já foi ligado (Bind) pelo pion.
func (s *WebRtcMediaStack) VideoBound() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	vt := s.videoTrack
	s.mu.Unlock()
	return vt != nil && vt.isBound()
}

// SetOnVideoRR registra o callback de RTCP Receiver Report: a prova de que o
// viewer está RECEBENDO o track de vídeo.
func (s *WebRtcMediaStack) SetOnVideoRR(fn func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onVideoRR = fn
	s.mu.Unlock()
}

// NegotiatedVideoCodec retorna o MIME type do track de vídeo negociado (ex.: "video/H264").
func (s *WebRtcMediaStack) NegotiatedVideoCodec() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.negotiatedVideoMime
}

// WriteVideoSample envia uma amostra codificada (H.264 Annex-B ou AV1 OBU) pelo track RTP.
func (s *WebRtcMediaStack) WriteVideoSample(sample media.Sample) error {
	if s == nil {
		return fmt.Errorf("webrtc stack nil")
	}
	s.mu.Lock()
	vt := s.videoTrack
	closed := s.closed
	s.mu.Unlock()
	if closed || vt == nil {
		return fmt.Errorf("track de vídeo não disponível")
	}
	// Sem bind o pion devolve nil sem enviar NADA. Transformar isso em erro é o
	// que faz o pipeline voltar ao caminho de frames em vez de reportar sucesso.
	if !vt.isBound() {
		return fmt.Errorf("track de vídeo ainda não ligado (sem bind)")
	}
	return vt.WriteSample(sample)
}

// iceGatheringTimeout limita a espera pelos candidatos ICE (1.5s evita travar
// a sinalização por 8s quando um servidor STUN/TURN está inacessível).
var iceGatheringTimeout = 1500 * time.Millisecond

// Limites de envio via data channel.
//
// sctpMaxMessageBytes é o teto de mensagem SCTP que ANUNCIAMOS (ver
// newSettingEngine). 256 KB é o limite típico de RECEPÇÃO dos navegadores.
//
// maxWebRtcMessageBytes é o guard de aplicação e precisa espelhar o negociado:
// enquanto ele valia 240 KB e o pion negociava 64 KB, qualquer frame entre os
// dois valores era REJEITADO pelo Send e caía para o NATS — o data channel
// ficava aberto e ocioso nos frames grandes, que são justamente os keyframes.
// O negociado real é min(anúncio local, anúncio do viewer); se o viewer anunciar
// menos, o pion devolve erro no Send e o fallback para NATS continua valendo.
const (
	maxWebRtcMediaBufferedBytes = 1536 * 1024 // 1.5 MB: evita aborto de FRAG em keyframes WebP
	sctpMaxMessageBytes         = 256 * 1024
	maxWebRtcMessageBytes       = sctpMaxMessageBytes
	webRtcFragChunkBytes        = 240 * 1024
	webRtcFragHeaderLen         = 20
)

// registerDataChannels instala o handler único de data channels no peer connection,
// roteando cada canal entrante pelo seu label.
//
// A tolerância a erro no OnMessage é deliberada: um payload corrompido não pode
// derrubar a sessão inteira; o handler é chamado em panic-safe.
func (s *WebRtcMediaStack) registerDataChannels(peerConn *webrtc.PeerConnection) {
	peerConn.OnDataChannel(func(channel *webrtc.DataChannel) {
		label := channel.Label()

		s.mu.Lock()
		var handler func([]byte)
		valid := true
		switch label {
		case WebRtcChannelMedia:
			handler = s.onMedia
		case WebRtcChannelControl:
			handler = s.onControl
		case WebRtcChannelTunnel:
			handler = s.onTunnel
		case WebRtcChannelFiles:
			handler = s.onFiles
		case WebRtcChannelRdp:
			handler = s.onRdp
		case WebRtcChannelTerminal:
			handler = s.onTerminal
		case WebRtcChannelProcesses:
			handler = s.onProcesses
		default:
			valid = false
		}
		if valid {
			s.channels[label] = channel
		}
		s.mu.Unlock()

		if !valid {
			log.Printf("[remote-session-webrtc] data channel com label desconhecido ignorado: session=%s label=%q\n",
				s.sessionID, label)
			return
		}

		if handler != nil {
			channel.OnMessage(func(msg webrtc.DataChannelMessage) {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[remote-session-webrtc] panic recuperado no handler de %s: session=%s err=%v\n",
							label, s.sessionID, r)
					}
				}()
				handler(msg.Data)
			})
		}

		channel.OnOpen(func() {
			log.Printf("[remote-session-webrtc] data channel aberto: session=%s label=%s\n",
				s.sessionID, label)
			if label == WebRtcChannelMedia {
				s.mu.Lock()
				cb := s.onMediaOpen
				s.mu.Unlock()
				if cb != nil {
					cb()
				}
			}
		})

		channel.OnClose(func() {
			s.mu.Lock()
			if s.channels[label] == channel {
				delete(s.channels, label)
			}
			s.mu.Unlock()
			log.Printf("[remote-session-webrtc] data channel fechado: session=%s label=%s\n",
				s.sessionID, label)
		})
	})
}

// AddCandidate aplica um candidato ICE remoto ao peer connection ativo.
func (s *WebRtcMediaStack) AddCandidate(candidate string) error {
	s.mu.Lock()
	if s.closed || s.peerConn == nil {
		s.mu.Unlock()
		return nil
	}
	peerConn := s.peerConn
	s.mu.Unlock()

	return peerConn.AddICECandidate(webrtc.ICECandidateInit{Candidate: candidate})
}

// SendMediaNoSpill envia um frame pelo DataChannel "media" SEM furar a fila via
// NATS quando BufferedAmount > maxWebRtcMediaBufferedBytes: retorna
// (sent=false, congested=true) para que o SessionScreen descarte o frame
// intermediário e acione o gate de FPS em vez de entregar fora de ordem.
func (s *WebRtcMediaStack) SendMediaNoSpill(data []byte) (sent bool, congested bool) {
	s.mu.Lock()
	channel := s.channels[WebRtcChannelMedia]
	s.mu.Unlock()

	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return false, false
	}
	if channel.BufferedAmount() > maxWebRtcMediaBufferedBytes {
		return false, true
	}
	if len(data) > maxWebRtcMessageBytes {
		// Garante folga antes de fragmentar para nunca abandonar um frame FRAG no meio.
		if channel.BufferedAmount()+uint64(len(data)) > maxWebRtcMediaBufferedBytes && channel.BufferedAmount() > 0 {
			return false, true
		}
		return s.sendMediaFragmented(channel, data), false
	}
	if err := channel.Send(data); err != nil {
		log.Printf("[remote-session-webrtc] falha ao enviar em %s: session=%s err=%v\n",
			WebRtcChannelMedia, s.sessionID, err)
		return false, false
	}
	return true, false
}

// Send publica bytes num data channel. Para o canal "media", frames acima de
// maxWebRtcMessageBytes são fragmentados com cabeçalho "FRAG" (20 bytes) para
// permanecerem em P2P sem cair para o NATS e misturar ordem entre transportes.
func (s *WebRtcMediaStack) Send(label string, data []byte) bool {
	s.mu.Lock()
	channel := s.channels[label]
	s.mu.Unlock()

	if channel == nil || channel.ReadyState() != webrtc.DataChannelStateOpen {
		return false
	}

	if label == WebRtcChannelMedia {
		if channel.BufferedAmount() > maxWebRtcMediaBufferedBytes {
			return false
		}
		if len(data) > maxWebRtcMessageBytes {
			return s.sendMediaFragmented(channel, data)
		}
	} else if len(data) > maxWebRtcMessageBytes {
		return false
	}

	if err := channel.Send(data); err != nil {
		log.Printf("[remote-session-webrtc] falha ao enviar em %s: session=%s err=%v\n",
			label, s.sessionID, err)
		return false
	}
	return true
}

var webRtcFragBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, webRtcFragHeaderLen+webRtcFragChunkBytes)
		return &buf
	},
}

func (s *WebRtcMediaStack) sendMediaFragmented(channel *webrtc.DataChannel, data []byte) bool {
	totalLen := len(data)
	fragCnt := (totalLen + webRtcFragChunkBytes - 1) / webRtcFragChunkBytes
	if fragCnt <= 0 || fragCnt > 0xFFFF {
		return false
	}
	var frameSeq uint32
	if len(data) >= 4 {
		frameSeq = binary.BigEndian.Uint32(data[0:4])
	}
	pktPtr := webRtcFragBufPool.Get().(*[]byte)
	pkt := *pktPtr
	defer webRtcFragBufPool.Put(pktPtr)

	copy(pkt[0:4], "FRAG")
	binary.BigEndian.PutUint32(pkt[4:8], frameSeq)
	binary.BigEndian.PutUint32(pkt[8:12], uint32(totalLen))
	binary.BigEndian.PutUint16(pkt[18:20], uint16(fragCnt))

	for idx := 0; idx < fragCnt; idx++ {
		if idx > 0 && channel.BufferedAmount() > maxWebRtcMediaBufferedBytes {
			// Aguarda um breve instante em vez de abortar fragmento no meio.
			time.Sleep(2 * time.Millisecond)
			if channel.BufferedAmount() > maxWebRtcMediaBufferedBytes*2 {
				return false
			}
		}
		offset := idx * webRtcFragChunkBytes
		end := offset + webRtcFragChunkBytes
		if end > totalLen {
			end = totalLen
		}
		chunkLen := end - offset
		binary.BigEndian.PutUint32(pkt[12:16], uint32(offset))
		binary.BigEndian.PutUint16(pkt[16:18], uint16(idx))
		copy(pkt[webRtcFragHeaderLen:webRtcFragHeaderLen+chunkLen], data[offset:end])
		if err := channel.Send(pkt[:webRtcFragHeaderLen+chunkLen]); err != nil {
			log.Printf("[remote-session-webrtc] falha ao enviar fragmento %d/%d em media: session=%s err=%v\n",
				idx+1, fragCnt, s.sessionID, err)
			return false
		}
	}
	return true
}

// IsConnected informa se há um peer connection em estado utilizável.
//
// A API do pion expõe um único estado terminal de sucesso no peer connection
// (PeerConnectionStateConnected). O "completed" existe no ICE, não aqui —
// referenciá-lo não compila. Só "connected" é o critério correto.
func (s *WebRtcMediaStack) IsConnected() bool {
	s.mu.Lock()
	peerConn := s.peerConn
	s.mu.Unlock()

	if peerConn == nil {
		return false
	}

	return peerConn.ConnectionState() == webrtc.PeerConnectionStateConnected
}

// Close encerra o peer connection e os canais. Idempotente.
func (s *WebRtcMediaStack) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.closeCh != nil {
		close(s.closeCh)
	}
	peerConn := s.peerConn
	s.peerConn = nil
	s.videoTrack = nil
	s.negotiatedVideoMime = ""
	s.channels = make(map[string]*webrtc.DataChannel)
	s.mu.Unlock()

	if peerConn != nil {
		if err := peerConn.Close(); err != nil {
			log.Printf("[remote-session-webrtc] erro ao fechar peer connection: session=%s err=%v\n",
				s.sessionID, err)
		}
	}
}
