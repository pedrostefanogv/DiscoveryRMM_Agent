//go:build windows

package remotesession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/pion/webrtc/v4/pkg/media"

	"discovery/app/core/netproxy"
	"discovery/app/core/platform"
	"discovery/app/core/remotesession/rdcleanpath"
	"discovery/app/core/safego"
	"discovery/app/core/screen"
	"discovery/app/core/screen/videoenc"
	"discovery/app/core/sessioncontrol"
	"discovery/app/core/sessionlive"
	"discovery/app/core/terminal"
)

// Session representa uma sessao remota ativa gerenciada pelo agent.
type Session struct {
	ID           string              `json:"sessionId"`
	Kind         string              `json:"kind"` // screen, terminal, files, processes, proxy, rdp, all
	Rights       RemoteSessionRights `json:"rights,omitempty"`
	Transport    string              `json:"transport"`    // webrtc, nats, http
	Quality      string              `json:"quality"`      // ultra, high, medium, low, ultralow
	Codec        string              `json:"codec"`        // jpeg, webp, h264
	ImageQuality int                 `json:"imageQuality"` // compressão JPEG/WebP 1-100, default 70
	MaxFps       int                 `json:"maxFps"`       // taxa máxima de quadros por segundo, default 15
	NatsSubject  string              `json:"natsSubject"`  // subject base para stream
	ExpiresAt    time.Time           `json:"expiresAtUtc"`
	StartedAt    time.Time           `json:"startedAtUtc"`
	Recording    bool                `json:"recording"`
	ProxyPolicy  *ProxyPolicy        `json:"-"`
	banner       SessionBanner

	// ── Estado do transporte WebRTC (indicador de conexão) ──────────────
	//
	// Existe para responder à pergunta do operador: "esta sessão está em WebRTC
	// ou em NATS?". Sem isto ele só descobriria olhando o tráfego de rede.
	//
	// O valor é PUBLICADO no canal .control e no evento "started", então o
	// console exibe um selo em tempo real — inclusive quando houve FALLBACK,
	// que é o caso em que o operador mais precisa saber (a sessão funciona, mas
	// não pelo caminho que ele configurou).
	WebRtcPolicy *WebRtcPolicy `json:"-"`

	// transportState é o estado corrente: nats | webrtc | webrtc-fallback.
	//
	// transportMu é PONTEIRO pelo mesmo motivo de controlSeqMu: Session é
	// copiada por valor em GetActiveSessions (snapshot para a UI/tray), e um
	// sync.RWMutex embutido faria `go vet` acusar "copies lock value" —
	// além de a cópia carregar um mutex já travado, que é um deadlock esperando
	// acontecer. Um ponteiro compartilha a proteção sem ser copiado.
	transportState string
	transportMu    *sync.RWMutex

	// transportReason explica POR QUE não está em WebRTC (ex.: "relayOnly sem
	// TURN", "ICE falhou: timeout"). Texto curto exibido no tooltip do selo.
	transportReason string
	// tray é o ícone da bandeja da sessão (aviso local + Desconectar). Também
	// serve de indicador do input lock — evita um segundo ícone.
	tray SessionTray

	// estado interno
	stopCh chan struct{}
	doneCh chan struct{}
	Meta   map[string]any `json:"-"` // metadados do payload original (shell, termCols, termRows, etc.)

	// liveness (ping/pong no canal .control)
	live            *sessionlive.Peer   // presenca do viewer e deadline deslizante
	runner          *sessionlive.Runner // loop de ping/avaliacao de ausencia
	ttl             time.Duration       // janela de renovacao concedida a cada sinal do viewer
	initialDeadline time.Time           // prazo original do start (fallback sem primeiro ping)
	maxDeadline     time.Time           // teto absoluto (startedAt + duracao maxima)
	controlSub      *nats.Subscription  // assinatura do canal .control (por sessao)
	controlSeq      uint64
	controlSeqMu    *sync.Mutex // ponteiro: Session e copiada em GetActiveSessions
}

// Manager gerencia o lifecycle de sessoes remotas no agent.
type Manager struct {
	mu             sync.RWMutex
	sessions       map[string]*Session       // key: sessionId
	screenSessions map[string]*SessionScreen // key: sessionId — referência às goroutines ativas
	// webrtcSessions guarda o estado de negociação WebRTC por sessão. Só existe
	// quando a política autorizou o WebRTC para aquela sessão.
	webrtcSessions map[string]*WebRtcSession
	// webrtcDataSinks mapeia sessionId → pontos de entrega do caminho de dados
	// (input/túnel/arquivos). As sessões vivem em goroutines com escopo local, então
	// este registro é como o data channel alcança o pipeline delas.
	webrtcDataSinks map[string]webrtcDataSink
	nc              *nats.Conn
	natsStream      *NatsStreamHandler

	// callbacks para notificar a UI/tray
	onSessionStarted func(sessionID, kind string)
	onSessionEnded   func(sessionID, reason string)

	// started indica se Startup foi chamado com sucesso.
	started bool

	// Consentimento (somente screen/all). Injetado pelo processo que roda a
	// sessão: worker (sessão interativa) ou UI standalone.
	consentPrompt   func(context.Context, ConsentRequest) ConsentDecision
	consentReporter func(context.Context, string, ConsentDecision) error
	// proxyAuditReporter reporta ao servidor cada destino tentado pelo proxy
	// (permitido ou barrado). Injetado de fora para evitar ciclo de import
	// (o pacote app ja importa remotesession) — mesmo padrao do consentReporter.
	proxyAuditReporter func(ctx context.Context, sessionID, host string, port int, allowed bool, reason, mode string) error
	interactiveUser    func() string
	newBanner          func(BannerOptions) (SessionBanner, error)
	newTray            func(TrayOptions) (SessionTray, error)
	// sessionStatus consulta o estado autoritativo da sessão no servidor
	// (usado no replay do worker para não repetir/ressuscitar consentimento).
	sessionStatus RemoteSessionStatusFetcher

	consentMu        sync.Mutex
	consentCancel    context.CancelFunc
	consentSessionID string
}

// NewManager cria um novo gerenciador de sessoes remotas.
func NewManager(nc *nats.Conn) *Manager {
	return &Manager{
		sessions:        make(map[string]*Session),
		screenSessions:  make(map[string]*SessionScreen),
		webrtcSessions:  make(map[string]*WebRtcSession),
		webrtcDataSinks: make(map[string]webrtcDataSink),
		nc:              nc,
	}
}

// SetNatsConn configura a conexão NATS e inicializa o NatsStreamHandler.
// Deve ser chamado após a conexão NATS ser estabelecida.
func (m *Manager) SetNatsConn(nc *nats.Conn, tenantID, siteID, agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nc = nc
	m.natsStream = NewNatsStreamHandler(nc, tenantID, siteID, agentID)
}

// SetCallbacks configura callbacks para notificar a UI/tray sobre mudancas de sessao.
func (m *Manager) SetCallbacks(onStarted func(sessionID, kind string), onEnded func(sessionID, reason string)) {
	m.onSessionStarted = onStarted
	m.onSessionEnded = onEnded
}

// SetConsentPrompt injeta o renderer do prompt de autorização (PSADT/nativo).
func (m *Manager) SetConsentPrompt(fn func(context.Context, ConsentRequest) ConsentDecision) {
	m.consentPrompt = fn
}

// SetConsentReporter injeta o reporte da decisão ao servidor (HTTP agent-auth).
func (m *Manager) SetConsentReporter(fn func(context.Context, string, ConsentDecision) error) {
	m.consentReporter = fn
}

// SetProxyAuditReporter injeta o reporte de destino do proxy ao servidor
// (HTTP agent-auth). Sem ele a auditoria de conexao do proxy fica inativa no
// agent — o servidor nao ve o destino, porque o trafego nao passa pela API.
func (m *Manager) SetProxyAuditReporter(fn func(ctx context.Context, sessionID, host string, port int, allowed bool, reason, mode string) error) {
	m.proxyAuditReporter = fn
}

// SetInteractiveUser injeta o detector de usuário interativo (WTS).
func (m *Manager) SetInteractiveUser(fn func() string) {
	m.interactiveUser = fn
}

// SetBannerFactory injeta o criador do banner local (Win32).
func (m *Manager) SetBannerFactory(fn func(BannerOptions) (SessionBanner, error)) {
	m.newBanner = fn
}

// SetTrayFactory injeta o criador do ícone da bandeja da sessão.
func (m *Manager) SetTrayFactory(fn func(TrayOptions) (SessionTray, error)) {
	m.newTray = fn
}

// respawnStatusQueryTimeout limita a consulta de status no replay do worker
// (o start está no caminho crítico; sem resposta, cai no prompt normal).
const respawnStatusQueryTimeout = 8 * time.Second

// queryRespawnSessionStatus consulta o status autoritativo da sessão.
func (m *Manager) queryRespawnSessionStatus(ctx context.Context, sessionID string) (RemoteSessionStatus, error) {
	queryCtx, cancel := context.WithTimeout(ctx, respawnStatusQueryTimeout)
	defer cancel()
	return m.sessionStatus(queryCtx, sessionID)
}

// SetSessionStatusFetcher injeta o consultor do estado da sessão no servidor
// (agent-auth). Usado no REPLAY do worker: sessão já ACTIVE não reexibe o prompt
// de consentimento; sessão negada/encerrada não inicia.
func (m *Manager) SetSessionStatusFetcher(fn RemoteSessionStatusFetcher) {
	m.sessionStatus = fn
}

// StopByUser encerra a sessão a pedido do usuário local (banner).
func (m *Manager) StopByUser(sessionID, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeSessionLocked(sessionID, reason)
}

// HandleCommand processa comandos de sessao remota recebidos via NATS.
// Retorna (ok, errorMessage).
func (m *Manager) HandleCommand(ctx context.Context, payload map[string]any) (bool, string) {
	action := toString(payload["action"])
	if action == "" {
		return false, "payload sem action"
	}

	switch action {
	case "start":
		return m.handleStart(ctx, payload)
	case "stop":
		return m.handleStop(ctx, payload)
	case "quality":
		return m.handleQuality(ctx, payload)
	case "bandwidth":
		return m.handleBandwidth(payload)
	case "recording_start":
		return m.handleRecordingStart(ctx, payload)
	case "recording_stop":
		return m.handleRecordingStop(ctx, payload)
	default:
		return false, fmt.Sprintf("acao desconhecida: %s", action)
	}
}

func (m *Manager) handleStart(ctx context.Context, payload map[string]any) (bool, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID := toString(payload["sessionId"])
	if sessionID == "" {
		return false, "payload sem sessionId"
	}

	kind := ParseRemoteSessionKind(payload["kind"])
	rights := ParseRemoteSessionRights(payload["rights"])
	transport := normalizeTransport(toString(payload["transport"]))

	// Política de WebRTC (bloco "webrtc" do payload). Fail-closed: um bloco
	// ausente ou malformado resulta em WebRTC desligado, e a sessão segue pelo
	// NATS — rejeitar o start inteiro por causa de uma otimização de transporte
	// deixaria o operador sem acesso.
	webRtcPolicy := ParseWebRtcPolicy(payload["webrtc"])

	quality := toString(payload["quality"])
	codec := toString(payload["codec"])
	natsSubject := toString(payload["natsSubject"])
	imageQuality := toInt(payload["imageQuality"], 70)
	maxFps := toInt(payload["maxFps"], 15)

	log.Printf("[remote-session] handleStart: sessionId=%s kind=%s rights=%d transport=%s quality=%s codec=%s imageQ=%d maxFps=%d natsSubject=%s\n",
		sessionID, kind, rights, transport, quality, codec, imageQuality, maxFps, natsSubject)

	// Sem stream NATS não há como iniciar a captura: recusa ANTES de pedir
	// autorização ao usuário (não faz sentido ele aprovar uma sessão que não
	// abriria). Mantém o comportamento anterior de não criar sessão fantasma.
	if m.natsStream == nil {
		log.Printf("[remote-session] handleStart: natsStream NAO configurado — rejeitando start sessionId=%s kind=%s\n",
			sessionID, kind)
		return false, "nats stream not ready"
	}

	// Valida o kind ANTES de registrar: um kind desconhecido criava sessão
	// fantasma (banner/tray/liveness ativos, nenhum stream de dados) e ainda
	// consumia a vaga do kind no mapa de sessões ("uma por kind"). Recusa o
	// start na fonte — nada é criado e o servidor recebe o erro.
	switch kind {
	case KindScreen, KindAll, KindTerminal, KindFiles, KindProcesses, KindProxy, KindRdp, KindRegistry:
	default:
		log.Printf("[remote-session] handleStart: kind não suportado %q sessionId=%s — rejeitando\n", kind, sessionID)
		return false, "kind não suportado: " + kind
	}

	// Decisão do transporte, DEPOIS da validação de kind (a política depende
	// dele) e ANTES de criar a sessão. O motivo da recusa fica registrado em vez
	// de o operador ver "conectando..." sem causa.
	useWebRtc, webRtcSkipReason := resolveWebRtcTransport(transport, kind, webRtcPolicy)
	if useWebRtc {
		log.Printf("[remote-session] handleStart: WebRTC AUTORIZADO sessionId=%s kind=%s stun=%v turn=%v relayOnly=%v fallback=%v\n",
			sessionID, kind, webRtcPolicy.HasStun(), webRtcPolicy.HasTurn(), webRtcPolicy.RelayOnly, webRtcPolicy.FallbackToNats)
	} else if transport == "webrtc" {
		log.Printf("[remote-session] handleStart: WebRTC recusado sessionId=%s kind=%s motivo=%q — seguindo em NATS\n",
			sessionID, kind, webRtcSkipReason)
	}

	if kind == KindProxy && rights.Has(RightsNoProxy) {
		log.Printf("[remote-session] handleStart: proxy bloqueado por rights (NoProxy) sessionId=%s\n", sessionID)
		return false, "proxy bloqueado por restricao da sessao (NoProxy)"
	}
	if kind == KindRdp && rights.Has(RightsNoRdp) {
		log.Printf("[remote-session] handleStart: rdp bloqueado por rights (NoRdp) sessionId=%s\n", sessionID)
		return false, "rdp bloqueado por restricao da sessao (NoRdp)"
	}
	if kind == KindRegistry && rights.Has(RightsNoRegistry) {
		log.Printf("[remote-session] handleStart: registro bloqueado por rights (NoRegistry) sessionId=%s\n", sessionID)
		return false, "registro bloqueado por restricao da sessao (NoRegistry)"
	}

	var proxyPolicy *ProxyPolicy
	if kind == KindProxy || kind == KindRdp {
		parsedPolicy := ParseProxyPolicy(payload, kind)
		proxyPolicy = &parsedPolicy
	}

	// Consentimento: desktop (screen/all), terminal, proxy e rdp (espelha
	// RemoteConsentPolicy.AppliesTo da API). Arquivos e processos seguem sem prompt.
	consentCfg := ParseConsentConfig(payload)
	consentKind := kind == KindScreen || kind == KindAll || kind == KindTerminal || kind == KindProxy || kind == KindRdp
	if consentCfg != nil && consentKind {
		skipConsent := false
		// REPLAY do worker (watchdog de crash/logoff): a sessão pode JÁ ter sido
		// autorizada (ou já ter sido negada/encerrada) no servidor. Consulta o
		// estado autoritativo para NÃO reexibir o prompt em sessão aprovada e NÃO
		// "ressuscitar" sessão negada (o prompt reaparecia no replay).
		if consentCfg.Mode == "prompt" && toBool(payload["respawn"]) && m.sessionStatus != nil {
			status, statusErr := m.queryRespawnSessionStatus(ctx, sessionID)
			switch {
			case statusErr != nil:
				log.Printf("[remote-session] respawn %s: consulta de status falhou (%v) — seguindo com prompt normal\n", sessionID, statusErr)
			case classifyRespawnSessionStatus(status.Status) == respawnConsentSkip:
				log.Printf("[remote-session] respawn %s: sessão já ACTIVE no servidor — consentimento já autorizado, sem novo prompt\n", sessionID)
				skipConsent = true
			case classifyRespawnSessionStatus(status.Status) == respawnConsentRefuse:
				log.Printf("[remote-session] respawn %s: sessão não está aguardando/ativa (status=%s) — start recusado sem prompt\n", sessionID, status.Status)
				return true, "respawn: sessão já encerrada no servidor (status=" + status.Status + ")"
			}
		}
		if !skipConsent {
			if allowed, reason := m.runConsentGate(ctx, sessionID, payload); !allowed {
				log.Printf("[remote-consent] start recusado sessionId=%s: %s\n", sessionID, reason)
				return true, reason
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Fecha sessao anterior do mesmo tipo ou mesmo sessionId (re-scan porque
	// closeSessionLocked solta/readquire m.mu temporariamente).
	for {
		var targetID string
		for id, s := range m.sessions {
			if s.Kind == kind || sameSessionID(id, sessionID) {
				targetID = id
				break
			}
		}
		if targetID == "" {
			break
		}
		log.Printf("[remote-session] handleStart: fechando sessao anterior %s (kind=%s)\n", targetID, kind)
		m.closeSessionLocked(targetID, "superseded")
	}

	now := time.Now().UTC()
	expiresAt, _ := time.Parse(time.RFC3339, toString(payload["expiresAtUtc"]))
	if expiresAt.IsZero() {
		expiresAt = now.Add(30 * time.Minute)
	}
	expiresAt = expiresAt.UTC()

	maxExpiresAt, _ := time.Parse(time.RFC3339, toString(payload["maxExpiresAtUtc"]))
	maxExpiresAt = maxExpiresAt.UTC()
	if maxExpiresAt.IsZero() {
		// Servidor antigo (sem contrato de liveness): o teto absoluto e o
		// proprio prazo do start — a sessao nao pode ser renovada alem dele.
		maxExpiresAt = expiresAt
	}
	renewalTTL := expiresAt.Sub(now)
	if renewalTTL <= 0 {
		renewalTTL = 30 * time.Minute
	}
	liveness := parseLivenessConfig(payload["liveness"])

	livePeer := sessionlive.NewPeer(sessionlive.Config{
		Interval:      time.Duration(liveness.PingIntervalSeconds) * time.Second,
		MissesAllowed: liveness.MissedPingsBeforeClose,
		InitialGrace:  time.Duration(liveness.InitialGraceSeconds) * time.Second,
		MaxDeadline:   maxExpiresAt,
		// Acesso remoto: viewers antigos nao enviam ping. Sem o primeiro sinal
		// NAO fechar por ausencia — a sessao cai no prazo original do start.
		// EXCEÇÃO: sessão com consentimento só existe em agent >= MinimumAgentVersion
		// e o viewer dessa mesma versão já fala ping/pong. Se ninguém conectar
		// dentro de InitialGrace, fecha (evita banner "suporte conectado" preso).
		CloseWithoutPeerSignal: consentCfg != nil && consentCfg.Required,
	}, now)

	session := &Session{
		ID:              sessionID,
		Kind:            kind,
		Rights:          rights,
		Transport:       transport,
		Quality:         quality,
		Codec:           codec,
		ImageQuality:    imageQuality,
		MaxFps:          maxFps,
		NatsSubject:     natsSubject,
		StartedAt:       now,
		ExpiresAt:       expiresAt,
		ProxyPolicy:     proxyPolicy,
		WebRtcPolicy:    &webRtcPolicy,
		stopCh:          make(chan struct{}),
		doneCh:          make(chan struct{}),
		Meta:            payload, // payload original (shell, termCols, termRows, etc.)
		live:            livePeer,
		ttl:             renewalTTL,
		initialDeadline: expiresAt,
		maxDeadline:     maxExpiresAt,
		controlSeqMu:    &sync.Mutex{},
		transportMu:     &sync.RWMutex{},
	}

	// Canal .control assinado para TODO kind: carrega a liveness do viewer
	// (ping/pong) e comandos de dominio (ex. keyframe da tela). Fail-fast: sem
	// assinatura a sessao nao sabe se o viewer esta vivo; melhor recusar o
	// start do que abrir uma sessao que se autodestroi.
	controlSub, cerr := m.natsStream.SubscribeToControl(sessionID, func(data []byte) {
		m.handleControlFrame(session, data)
	})
	if cerr != nil {
		log.Printf("[remote-session] handleStart: ERRO ao subscrever control sessionId=%s: %v\n", sessionID, cerr)
		// A falha aqui acontece DEPOIS do consentimento concedido/reportado: sem
		// evento, o servidor via uma sessão aceita que nunca existiu (o viewer
		// ficava preso no "conectando"). Publica erro + closed para o viewer e o
		// servidor encerrarem a sessão limpo.
		m.publishEvent(sessionID, "error", map[string]string{
			"scope": "control",
			"error": cerr.Error(),
		})
		m.publishEvent(sessionID, "closed", map[string]string{"reason": "subscribe-control-failed"})
		return false, "subscribe control: " + cerr.Error()
	}
	session.controlSub = controlSub

	// Estado inicial do transporte. Quando o WebRTC é autorizado mas ainda não
	// conectou, começamos em NATS com motivo "aguardando negociação WebRTC":
	// só promovemos para "webrtc" em handleWebRtcPeerState quando o peer
	// connection atingir "connected", evitando selo verde mentiroso.
	if useWebRtc {
		session.SetTransportState(TransportStateNats, "aguardando negociação WebRTC")
	} else {
		reason := webRtcSkipReason
		if reason == "" && transport == "webrtc" {
			reason = "transporte efetivo é NATS"
		}
		session.SetTransportState(TransportStateNats, reason)
	}

	m.sessions[sessionID] = session

	// Estado de negociação WebRTC: criado APENAS quando a política autorizou.
	// Só a partir daqui o agente aceita .webrtc.in para esta sessão — um viewer
	// adulterado que publique no canal antes da autorização não encontra
	// ninguém ouvindo.
	if useWebRtc {
		m.webrtcSessions[sessionID] = NewWebRtcSession(
			sessionID,
			webRtcPolicy,
			func(answerSDP string) error {
				gen := m.webRtcSessionFor(sessionID).Generation()
				frame, err := EncodeSignalFrame(SignalFrame{
					Kind:       SignalKindAnswer,
					SDP:        answerSDP,
					Generation: gen,
				})
				if err != nil {
					return err
				}
				return m.natsStream.PublishWebRtcOut(sessionID, frame)
			},
			func(candidate string) error {
				ws := m.webRtcSessionFor(sessionID)
				if ws == nil {
					return nil
				}
				stack := ws.MediaStack()
				if stack == nil {
					return nil
				}
				return stack.AddCandidate(candidate)
			},
			func(reason string) {
				// Fallback: a sessão CONTINUA, agora pelo NATS. O estado vai para
				// o indicador — é assim que o operador descobre que não está em
				// WebRTC apesar de ter configurado.
				m.markTransportFallback(sessionID, reason)
			},
			func(reason string) {
				// Sem fallback autorizado: encerra com motivo EXPLÍCITO. Nunca
				// deixar uma sessão pendurada numa tela preta silenciosa.
				log.Printf("[remote-session-webrtc] encerrando sessão por falha sem fallback: session=%s motivo=%q\n",
					sessionID, reason)
				m.closeSession(sessionID, "webrtc-failed: "+reason)
			},
		)

		// Handlers do caminho de DADOS: ligam os data channels ao pipeline que já
		// existe. O input do viewer, os bytes do túnel e os chunks de arquivo
		// entram pelos MESMOS handlers que o caminho NATS usa — não há um segundo
		// caminho de processamento para manter em sincronia.
		//
		// Registrado AGORA (antes de qualquer oferta) porque os handlers são
		// instalados no data channel no instante em que o peer connection nasce:
		// chegar depois significaria perder os primeiros frames.
		m.webrtcSessions[sessionID].SetDataHandlers(
			func(frame []byte) { m.handleWebRtcFrame(sessionID, frame) },
			func(input []byte) { m.handleWebRtcInput(sessionID, input) },
			func(data []byte) { m.handleWebRtcTunnel(sessionID, data) },
			func(data []byte) { m.handleWebRtcFiles(sessionID, data) },
			func(state string) { m.handleWebRtcPeerState(sessionID, state) },
		)
		m.webrtcSessions[sessionID].SetOnMediaOpen(func() {
			sink := m.dataSinkFor(sessionID)
			if sink.onMediaOpen != nil {
				sink.onMediaOpen()
			}
		})
		m.webrtcSessions[sessionID].SetRdpHandler(func(data []byte) {
			m.handleWebRtcRdp(sessionID, data)
		})
		// Canais adicionados depois (terminal e processos): registrados AQUI, antes de
		// qualquer oferta, pelo mesmo motivo do RDP — o handler é instalado no data
		// channel no instante em que o peer connection nasce.
		m.webrtcSessions[sessionID].SetTerminalHandler(func(data []byte) {
			m.handleWebRtcTerminal(sessionID, data)
		})
		m.webrtcSessions[sessionID].SetProcessesHandler(func(data []byte) {
			m.handleWebRtcProcesses(sessionID, data)
		})

		go m.runWebRtcSignaling(ctx, sessionID)
	}

	// Banner local (click-through) + ícone da bandeja: exibidos na sessão
	// interativa e excluídos da captura. A desconexão mora no ícone — o banner
	// não captura cliques (ver screen/session_banner_windows.go).
	//
	// KindRdp NÃO entra aqui: o banner "Sessão remota em andamento" é um aviso
	// para o usuário LOCAL de que a tela DELE está sendo vista. No acesso via
	// túnel RDP isso não se aplica — o RDP abre um LOGON SEPARADO no
	// TermService, sem espelhar o console de quem está na máquina. O banner ali
	// é ruído (aparecia sobre o próprio desktop remoto) e induz a uma leitura
	// errada de que o operador está vendo a sessão do usuário local.
	//
	// O CONSENTIMENTO continua valendo para RDP (ver consentKind em handleStart):
	// são controles distintos — o banner informa, o consentimento autoriza.
	if kind == KindScreen || kind == KindAll || kind == KindProxy {
		if bannerCfg := ParseBannerConfig(payload); bannerCfg != nil && bannerCfg.Enabled {
			monitorIndex := toInt(payload["monitorIndex"], 0)
			if m.newTray != nil {
				tray, err := m.newTray(TrayOptions{
					Operator:        bannerCfg.Operator,
					Text:            bannerCfg.Text,
					AllowDisconnect: bannerCfg.AllowDisconnect,
					OnDisconnect: func() {
						go m.StopByUser(sessionID, "banner-disconnect")
					},
				})
				if err != nil {
					log.Printf("[session-tray] não foi possível criar o ícone da bandeja: %v\n", err)
				} else {
					session.tray = tray
				}
			}
			if m.newBanner != nil {
				// A dica "Para encerrar, clique no ícone do agente na bandeja do
				// sistema" só faz sentido se o ícone realmente foi criado
				// (allowDisconnect controla o menu).
				banner, err := m.newBanner(BannerOptions{
					SessionID:       sessionID,
					Operator:        bannerCfg.Operator,
					Text:            bannerCfg.Text,
					BrandName:       bannerCfg.BrandName,
					AccentColor:     bannerCfg.AccentColor,
					AllowDisconnect: bannerCfg.AllowDisconnect && session.tray != nil,
					MonitorIndex:    monitorIndex,
				})
				if err != nil {
					log.Printf("[session-banner] não foi possível exibir o banner: %v\n", err)
				} else {
					session.banner = banner
				}
			}
		}
	}

	// Evento "started" já carrega o estado do transporte: o console exibe o selo
	// (WebRTC / NATS / fallback) sem precisar de uma segunda consulta.
	m.natsStream.PublishEvent(sessionID, "started", session)
	m.natsStream.PublishTransportInfo(sessionID, session.TransportInfo())

	// Republicação periódica do estado do transporte.
	//
	// O envio pontual acima NÃO basta: ele acontece alguns milissegundos depois
	// do start, enquanto o viewer ainda está assinando o .control. A mensagem
	// caía no vazio e o selo ficava preso no default ("NATS") mesmo com o peer
	// connection conectado. Um tick é o que torna o indicador auto-corretivo em
	// vez de dependente de uma janela de tempo.
	safego.Go(func() { m.runTransportInfoRepublisher(ctx, sessionID) }, func(line string) {
		fmt.Printf("[remote-session-transport] %s\n", line)
	})

	// Inicia o stream conforme o tipo (goroutine com safego)
	switch kind {
	case "screen", "all":
		safego.Go(func() {
			m.runScreenSession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-screen] %s\n", line)
		})
	case "terminal":
		safego.Go(func() {
			m.runTerminalSession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-term] %s\n", line)
		})
	case "files":
		safego.Go(func() {
			m.runFilesSession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-files] %s\n", line)
		})
	case "processes":
		safego.Go(func() {
			m.runProcessesSession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-processes] %s\n", line)
		})
	case "registry":
		safego.Go(func() {
			m.runRegistrySession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-registry] %s\n", line)
		})
	case "proxy":
		safego.Go(func() {
			m.runProxySession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-proxy] %s\n", line)
		})
	case "rdp":
		safego.Go(func() {
			m.runRdpSession(ctx, session)
		}, func(line string) {
			fmt.Printf("[remote-session-rdp] %s\n", line)
		})
	}

	// Loop de liveness: envia ping ao viewer e avalia o deadline deslizante
	// (renovado a cada sinal do viewer) com teto absoluto em maxDeadline.
	session.runner = sessionlive.NewRunner(livePeer, sessionlive.RunnerOptions{
		OnTick: func(context.Context) {
			m.tickLiveness(session)
		},
		OnPeerLost: func(reason string) {
			log.Printf("[remote-session] viewer ausente (%s): encerrando sessao %s\n", reason, sessionID)
			m.closeSession(sessionID, "viewer-timeout")
		},
		Logf: func(line string) {
			log.Printf("[remote-session-live] %s\n", line)
		},
	})
	safego.Go(func() {
		session.runner.Run(ctx)
	}, func(line string) {
		fmt.Printf("[remote-session-live] %s\n", line)
	})

	if m.onSessionStarted != nil {
		m.onSessionStarted(sessionID, kind)
	}

	return true, ""
}

func (m *Manager) handleStop(_ context.Context, payload map[string]any) (bool, string) {
	sessionID := toString(payload["sessionId"])
	if sessionID == "" {
		return false, "payload sem sessionId"
	}

	m.mu.Lock()
	resolvedID := m.findSessionIDLocked(sessionID)
	if resolvedID == "" {
		resolvedID = sessionID
	}
	closed := m.closeSessionLocked(resolvedID, "stopped-by-server")
	m.mu.Unlock()

	if !closed {
		// Pode ser um stop durante o prompt de consentimento (a sessão ainda não
		// foi registrada): cancela a espera e reporta a recusa.
		if m.cancelPendingConsent() {
			return true, "consentimento cancelado pelo servidor"
		}
		return false, "sessao nao encontrada"
	}
	return true, ""
}

// handleBandwidth aplica a POLÍTICA DE TETO DE BANDA vinda do servidor/viewer
// no canal .control (ação "bandwidth"). É o controle em RUNTIME do gate de
// captura — separado da qualidade, que apenas muda a compressão.
//
// Payload:
//
//	{ "action":"bandwidth", "sessionId":"...",
//	  "mode":"auto"|"hd"|"manual",
//	  "ceilingKbps": 8000,        // modo manual (0 = sem limite)
//	  "autoMinKbps": 1000, "autoMaxKbps": 30000, "autoStepKbps": 2000,
//	  "serverMaxKbps": 0 }        // teto absoluto do servidor (qualquer modo)
//
// Todos os campos numéricos são OPCIONAIS: o que não vier preserva o valor
// corrente, para o viewer poder trocar só o modo sem reenviar a política toda.
func (m *Manager) handleBandwidth(payload map[string]any) (bool, string) {
	sessionID := toString(payload["sessionId"])
	mode := toString(payload["mode"])
	if sessionID == "" {
		return false, "payload sem sessionId"
	}
	if mode == "" {
		return false, "payload sem mode"
	}
	switch BandwidthMode(mode) {
	case BandwidthAuto, BandwidthHD, BandwidthManual:
	default:
		return false, fmt.Sprintf("modo de banda invalido: %s", mode)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Valida que a sessão existe (a política só se aplica a sessão viva).
	s, ok := m.sessions[sessionID]
	if !ok {
		return false, "sessao nao encontrada"
	}

	// Campos opcionais: -1/ausente = preserva o corrente.
	autoMin := toFloat(payload["autoMinKbps"], -1)
	autoMax := toFloat(payload["autoMaxKbps"], -1)
	autoStep := toFloat(payload["autoStepKbps"], -1)
	serverMax := toFloat(payload["serverMaxKbps"], -1)
	ceiling := toFloat(payload["ceilingKbps"], -1)
	userAutoCap := toFloat(payload["userAutoCapKbps"], -1)

	bwCfg := BandwidthGateConfig{
		Mode:            BandwidthMode(mode),
		CeilingKbps:     ceiling,
		AutoMinKbps:     autoMin,
		AutoMaxKbps:     autoMax,
		AutoStepKbps:    autoStep,
		ServerMaxKbps:   serverMax,
		UserAutoCapKbps: int(userAutoCap),
	}

	// Persiste no registro da sessão para evitar corrida quando PUT /bandwidth
	// chega antes de runScreenSession registrar m.screenSessions[sessionID].
	if s.Meta == nil {
		s.Meta = make(map[string]any)
	}
	bwMap := map[string]any{"mode": mode}
	if ceiling >= 0 {
		bwMap["ceilingKbps"] = ceiling
	}
	if autoMin > 0 {
		bwMap["autoMinKbps"] = autoMin
	}
	if autoMax > 0 {
		bwMap["autoMaxKbps"] = autoMax
	}
	if autoStep > 0 {
		bwMap["autoStepKbps"] = autoStep
	}
	if serverMax >= 0 {
		bwMap["serverMaxKbps"] = serverMax
	}
	if userAutoCap >= 0 {
		bwMap["userAutoCapKbps"] = userAutoCap
	}
	s.Meta["bandwidth"] = bwMap

	screen, ok := m.screenSessions[sessionID]
	if !ok {
		// Sessão screen ainda inicializando (ou kind sem tela): política salva
		// em s.Meta["bandwidth"] para aplicação atômica no runScreenSession.
		return true, "politica de banda salva para aplicacao no inicio da tela"
	}

	screen.ConfigureBandwidth(bwCfg)

	snap := screen.BandwidthSnapshot()
	hardCap := 0
	if screen.bandwidthGate != nil {
		hardCap = screen.bandwidthGate.HardCapKbps()
	}
	log.Printf("[remote-session] bandwidth: sessionId=%s mode=%s tetoAutoLegadoKbps=%.0f tetoDuroKbps=%d",
		sessionID, mode, snap.CeilingKbps, hardCap)
	return true, ""
}

func (m *Manager) handleQuality(_ context.Context, payload map[string]any) (bool, string) {
	sessionID := toString(payload["sessionId"])
	quality := toString(payload["quality"])
	codec := toString(payload["codec"])
	imageQuality := payload["imageQuality"] // pode ser nil ou float64
	maxFpsVal := payload["maxFps"]          // pode ser nil ou float64
	autoMode := false
	if a, ok := payload["auto"].(bool); ok {
		autoMode = a
	}
	if sessionID == "" || quality == "" {
		return false, "payload sem sessionId ou quality"
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.sessions[sessionID]
	if !ok {
		return false, "sessao nao encontrada"
	}
	s.Quality = quality
	if codec != "" {
		s.Codec = codec
	}
	if s.Meta == nil {
		s.Meta = make(map[string]any)
	}
	s.Meta["auto"] = autoMode
	if autoMode {
		s.ImageQuality = 0
		if mf, ok := toFloat64(maxFpsVal); ok {
			s.MaxFps = int(mf)
		} else {
			s.MaxFps = 0
		}
	} else {
		if iq, ok := toFloat64(imageQuality); ok {
			s.ImageQuality = int(iq)
		} else {
			s.ImageQuality = 0
		}
		if mf, ok := toFloat64(maxFpsVal); ok {
			s.MaxFps = int(mf)
		} else {
			s.MaxFps = 0
		}
	}

	// Propaga mudanca para a sessao ativa (SessionScreen)
	if screen, ok := m.screenSessions[sessionID]; ok {
		// Define modo manual/auto ANTES de SetQuality para garantir que SetProfile
		// nunca sobrescreva a escada aprendida quando autoMode == true.
		screen.SetManualMode(!autoMode)
		screen.SetQuality(quality)
		if codec != "" {
			screen.SetCodec(codec)
		}
		if autoMode {
			screen.ResetAutoToProfile()
			screen.ClearMaxFps()
			if mf, ok := toFloat64(maxFpsVal); ok {
				screen.SetMaxFps(int(mf))
			}
		} else {
			if iq, ok := toFloat64(imageQuality); ok {
				screen.SetImageQuality(int(iq))
			} else {
				screen.ClearImageQuality()
			}
			if mf, ok := toFloat64(maxFpsVal); ok {
				screen.SetMaxFps(int(mf))
			} else {
				screen.ClearMaxFps()
			}
		}
		log.Printf("[remote-session] qualidade alterada: sessionId=%s quality=%s codec=%s imageQ=%d maxFps=%d auto=%v\n",
			sessionID, quality, codec, s.ImageQuality, s.MaxFps, autoMode)
	} else {
		log.Printf("[remote-session] qualidade pendente salva no registro (screen ainda iniciando): sessionId=%s quality=%s codec=%s imageQ=%d maxFps=%d auto=%v\n",
			sessionID, quality, codec, s.ImageQuality, s.MaxFps, autoMode)
	}

	m.publishEvent(sessionID, "quality_changed", map[string]string{
		"quality":      quality,
		"codec":        codec,
		"imageQuality": fmt.Sprintf("%d", s.ImageQuality),
		"maxFps":       fmt.Sprintf("%d", s.MaxFps),
	})

	return true, ""
}

// handleRecordingStart inicia o tap REAL de gravação da sessão de tela.
// M33: antes só setava o flag e emitia "recording_started" — nenhum frame era
// capturado (RecordingSource.Start() nunca era chamado).
func (m *Manager) handleRecordingStart(_ context.Context, payload map[string]any) (bool, string) {
	sessionID := toString(payload["sessionId"])
	if sessionID == "" {
		return false, "payload sem sessionId"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok {
		return false, "sessao nao encontrada"
	}
	s.Recording = true
	if ss, ok := m.screenSessions[sessionID]; ok && ss != nil && ss.recording != nil {
		ss.recording.Start()
	}
	m.publishEvent(sessionID, "recording_started", nil)
	return true, ""
}

func (m *Manager) handleRecordingStop(_ context.Context, payload map[string]any) (bool, string) {
	sessionID := toString(payload["sessionId"])
	if sessionID == "" {
		return false, "payload sem sessionId"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok {
		return false, "sessao nao encontrada"
	}
	s.Recording = false
	if ss, ok := m.screenSessions[sessionID]; ok && ss != nil && ss.recording != nil {
		ss.recording.Stop()
	}
	m.publishEvent(sessionID, "recording_stopped", nil)
	return true, ""
}

func (m *Manager) closeSessionLocked(sessionID, reason string) bool {
	s, ok := m.sessions[sessionID]
	if !ok {
		return false
	}
	// RequestClose (não Close): este método roda com m.mu preso e Close espera
	// até 2s pela thread da janela — uma janela travada segurava o mutex do
	// manager e bloqueava TODAS as sessões/comandos.
	if s.banner != nil {
		s.banner.RequestClose()
		s.banner = nil
	}
	if s.tray != nil {
		// Não zera o campo: runScreenSession pode ler session.tray na
		// inicialização (o campo só é escrito antes da goroutine começar).
		s.tray.RequestClose()
	}
	delete(m.sessions, sessionID)
	delete(m.screenSessions, sessionID) // limpa referencia da SessionScreen

	// Encerra o estado de negociação WebRTC: marca como fechado para que frames
	// tardios no .webrtc.in sejam descartados em vez de reabrir uma negociação
	// de uma sessão que já morreu.
	if ws := m.webrtcSessions[sessionID]; ws != nil {
		ws.Close()
		delete(m.webrtcSessions, sessionID)
	}
	delete(m.webrtcDataSinks, sessionID)

	select {
	case <-s.stopCh:
		// ja fechado
	default:
		close(s.stopCh)
	}

	// Para o loop de liveness antes de avisar o viewer (evita novo ping).
	if s.runner != nil {
		s.runner.Stop()
	}

	// Snapshot do estado que a publicação precisa: sendControl, Unsubscribe,
	// PublishEvent e onSessionEnded rodam FORA do m.mu — publicar no NATS com
	// o mutex do manager preso bloqueava TODAS as sessões/comandos atrás de
	// I/O de rede (e o callback onSessionEnded pode reentrar no manager).
	controlSub := s.controlSub
	hasStream := m.natsStream != nil
	onEnded := m.onSessionEnded

	m.mu.Unlock()
	defer m.mu.Lock()

	// Avisa o viewer pelo canal .control (motivo do encerramento), para que a
	// popup mostre o placeholder em vez de continuar tentando conectar.
	m.sendControl(s, ControlTypeClosed, map[string]any{"reason": strings.TrimSpace(reason)})

	if controlSub != nil {
		_ = controlSub.Unsubscribe()
	}

	if hasStream {
		m.natsStream.PublishEvent(sessionID, "closed", map[string]string{"reason": reason})
	} else {
		m.publishEventLegacy(sessionID, "closed", nil)
	}

	if onEnded != nil {
		onEnded(sessionID, reason)
	}
	return true
}

func (m *Manager) publishEventLegacy(sessionID, eventType string, data any) {
	if m.nc == nil || !m.nc.IsConnected() {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"sessionId": sessionID,
		"eventType": eventType,
		"data":      data,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
	// Fallback: publica no subject legacy; sera substituido quando natsStream configurado
	if pubErr := m.nc.Publish(fmt.Sprintf("agent.remote.session.%s.event", sessionID), payload); pubErr != nil {
		// A5 (auditoria 2026-10-21): entrega silenciada dificultava diagnosticar
		// sessões sem eventos no console.
		log.Printf("[remote-session] falha ao publicar evento %s da sessão %s: %v\n", eventType, sessionID, pubErr)
	}
}

func (m *Manager) publishEvent(sessionID, eventType string, data any) {
	if m.natsStream != nil {
		if pubErr := m.natsStream.PublishEvent(sessionID, eventType, data); pubErr != nil {
			log.Printf("[remote-session] falha no PublishEvent %s da sessão %s: %v\n", eventType, sessionID, pubErr)
		}
		return
	}
	m.publishEventLegacy(sessionID, eventType, data)
}

// livenessConfig espelha o bloco `liveness` do payload de start enviado pelo
// backend (RemoteAccessOptions). Defaults iguais aos do debug remoto.
type livenessConfig struct {
	PingIntervalSeconds    int
	MissedPingsBeforeClose int
	InitialGraceSeconds    int
}

func parseLivenessConfig(raw any) livenessConfig {
	cfg := livenessConfig{PingIntervalSeconds: 5, MissedPingsBeforeClose: 3, InitialGraceSeconds: 60}
	m, ok := raw.(map[string]any)
	if !ok {
		return cfg
	}
	if v := toInt(m["pingIntervalSeconds"], 0); v > 0 {
		cfg.PingIntervalSeconds = v
	}
	if v := toInt(m["missedPingsBeforeClose"], 0); v > 0 {
		cfg.MissedPingsBeforeClose = v
	}
	if v := toInt(m["initialGraceSeconds"], 0); v > 0 {
		cfg.InitialGraceSeconds = v
	}
	return cfg
}

// tickLiveness roda a cada intervalo do runner: envia ping, avalia o teto
// absoluto e renova o deadline quando o viewer ja provou estar vivo.
func (m *Manager) tickLiveness(session *Session) {
	if session == nil || session.live == nil {
		return
	}
	now := time.Now().UTC()

	m.sendControl(session, ControlTypePing, nil)

	if session.live.ExceededMaxDeadline(now) {
		log.Printf("[remote-session] teto de sessao atingido (max-duration): sessionId=%s\n", session.ID)
		m.closeSession(session.ID, "max-duration")
		return
	}

	// Sem o primeiro sinal do viewer (viewer antigo, sem ping): o prazo
	// original do start continua valendo — nao renovar no escuro.
	if !session.live.PeerSeen() {
		if now.After(session.initialDeadline) {
			log.Printf("[remote-session] prazo original expirado sem sinal do viewer: sessionId=%s\n", session.ID)
			m.closeSession(session.ID, "expired")
		}
		return
	}

	m.extendDeadline(session)
}

// extendDeadline renova o prazo da sessao enquanto o viewer estiver vivo,
// sem ultrapassar maxDeadline (teto absoluto).
func (m *Manager) extendDeadline(session *Session) {
	if session == nil || session.live == nil {
		return
	}
	next := session.live.Deadline(time.Now().UTC(), session.ttl)
	if next.IsZero() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[session.ID]; ok {
		session.ExpiresAt = next
	}
}

// closeSession adquire o lock do manager e encerra a sessao. Usado pelos
// callbacks que rodam fora do lock (runner de liveness).
func (m *Manager) closeSession(sessionID, reason string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closeSessionLocked(sessionID, reason)
}

// handleControlFrame processa um frame do canal .control da sessao.
// Valida sessionId, descarta o eco do proprio agente e trata ping/pong
// (liveness) e keyframe (tela).
func (m *Manager) handleControlFrame(session *Session, data []byte) {
	if session == nil {
		return
	}
	env, err := DecodeRemoteSessionControl(data)
	if err != nil {
		log.Printf("[remote-session] frame de controle descartado: %v\n", err)
		return
	}
	// Comparação tolerante a hífens: o subject NATS usa o GUID sem hífens e o
	// viewer pode mandar o GUID canônico (com hífens) no envelope tipado.
	if env.SessionID != "" && !sameSessionID(env.SessionID, session.ID) {
		return
	}
	if env.From == sessioncontrol.RoleAgent {
		return // eco do proprio agente
	}

	// Presenca: somente ping/pong do VIEWER contam. O servidor nao prova que
	// o navegador esta vivo.
	if session.live != nil && env.From == sessioncontrol.RoleViewer &&
		(env.Type == ControlTypePing || env.Type == ControlTypePong) {
		session.live.NotePeerSignal(time.Now().UTC())
		// LEASE do KVM lock: qualquer ping/pong do viewer renova o bloqueio. Se
		// o viewer sumir (aba fechada, rede, API), o lease expira e o agent
		// devolve teclado/mouse ao usuário da máquina remota sozinho.
		if lk := m.inputLockFor(session.ID); lk != nil {
			lk.Renew()
		}
	}

	switch env.Type {
	case ControlTypePing:
		m.sendControl(session, ControlTypePong, nil)
	case ControlTypeRttPing:
		if ts, ok := toFloat64(env.Payload["ts"]); ok {
			m.sendRttPong(session.ID, ts)
		}
	case ControlTypeKeyframe:
		if screenSession := m.screenSessionFor(session.ID); screenSession != nil {
			screenSession.RequestKeyFrame()
		}
	case ControlTypeInputLock:
		// Bloqueio/destrave + query de estado. Só o VIEWER pode comandar e só
		// sessões de TELA têm um gerenciador (terminal/arquivos ignoram).
		if env.From != sessioncontrol.RoleViewer {
			log.Printf("[remote-session] inputLock ignorado: papel %q nao pode comandar o bloqueio\n", env.From)
			break
		}
		lk := m.inputLockFor(session.ID)
		if lk == nil {
			log.Printf("[remote-session] inputLock ignorado: sessao %s sem sessao de tela ativa\n", session.ID)
			break
		}
		lk.HandleCommand(env.Payload)
	case ControlTypeWebRtcReady:
		// Handshake de prontidão: o viewer avisa que JÁ assinou .webrtc.out e criou
		// o peer. Só então o estado do transporte é reenviado — antes disso a
		// mensagem não teria destinatário e cairia no vazio (a corrida que prendia
		// o selo em "NATS"). Idempotente: reenviar o mesmo estado é inofensivo.
		if env.From != sessioncontrol.RoleViewer {
			log.Printf("[remote-session-webrtc] webrtcReady ignorado: papel %q nao e viewer\n", env.From)
			break
		}
		if m.webRtcSessionFor(session.ID) == nil {
			// Sessão sem WebRTC autorizado: nada a negociar, nada a anunciar.
			break
		}
		log.Printf("[remote-session-webrtc] viewer pronto: reenviando estado do transporte session=%s\n", session.ID)
		// Pelo publicador dedicado, e NÃO por sendControl: sendControl usa o codec
		// cru, que recusa o frame inteiro acima de 512 B sem degradar. Reenviar o
		// estado é o ponto do handshake — falhar aqui por causa de um motivo longo
		// anularia a correção da corrida exatamente no caminho de fallback.
		if m.natsStream != nil {
			_ = m.natsStream.PublishTransportInfo(session.ID, session.TransportInfo())
		}
	case ControlTypeViewerCapabilities:
		if env.From != sessioncontrol.RoleViewer {
			break
		}
		if ss := m.screenSessionFor(session.ID); ss != nil {
			var decoders []string
			if raw, ok := env.Payload["videoDecoders"].([]any); ok {
				for _, item := range raw {
					if s, ok := item.(string); ok {
						decoders = append(decoders, s)
					}
				}
			} else if rawStrs, ok := env.Payload["videoDecoders"].([]string); ok {
				decoders = rawStrs
			}
			ss.SetViewerCapabilities(decoders)
			if mv, ok := env.Payload["moveRects"].(bool); ok {
				ss.SetViewerMoveRects(mv)
			}
		}
	case ControlTypeViewport:
		if env.From != sessioncontrol.RoleViewer {
			break
		}
		if ss := m.screenSessionFor(session.ID); ss != nil {
			vw, okW := toFloat64(env.Payload["width"])
			vh, okH := toFloat64(env.Payload["height"])
			dpr := 1.0
			if d, okD := toFloat64(env.Payload["dpr"]); okD && d > 0 {
				dpr = d
			}
			scaleMode, _ := env.Payload["scaleMode"].(string)
			if okW && okH && vw > 0 && vh > 0 {
				ss.SetViewport(int(vw), int(vh), dpr, scaleMode)
			}
		}
	case ControlTypePong, ControlTypeClosed:
		// presenca ja registrada acima
	case ControlTypeVideoReady:
		// Prova POSITIVA de que o viewer decodificou o track RTP: para o
		// watchdog de egresso e mantém o vídeo ativo.
		if env.From != sessioncontrol.RoleViewer {
			break
		}
		if ss := m.screenSessionFor(session.ID); ss != nil {
			ss.NoteVideoReceived("video_ready")
		}
	case ControlTypeVideoSuspend:
		// Válvula de escape: o viewer provou que o track não decodifica. O
		// agent volta ao pipeline de frames IMEDIATAMENTE (sem derrubar a sessão).
		if env.From != sessioncontrol.RoleViewer {
			log.Printf("[remote-session] video_suspend ignorado: papel %q nao e viewer\n", env.From)
			break
		}
		if ss := m.screenSessionFor(session.ID); ss != nil {
			ss.SuspendVideo("pedido do viewer (video_suspend)")
		}
	case ControlTypeVideoResume:
		if env.From != sessioncontrol.RoleViewer {
			log.Printf("[remote-session] video_resume ignorado: papel %q nao e viewer\n", env.From)
			break
		}
		if ss := m.screenSessionFor(session.ID); ss != nil {
			ss.ResumeVideo()
		}
	}
}

// sendRttPong responde a {"type":"rtt-ping","ts":<num>} com {"type":"rtt-pong","ts":<num>}
// pelo DataChannel "control" (quando aberto) e pelo subject NATS .event, garantindo
// medição de RTT sem clock skew tanto em WebRTC quanto em NATS.
func (m *Manager) sendRttPong(sessionID string, ts float64) {
	raw, err := json.Marshal(map[string]any{
		"type": "rtt-pong",
		"ts":   ts,
	})
	if err != nil {
		return
	}
	if ws := m.webRtcSessionFor(sessionID); ws != nil {
		if stack := ws.MediaStack(); stack != nil && stack.IsConnected() {
			_ = stack.Send(WebRtcChannelControl, raw)
		}
	}
	if m.natsStream != nil {
		_ = m.natsStream.PublishRawEvent(sessionID, raw)
	}
}

// sameSessionID compara ids de sessão tolerando hífens e caixa.
func sameSessionID(a, b string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
	}
	return norm(a) == norm(b)
}

// screenSessionFor devolve a sessão de tela ativa (nil quando não há).
func (m *Manager) screenSessionFor(sessionID string) *SessionScreen {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.screenSessions[sessionID]
}

// inputLockFor devolve o gerenciador de bloqueio de entrada da sessão de tela
// (nil quando a sessão não é de tela ou o manager ainda não foi anexado).
func (m *Manager) inputLockFor(sessionID string) *InputLockManager {
	ss := m.screenSessionFor(sessionID)
	if ss == nil {
		return nil
	}
	return ss.InputLock()
}

// sendControl publica um frame de controle no subject .control da sessao.
func (m *Manager) sendControl(session *Session, typ string, payload map[string]any) {
	if session == nil || m.natsStream == nil {
		return
	}
	var seq uint64
	if session.controlSeqMu != nil {
		// O seq DEVE ser lido sob o mesmo mutex da incrementação: a leitura
		// fora do lock é uma data race real (detectada com -race) entre a
		// goroutine de liveness/watchdog e a que encerra a sessão.
		session.controlSeqMu.Lock()
		session.controlSeq++
		seq = session.controlSeq
		session.controlSeqMu.Unlock()
	} else {
		seq = session.controlSeq
	}

	env := sessioncontrol.NewEnvelope(sessioncontrol.RoleAgent, typ, session.ID, seq, payload)
	raw, err := encodeRemoteSessionControl(env)
	if err != nil {
		log.Printf("[remote-session] falha ao codificar controle: %v\n", err)
		return
	}
	if err := m.natsStream.PublishControl(session.ID, raw); err != nil && typ != ControlTypeClosed {
		log.Printf("[remote-session] falha ao publicar controle %s: %v\n", typ, err)
	}
}

// ── Stream runners (iniciados em goroutines pelo handleStart) ──

// applyBandwidthPolicy lê o bloco "bandwidth" do start (Meta) e configura o
// teto de banda da sessão de tela.
//
// Bloco esperado (todos os campos opcionais):
//
//	"bandwidth": { "mode":"auto|hd|manual", "ceilingKbps":8000,
//	               "autoMinKbps":1000, "autoMaxKbps":30000,
//	               "autoStepKbps":2000, "serverMaxKbps":0 }
//
// Ausente ou inválido: mantém o default do agent (modo hd, sem teto) e apenas
// registra no log — uma política malformada não pode derrubar a sessão.
func applyBandwidthPolicy(screenSession *SessionScreen, raw any) {
	if raw == nil {
		return // sem política: default do agent (sem teto)
	}
	block, ok := raw.(map[string]any)
	if !ok {
		log.Printf("[remote-session] bandwidth: bloco invalido (tipo %T) — usando default\n", raw)
		return
	}

	mode := strings.ToLower(strings.TrimSpace(toString(block["mode"])))
	switch BandwidthMode(mode) {
	case BandwidthAuto, BandwidthHD, BandwidthManual:
	default:
		log.Printf("[remote-session] bandwidth: modo %q invalido — usando default\n", mode)
		return
	}

	cfg := BandwidthGateConfig{
		Mode:            BandwidthMode(mode),
		CeilingKbps:     toFloat(block["ceilingKbps"], -1),
		AutoMinKbps:     toFloat(block["autoMinKbps"], -1),
		AutoMaxKbps:     toFloat(block["autoMaxKbps"], -1),
		AutoStepKbps:    toFloat(block["autoStepKbps"], -1),
		ServerMaxKbps:   toFloat(block["serverMaxKbps"], -1),
		UserAutoCapKbps: int(toFloat(block["userAutoCapKbps"], -1)),
	}
	screenSession.ConfigureBandwidth(cfg)

	snap := screenSession.BandwidthSnapshot()
	hardCap := 0
	if screenSession.bandwidthGate != nil {
		hardCap = screenSession.bandwidthGate.HardCapKbps()
	}
	log.Printf("[remote-session] bandwidth aplicado: mode=%s tetoAutoLegadoKbps=%.0f tetoDuroKbps=%d serverMax=%.0f userAutoCap=%d\n",
		snap.Mode, snap.CeilingKbps, hardCap, cfg.ServerMaxKbps, cfg.UserAutoCapKbps)
}

// attachAndConfigureScreenSession aplica atomicamente o snapshot de overrides
// pendentes (qualidade, codec, auto, bandwidth, tileMode, cursorSeparate) e
// registra screenSession em m.screenSessions sob um único m.mu.Lock(), evitando
// corrida de mapa em session.Meta e sobrescrita por comandos simultâneos.
func (m *Manager) attachAndConfigureScreenSession(session *Session, screenSession *SessionScreen) (tileMode, cursorSeparate bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	initQuality := session.Quality
	initCodec := session.Codec
	initImageQ := session.ImageQuality
	initMaxFps := session.MaxFps
	autoStart := true
	if a, ok := session.Meta["auto"].(bool); ok {
		autoStart = a
	}
	initBandwidth := session.Meta["bandwidth"]
	tileMode = true
	if tm, ok := session.Meta["tileMode"].(bool); ok {
		tileMode = tm
	}
	cursorSeparate = true
	if cs, ok := session.Meta["cursorSeparate"].(bool); ok {
		cursorSeparate = cs
	}

	screenSession.SetManualMode(!autoStart)
	screenSession.SetQuality(initQuality)
	screenSession.SetCodec(initCodec)
	if initImageQ > 0 && !autoStart {
		screenSession.SetImageQuality(initImageQ)
	} else if autoStart {
		screenSession.SetImageQualityAuto(SeedAutoImageQuality())
	}
	if initMaxFps > 0 {
		screenSession.SetMaxFps(initMaxFps)
	} else if initQuality == "unlimited" {
		screenSession.SetMaxFps(0)
	}
	screenSession.SetTileMode(tileMode)
	applyBandwidthPolicy(screenSession, initBandwidth)
	screenSession.SetCursorSeparate(cursorSeparate)

	// Só registra em m.screenSessions DEPOIS de concluir a configuração inicial
	// para que handleQuality/handleBandwidth concorrentes não sejam sobrescritos.
	m.screenSessions[session.ID] = screenSession
	return tileMode, cursorSeparate
}

func (m *Manager) runScreenSession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		log.Printf("[remote-session-screen] ERRO: natsStream nao configurado para sessao %s\n", session.ID)
		return
	}

	m.mu.RLock()
	logQuality := session.Quality
	logCodec := session.Codec
	monitorIndex := 0
	if idx, ok := session.Meta["monitorIndex"].(float64); ok && int(idx) >= 0 {
		monitorIndex = int(idx)
	}
	m.mu.RUnlock()

	log.Printf("[remote-session-screen] iniciando screen capturer para sessao %s (quality=%s codec=%s)\n",
		session.ID, logQuality, logCodec)

	// Pré-aquece o sampler de CPU fora de m.mu antes de semear o modo Auto.
	platform.WarmupCPUSampler(250 * time.Millisecond)

	screenSession, err := NewSessionScreenMonitor(session.ID, m.natsStream, monitorIndex)
	if err != nil {
		log.Printf("[remote-session-screen] ERRO ao criar SessionScreen: %v\n", err)
		m.publishEvent(session.ID, "error", map[string]string{"error": err.Error()})
		return
	}
	defer screenSession.Stop()

	log.Printf("[remote-session-screen] SessionScreen criado com sucesso para sessao %s\n", session.ID)

	// Publica a lista de monitores do agent para o viewer (seletor dinâmico).
	if mons, err := screen.GetMonitors(); err == nil && len(mons) > 0 {
		if pubErr := m.natsStream.PublishMonitors(session.ID, mons); pubErr != nil {
			log.Printf("[remote-session-screen] falha ao publicar monitors da sessao %s: %v\n", session.ID, pubErr)
		} else {
			log.Printf("[remote-session-screen] %d monitor(es) publicado(s) para sessao %s\n", len(mons), session.ID)
		}
	}

	tileMode, cursorSeparate := m.attachAndConfigureScreenSession(session, screenSession)
	defer func() {
		m.mu.Lock()
		delete(m.screenSessions, session.ID)
		m.mu.Unlock()
	}()
	log.Printf("[remote-session-screen] tile-mode=%v para sessao %s\n", tileMode, session.ID)
	log.Printf("[remote-session-screen] cursor-separate=%v para sessao %s\n", cursorSeparate, session.ID)

	// Subscreve input do viewer (mouse/teclado + netstats + frame_ack p/ adaptação)
	screenSession.inputCtrl.SetNetstatsHandler(func(fb NetworkFeedback) {
		screenSession.UpdateNetworkMetrics(fb)
	})
	screenSession.inputCtrl.SetFrameAckHandler(func(seq uint32) {
		screenSession.ObserveFrameAck(seq)
	})
	screenSession.inputCtrl.SetRttPingHandler(func(ts float64) {
		m.sendRttPong(session.ID, ts)
	})
	// Teclas especiais (Ctrl+Alt+Del, Win+L, Alt+Tab...): publica o resultado no
	// .event para feedback no viewer. Sem isso a SAS recusada pela política
	// SoftwareSASGeneration do Windows falharia em silêncio (o operador acharia
	// que a tela remota "ignorou" a combinação).
	screenSession.inputCtrl.SetSpecialKeyHandler(func(combo, method string, err error) {
		payload := map[string]any{"combo": combo, "method": method, "ok": err == nil}
		if err != nil {
			payload["error"] = err.Error()
		}
		m.publishEvent(session.ID, "special_key", payload)
	})
	inputSub, err := m.natsStream.SubscribeToInput(session.ID, func(data []byte) {
		screenSession.inputCtrl.HandleInput(data)
	})
	if err != nil {
		log.Printf("[remote-session-screen] ERRO ao subscrever input: %v", err)
	} else {
		defer inputSub.Unsubscribe()
	}

	// Sink do caminho WebRTC: o data channel de input entrega ao MESMO
	// InputController. Assim o KVM lock, a validação de direitos e o rate limiting
	// valem igual nos dois transportes — não há caminho privilegiado.
	//
	// Registrado SEMPRE (mesmo sem WebRTC autorizado): o custo é um struct, e
	// condicionar ao uso criaria um ponto de divergência entre o que a sessão
	// oferece e o que o indicador diz.
	m.RegisterWebRtcDataSink(session.ID, webrtcDataSink{
		onInput: func(data []byte) {
			screenSession.inputCtrl.HandleInput(data)
		},
		onMediaOpen: func() {
			screenSession.RequestKeyFrame()
		},
	})
	basePolicy := disabledWebRtcPolicy()
	if session.WebRtcPolicy != nil {
		basePolicy = *session.WebRtcPolicy
	}
	videoPolicy := ParseVideoPolicy(session.Meta["video"], basePolicy)
	screenSession.ConfigureVideoStream(videoPolicy)
	if vpRaw, ok := session.Meta["viewport"].(map[string]any); ok {
		vw, okW := toFloat64(vpRaw["width"])
		vh, okH := toFloat64(vpRaw["height"])
		dpr := 1.0
		if d, okD := toFloat64(vpRaw["dpr"]); okD && d > 0 {
			dpr = d
		}
		scaleMode, _ := vpRaw["scaleMode"].(string)
		if okW && okH && vw > 0 && vh > 0 {
			screenSession.SetViewport(int(vw), int(vh), dpr, scaleMode)
		}
	}
	screenSession.SetWebRtcSendFrame(func(data []byte) bool {
		ws := m.webRtcSessionFor(session.ID)
		if ws == nil {
			return false
		}
		stack := ws.MediaStack()
		if stack == nil || !stack.IsConnected() {
			return false
		}
		return stack.Send(WebRtcChannelMedia, data)
	})
	screenSession.SetWebRtcSendFrameNoSpill(func(data []byte) (bool, bool) {
		ws := m.webRtcSessionFor(session.ID)
		if ws == nil {
			return false, false
		}
		stack := ws.MediaStack()
		if stack == nil || !stack.IsConnected() {
			return false, false
		}
		return stack.SendMediaNoSpill(data)
	})
	screenSession.SetWebRtcJitterObserver(func(jitterMs float64) {
		ws := m.webRtcSessionFor(session.ID)
		if ws == nil {
			return
		}
		if stack := ws.MediaStack(); stack != nil {
			stack.UpdatePlayoutDelayForJitter(jitterMs)
		}
	})
	var lastCallbacksStack *WebRtcMediaStack
	screenSession.SetWebRtcSendVideo(
		func(codec videoenc.Codec, data []byte, dur time.Duration) bool {
			ws := m.webRtcSessionFor(session.ID)
			if ws == nil {
				return false
			}
			stack := ws.MediaStack()
			if stack == nil || !stack.IsConnected() || !stack.HasVideoTrack() {
				return false
			}
			if lastCallbacksStack != stack {
				// Só limpa a prova quando estamos TROCANDO de stack/track: na
				// primeira vez (nil → stack) não há prova velha a descartar, e um
				// video_ready que tenha chegado antes do 1º sample seria apagado.
				if lastCallbacksStack != nil {
					screenSession.ResetVideoProof()
				}
				lastCallbacksStack = stack
				stack.SetVideoCallbacks(func() { screenSession.RequestKeyFrameFromRTCP() }, screenSession.SetRTCPBitrateEstimate)
				// RTCP Receiver Report do browser = prova de que ele está RECEBENDO
				// o vídeo. É o que mantém o caminho RTP vivo no watchdog de egresso.
				stack.SetOnVideoRR(func() { screenSession.NoteVideoReceived("rtcp-rr") })
			}
			return stack.WriteVideoSample(media.Sample{Data: data, Duration: dur}) == nil
		},
		func() string {
			ws := m.webRtcSessionFor(session.ID)
			if ws == nil {
				return ""
			}
			stack := ws.MediaStack()
			if stack == nil || !stack.IsConnected() || !stack.HasVideoTrack() {
				return ""
			}
			return stack.NegotiatedVideoCodec()
		},
		// Bound: NEGOCIADO não basta. Sem bind o pion aceita a amostra e não
		// envia nada — o agent contava frame como enviado sem pacote sair.
		func() bool {
			ws := m.webRtcSessionFor(session.ID)
			if ws == nil {
				return false
			}
			stack := ws.MediaStack()
			if stack == nil || !stack.IsConnected() {
				return false
			}
			return stack.VideoBound()
		},
	)

	// ── KVM input lock (bloqueio de teclado/mouse do host remoto) ──
	// O estado autoritativo é publicado no .control; a liberação é garantida
	// por: (1) Close() no Stop desta sessão, (2) lease renovado pelos pings do
	// viewer com watchdog próprio, (3) saída do processo (thread pinada).
	lockMgr := NewInputLockManager(session.ID, func(state InputLockState) {
		m.sendControl(session, ControlTypeInputLockChanged, state.Payload())
	})
	screenSession.SetInputLock(lockMgr)
	// O ícone da bandeja da sessão também é o indicador do input lock: um único
	// ícone (sem duplicar quando o viewer bloqueia teclado/mouse).
	if session.tray != nil {
		lockMgr.setIndicator(session.tray)
	}
	// Estado inicial (destravado) para viewers que já estejam assinando; quem
	// conectar depois manda query e recebe a resposta pelo .control.
	lockMgr.PublishCurrent("session_start")

	// ── Anotações visuais na tela (overlay click-through) ──
	gx, gy, gw, gh := screenSession.Geometry()
	annoOverlay := screen.NewAnnotationOverlay(image.Rect(gx, gy, gx+gw, gy+gh))
	screenSession.SetAnnotationOverlay(annoOverlay)
	annoSub, annoErr := m.natsStream.SubscribeToAnnotate(session.ID, func(data []byte) {
		if err := annoOverlay.HandleCommand(data); err != nil {
			log.Printf("[remote-session-screen] comando .annotate ignorado: %v", err)
		}
	})
	if annoErr != nil {
		log.Printf("[remote-session-screen] ERRO ao subscrever annotate: %v", annoErr)
	} else {
		defer annoSub.Unsubscribe()
	}

	// O canal .control e assinado uma unica vez em handleStart (para todos os
	// kinds); o keyframe chega por handleControlFrame -> RequestKeyFrame().

	// ── Clipboard (somente texto, bidirecional) ──
	// viewer→agent: o viewer publica o texto em .clipboard.req; o agent aplica
	//   no clipboard do Windows (SetClipboardText) e injeta Ctrl+V para colar.
	// agent→viewer: um monitor detecta mudança no clipboard da máquina remota e
	//   publica em .clipboard; o viewer escreve no clipboard local do usuário.
	var clipboardMu sync.Mutex
	lastPublished := ""   // último texto publicado ao viewer (evita eco)
	lastSetByViewer := "" // último texto aplicado a partir do viewer (evita re-publicar)

	clipSub, clipErr := m.natsStream.SubscribeToClipboardReq(session.ID, func(text string, paste bool) {
		if err := screen.SetClipboardText(text); err != nil {
			log.Printf("[remote-session-screen] SetClipboardText falhou: %v", err)
			return
		}
		clipboardMu.Lock()
		lastSetByViewer = text
		lastPublished = text
		clipboardMu.Unlock()
		// paste=false: apenas set silencioso do clipboard remoto. O Ctrl+V
		// incondicional era digitado no app focado errado — agora a injeção
		// acontece somente com a flag explícita do operador.
		if !paste {
			return
		}
		// paste=true (explícito): injeta Ctrl+V para colar no app focado.
		_ = screen.InjectKeyDown(screen.VK_CONTROL)
		_ = screen.InjectKeyPress('V')
		_ = screen.InjectKeyUp(screen.VK_CONTROL)
	})
	if clipErr != nil {
		log.Printf("[remote-session-screen] ERRO ao subscrever clipboard.req: %v", clipErr)
	} else {
		defer clipSub.Unsubscribe()
	}

	// Monitor do clipboard da máquina remota (1s): publica ao viewer quando muda.
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				text, err := screen.GetClipboardText()
				if err != nil {
					continue
				}
				clipboardMu.Lock()
				if text != "" && text != lastPublished && text != lastSetByViewer {
					lastPublished = text
					clipboardMu.Unlock()
					if err := m.natsStream.PublishClipboard(session.ID, text); err != nil {
						log.Printf("[remote-session-screen] PublishClipboard falhou: %v", err)
					}
				} else {
					clipboardMu.Unlock()
				}
			case <-session.stopCh:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	// Context que encerra quando stopCh fecha ou expires
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	fps := screenSession.quality.Current().EffectiveFps()
	// 0 = sem limite (o loop de captura respeita: curFps 0 = sem throttle)
	log.Printf("[remote-session-screen] iniciando loop de captura (fps=%d) para sessao %s\n", fps, session.ID)
	if err := screenSession.Start(ctx, fps); err != nil {
		log.Printf("[remote-session-screen] loop de captura encerrado com erro: %v\n", err)
		m.publishEvent(session.ID, "error", map[string]string{"error": err.Error()})
	} else {
		log.Printf("[remote-session-screen] loop de captura encerrado normalmente para sessao %s\n", session.ID)
	}
}

func (m *Manager) runTerminalSession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		log.Printf("[remote-session-term] ERRO: natsStream nao configurado para sessao %s\n", session.ID)
		return
	}

	// Shell padrao: powershell
	defaultShell := terminal.ShellPowerShell
	if sk, ok := sessionMetaString(session, "shell"); ok && sk != "" {
		// A14: campo shell vem do servidor sem validação — restringe aos
		// ShellKind conhecidos e a distros WSL no charset permitido antes
		// de chegar ao CreateProcessW (via ConPTY).
		defaultShell = terminal.ValidateSessionShellKind(sk)
	}

	cols := sessionMetaInt(session, "termCols", 120)
	rows := sessionMetaInt(session, "termRows", 40)

	// Run-as do terminal (Meta "runAs": "user"|"admin"|"system"|"custom"). Default: user.
	runAs := terminal.RunAsUser
	if raw, ok := sessionMetaString(session, "runAs"); ok {
		if !terminal.ValidRunAs(raw) {
			log.Printf("[remote-session-term] runAs invalido %q do servidor — usando default (user)", raw)
		} else {
			runAs = terminal.ParseRunAs(raw)
		}
	}

	var customCreds *terminal.RunAsCredentials
	if runAs == terminal.RunAsCustom {
		username, _ := sessionMetaString(session, "runAsUsername")
		domain, _ := sessionMetaString(session, "runAsDomain")
		password, _ := sessionMetaString(session, "runAsPassword")
		elevate := true
		if ev, ok := session.Meta["runAsElevate"].(bool); ok {
			elevate = ev
		}
		// Remove imediatamente a senha do mapa de metadados da sessão.
		delete(session.Meta, "runAsPassword")
		customCreds = &terminal.RunAsCredentials{
			Username: username,
			Domain:   domain,
			Password: password,
			Elevate:  elevate,
		}
	}

	log.Printf("[remote-session-term] iniciando console para sessao %s (shell=%s cols=%d rows=%d runas=%s)\n",
		session.ID, defaultShell, cols, rows, string(runAs))

	// Fase visível para o viewer ANTES de criar o shell: a escada de backend
	// pode levar ~1,5 s em máquinas com AV. Sem este evento a UI mostra apenas
	// "Conectando…" sem explicar o que está acontecendo.
	m.publishEvent(session.ID, "terminal_preparing", map[string]any{
		"shell": string(defaultShell),
		"cols":  cols,
		"rows":  rows,
		"runAs": string(runAs),
	})

	// Tempo até o ready, publicado no term.ready e logado para diagnóstico.
	startedAt := session.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}

	sessTerm := NewSessionTerminal(session.ID, m.natsStream, session.Recording)

	// ── Caminho de dados WebRTC do terminal ──
	//
	// SAÍDA: o data channel é o caminho preferido; o NATS continua sendo o
	// fallback por mensagem (o próprio publishOut decide). O NATS NUNCA é
	// desligado — é o que garante que o terminal não quebra se o peer cair.
	sendTerminal := m.webRtcSendOn(session.ID, WebRtcChannelTerminal)
	sessTerm.SetWebRtcSend(func(payload string) bool { return sendTerminal([]byte(payload)) })

	// ENTRADA: entrega ao MESMO handler do .term.in (rate limit, versão de
	// protocolo e replay valem igual). Um data channel não é caminho privilegiado.
	m.RegisterWebRtcDataSink(session.ID, webrtcDataSink{
		onTerminal: func(data []byte) {
			if !sessTerm.DeliverInput(data) {
				log.Printf("[remote-session-term] entrada WebRTC descartada (handler ainda nao pronto): session=%s", session.ID)
			}
		},
	})

	// Quando o console (shell) encerra, fecha a sessão para liberar recursos
	// e notificar o viewer (não deixa sessão "morta" ativa).
	sessTerm.SetOnExit(func(reason string) {
		log.Printf("[remote-session-term] console encerrado (sessao %s): %s", session.ID, reason)
		m.mu.Lock()
		m.closeSessionLocked(session.ID, "terminal-exit")
		m.mu.Unlock()
	})

	// Lista de shells em PARALELO com a criação do console: AvailableShellKinds
	// consulta o wsl.exe (com timeout de 1,5 s). A lista é só UX — o ready não
	// pode esperar por ela.
	shellsCh := make(chan []string, 1)
	go func() { shellsCh <- terminal.AvailableShellKinds() }()

	// Console único — cria o terminal (subjects fixos term.out / term.in)
	console, err := sessTerm.StartRunAsOpts(ctx, defaultShell, cols, rows, runAs, customCreds)
	if customCreds != nil {
		customCreds.Password = ""
		customCreds = nil
	}
	if err != nil {
		log.Printf("[remote-session-term] ERRO ao iniciar console (conptyDisponivel=%v): %v",
			terminal.IsConPTYAvailable(), err)
		// A falha de start era INVISIVEL: o evento ia para .event (sem nenhum
		// assinante no viewer) e a sessao continuava "ativa" — o operador via
		// um terminal vazio sem mensagem. Agora o erro vai no .term.out (que o
		// viewer assina) e a sessao e encerrada, disparando o evento closed do
		// canal .control para a liveness parar de tentar reconectar.
		sessTerm.PublishError("terminal_start_failed", err.Error())
		m.publishEvent(session.ID, "error", map[string]string{"scope": "terminal", "error": err.Error()})
		m.mu.Lock()
		m.closeSessionLocked(session.ID, "terminal-start-failed")
		m.mu.Unlock()
		return
	}

	// Notificar viewer com shells disponiveis e console pronto.
	// A lista vem do pacote terminal (powershell/cmd + zsh quando instalado +
	// wsl:<distro>): antes era hardcoded e o zsh nunca aparecia no term.ready.
	// Espera no máximo 300 ms; se o wsl.exe estiver lento, publica o fallback e
	// o seletor continua funcional (a lista é apenas UX).
	availableShells := []string{string(terminal.ShellPowerShell), string(terminal.ShellCmd)}
	select {
	case reported := <-shellsCh:
		if len(reported) > 0 {
			availableShells = reported
		}
	case <-time.After(300 * time.Millisecond):
		log.Printf("[remote-session-term] lista de shells não chegou em 300ms — publicando fallback %v", availableShells)
	}

	// Dimensoes EFETIVAS do console: Start aplica clamp, entao o valor pedido
	// pelo servidor pode nao ser o que o ConPTY/console recebeu.
	// T5: alem dos campos atuais, o ready carrega shellKind/shellPath reais e
	// as capacidades (aditivas — consumidores antigos ignoram campos extras).
	backend := "none"
	shellKind := string(defaultShell)
	if console.Shell != nil {
		backend = terminal.ShellBackendName(console.Shell)
		shellKind = string(console.Shell.ShellKind())
	}
	_, shellPath := terminal.ResolveShell(defaultShell)
	// cwd EFETIVO da sessão: reportado pelo shell (OSC 633) quando o 1º prompt
	// já chegou; senão heurístico/processo. A integração é injetada no Start e
	// pode reportar depois — o subject .term.cwd cobre as mudanças seguintes.
	cwd := sessTerm.CurrentCwd()
	// Identidade EFETIVA do console (fallback do runAs resolvido no Start).
	effRunAs := sessTerm.runAsEffective
	if effRunAs == "" {
		effRunAs = terminal.EffectiveRunAs(runAs)
	}
	ready := buildTermReadyPayload(availableShells, console.ID, console.Cols, console.Rows, shellKind, shellPath, backend, cwd, effRunAs)
	ready["elevated"] = sessTerm.runAsInfo.Elevated
	if sessTerm.runAsInfo.Identity != "" {
		ready["identity"] = sessTerm.runAsInfo.Identity
	}
	if sessTerm.runAsInfo.Warning != "" {
		ready["runAsWarning"] = sessTerm.runAsInfo.Warning
	}
	startupMs := time.Since(startedAt).Milliseconds()
	ready["startupMs"] = startupMs
	if err := m.natsStream.PublishTermReady(session.ID, ready); err != nil {
		sessTerm.notePublishError()
	}
	// Guarda o payload para republicar no handshake (hello) e em cada resize.
	readyPayload, _ := json.Marshal(ready)
	sessTerm.SetReadyPayload(readyPayload)
	// T3: frame de gravacao kind=ready.
	sessTerm.RecordReady(backend, shellKind, console.Cols, console.Rows)
	log.Printf("[remote-session-term] console pronto para sessao %s (consoleId=%s, shells=%v backend=%s startup_ms=%d)\n",
		session.ID, console.ID, availableShells, backend, startupMs)
	log.Printf("[remote-session-timing] session=%s shell=%s backend=%s startup_ms=%d",
		session.ID, shellKind, backend, startupMs)

	// ── Upgrade automático legacy → ConPTY ──
	// Quando a abertura caiu no fallback legacy (bloqueio de AV mata os filhos
	// do ConPTY na rajada inicial), tenta ConPTY em background periodicamente:
	// spawns ÚNICOS (sem rajada) a cada 60s não reativam o bloqueio; se um
	// sobreviver, o console é substituído na MESMA sessão (hot-swap atômico
	// do StartRunAs) e o operador recupera VT completo sem reabrir.
	if backend == "legacy" && runAs != terminal.RunAsCustom {
		go func() {
			// 2026-10-27 (2ª rodada): primeira tentativa em 3s (era 15s) — o
			// bloqueio do AV/EDR é INTERMITENTE (rajadas) e um spawn ÚNICO não
			// reativa o bloqueio comportamental; com isso o operador passa no
			// modo compatibilidade ~3s em vez de ~15s. Depois mantém 60s.
			// Máximo de 5 tentativas (era 10): rajada longa de spawns reativa
			// o bloqueio comportamental do AV sem ganho.
			const (
				firstUpgradeDelay  = 3 * time.Second
				upgradeInterval    = 60 * time.Second
				maxUpgradeAttempts = 5
			)
			timer := time.NewTimer(firstUpgradeDelay)
			defer timer.Stop()
			for attempt := 1; attempt <= maxUpgradeAttempts; attempt++ {
				select {
				case <-session.stopCh:
					return
				case <-ctx.Done():
					return
				case <-timer.C:
				}
				if attempt < maxUpgradeAttempts {
					timer.Reset(upgradeInterval)
				}
				// Força backend ConPTY (sem fallback para legacy na escada):
				// o worker é um processo dedicado a esta sessão.
				os.Setenv("DISCOVERY_TERM_BACKEND", "conpty")
				_, uerr := sessTerm.StartRunAs(ctx, defaultShell, console.Cols, console.Rows, runAs)
				os.Unsetenv("DISCOVERY_TERM_BACKEND")
				if uerr == nil {
					log.Printf("[remote-session-term] upgrade legacy→ConPTY concluído (tentativa %d) — VT completo restaurado", attempt)
					return
				}
				log.Printf("[remote-session-term] upgrade legacy→ConPTY falhou (tentativa %d/%d): %v", attempt, maxUpgradeAttempts, uerr)
			}
		}()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	<-ctx.Done()
	sessTerm.Stop()
}

// sessionMetaString extrai string de session.meta (via payload original).
// Como Session nao tem campo meta, usamos valores default.
func sessionMetaString(session *Session, key string) (string, bool) {
	if session.Meta == nil {
		return "", false
	}
	v, ok := session.Meta[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func sessionMetaInt(session *Session, key string, defaultVal int) int {
	if session.Meta == nil {
		return defaultVal
	}
	v, ok := session.Meta[key]
	if !ok {
		return defaultVal
	}
	switch val := v.(type) {
	case float64:
		return int(val)
	case int:
		return val
	case int64:
		return int(val)
	default:
		return defaultVal
	}
}

func (m *Manager) runFilesSession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		return
	}
	closeReason := "files-ended"
	defer func() {
		m.closeSession(session.ID, closeReason)
	}()

	// Raiz padrão: C:\ (Windows). Pode ser sobrescrita via payload Meta["rootPath"].
	rootPath := "C:\\"
	if rp, ok := sessionMetaString(session, "rootPath"); ok && rp != "" {
		rootPath = rp
	}

	sf := NewSessionFiles(session.ID, m.natsStream, rootPath)
	sf.SetWebRtcSend(func(data []byte) bool {
		ws := m.webRtcSessionFor(session.ID)
		if ws == nil {
			return false
		}
		stack := ws.MediaStack()
		if stack == nil || !stack.IsConnected() {
			return false
		}
		return stack.Send(WebRtcChannelFiles, data)
	})
	m.RegisterWebRtcDataSink(session.ID, webrtcDataSink{
		onFiles: sf.HandleWebRtcRequest,
	})
	log.Printf("[remote-session-files] sessão de arquivos iniciada para %s (root=%s)", session.ID, rootPath)

	// Context que encerra quando stopCh fecha (sessão encerrada/expirou)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	if err := sf.Start(ctx); err != nil {
		log.Printf("[remote-session-files] sessão encerrada: %v", err)
	} else {
		log.Printf("[remote-session-files] sessão encerrada normalmente para %s", session.ID)
	}
}

func (m *Manager) runProxySession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		return
	}

	closeReason := "proxy-ended"
	defer func() {
		m.closeSession(session.ID, closeReason)
	}()

	if session.Rights.Has(RightsNoProxy) {
		closeReason = "rights-denied"
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "proxy",
			"error": "proxy bloqueado por restricao da sessao (NoProxy)",
		})
		return
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-runCtx.Done():
		}
	}()

	policy := ParseProxyPolicy(session.Meta, KindProxy)
	if session.ProxyPolicy != nil {
		policy = *session.ProxyPolicy
	}

	allowlist, err := BuildProxyAllowlist(policy, KindProxy, 0)
	if err != nil {
		closeReason = "policy-invalid"
		log.Printf("[remote-session-proxy] politica invalida para sessao %s: %v", session.ID, err)
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "proxy",
			"error": err.Error(),
		})
		return
	}

	// Auditoria de destino: o trafego do proxy nao passa pela API, entao o
	// destino (e o bloqueio) so chegam ao servidor se o agent reportar.
	// Best-effort: a goroutine isola latencia/falha de rede do caminho da
	// requisicao, para que auditar nunca atrase a navegacao do operador.
	sessionID := session.ID
	httpProxy := netproxy.NewProxyWithConfig(allowlist, netproxy.ProxyConfig{
		MaxResponseBytes:      policy.MaxResponseBytes,
		NatsMaxPayloadBytes:   m.natsStream.EffectiveMaxPayloadBytes(),
		InsecureTLSSkipVerify: policy.InsecureSkipVerify,
		Audit: func(host string, port int, allowed bool, reason, mode string) {
			reporter := m.proxyAuditReporter
			if reporter == nil {
				return
			}
			safego.Go(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := reporter(ctx, sessionID, host, port, allowed, reason, mode); err != nil {
					log.Printf("[remote-session-proxy] auditoria de destino %s:%d falhou: %v", host, port, err)
				}
			}, nil)
		},
	})
	defer httpProxy.Close()

	tunnel := NewSessionTunnel(m.natsStream, TunnelConfig{
		SessionID: session.ID,
		Mode:      KindProxy,
		Allowlist: allowlist,
	})
	defer tunnel.Close()

	proxySub, err := m.natsStream.SubscribeToProxyReqStream(session.ID, func(reqData []byte, emit func([]byte) error) {
		_ = httpProxy.HandleRequestStream(runCtx, reqData, emit)
	})
	if err != nil {
		closeReason = "subscribe-proxy-failed"
		log.Printf("[remote-session-proxy] ERRO ao subscrever proxy.req sessao %s: %v", session.ID, err)
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "proxy",
			"error": err.Error(),
		})
		return
	}
	defer proxySub.Unsubscribe()

	if err := tunnel.Subscribe(runCtx); err != nil {
		closeReason = "subscribe-tunnel-failed"
		log.Printf("[remote-session-proxy] ERRO ao subscrever tunnel.in sessao %s: %v", session.ID, err)
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "tunnel",
			"error": err.Error(),
		})
		return
	}

	_ = m.natsStream.PublishProxyReady(session.ID, map[string]any{
		"status":           "ready",
		"mode":             KindProxy,
		"http":             true,
		"ws":               true,
		"tunnel":           true,
		"protocolVersion":  1,
		"allowLoopback":    policy.AllowLoopback,
		"maxResponseBytes": policy.MaxResponseBytes,
	})

	_ = tunnel.Run(runCtx)
}

func (m *Manager) runRdpSession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		return
	}

	closeReason := "rdp-ended"
	defer func() {
		m.closeSession(session.ID, closeReason)
	}()

	if session.Rights.Has(RightsNoRdp) {
		closeReason = "rights-denied"
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "rdp",
			"error": "rdp bloqueado por restricao da sessao (NoRdp)",
		})
		return
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-runCtx.Done():
		}
	}()

	policy := ParseProxyPolicy(session.Meta, KindRdp)
	if session.ProxyPolicy != nil {
		policy = *session.ProxyPolicy
	}

	rdpStatus := CheckRDPPreflight(runCtx)
	effPort := policy.RdpPort
	if effPort <= 0 {
		effPort = rdpStatus.Port
	}
	effPort = normalizeRDPPort(effPort)

	allowlist, err := BuildProxyAllowlist(policy, KindRdp, effPort)
	if err != nil {
		closeReason = "policy-invalid"
		log.Printf("[remote-session-rdp] politica invalida para sessao %s: %v", session.ID, err)
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "rdp",
			"error": err.Error(),
		})
		return
	}

	tunnel := NewSessionTunnel(m.natsStream, TunnelConfig{
		SessionID: session.ID,
		Mode:      KindRdp,
		Allowlist: allowlist,
		RDPPort:   effPort,
	})
	// O tunel legado continua atendendo o mstsc via --rdp-tunnel (transporte
	// binario multiplexado em .tunnel.in/.tunnel.out).
	defer tunnel.Close()

	if err := tunnel.Subscribe(runCtx); err != nil {
		closeReason = "subscribe-tunnel-failed"
		log.Printf("[remote-session-rdp] ERRO ao subscrever tunnel.in sessao %s: %v", session.ID, err)
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "rdp",
			"error": err.Error(),
		})
		return
	}

	// ── ORDEM CRÍTICA (corrige perda do RDCleanPath Request) ────────────────
	//
	// O .proxy.ready diz ao site "pode conectar". O site então abre o WebSocket,
	// e o IronRDP publica o RDCleanPath Request em .rdp.cleanpath.in.
	//
	// Se publicarmos .proxy.ready ANTES de o worker assinar .rdp.cleanpath.in,
	// existe uma janela (medida em ~78 ms no log de produção) em que o Request
	// chega ao NATS SEM ASSINANTE. O NATS não retém mensagens: o Request é
	// descartado, e o agent espera 15 s em vão ("timeout aguardando request").
	//
	// Por isso o transporte RDCleanPath é criado AGORA, de forma síncrona, e só
	// depois publicamos ready. A execução da sessão continua em goroutine.
	rdpTransport, rdpErr := m.subscribeRdpCleanPath(session.ID)
	if rdpErr != nil {
		closeReason = "subscribe-cleanpath-failed"
		log.Printf("[remote-session-rdp] ERRO ao assinar rdp.cleanpath.in sessao %s: %v", session.ID, rdpErr)
		m.publishEvent(session.ID, "error", map[string]string{
			"scope": "rdp",
			"error": rdpErr.Error(),
		})
		return
	}
	rdpTransport.SetWebRtcSend(func(data []byte) bool {
		ws := m.webRtcSessionFor(session.ID)
		if ws == nil {
			return false
		}
		stack := ws.MediaStack()
		if stack == nil || !stack.IsConnected() {
			return false
		}
		return stack.Send(WebRtcChannelRdp, data)
	})
	m.RegisterWebRtcDataSink(session.ID, webrtcDataSink{
		onRdp: rdpTransport.Deliver,
	})

	_ = m.natsStream.PublishProxyReady(session.ID, map[string]any{
		"status":          "ready",
		"mode":            KindRdp,
		"tunnel":          true,
		"protocolVersion": 1,
		"rdpHost":         "127.0.0.1",
		"rdpPort":         effPort,
		"rdpStatus":       rdpStatus,
	})

	// WebRDP no navegador (IronRDP WASM) via RDCleanPath, em subjects DEDICADOS
	// (.rdp.cleanpath.in/.out). Roda em paralelo ao tunel legado porque os
	// canais sao disjuntos: mixar no mesmo subject faria o RemoteProxy e o
	// RemoteRdp interpretarem os bytes um do outro.
	rdpCtx, rdpCancel := context.WithCancel(runCtx)
	defer rdpCancel()
	go m.runRdpCleanPath(rdpCtx, session, effPort, rdpStatus, rdpTransport)

	_ = tunnel.Run(runCtx)
}

// subscribeRdpCleanPath cria o transporte e ASSINA .rdp.cleanpath.in de forma
// SÍNCRONA, devolvendo apenas quando a inscrição está registrada no servidor.
//
// Precisa ser síncrono: o chamador só publica .proxy.ready (que libera o viewer
// a conectar) DEPOIS desta função retornar. Caso contrário o Request pode ser
// publicado antes de existir assinante e ser descartado pelo NATS.
func (m *Manager) subscribeRdpCleanPath(sessionID string) (*rdcleanpath.NatsTransport, error) {
	if m.natsStream == nil {
		return nil, fmt.Errorf("nats stream indisponivel")
	}
	return rdcleanpath.NewNatsTransport(
		sessionID,
		m.natsStream, // implementa PublishRdpCleanpathOut
		func(id string, handler func(data []byte)) (func(), error) {
			sub, subErr := m.natsStream.SubscribeToRdpCleanpathIn(id, handler)
			if subErr != nil {
				return nil, subErr
			}
			return func() { _ = sub.Unsubscribe() }, nil
		},
	)
}

// runRdpCleanPath atende o WebRDP do navegador (RDCleanPath) para uma sessao RDP.
//
// O RDCleanPath tem handshake e depois relay puro, entao o agent mantem uma
// maquina de estados por conexao (ver pacote rdcleanpath). O destino e SEMPRE
// 127.0.0.1:<port> — o campo destination vindo do cliente e ignorado, evitando
// que o tunel vire um SSRF.
// O parametro initialTransport e o transporte JÁ ASSINADO criado por
// subscribeRdpCleanPath antes de o agent publicar .proxy.ready — é o que fecha
// a janela de corrida em que o RDCleanPath Request era descartado pelo NATS por
// não haver assinante ainda.
func (m *Manager) runRdpCleanPath(ctx context.Context, session *Session, rdpPort int, rdpStatus RDPStatus, initialTransport *rdcleanpath.NatsTransport) {
	if m.natsStream == nil {
		return
	}

	// Authenticate: valida o proxy_auth do cliente. Fail-closed — sem esta
	// funcao o agent recusaria todos os requests (por design).
	//
	// O proxy_auth carrega o ticket efemero que a API emitiu para o handshake
	// WebSocket. O agent NAO tem acesso ao store de tickets (ele vive na API),
	// entao a validacao aqui e de FORMATO e PRESENCA: um proxy_auth vazio ou com
	// tamanho absurdo e recusado. A autorizacao forte ja ocorreu na API
	// (UserAuthMiddleware consome o ticket de uso unico antes do upgrade WS) e no
	// JWT escopado do NATS, que so entrega os subjects desta sessao.
	authFunc := func(ctx context.Context, proxyAuth, destination string) error {
		if strings.TrimSpace(proxyAuth) == "" {
			return fmt.Errorf("proxy_auth ausente")
		}
		if len(proxyAuth) > 4096 {
			return fmt.Errorf("proxy_auth excede o tamanho maximo")
		}
		return nil
	}

	server := &rdcleanpath.Server{
		RDPPort:          rdpPort,
		AllowInsecureTLS: true, // RDP usa certificado self-signed; a cadeia vai ao cliente
		Authenticate:     authFunc,
		Logf: func(format string, args ...any) {
			log.Printf("[rdcleanpath] session=%s "+format, append([]any{session.ID}, args...)...)
		},
	}

	log.Printf("[remote-session-rdp] WebRDP (RDCleanPath) ativo na sessao %s (porta %d)", session.ID, rdpPort)

	// Loop de supervisao: cada tentativa do viewer (conexao inicial, "tentar
	// novamente" apos falha, reconexao) abre um novo WebSocket para o MESMO
	// subject. Cada Session consome UM request e encerra, entao precisamos
	// recriar transporte e sessao a cada iteracao — servir UMA vez deixaria o
	// retry do operador sem resposta (bug de usabilidade real).
	//
	// A PRIMEIRA iteracao usa initialTransport (assinar antes do .proxy.ready).
	// As seguintes criam transporte novo, pois Session.Run fecha o transporte ao
	// sair — e cada assinatura precisa existir ANTES de o viewer reconectar.
	transport := initialTransport
	for {
		if ctx.Err() != nil {
			break
		}

		if transport == nil {
			var err error
			transport, err = m.subscribeRdpCleanPath(session.ID)
			if err != nil {
				log.Printf("[remote-session-rdp] ERRO ao assinar cleanpath sessao %s: %v", session.ID, err)
				m.publishEvent(session.ID, "error", map[string]string{
					"scope": "rdp",
					"error": err.Error(),
				})
				return
			}
		}

		rcSession := rdcleanpath.NewSession(rdcleanpath.SessionConfig{
			Server: server,
			Logf: func(format string, args ...any) {
				log.Printf("[rdcleanpath] session=%s "+format, append([]any{session.ID}, args...)...)
			},
		})

		runErr := rcSession.Run(ctx, transport)
		_ = transport.Close()
		// Próxima iteração (retry) precisa de assinatura nova.
		transport = nil

		// Contexto encerrado (stop da sessao / logoff): sai do loop sem erro.
		if ctx.Err() != nil {
			break
		}
		// Timeout aguardando request e o caso NORMAL quando o operador sai da
		// aba sem conectar: apenas volta a aguardar, sem poluir o log com erro.
		if runErr != nil && !errors.Is(runErr, context.Canceled) && !isAwaitRequestTimeout(runErr) {
			log.Printf("[remote-session-rdp] WebRDP encerrou com erro na sessao %s: %v (aguardando nova tentativa)", session.ID, runErr)
		}
	}

	log.Printf("[remote-session-rdp] WebRDP (RDCleanPath) encerrado na sessao %s", session.ID)
}

// isAwaitRequestTimeout informa se o erro e o timeout normal de espera pelo
// request inicial (viewer abriu e nao enviou nada). Nao e falha: o loop deve
// apenas voltar a aguardar.
func isAwaitRequestTimeout(err error) bool {
	return err != nil && strings.Contains(err.Error(), "timeout aguardando request")
}

// runProcessesSession inicia a sessão de processos/serviços remota.
func (m *Manager) runProcessesSession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		return
	}
	closeReason := "processes-ended"
	defer func() {
		m.closeSession(session.ID, closeReason)
	}()

	sp := NewSessionProcesses(session.ID, m.natsStream)
	log.Printf("[remote-session-processes] sessão de processos/serviços iniciada para %s", session.ID)

	// Caminho de dados WebRTC: requisição e resposta pelo MESMO canal, com o
	// mesmo handleRequest do NATS. O par requestId continua sendo o que pareia as
	// duas pontas, então não há estado novo de correlação para manter.
	//
	// Registrado ANTES do Start (que assina o .proc.req): o NATS permanece ativo
	// como fallback e é o que responde quando o canal não está utilizável.
	sendProcesses := m.webRtcSendOn(session.ID, WebRtcChannelProcesses)
	m.RegisterWebRtcDataSink(session.ID, webrtcDataSink{
		onProcesses: func(req []byte) {
			resp := sp.HandleRequest(req)
			if len(resp) == 0 {
				return
			}
			if sendProcesses(resp) {
				return
			}
			// Canal indisponível (fechou no meio, payload acima do teto SCTP): a
			// resposta vai pelo NATS, que o viewer também escuta. Sem isto o pedido
			// ficaria pendurado até o timeout.
			if err := m.natsStream.PublishProcResp(session.ID, resp); err != nil {
				log.Printf("[remote-session-processes] falha ao responder pelo NATS: %v", err)
			}
		},
	})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	if err := sp.Start(ctx); err != nil {
		log.Printf("[remote-session-processes] sessão encerrada: %v", err)
	} else {
		log.Printf("[remote-session-processes] sessão encerrada normalmente para %s", session.ID)
	}
}

// runRegistrySession inicia a sessao de navegacao/edicao do Registro.
//
// Espelha runProcessesSession: sem banner/tray (o registro nao altera a tela do
// usuario, e o precedente de Processos tambem nao exibe aviso local). O
// consentimento, quando a politica exigir, ja foi resolvido em handleStart.
func (m *Manager) runRegistrySession(ctx context.Context, session *Session) {
	defer close(session.doneCh)

	if m.natsStream == nil {
		return
	}
	closeReason := "registry-ended"
	defer func() {
		m.closeSession(session.ID, closeReason)
	}()

	sr := NewSessionRegistry(session.ID, m.natsStream)
	log.Printf("[remote-session-registry] sessao de registro iniciada para %s", session.ID)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-session.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	if err := sr.Start(ctx); err != nil {
		log.Printf("[remote-session-registry] sessao encerrada: %v", err)
	} else {
		log.Printf("[remote-session-registry] sessao encerrada normalmente para %s", session.ID)
	}
}

// GetActiveSessions retorna um snapshot das sessoes ativas (para UI/tray).
func (m *Manager) GetActiveSessions() []Session {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		result = append(result, *s)
	}
	return result
}

// HasSession retorna true se existe sessao ativa com o sessionID informado
// (tolerando diferencas de hifens/caixa em UUIDs).
func (m *Manager) HasSession(sessionID string) bool {
	if m == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.findSessionIDLocked(sessionID) != ""
}

func (m *Manager) findSessionIDLocked(sessionID string) string {
	if _, ok := m.sessions[sessionID]; ok {
		return sessionID
	}
	for id := range m.sessions {
		if sameSessionID(id, sessionID) {
			return id
		}
	}
	return ""
}

// HasActiveSession retorna true se existe sessao do tipo especificado.
func (m *Manager) HasActiveSession(kind string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.sessions {
		if s.Kind == kind {
			return true
		}
	}
	return false
}

// CountActive retorna o numero de sessoes ativas.
func (m *Manager) CountActive() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sessions)
}

// StopAll fecha todas as sessoes ativas.
func (m *Manager) StopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.sessions {
		m.closeSessionLocked(id, "agent-shutdown")
	}
}

// ServiceName retorna o nome do service para logging.
func (m *Manager) ServiceName() string {
	return "remotesession.Manager"
}

// Startup marca o ciclo de vida do domínio de acesso remoto como iniciado.
// Não há contexto de ciclo de vida próprio a preparar: as goroutines de
// sessão são controladas por stopCh (fechado via StopAll/closeSessionLocked),
// não por um ctx compartilhado. Idempotente: a primeira chamada vence.
func (m *Manager) Startup(_ context.Context) error {
	if m == nil {
		return nil
	}
	if m.started {
		return nil
	}
	m.started = true
	return nil
}

// Shutdown encerra todas as sessoes ativas via StopAll (fecha stopCh de cada
// sessão, parando as goroutines de stream). Idempotente.
func (m *Manager) Shutdown() error {
	if m == nil || !m.started {
		return nil
	}
	m.StopAll()
	m.started = false
	return nil
}

// normalizeTransport mapeia o transporte pedido pelo servidor para o que o
// binario realmente suporta.
//
// "webrtc" é PRESERVADO aqui (não é mais rebaixado para NATS como antes): quem
// decide se o WebRTC é usado de fato é a política do bloco "webrtc" do payload
// (ver resolveWebRtcTransport). O rebaixamento acontece lá, com o motivo
// registrado — rebaixar silenciosamente aqui apagaria a informação de que o
// operador PEDIU WebRTC, que é justamente o que o indicador precisa mostrar.
func normalizeTransport(requested string) string {
	if requested == "" {
		return "nats"
	}
	return strings.ToLower(requested)
}

// Estados possíveis do transporte de uma sessão. São o que o indicador do
// console exibe; "webrtc-fallback" é o mais importante deles, porque a sessão
// está funcionando por um caminho DIFERENTE do que o operador configurou.
const (
	TransportStateNats     = "nats"
	TransportStateWebRtc   = "webrtc"
	TransportStateFallback = "webrtc-fallback"
)

// resolveWebRtcTransport decide se ESTA sessão usará WebRTC e registra o motivo
// quando não usar.
//
// A decisão é fail-closed e revalidada aqui (o agente é o ponto de coerção): o
// servidor pode ter autorizado, mas se a política não valida — relayOnly sem
// TURN, nenhum servidor ICE — o caminho é o NATS, e o motivo fica registrado
// para o operador em vez de virar um "conectando..." sem causa.
//
// Retorna (usar WebRTC?, motivo quando não usar).
func resolveWebRtcTransport(requestedTransport, kind string, policy WebRtcPolicy) (bool, string) {
	if requestedTransport != "webrtc" {
		return false, ""
	}

	if !policy.Enabled {
		// O servidor pediu o transporte mas não mandou o bloco: é exatamente o
		// caso de um agente antigo ou de política desligada. Segue NATS.
		return false, "bloco webrtc ausente ou desabilitado pelo servidor"
	}

	if reason := policy.Validate(); reason != "" {
		return false, reason
	}

	if !policy.AllowsKind(kind) {
		return false, "kind " + kind + " não está na lista de kinds autorizados pelo servidor"
	}

	return true, ""
}

// runWebRtcSignaling assina o canal de sinalização da sessão e processa os
// frames até a sessão encerrar.
//
// O loop termina junto com a sessão (stopCh/doneCh): sem isso a assinatura
// sobreviveria ao encerramento e um frame tardio reabriria estado morto.
func (m *Manager) runWebRtcSignaling(ctx context.Context, sessionID string) {
	session := m.sessionFor(sessionID)
	if session == nil {
		return
	}

	// Fila serializada fora do callback NATS: HandleFrame pode esperar até 8 s
	// no ICE gathering e não deve bloquear o dispatcher da conexão NATS.
	frameCh := make(chan []byte, 32)

	sub, err := m.natsStream.SubscribeToWebRtcIn(sessionID, func(data []byte) {
		buf := append([]byte(nil), data...)
		select {
		case frameCh <- buf:
		default:
			log.Printf("[remote-session-webrtc] fila de sinalização cheia; frame descartado: session=%s\n", sessionID)
		}
	})
	if err != nil {
		log.Printf("[remote-session-webrtc] falha ao assinar .webrtc.in: session=%s err=%v\n", sessionID, err)
		// Sem canal de sinalização o WebRTC não tem como negociar: aplica a
		// política de falha (fallback para NATS ou encerramento explícito).
		if ws := m.webRtcSessionFor(sessionID); ws != nil {
			ws.Fail("falha ao assinar o canal de sinalização")
		} else {
			m.markTransportFallback(sessionID, "falha ao assinar o canal de sinalização")
		}
		return
	}
	defer sub.Unsubscribe()

	for {
		select {
		case <-ctx.Done():
			return
		case <-session.stopCh:
			return
		case <-session.doneCh:
			return
		case buf := <-frameCh:
			ws := m.webRtcSessionFor(sessionID)
			if ws == nil {
				continue
			}
			if err := ws.HandleFrame(buf); err != nil {
				// HandleFrame já aplicou a política de falha (fallback ou
				// encerramento). Aqui só registramos para diagnóstico.
				log.Printf("[remote-session-webrtc] frame rejeitado: session=%s err=%v\n", sessionID, err)
			}
		}
	}
}

// ── Handlers do caminho de dados WebRTC ────────────────────────────────
//
// Os data channels alimentam o MESMO pipeline que o NATS usa. Nenhum deles cria
// lógica de domínio nova: só entrega os bytes ao ponto que o caminho NATS usaria,
// para não existir uma segunda implementação de input/túnel/arquivos para manter
// em sincronia (e auditar).
//
// NOTA DE ARQUITETURA: o SessionScreen, o SessionTunnel e o SessionFiles são
// criados DENTRO das goroutines de sessão (runScreenSession, runProxySession,
// runRdpSession, runFilesSession) e vivem no escopo local delas — não há mapa no
// Manager para consultá-los. Por isso estes handlers usam um registro explícito
// (webrtcDataSinks) preenchido por cada sessão quando ela sobe. Sem esse
// registro, o handler de mídia não teria como alcançar o InputController da
// sessão de tela, que é quem aplica o input.

// webrtcDataSink é o ponto de entrega de um tipo de dado para a sessão.
type webrtcDataSink struct {
	// onInput aplica input do viewer (mouse/teclado).
	onInput func([]byte)
	// onTunnel entrega bytes do túnel TCP/RDP (framing de 6 B).
	onTunnel func([]byte)
	// onFiles entrega um chunk do servidor de arquivos (formato 'DF').
	onFiles func([]byte)
	// onRdp entrega bytes do canal dedicado RDCleanPath (WebRDP).
	onRdp func([]byte)
	// onTerminal entrega stdin/resize/hello do viewer.
	onTerminal func([]byte)
	// onProcesses entrega uma requisição de processos/serviços.
	onProcesses func([]byte)
	// onMediaOpen é disparado quando o data channel "media" do WebRTC abre.
	onMediaOpen func()
}

// RegisterWebRtcDataSink registra os pontos de entrega do caminho de dados desta
// sessão fazendo merge dos callbacks não-nulos (uma sessão KindAll pode
// registrar input, tunnel e files em goroutines separadas). Removido no
// encerramento (closeSessionLocked). Idempotente.
func (m *Manager) RegisterWebRtcDataSink(sessionID string, sink webrtcDataSink) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.webrtcDataSinks == nil {
		m.webrtcDataSinks = make(map[string]webrtcDataSink)
	}
	cur := m.webrtcDataSinks[sessionID]
	if sink.onInput != nil {
		cur.onInput = sink.onInput
	}
	if sink.onTunnel != nil {
		cur.onTunnel = sink.onTunnel
	}
	if sink.onFiles != nil {
		cur.onFiles = sink.onFiles
	}
	if sink.onRdp != nil {
		cur.onRdp = sink.onRdp
	}
	if sink.onTerminal != nil {
		cur.onTerminal = sink.onTerminal
	}
	if sink.onProcesses != nil {
		cur.onProcesses = sink.onProcesses
	}
	if sink.onMediaOpen != nil {
		cur.onMediaOpen = sink.onMediaOpen
	}
	m.webrtcDataSinks[sessionID] = cur
}

// dataSinkFor devolve o ponto de entrega da sessão (zero value quando não há).
func (m *Manager) dataSinkFor(sessionID string) webrtcDataSink {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.webrtcDataSinks[sessionID]
}

// handleWebRtcFrame entrega um frame de tela recebido pelo data channel.
//
// No sentido agente→viewer os frames SAEM por SendToViewer; este handler cobre o
// fluxo inverso, que não existe para tela hoje. É no-op registrado em vez de
// erro: um frame inesperado não pode derrubar a sessão.
func (m *Manager) handleWebRtcFrame(sessionID string, _ []byte) {
	log.Printf("[remote-session-webrtc] frame recebido no data channel de mídia (ignorado): session=%s\n", sessionID)
}

// handleWebRtcInput aplica input do viewer vindo do data channel.
//
// Entrega ao MESMO InputController que o caminho NATS usa, então a validação de
// direitos, o KVM lock e o rate limiting continuam valendo — um viewer que
// publique pelo data channel NÃO ganha um atalho que contorne essas checagens.
// (Defesa em profundidade: o data channel não é um canal privilegiado.)
func (m *Manager) handleWebRtcInput(sessionID string, input []byte) {
	// Comandos de controle enviados pelo DataChannel "control" (ex.:
	// {"action":"video-resume"}, {"action":"keyframe"}, {"type":"rtt-ping"})
	// são roteados para handleControlFrame em vez do InputController.
	if len(input) > 0 && input[0] == '{' {
		if _, err := DecodeRemoteSessionControl(input); err == nil {
			if session := m.sessionFor(sessionID); session != nil {
				m.handleControlFrame(session, input)
				return
			}
		}
	}
	sink := m.dataSinkFor(sessionID)
	if sink.onInput == nil {
		log.Printf("[remote-session-webrtc] input recebido sem sessão de tela ativa: session=%s bytes=%d\n",
			sessionID, len(input))
		return
	}
	sink.onInput(input)
}

// handleWebRtcTunnel entrega bytes do túnel TCP/RDP.
//
// O framing é o MESMO do caminho NATS (6 B de header), então os bytes entram
// direto no SessionTunnel da sessão, sem adaptação.
func (m *Manager) handleWebRtcTunnel(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	sink := m.dataSinkFor(sessionID)
	if sink.onTunnel == nil {
		log.Printf("[remote-session-webrtc] bytes de túnel sem sessão de túnel ativa: session=%s bytes=%d\n",
			sessionID, len(data))
		return
	}
	sink.onTunnel(data)
}

// handleWebRtcFiles entrega um chunk do servidor de arquivos.
//
// Formato binário 'DF' idêntico ao do caminho NATS (fileserver), então o
// SessionFiles da sessão processa sem adaptação.
func (m *Manager) handleWebRtcFiles(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	sink := m.dataSinkFor(sessionID)
	if sink.onFiles == nil {
		return
	}
	sink.onFiles(data)
}

// handleWebRtcRdp entrega bytes do canal dedicado RDCleanPath (WebRDP).
func (m *Manager) handleWebRtcRdp(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	sink := m.dataSinkFor(sessionID)
	if sink.onRdp == nil {
		return
	}
	sink.onRdp(data)
}

// handleWebRtcTerminal entrega uma mensagem de entrada do terminal.
//
// Entrega ao MESMO handler que o .term.in usa, então o rate limit de input, a
// validação de versão de protocolo e o replay por seq valem igual nos dois
// caminhos — o data channel não é um caminho privilegiado.
func (m *Manager) handleWebRtcTerminal(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	sink := m.dataSinkFor(sessionID)
	if sink.onTerminal == nil {
		log.Printf("[remote-session-term] mensagem de terminal sem sessao ativa: session=%s bytes=%d", sessionID, len(data))
		return
	}
	sink.onTerminal(data)
}

// handleWebRtcProcesses entrega uma requisição de processos/serviços.
//
// O data channel é orientado a MENSAGEM: cada callback é uma requisição inteira,
// então o mesmo handleRequest do caminho NATS é aplicado sem framing.
func (m *Manager) handleWebRtcProcesses(sessionID string, data []byte) {
	if len(data) == 0 {
		return
	}
	sink := m.dataSinkFor(sessionID)
	if sink.onProcesses == nil {
		log.Printf("[remote-session-processes] requisicao sem sessao ativa: session=%s bytes=%d", sessionID, len(data))
		return
	}
	sink.onProcesses(data)
}

// webRtcSendOn monta um enviador para o data channel `label` da sessão.
//
// Devolve false quando o canal ainda não está utilizável (negociação em curso,
// sessão sem WebRTC, payload acima do teto SCTP): o chamador decide cair para o
// NATS. É o único lugar que decide "pode ir por P2P agora", para as rotas novas
// não reimplementarem a checagem de stack/estado.
func (m *Manager) webRtcSendOn(sessionID, label string) func([]byte) bool {
	return func(data []byte) bool {
		ws := m.webRtcSessionFor(sessionID)
		if ws == nil {
			return false
		}
		stack := ws.MediaStack()
		if stack == nil || !stack.IsConnected() {
			return false
		}
		return stack.Send(label, data)
	}
}

// handleWebRtcPeerState traduz o estado do peer connection para o indicador.
//
// "connected" promove a sessão para WebRTC; "failed"/"disconnected" acionam o
// fallback. É AQUI que o selo do console muda — sem isto o transporte seria
// negociado mas o operador continuaria vendo "negociando" para sempre.
func (m *Manager) handleWebRtcPeerState(sessionID, state string) {
	session := m.sessionFor(sessionID)
	if session == nil {
		return
	}

	switch state {
	case "connected":
		session.SetTransportState(TransportStateWebRtc, "")
		if m.natsStream != nil {
			_ = m.natsStream.PublishTransportInfo(sessionID, m.transportInfoFor(session))
		}
		m.publishTransportEvent(sessionID, session)

	case "failed":
		// O ICE desistiu: aplica a política de falha (fallback para NATS ou
		// encerramento explícito quando FallbackToNats == false).
		if ws := m.webRtcSessionFor(sessionID); ws != nil {
			ws.Fail("conexão WebRTC falhou (ICE não estabeleceu)")
		} else {
			m.markTransportFallback(sessionID, "conexão WebRTC falhou (ICE não estabeleceu)")
		}

	case "disconnected":
		// Transitório: não cai para NATS ainda (o ICE pode se recuperar). O
		// estado observável continua sendo o último bom, para o selo não piscar.
		log.Printf("[remote-session-webrtc] peer connection desconectado (aguardando recuperação): session=%s\n", sessionID)

	case "closed":
		// Ignora o evento "closed" disparado pelo próprio teardown normal da
		// sessão (closeSessionLocked chama ws.Close() antes do peerConn.Close()).
		ws := m.webRtcSessionFor(sessionID)
		if ws == nil || ws.IsClosed() {
			return
		}
		ws.Fail("peer connection encerrado")
	}
}

// markTransportFallback muda o estado do transporte para "webrtc-fallback" e
// PUBLICA a mudança no .control.
//
// A publicação é o ponto inteiro: sem ela o console continuaria exibindo o selo
// "WebRTC" enquanto a sessão já trafega por NATS. O operador precisa saber que a
// sessão funciona por um caminho diferente do que ele configurou.
func (m *Manager) markTransportFallback(sessionID, reason string) {
	session := m.sessionFor(sessionID)
	if session == nil {
		return
	}

	session.SetTransportState(TransportStateFallback, reason)
	log.Printf("[remote-session-webrtc] FALLBACK para NATS: session=%s motivo=%q\n", sessionID, reason)

	if m.natsStream != nil {
		_ = m.natsStream.PublishTransportInfo(sessionID, m.transportInfoFor(session))
	}

	m.publishTransportEvent(sessionID, session)
}

func (m *Manager) transportInfoFor(session *Session) TransportInfo {
	if session == nil {
		return TransportInfo{State: TransportStateNats, Active: TransportStateNats}
	}
	info := session.TransportInfo()
	if ss := m.screenSessionFor(session.ID); ss != nil {
		info.VideoCodec, info.VideoBackend, info.HWAccelerated, info.VideoPath = ss.VideoTelemetry()
	}
	return info
}

// publishTransportEvent publica o estado do transporte como evento da sessão,
// para viewers que escutam .event em vez de .control.
func (m *Manager) publishTransportEvent(sessionID string, session *Session) {
	if m.natsStream == nil || session == nil {
		return
	}
	_ = m.natsStream.PublishEvent(sessionID, "transport", session.TransportInfo())
}

// transportInfoRepublishInterval é o período do reenvio do estado do
// transporte enquanto a sessão estiver viva.
//
// Por que republicar em vez de só enviar na transição: o canal .control é
// pub/sub SEM retenção. Um viewer que assina 200 ms depois do evento perde a
// transição para sempre — e era exatamente essa a falha observada (peer
// "connected", canais abertos, selo em "NATS"). O custo é um frame de ~250 B
// a cada 5 s por sessão.
const transportInfoRepublishInterval = 5 * time.Second

// runTransportInfoRepublisher mantém o selo do console correto por
// convergência: cada tick reafirma o estado corrente. Encerra junto com a
// sessão (ctx/stopCh) para não vazar goroutine.
func (m *Manager) runTransportInfoRepublisher(ctx context.Context, sessionID string) {
	ticker := time.NewTicker(transportInfoRepublishInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		session := m.sessionFor(sessionID)
		if session == nil {
			return
		}
		// Sessão encerrada: o mapa pode ainda conter a entrada por um instante.
		select {
		case <-session.stopCh:
			return
		case <-session.doneCh:
			return
		default:
		}

		if m.natsStream != nil {
			_ = m.natsStream.PublishTransportInfo(sessionID, m.transportInfoFor(session))
		}
	}
}

// sessionFor devolve a sessão ativa pelo id (nil quando não existe).
func (m *Manager) sessionFor(sessionID string) *Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sessions[sessionID]
}

// webRtcSessionFor devolve o estado de negociação WebRTC da sessão.
func (m *Manager) webRtcSessionFor(sessionID string) *WebRtcSession {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.webrtcSessions[sessionID]
}

// ── Estado do transporte (indicador de conexão) ─────────────────────────

// SetTransportState registra o estado corrente do transporte. Thread-safe: o
// fallback é decidido numa goroutine de sessão enquanto o console consulta.
func (s *Session) SetTransportState(state, reason string) {
	if s == nil {
		return
	}
	// O motivo é limitado AQUI, na entrada, porque este é o único ponto por onde
	// TODAS as transições passam.
	//
	// Ele pode vir do VIEWER (frame de sinalização de erro) ou de um erro do
	// pion, sem tamanho garantido. O envelope do .control tem teto de 512 B e o
	// codec RECUSA o frame inteiro acima disso — o selo congelaria no último
	// estado, justamente no caminho de fallback. Limitar na origem mantém o
	// estado publicável em todos os caminhos (.control, evento e handshake) e
	// evita repetir a tentativa falha a cada republicação.
	reason = clampText(reason, transportInfoMaxReasonChars)

	if s.transportMu == nil {
		// Sessão construída fora de handleStart (testes, caminhos legados): a
		// proteção não existe, mas gravar o estado ainda é seguro o bastante
		// porque não há concorrência nesses caminhos.
		s.transportState = state
		s.transportReason = reason
		return
	}

	s.transportMu.Lock()
	defer s.transportMu.Unlock()
	s.transportState = state
	s.transportReason = reason
}

// TransportState devolve o estado corrente e o motivo. Quando nada foi definido
// ainda, deriva do transporte pedido — nunca devolve vazio, para o console não
// exibir um selo em branco.
func (s *Session) TransportState() (string, string) {
	if s == nil {
		return TransportStateNats, ""
	}
	if s.transportMu == nil {
		if s.transportState != "" {
			return s.transportState, s.transportReason
		}
		if s.Transport == "webrtc" {
			return TransportStateWebRtc, ""
		}
		return TransportStateNats, ""
	}

	s.transportMu.RLock()
	defer s.transportMu.RUnlock()

	if s.transportState != "" {
		return s.transportState, s.transportReason
	}

	if s.Transport == "webrtc" {
		return TransportStateWebRtc, ""
	}
	return TransportStateNats, ""
}

// TransportInfo é o bloco de diagnóstico do transporte publicado ao console.
//
// É ADITIVO: vai no evento "started" e no canal .control. O console que não o
// conhece simplesmente o ignora, então nenhum cliente precisa ser atualizado em
// sincronia com o agente.
type TransportInfo struct {
	// State: nats | webrtc | webrtc-fallback.
	State string `json:"state"`
	// Requested é o transporte que o SERVIDOR pediu (pode diferir do efetivo).
	Requested string `json:"requested"`
	// Active é o transporte realmente em uso.
	Active string `json:"active"`
	// Reason explica por que não está em WebRTC (vazio quando está).
	Reason string `json:"reason,omitempty"`
	// HasStun/HasTurn descrevem a configuração ICE aplicada, para o operador
	// distinguir "sem TURN configurado" de "TURN configurado mas inalcançável".
	HasStun bool `json:"hasStun"`
	HasTurn bool `json:"hasTurn"`
	// RelayOnly indica que todo o tráfego está forçado pelo TURN.
	RelayOnly bool `json:"relayOnly"`
	// Telemetria opcional de vídeo HW (mantida compacta para respeitar o teto de 512 B).
	VideoCodec    string `json:"videoCodec,omitempty"`
	VideoBackend  string `json:"videoBackend,omitempty"`
	HWAccelerated bool   `json:"hwAccelerated,omitempty"`
	VideoPath     string `json:"videoPath,omitempty"`
}

// TransportInfo monta o bloco de diagnóstico a partir do estado corrente.
func (s *Session) TransportInfo() TransportInfo {
	if s == nil {
		return TransportInfo{State: TransportStateNats, Active: TransportStateNats}
	}

	state, reason := s.TransportState()

	info := TransportInfo{
		State:     state,
		Requested: s.Transport,
		Active:    TransportStateNats,
		Reason:    reason,
	}

	if state == TransportStateWebRtc {
		info.Active = "webrtc"
	}

	if s.WebRtcPolicy != nil {
		info.HasStun = s.WebRtcPolicy.HasStun()
		info.HasTurn = s.WebRtcPolicy.HasTurn()
		info.RelayOnly = s.WebRtcPolicy.RelayOnly
	}

	return info
}

// helper
func toString(v any) string {
	s, _ := v.(string)
	return s
}

func toInt(v any, defaultVal int) int {
	switch val := v.(type) {
	case float64:
		return int(val)
	case int:
		return val
	case int64:
		return int(val)
	default:
		return defaultVal
	}
}

// toFloat converte um valor JSON em float64, devolvendo defaultVal quando o
// campo está ausente ou não é numérico. Usado pelos campos OPCIONAIS do
// comando de banda: ausente = preserva o valor corrente (-1 por convenção).
func toFloat(v any, defaultVal float64) float64 {
	if f, ok := toFloat64(v); ok {
		return f
	}
	return defaultVal
}

func toFloat64(v any) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	default:
		return 0, false
	}
}
