package agentconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
)

const (
	natsFanoutAckWait       = 30 * time.Minute
	globalPongWatchdogEvery = 30 * time.Second
	// globalPongReconnectAfter: quando o NATS está CONECTADO mas o servidor
	// parou de publicar tenant.global.pong. Reduzido de 6min para 3min para
	// alinhar com syncmeta.GlobalPongStaleAfter; a queda de transporte em si é
	// tratada antes por transportDownGrace (15s).
	globalPongReconnectAfter = 3 * time.Minute

	fanoutStreamPrefix      = "DISCOVERY_FANOUT_COMMANDS"
	fanoutGlobalStreamName  = "DISCOVERY_FANOUT_COMMANDS_GLOBAL"
	supportChatStreamPrefix = "DISCOVERY_SUPPORT_CHAT"
)

type natsCommandRouteScope string

const (
	natsCommandRouteAgent  natsCommandRouteScope = "agent"
	natsCommandRouteSite   natsCommandRouteScope = "site"
	natsCommandRouteClient natsCommandRouteScope = "client"
	natsCommandRouteGlobal natsCommandRouteScope = "global"
)

func (scope natsCommandRouteScope) isFanout() bool {
	return scope == natsCommandRouteSite || scope == natsCommandRouteClient || scope == natsCommandRouteGlobal
}

// â”€â”€â”€ NATS Session â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

// authFailureNotify guarda o último aviso de falha de autorização (loop de
// reconexão com credencial revogada é silencioso por design do cliente NATS).
var (
	authFailureMu       sync.Mutex
	authFailureLastWarn time.Time
)

// logAuthFailureThrottled registra falha de autorização no máximo 1x/5min.
func (r *Runtime) logAuthFailureThrottled(err error) {
	authFailureMu.Lock()
	defer authFailureMu.Unlock()
	now := time.Now()
	if now.Sub(authFailureLastWarn) < 5*time.Minute {
		return
	}
	authFailureLastWarn = now
	r.logf("[nats][auth] FALHA DE AUTORIZACAO recorrente: %v — verificando credencial/token do agente; reconexão continua em loop (IgnoreAuthErrorAbort + MaxReconnects=-1)", err)
}

func (r *Runtime) runNATSSession(ctx context.Context, cfg Config, server, transportLabel string, connectTimeout time.Duration) error {
	if !guidPattern.MatchString(strings.TrimSpace(cfg.AgentID)) {
		return fmt.Errorf("agentId invalido para NATS: esperado GUID")
	}

	natsURL, err := normalizeNATSURL(server)
	if err != nil {
		return err
	}

	wsProxyPath := natsWebSocketProxyPath(natsURL)

	opts := []nats.Option{
		nats.Name("discovery-agent-" + cfg.AgentID),
		nats.Timeout(connectTimeout),
		nats.ReconnectWait(reconnectBase),
		nats.MaxReconnects(-1),
		// Erro de autorizacao NAO pode abortar a reconexao: durante um
		// restart/redeploy da API o auth callout fica alguns segundos sem
		// assinante e o nats-server recusa com "authentication error". Sem este
		// flag o cliente Go encerra a reconexao em definitivo e o agente fica
		// offline ate um novo ciclo manual.
		nats.IgnoreAuthErrorAbort(),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			// Inicia a carência: se a reconexão não voltar em transportDownGrace,
			// o watchdog encerra a sessão e o Run marca offline. Antes o agente
			// ficava preso em RECONNECTING até o watchdog de global pong (6min).
			r.markTransportDown()
			r.logf("[heartbeat][nats] NATS desconectado: %v — heartbeats suspensos ate reconexao", err)
		}),
		nats.ReconnectHandler(func(_ *nats.Conn) {
			r.clearTransportDown()
			r.logf("[heartbeat][nats] NATS reconectado — heartbeats retomados")
		}),
		nats.ClosedHandler(func(_ *nats.Conn) {
			r.logf("[heartbeat][nats] conexao NATS encerrada permanentemente — heartbeats nao serao mais enviados")
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			// Erros assíncronos do NATS (ex: Permissions Violation em subscribes
			// de remote session, publish negado, etc.) — loga para diagnóstico.
			r.logf("[nats][error] %v", err)
			// Credencial revogada/expirada: com IgnoreAuthErrorAbort + MaxReconnects(-1)
			// o cliente fica em loop silencioso de reconexao. Loga com destaque, no
			// maximo uma vez a cada 5 min por processo, para o operador diagnosticar.
			if err != nil && strings.Contains(strings.ToLower(err.Error()), "authorization") {
				r.logAuthFailureThrottled(err)
			}
		}),
	}
	if wsProxyPath != "" {
		opts = append(opts, nats.ProxyPath(wsProxyPath))
		r.logf("[transport][%s] websocket proxyPath aplicado: %s", transportLabel, wsProxyPath)
	}

	// C2: pin de TLS no transporte WSS. EnforceTLSHashValidation=true ativa o
	// VerifyPeerCertificate que compara o SHA-256 do certificado folha com
	// NatsTLSCertHash (publicado na configuração efetiva do servidor). Sem
	// enforce, o comportamento anterior é preservado (pin apenas reportado).
	if u, urlErr := url.Parse(natsURL); urlErr == nil && strings.EqualFold(u.Scheme, "wss") {
		opts = append(opts, nats.Secure(tlsutil.PinnedTLSConfig(cfg.NatsTLSCertHash, cfg.EnforceTLSHashValidation)))
		if cfg.EnforceTLSHashValidation {
			r.logf("[transport][%s] pin TLS ativo (hash publicado=%t)", transportLabel, strings.TrimSpace(cfg.NatsTLSCertHash) != "")
		}
	}
	authToken, err := netutil.NormalizeAgentToken(cfg.AuthToken)
	if err != nil {
		return fmt.Errorf("authToken invalido para NATS: %w", err)
	}
	tokenOpts := append([]nats.Option{}, opts...)
	tokenOpts = append(tokenOpts, nats.Token(authToken))
	aclJWT := extractJWTToken(authToken)

	nc, err := nats.Connect(natsURL, tokenOpts...)
	if err != nil {
		return fmt.Errorf("falha ao conectar NATS: %w", err)
	}
	defer nc.Close()

	ipAddr := detectLocalIP()
	subjects, err := resolveNATSSubjects(cfg)
	if err != nil {
		return err
	}
	if err := r.validateAgentIdentityACL(subjects, aclJWT); err != nil {
		return fmt.Errorf("ACL/JWT do AgentIdentity invalida: %w", err)
	}

	hb := r.collectHeartbeat(cfg, ipAddr)
	hbLog := heartbeatLogPayload(hb)
	if err := publishJSON(nc, subjects.Heartbeat, hb); err != nil {
		r.logf("[heartbeat][nats] falha ao publicar heartbeat inicial (subject=%s): %v payload=%s", subjects.Heartbeat, err, hbLog)
	} else {
		r.logf("[heartbeat][nats] heartbeat inicial publicado com sucesso (subject=%s) payload=%s", subjects.Heartbeat, hbLog)
	}

	r.setStatusConnected(cfg.AgentID, natsURL, transportLabel)
	r.logf("agente conectado ao NATS (commandUnicast=%s, commandSite=%s, commandClient=%s, commandGlobal=%s, globalPong=%s, syncSubject=%s, p2pDiscovery=%s)", subjects.CommandAgent, subjects.CommandSiteFanout, subjects.CommandClientFanout, subjects.CommandGlobalFanout, subjects.GlobalPong, subjects.SyncPing, subjects.P2PDiscovery)

	// Notifica subscribers que a conexão NATS está pronta (ex: remoteSessionMgr)
	if r.opts.OnNatsConnected != nil {
		r.opts.OnNatsConnected(nc, cfg)
	}

	if _, err = nc.Subscribe(subjects.CommandAgent, r.natsCommandHandler(ctx, nc, cfg, subjects, natsCommandRouteAgent, false)); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de comando unicast: %w", err)
	}
	if err := r.subscribeFanoutCommand(ctx, nc, cfg, subjects, subjects.CommandSiteFanout, natsCommandRouteSite); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de comando fan-out site: %w", err)
	}
	if err := r.subscribeFanoutCommand(ctx, nc, cfg, subjects, subjects.CommandClientFanout, natsCommandRouteClient); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de comando fan-out client: %w", err)
	}
	if err := r.subscribeFanoutCommand(ctx, nc, cfg, subjects, subjects.CommandGlobalFanout, natsCommandRouteGlobal); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de comando fan-out global: %w", err)
	}
	if _, err = nc.Subscribe(subjects.SyncPing, r.natsSyncPingHandler()); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de sync ping: %w", err)
	}
	if _, err = nc.Subscribe(subjects.P2PDiscovery, r.natsP2PDiscoveryHandler()); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de discovery P2P: %w", err)
	}
	if subjects.P2PEvents != "" {
		if _, err = nc.Subscribe(subjects.P2PEvents, r.natsP2PEventHandler()); err != nil {
			r.logf("[p2p][events] falha ao inscrever em %s: %v (continuando sem eventos)", subjects.P2PEvents, err)
		} else {
			r.logf("[p2p][events] inscrito em %s", subjects.P2PEvents)
		}
	}
	// Chat de suporte: canal servidor -> agent com consumer JetStream durável.
	// Não é fatal — o chat é um recurso opcional e o fallback core segue valendo.
	if chatErr := r.subscribeSupportChat(nc, subjects); chatErr != nil {
		r.logf("[supportchat] falha ao assinar o canal do chat de suporte: %v (continuando)", chatErr)
	}

	globalPongReceived := make(chan time.Time, 1)
	if _, err = nc.Subscribe(subjects.GlobalPong, r.natsGlobalPongHandler(globalPongReceived)); err != nil {
		return fmt.Errorf("falha ao inscrever no subject de global pong: %w", err)
	}

	return r.runNATSEventLoop(ctx, nc, cfg, subjects, ipAddr, globalPongReceived, transportLabel)
}

func natsWebSocketProxyPath(natsURL string) string {
	u, err := url.Parse(strings.TrimSpace(natsURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "ws" && scheme != "wss" {
		return ""
	}
	path := strings.TrimSpace(u.EscapedPath())
	if path == "" || path == "/" {
		return ""
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

func (r *Runtime) subscribeFanoutCommand(ctx context.Context, nc *nats.Conn, cfg Config, subjects natsSubjects, subject string, route natsCommandRouteScope) error {
	js, err := nc.JetStream()
	if err == nil {
		durable := natsFanoutDurableName(cfg, route)
		var lastErr error
		candidates := natsFanoutStreamCandidates(cfg, route)
		for idx, streamName := range candidates {
			if _, subErr := js.Subscribe(subject, r.natsCommandHandler(ctx, nc, cfg, subjects, route, true),
				nats.BindStream(streamName),
				nats.Durable(durable),
				nats.ManualAck(),
				nats.AckExplicit(),
				nats.AckWait(natsFanoutAckWait),
				nats.DeliverAll(),
				nats.MaxAckPending(256),
			); subErr == nil {
				if idx > 0 {
					r.logf("[nats][jetstream] fan-out usando stream legado (migracao) stream=%s subject=%s durable=%s", streamName, subject, durable)
				} else {
					r.logf("[nats][jetstream] fan-out com replay habilitado stream=%s subject=%s durable=%s", streamName, subject, durable)
				}
				return nil
			} else {
				lastErr = subErr
			}
		}
		r.logf("[nats][jetstream] indisponivel para subject=%s streams=%v (fallback core): %v", subject, candidates, lastErr)
	} else {
		r.logf("[nats][jetstream] nao disponivel (fallback core) subject=%s: %v", subject, err)
	}

	if _, subErr := nc.Subscribe(subject, r.natsCommandHandler(ctx, nc, cfg, subjects, route, false)); subErr != nil {
		return subErr
	}
	r.logf("[nats][core] fan-out sem replay subject=%s", subject)
	return nil
}

// subscribeSupportChat assina o canal servidor -> agent do chat de suporte.
//
// Usa consumer JetStream durável (AckExplicit/ManualAck/DeliverAll) vinculado
// explicitamente ao stream isolado por tenant (DISCOVERY_SUPPORT_CHAT_{clientIdN},
// com fallback ao stream legado DISCOVERY_SUPPORT_CHAT durante migração) para que
// uma mensagem do atendente enviada enquanto o agent estava reconectando seja
// entregue no replay. Se o stream não existir (ou o JetStream estiver
// indisponível), cai para core NATS com log explícito do risco de perda —
// nesse modo a reconciliação acontece pelo snapshot REST ao abrir a janela.
func (r *Runtime) subscribeSupportChat(nc *nats.Conn, subjects natsSubjects) error {
	if r.opts.HandleSupportChatEnvelope == nil {
		return nil
	}

	handler := func(msg *nats.Msg) {
		err := r.opts.HandleSupportChatEnvelope(context.Background(), msg.Data)

		if msg.Reply != "" {
			if err != nil {
				_ = msg.Nak()
			} else {
				_ = msg.Ack()
			}
		}

		if err != nil {
			r.logf("[supportchat] falha ao processar envelope do servidor: %v", err)
		}
	}

	if js, err := nc.JetStream(); err == nil {
		durable := natsSupportChatDurableName(subjects.AgentID)

		// Retry curto: numa reconexão o broker pode ainda considerar o consumer
		// durável "preso" à conexão anterior ("consumer is already bound to a
		// subscription"). Sem o retry o agent degradava para core NATS (SEM
		// replay) logo no primeiro reconectar — perdendo a durabilidade.
		const subscribeAttempts = 3
		candidates := natsSupportChatStreamCandidates(subjects.ClientID)
		var lastErr error

		for idx, streamName := range candidates {
			for attempt := 1; attempt <= subscribeAttempts; attempt++ {
				_, subErr := js.Subscribe(subjects.SupportChatServer, handler,
					nats.BindStream(streamName),
					nats.Durable(durable),
					nats.ManualAck(),
					nats.AckExplicit(),
					nats.AckWait(30*time.Second),
					nats.DeliverAll(),
					nats.MaxAckPending(64),
				)
				if subErr == nil {
					if idx > 0 {
						r.logf("[supportchat][jetstream] canal servidor->agent usando stream legado (migracao) stream=%s subject=%s durable=%s", streamName, subjects.SupportChatServer, durable)
					} else {
						r.logf("[supportchat][jetstream] canal servidor->agent com replay ativo stream=%s subject=%s durable=%s", streamName, subjects.SupportChatServer, durable)
					}
					return nil
				}
				lastErr = subErr

				if !strings.Contains(subErr.Error(), "already bound") || attempt == subscribeAttempts {
					break
				}

				r.logf("[supportchat][jetstream] durable ainda preso à conexao anterior (stream=%s tentativa %d/%d): %v", streamName, attempt, subscribeAttempts, subErr)
				time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
			}
		}

		r.logf("[supportchat][jetstream] indisponivel streams=%v (fallback core, SEM replay): %v", candidates, lastErr)
	} else {
		r.logf("[supportchat][jetstream] indisponivel (fallback core, SEM replay): %v", err)
	}

	if _, err := nc.Subscribe(subjects.SupportChatServer, handler); err != nil {
		return err
	}

	r.logf("[supportchat][core] canal servidor->agent sem replay subject=%s", subjects.SupportChatServer)
	return nil
}

func normalizeCompactGUID(value string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "-", ""))
}

func natsFanoutStreamCandidates(cfg Config, route natsCommandRouteScope) []string {
	if route == natsCommandRouteGlobal {
		return []string{fanoutGlobalStreamName, fanoutStreamPrefix}
	}
	cid := normalizeCompactGUID(cfg.ClientID)
	if cid == "" {
		return []string{fanoutStreamPrefix}
	}
	return []string{fanoutStreamPrefix + "_" + cid, fanoutStreamPrefix}
}

func natsSupportChatStreamCandidates(clientID string) []string {
	cid := normalizeCompactGUID(clientID)
	if cid == "" {
		return []string{supportChatStreamPrefix}
	}
	return []string{supportChatStreamPrefix + "_" + cid, supportChatStreamPrefix}
}

func natsSupportChatDurableName(agentID string) string {
	compact := normalizeCompactGUID(agentID)
	if compact == "" {
		compact = "unknown"
	}
	durable := "agent-" + compact
	if len(durable) > 80 {
		durable = durable[:80]
	}
	return durable + "-supportchat"
}

func natsFanoutDurableName(cfg Config, route natsCommandRouteScope) string {
	agentID := normalizeCompactGUID(cfg.AgentID)
	if agentID == "" {
		agentID = "unknown"
	}
	if len(agentID) > 24 {
		agentID = agentID[:24]
	}
	return fmt.Sprintf("agent-%s-%s", agentID, string(route))
}

// â”€â”€â”€ NATS Handlers â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (r *Runtime) natsCommandHandler(ctx context.Context, nc *nats.Conn, cfg Config, subjects natsSubjects, route natsCommandRouteScope, requiresAck bool) func(msg *nats.Msg) {
	return func(msg *nats.Msg) {
		r.msgRxCommand.Add(1)
		var env natsCommandEnvelope
		if err := json.Unmarshal(msg.Data, &env); err != nil {
			r.logf("mensagem de comando NATS invalida (subject=%s): %v", strings.TrimSpace(msg.Subject), err)
			if requiresAck {
				_ = ackNATSMessage(msg)
			}
			return
		}
		sanitizeNATSCommandEnvelope(&env)
		expiresAt, err := validateNATSCommandEnvelope(route, cfg, &env)
		if err != nil {
			r.logf("comando NATS descartado por validacao (subject=%s): %v", strings.TrimSpace(msg.Subject), err)
			if requiresAck {
				_ = ackNATSMessage(msg)
			}
			return
		}
		now := time.Now().UTC()
		if isCommandExpired(expiresAt, now) {
			r.logf("comando NATS expirado descartado dispatchId=%s commandId=%s subject=%s expiresAtUtc=%s", env.DispatchID, env.CommandID, strings.TrimSpace(msg.Subject), strings.TrimSpace(env.ExpiresAtUTC))
			if requiresAck {
				_ = ackNATSMessage(msg)
			}
			return
		}

		// Dedupe:
		//  - fan-out: idempotencyKey|dispatchId (mensagem única para N agentes
		//    com replay JetStream);
		//  - comando de UM agente: CommandId. O servidor REENTREGA o comando
		//    enquanto não houver confirmação (agente estava offline), então sem
		//    dedupe um script/restart seria reexecutado a cada reentrega.
		dedupeKey := ""
		dedupeTTL := fanoutDedupeTTL(expiresAt, now)
		if route.isFanout() {
			dedupeKey = fanoutDedupeKey(env)
		} else {
			dedupeKey = agentCommandDedupeKey(env)
			if dedupeKey != "" {
				dedupeTTL = commandAgentDedupeTTL
			}
		}

		if dedupeKey != "" {
			cachedResult, shouldExecute := r.reserveFanoutDispatch(dedupeKey, dedupeTTL)
			if !shouldExecute {
				r.logf("comando duplicado ignorado (dedupe) cmdId=%s dispatchId=%s scope=%s subject=%s", strings.TrimSpace(env.CommandID), env.DispatchID, route, strings.TrimSpace(msg.Subject))

				// Republica o resultado já obtido: o servidor pode ter perdido a
				// primeira resposta (queda de conexão) e continua reenviando.
				if cachedResult != nil {
					if err := publishJSONResult(nc, subjects.Result, cachedResult); err != nil {
						r.logf("falha ao republicar result cacheado cmdId=%s: %v", strings.TrimSpace(env.CommandID), err)
						return
					}
				}

				// JetStream: sem resultado cacheado a mensagem NÃO é acked, para
				// que o broker reentregue quando a execução em curso terminar.
				if requiresAck && cachedResult != nil {
					if err := ackNATSMessage(msg); err != nil {
						r.logf("falha ao ack de comando duplicado cmdId=%s: %v", strings.TrimSpace(env.CommandID), err)
					}
				}
				return
			}
		}

		go r.executeAndPublishNATSCommand(ctx, nc, cfg, subjects, env, msg, requiresAck, dedupeKey)
	}
}

func (r *Runtime) executeAndPublishNATSCommand(ctx context.Context, nc *nats.Conn, cfg Config, subjects natsSubjects, env natsCommandEnvelope, msg *nats.Msg, requiresAck bool, dedupeKey string) {
	cmdType := normalizeCommandType(env.CommandType)

	// ── Comandos de energia: confirmar ANTES de executar ──
	//
	// Restart/shutdown reiniciam a máquina no meio da execução: o handler nunca
	// retorna, o result abaixo jamais é publicado e o ack nunca é dado. O
	// servidor então reentrega o comando a cada ~5 min por até 24 h
	// (PendingCommandRedeliveryService) e a máquina reinicia a cada reentrega —
	// loop de reinício observado em produção (54 reboots em ~5 h por um único
	// comando). Confirmando antes, o comando sai da fila de reentrega.
	//
	// Se o reboot NÃO acontecer (PSADT indisponível, usuário adiou, etc.), o
	// handler retorna e o resultado final publicado logo abaixo corrige o
	// estado no servidor.
	earlyConfirmed := false
	if isPowerActionWireType(cmdType) {
		confirmation := natsResultEnvelope{
			DispatchID: env.DispatchID,
			CommandID:  env.CommandID,
			AgentID:    strings.TrimSpace(cfg.AgentID),
			ExitCode:   0,
			Output:     fmt.Sprintf("comando de energia aceito pelo agente (tipo=%s); acao agendada — confirmacao antecipada para evitar reentrega apos o reboot", cmdType),
		}
		if dedupeKey != "" {
			r.completeFanoutDispatch(dedupeKey, confirmation)
		}
		if err := publishJSONResult(nc, subjects.Result, confirmation); err != nil {
			// Sem confirmacao publicada NAO adianta ackar: deixar a mensagem
			// pendente permite a reentrega e o result final ainda sai.
			// IMPORTANTE: o ack antecipado NAO vai para o outbox — ele
			// descreve uma acao "agendada" (exit=0) e, se o drain reenviasse
			// DEPOIS do result final, a API reverteria Failed->Completed.
			// Falha aqui é só log: o result final (logo abaixo, no mesmo
			// fluxo) é que segue para o outbox e corrige o estado.
			r.logf("falha ao publicar confirmacao antecipada do comando de energia (cmdId=%s): %v — ack antecipado descartado (fora do outbox)", env.CommandID, err)
		} else {
			if requiresAck {
				if err := ackNATSMessage(msg); err != nil {
					r.logf("falha ao ack antecipado do comando de energia (cmdId=%s): %v", env.CommandID, err)
				}
			}
			earlyConfirmed = true
			r.logf("power-action confirmado antes da execucao (result+ack) cmdId=%s tipo=%s — evita reentrega apos o reboot", env.CommandID, cmdType)
		}
	}

	exitCode, output, errText := r.executeCommand(ctx, cmdType, env.Payload)
	if len(output) > maxOutputBytes {
		output = output[:maxOutputBytes] + "\n... output truncado ..."
	}

	res := natsResultEnvelope{
		DispatchID:   env.DispatchID,
		CommandID:    env.CommandID,
		AgentID:      strings.TrimSpace(cfg.AgentID),
		ExitCode:     exitCode,
		Output:       output,
		ErrorMessage: errText,
	}
	if dedupeKey != "" {
		// O descomissionamento nunca vira resultado terminal no dedupe (ver
		// shouldCacheCommandResult). A chave é LIBERADA — não apenas não
		// cacheada — para que a próxima reentrega realmente execute de novo.
		//
		// Falha: a máquina continua instalada e o motivo pode ter desaparecido
		// (uninstaller recém-gravado, elevação de volta). Sucesso: o handler
		// responde antes de o uninstaller subir, então um lançamento que falhe
		// depois precisa de nova tentativa.
		//
		// Reexecução duplicada é contida no próprio handler, não no dedupe:
		// agentDecommissionLaunching (CAS em memória) e o marcador persistente
		// agent_decommission_request sobrevivem a reentrega e reboot.
		if shouldCacheCommandResult(cmdType, res.ExitCode) {
			r.completeFanoutDispatch(dedupeKey, res)
		} else {
			r.releaseCommandDedupe(dedupeKey)
			r.logf("dedupe liberado para reentrega de descomissionamento cmdId=%s exitCode=%d", env.CommandID, res.ExitCode)
		}
	}

	if err := publishJSONResult(nc, subjects.Result, res); err != nil {
		r.logf("falha ao publicar result (dispatchId=%s cmd=%s): %v", env.DispatchID, env.CommandID, err)
		r.enqueueCommandResultOutbox("nats", env.DispatchID, env.CommandID, exitCode, output, errText, err)
		return
	}
	if requiresAck && !earlyConfirmed {
		if err := ackNATSMessage(msg); err != nil {
			r.logf("falha ao ack do comando fan-out dispatchId=%s commandId=%s: %v", env.DispatchID, env.CommandID, err)
			return
		}
	}
	r.logf("result NATS publicado dispatchId=%s cmdId=%s exitCode=%d", env.DispatchID, env.CommandID, exitCode)
}

func sanitizeNATSCommandEnvelope(env *natsCommandEnvelope) {
	if env == nil {
		return
	}
	env.DispatchID = strings.TrimSpace(env.DispatchID)
	env.CommandID = strings.TrimSpace(env.CommandID)
	env.TargetScope = strings.ToLower(strings.TrimSpace(env.TargetScope))
	env.TargetClientID = strings.TrimSpace(env.TargetClientID)
	env.TargetSiteID = strings.TrimSpace(env.TargetSiteID)
	env.IssuedAtUTC = strings.TrimSpace(env.IssuedAtUTC)
	env.ExpiresAtUTC = strings.TrimSpace(env.ExpiresAtUTC)
	env.IdempotencyKey = strings.TrimSpace(env.IdempotencyKey)
}

func validateNATSCommandEnvelope(route natsCommandRouteScope, cfg Config, env *natsCommandEnvelope) (*time.Time, error) {
	if env == nil {
		return nil, fmt.Errorf("envelope ausente")
	}
	if normalizeCommandType(env.CommandType) == "" {
		return nil, fmt.Errorf("commandType ausente")
	}

	clientID := strings.TrimSpace(cfg.ClientID)
	siteID := strings.TrimSpace(cfg.SiteID)

	if route.isFanout() {
		if env.DispatchID == "" {
			return nil, fmt.Errorf("dispatchId obrigatorio para fan-out")
		}
		if env.IdempotencyKey == "" {
			return nil, fmt.Errorf("idempotencyKey obrigatorio para fan-out")
		}
		if env.TargetScope != string(route) {
			return nil, fmt.Errorf("targetScope=%q incoerente com subject fan-out %q", env.TargetScope, route)
		}
		if env.IssuedAtUTC == "" {
			return nil, fmt.Errorf("issuedAtUtc obrigatorio para fan-out")
		}
		if _, err := time.Parse(time.RFC3339, env.IssuedAtUTC); err != nil {
			return nil, fmt.Errorf("issuedAtUtc invalido: %w", err)
		}
		switch route {
		case natsCommandRouteSite:
			if env.TargetClientID == "" || env.TargetSiteID == "" {
				return nil, fmt.Errorf("targetClientId e targetSiteId obrigatorios para scope=site")
			}
		case natsCommandRouteClient:
			if env.TargetClientID == "" {
				return nil, fmt.Errorf("targetClientId obrigatorio para scope=client")
			}
		}
	} else {
		if env.CommandID == "" && env.DispatchID == "" {
			return nil, fmt.Errorf("commandId ou dispatchId obrigatorio para unicast")
		}
		if env.TargetScope != "" && env.TargetScope != string(natsCommandRouteAgent) {
			return nil, fmt.Errorf("targetScope=%q invalido para subject unicast", env.TargetScope)
		}
	}

	if env.TargetClientID != "" && clientID != "" && !strings.EqualFold(env.TargetClientID, clientID) {
		return nil, fmt.Errorf("targetClientId=%q nao corresponde ao clientId do agent", env.TargetClientID)
	}
	if env.TargetSiteID != "" && siteID != "" && !strings.EqualFold(env.TargetSiteID, siteID) {
		return nil, fmt.Errorf("targetSiteId=%q nao corresponde ao siteId do agent", env.TargetSiteID)
	}

	if env.ExpiresAtUTC == "" {
		return nil, nil
	}
	expiresAt, err := time.Parse(time.RFC3339, env.ExpiresAtUTC)
	if err != nil {
		return nil, fmt.Errorf("expiresAtUtc invalido: %w", err)
	}
	expiresAt = expiresAt.UTC()
	return &expiresAt, nil
}

func isCommandExpired(expiresAt *time.Time, now time.Time) bool {
	if expiresAt == nil {
		return false
	}
	return !expiresAt.After(now.UTC())
}

func fanoutDedupeKey(env natsCommandEnvelope) string {
	return strings.ToLower(strings.TrimSpace(env.IdempotencyKey)) + "|" + strings.ToLower(strings.TrimSpace(env.DispatchID))
}

// agentCommandDedupePrefix marca as chaves de dedupe de comando endereçado a
// UM agente. Fan-out e unicast compartilham o mesmo store; a persistência em
// disco é aplicada a TODAS as chaves (ver persistCommandDedupe).
const agentCommandDedupePrefix = "agent-cmd:"

// agentDecommissionWireType é o valor wire do comando de descomissionamento.
// Falha nele NÃO pode ser cacheada como resultado terminal no dedupe: o
// servidor reentrega até a confirmação e a máquina precisa de uma nova
// tentativa quando o motivo da falha desaparecer (ver executeAndPublishNATSCommand).
const agentDecommissionWireType = "decommissionagent"

// agentRecoveryWireType é o valor wire do comando de recuperação de fábrica.
// Mesma razão do descomissionamento para NÃO virar resultado terminal no
// dedupe: o handler responde exitCode=0 ANTES de o serviço reiniciar, então um
// sucesso cacheado impediria uma nova tentativa caso o reinício falhasse.
// Espelha app.recoveryWireType (o pacote core não depende da camada app).
const agentRecoveryWireType = "recovery"

// agentCommandDedupeKey identifica um comando endereçado a um único agente.
// Retorna "" quando o envelope não traz CommandId (nada a deduplicar).
func agentCommandDedupeKey(env natsCommandEnvelope) string {
	commandID := strings.ToLower(strings.TrimSpace(env.CommandID))
	if commandID == "" {
		return ""
	}
	return agentCommandDedupePrefix + commandID
}

func fanoutDedupeTTL(expiresAt *time.Time, now time.Time) time.Duration {
	ttl := commandFanoutDedupeDefaultTTL
	if expiresAt != nil {
		delta := expiresAt.UTC().Sub(now.UTC())
		if delta > ttl {
			ttl = delta
		}
	}
	if ttl < commandFanoutDedupeMinTTL {
		ttl = commandFanoutDedupeMinTTL
	}
	if ttl > commandFanoutDedupeMaxTTL {
		ttl = commandFanoutDedupeMaxTTL
	}
	return ttl
}

func (r *Runtime) reserveFanoutDispatch(dedupeKey string, ttl time.Duration) (*natsResultEnvelope, bool) {
	if strings.TrimSpace(dedupeKey) == "" {
		return nil, true
	}
	now := time.Now().UTC()

	r.dedupeMu.Lock()
	r.ensureDedupeLoadedLocked(now)

	for key, entry := range r.fanoutDedupe {
		if !entry.ExpiresAt.After(now) {
			delete(r.fanoutDedupe, key)
		}
	}

	if existing, ok := r.fanoutDedupe[dedupeKey]; ok {
		if existing.Result != nil {
			copyResult := *existing.Result
			r.dedupeMu.Unlock()
			return &copyResult, false
		}
		r.dedupeMu.Unlock()
		return nil, false
	}

	expiresAt := now.Add(ttl)
	r.fanoutDedupe[dedupeKey] = fanoutDedupeRecord{ExpiresAt: expiresAt}
	r.dedupeMu.Unlock()

	// Persiste a reserva: se o processo morrer no meio (reboot do comando de
	// energia), o próximo boot ainda reconhece o comando como já executado.
	r.persistCommandDedupe(dedupeKey, expiresAt, nil)
	return nil, true
}

// ensureDedupeLoadedLocked carrega (uma única vez) o dedupe persistido do
// disco. Chamado com dedupeMu travado. Best-effort: falha de I/O não impede a
// execução do comando — só mantém o dedupe em memória.
func (r *Runtime) ensureDedupeLoadedLocked(now time.Time) {
	if r.dedupeLoaded {
		return
	}
	r.dedupeLoaded = true
	if r.opts.LoadCommandDedupe == nil {
		return
	}

	entries := r.opts.LoadCommandDedupe()
	loaded := 0
	for _, entry := range entries {
		key := strings.TrimSpace(entry.Key)
		if key == "" || !entry.ExpiresAt.After(now) {
			continue
		}
		record := fanoutDedupeRecord{ExpiresAt: entry.ExpiresAt.UTC()}
		if entry.Result != nil {
			envelope := entry.Result.toEnvelope()
			record.Result = &envelope
		}
		r.fanoutDedupe[key] = record
		loaded++
	}
	if loaded > 0 {
		r.logf("[agent] dedupe de comandos restaurado do disco: %d entrada(s) (reentrega apos reboot nao reexecuta)", loaded)
	}
}

// persistCommandDedupe grava uma entrada de dedupe, quando o app injetou o
// hook. Persiste TANTO comandos endereçados a UM agente (prefixo "agent-cmd:",
// reentrega por CommandId) QUANTO chaves de fan-out (idempotencyKey|dispatchId):
// sem persistir o fan-out, um reboot dentro da janela de dedupe (30 min padrão)
// fazia o JetStream reentregar e o comando REEXECUTAR após o reboot — cenário
// do incidente de reboot loop. O teto de 500 entradas do store limita o disco.
func (r *Runtime) persistCommandDedupe(dedupeKey string, expiresAt time.Time, result *natsResultEnvelope) {
	if r.opts.PersistCommandDedupe == nil {
		return
	}
	if strings.TrimSpace(dedupeKey) == "" {
		return
	}

	entry := CommandDedupeEntry{Key: dedupeKey, ExpiresAt: expiresAt.UTC()}
	if result != nil {
		entry.Result = resultSnapshotFromEnvelope(*result)
	}
	if err := r.opts.PersistCommandDedupe(entry); err != nil {
		r.logf("falha ao persistir dedupe de comando cmd=%s: %v", dedupeKey, err)
	}
}

// releaseCommandDedupe libera uma reserva de dedupe SEM cachear resultado, de
// modo que a próxima reentrega do mesmo comando volte a executar. Usado quando
// a execução falhou de forma recuperável (ex.: descomissionamento sem
// uninstaller): manter o resultado de erro faria toda reentrega apenas
// republicar a falha, nunca tentando de novo.
func (r *Runtime) releaseCommandDedupe(dedupeKey string) {
	if strings.TrimSpace(dedupeKey) == "" {
		return
	}

	r.dedupeMu.Lock()
	r.ensureDedupeLoadedLocked(time.Now().UTC())
	delete(r.fanoutDedupe, dedupeKey)
	r.dedupeMu.Unlock()

	// Remove também a cópia persistida: sem isso um reboot restauraria a reserva
	// do disco e a reentrega seguinte ficaria suprimida de novo.
	r.deleteCommandDedupe(dedupeKey)
}

// shouldCacheCommandResult decide se o resultado de um comando vira terminal no
// dedupe (reentrega passa a apenas republicar, sem reexecutar).
//
// Exceções deliberadas: DecommissionAgent e Recovery NUNCA são terminais, nem
// no sucesso. Em ambos o handler responde ANTES de o efeito destrutivo
// acontecer (lançamento do uninstaller / reinício do serviço), então um
// resultado terminal cacheado impediria a nova tentativa que corrige a falha.
//
// No FALHA: o servidor reentrega o comando enquanto não houver confirmação e a
// máquina continua instalada, então a próxima entrega precisa TENTAR DE NOVO (o
// uninstaller pode ter acabado de ser gravado, a elevação pode ter voltado).
// Cachear o erro travava a máquina instalada para sempre.
//
// No SUCESSO: não cachear também é necessário, e por um motivo sutil. O handler
// responde exitCode=0 IMEDIATAMENTE, mas só lança o uninstaller ~5s depois, numa
// goroutine. Se aquele lançamento falhar (CreateProcess negado, binário removido
// por um antivírus no intervalo), o resultado terminal já estaria cacheado e a
// reentrega apenas republicaria "sucesso" — sem nunca tentar de novo, com a
// máquina instalada. Deixar o decommission fora do dedupe fecha a corrida.
//
// Isso é seguro porque a idempotência NÃO depende do dedupe: o handler tem o CAS
// em memória (agentDecommissionLaunching) e o marcador persistente
// (agent_decommission_request), que sobrevivem a reentrega e reboot. E se o
// uninstaller já tiver concluído, não existe mais agente na máquina para receber
// a reentrega.
func shouldCacheCommandResult(cmdType string, exitCode int) bool {
	if cmdType == agentDecommissionWireType || cmdType == agentRecoveryWireType {
		return false
	}
	return true
}

// deleteCommandDedupe remove a cópia persistida de uma entrada de dedupe.
// Best-effort: falha de I/O só é logada (o dedupe em memória já foi liberado).
func (r *Runtime) deleteCommandDedupe(dedupeKey string) {
	if r.opts.DeleteCommandDedupe == nil || strings.TrimSpace(dedupeKey) == "" {
		return
	}
	if err := r.opts.DeleteCommandDedupe(dedupeKey); err != nil {
		r.logf("falha ao remover dedupe persistido cmd=%s: %v", dedupeKey, err)
	}
}

func (r *Runtime) completeFanoutDispatch(dedupeKey string, result natsResultEnvelope) {
	if strings.TrimSpace(dedupeKey) == "" {
		return
	}
	now := time.Now().UTC()

	r.dedupeMu.Lock()
	r.ensureDedupeLoadedLocked(now)

	entry, ok := r.fanoutDedupe[dedupeKey]
	if !ok {
		entry = fanoutDedupeRecord{ExpiresAt: now.Add(commandFanoutDedupeDefaultTTL)}
	}
	if !entry.ExpiresAt.After(now) {
		entry.ExpiresAt = now.Add(commandFanoutDedupeMinTTL)
	}
	copyResult := result
	entry.Result = &copyResult
	r.fanoutDedupe[dedupeKey] = entry
	expiresAt := entry.ExpiresAt
	r.dedupeMu.Unlock()

	// Persiste o resultado junto da chave: numa reentrega pós-reboot o agente
	// republica esse result (em vez de reexecutar o comando) e consegue ackar.
	r.persistCommandDedupe(dedupeKey, expiresAt, &result)
}

func ackNATSMessage(msg *nats.Msg) error {
	if msg == nil {
		return nil
	}
	return msg.Ack()
}

func (r *Runtime) natsSyncPingHandler() func(msg *nats.Msg) {
	return func(msg *nats.Msg) {
		r.msgRxSyncPing.Add(1)
		var ping SyncPing
		if err := json.Unmarshal(msg.Data, &ping); err != nil {
			r.logf("mensagem de sync ping NATS invalida: %v", err)
			return
		}
		r.emitSyncPing(ping)
	}
}

func (r *Runtime) natsGlobalPongHandler(globalPongReceived chan<- time.Time) func(msg *nats.Msg) {
	return func(msg *nats.Msg) {
		r.msgRxGlobalPong.Add(1)
		pong, err := parseGlobalPongMessage(msg.Data)
		if err != nil {
			r.logf("mensagem de global pong NATS invalida: %v", err)
			return
		}
		receivedAt := time.Now().UTC()
		pong.ReceivedAt = receivedAt
		if globalPongReceived != nil {
			select {
			case globalPongReceived <- receivedAt:
			default:
			}
		}
		r.emitGlobalPong(pong)
	}
}

func (r *Runtime) natsP2PDiscoveryHandler() func(msg *nats.Msg) {
	return func(msg *nats.Msg) {
		r.msgRxP2P.Add(1)
		snapshot, err := parseP2PDiscoverySnapshot(msg.Data)
		if err != nil {
			r.logf("mensagem de discovery P2P NATS invalida: %v", err)
			return
		}
		snapshot.ReceivedAt = time.Now().UTC()
		if r.opts.OnP2PDiscoverySnapshot != nil {
			r.opts.OnP2PDiscoverySnapshot(snapshot)
		}
	}
}

func (r *Runtime) natsP2PEventHandler() func(msg *nats.Msg) {
	return func(msg *nats.Msg) {
		r.msgRxP2P.Add(1)
		var event PeerEventMessage
		if err := json.Unmarshal(msg.Data, &event); err != nil {
			r.logf("mensagem de evento P2P NATS invalida: %v", err)
			return
		}
		if r.opts.OnP2PEvent != nil {
			r.opts.OnP2PEvent(event)
		}
	}
}

// â”€â”€â”€ NATS Event Loop â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func (r *Runtime) runNATSEventLoop(ctx context.Context, nc *nats.Conn, cfg Config, subjects natsSubjects, ipAddr string, globalPongReceived <-chan time.Time, transportLabel string) error {
	heartbeatInterval := heartbeatEvery
	if cfg.HeartbeatInterval > 0 {
		heartbeatInterval = time.Duration(cfg.HeartbeatInterval) * time.Second
	}
	heartbeatTicker := time.NewTicker(heartbeatInterval)
	defer heartbeatTicker.Stop()
	drainTicker := time.NewTicker(commandResultDrainEvery)
	defer drainTicker.Stop()
	globalPongWatchdogTicker := time.NewTicker(globalPongWatchdogEvery)
	defer globalPongWatchdogTicker.Stop()

	// Quando conectado via NATS sobre WebSocket (wss), tenta periodicamente
	// voltar ao NATS nativo (nats://). Se o probe tiver sucesso, encerra a
	// sessão atual para que o loop Run reinicie e priorize o NATS nativo.
	// Usa um canal (nil quando não aplicável) em vez de um ponteiro de ticker:
	// um canal nil desabilita o case no select sem causar nil pointer dereference.
	var nativeNATSRecheckCh <-chan time.Time
	if isWSSLabel(transportLabel) && strings.TrimSpace(cfg.NatsServer) != "" {
		nativeNATSRecheckTicker := time.NewTicker(nativeNATSRecheckEvery)
		defer nativeNATSRecheckTicker.Stop()
		nativeNATSRecheckCh = nativeNATSRecheckTicker.C
		r.logf("[transport][nats] conectado via %s — recheck periodico do NATS nativo a cada %s", transportLabel, nativeNATSRecheckEvery)
	}

	connectedAt := time.Now().UTC()
	lastIPRefresh := time.Now()
	var lastGlobalPongAt time.Time

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.reloadCh:
			return fmt.Errorf("reload solicitado")
		case receivedAt := <-globalPongReceived:
			if receivedAt.IsZero() {
				receivedAt = time.Now().UTC()
			}
			lastGlobalPongAt = receivedAt.UTC()
		case <-heartbeatTicker.C:
			if time.Since(lastIPRefresh) >= 5*time.Minute {
				if fresh := detectLocalIP(); fresh != "" {
					ipAddr = fresh
				}
				lastIPRefresh = time.Now()
			}
			r.sendHeartbeatNATS(nc, subjects.Heartbeat, cfg, ipAddr)
		case forceDone := <-r.forceHeartbeatCh:
			r.sendHeartbeatNATS(nc, subjects.Heartbeat, cfg, ipAddr)
			forceDone <- struct{}{}
		case <-drainTicker.C:
			r.drainCommandResultOutbox(ctx, "nats", func(item CommandResultOutboxItem) error {
				res := natsResultEnvelope{
					DispatchID:   item.DispatchID,
					CommandID:    item.CommandID,
					AgentID:      strings.TrimSpace(cfg.AgentID),
					ExitCode:     item.ExitCode,
					Output:       item.Output,
					ErrorMessage: item.ErrorMessage,
				}
				return publishJSONResult(nc, subjects.Result, res)
			})
		case <-nativeNATSRecheckCh:
			if r.probeNativeNATS(cfg) {
				r.logf("[transport][nats] NATS nativo disponivel (%s) — alternando de %s para nats://", cfg.NatsServer, transportLabel)
				return fmt.Errorf("NATS nativo disponivel — alternando de %s para nats://", transportLabel)
			}
		case <-globalPongWatchdogTicker.C:
			status := nc.Status()
			if status == nats.CONNECTING || status == nats.RECONNECTING {
				// Queda de transporte persistente além da carência: encerra a
				// sessão para o Run marcar offline (erro não planejado). Sem
				// isto, a UI/tray ficavam "online" por até ~6min com o servidor
				// fora do ar, porque o cliente NATS reconecta para sempre.
				if down := r.transportDownSince.Load(); transportDownBeyondGrace(time.Now(), down, transportDownGrace) {
					age := time.Since(time.Unix(0, down)).Round(time.Second)
					r.logf("[heartbeat][nats] transporte indisponivel ha %s (status=%s) — encerrando sessao para marcar offline", age, status)
					return fmt.Errorf("transporte NATS indisponivel ha %s", age)
				}
				continue
			}
			if status == nats.CLOSED {
				return fmt.Errorf("conexao NATS encerrada")
			}

			// Relatório periódico de saúde das mensagens de entrada. Ajuda a
			// distinguir "servidor não publica" de "agente não recebe nada".
			r.logDiagnosticReport("watchdog global pong")
			r.logDecommissionStateDiagnostic()

			now := time.Now().UTC()
			if reconnect, age := shouldReconnectForMissingGlobalPong(now, connectedAt, lastGlobalPongAt); reconnect {
				roundedAge := age.Round(time.Second)
				if lastGlobalPongAt.IsZero() {
					r.logf("[heartbeat][nats] watchdog de global pong: sem tenant.global.pong desde conexao (%s) — forçando reconexao", roundedAge)
				} else {
					r.logf("[heartbeat][nats] watchdog de global pong: sem tenant.global.pong ha %s — forçando reconexao", roundedAge)
				}
				return fmt.Errorf("watchdog global pong: sem sinal recente (%s)", roundedAge)
			}
		}
	}
}

func shouldReconnectForMissingGlobalPong(now, connectedAt, lastGlobalPongAt time.Time) (bool, time.Duration) {
	reference := connectedAt
	if !lastGlobalPongAt.IsZero() {
		reference = lastGlobalPongAt
	}
	if reference.IsZero() || now.Before(reference) {
		return false, 0
	}
	age := now.Sub(reference)
	return age > globalPongReconnectAfter, age
}

// isWSSLabel reports whether a transport label refers to NATS over WebSocket.
func isWSSLabel(transportLabel string) bool {
	switch strings.ToLower(strings.TrimSpace(transportLabel)) {
	case "nats-ws", "nats-wss", "nats-ws/wss":
		return true
	default:
		return false
	}
}

// probeNativeNATS tenta uma conexão curta ao NATS nativo (nats://) para verificar
// se ele voltou a ficar disponível. Retorna true se a conexão foi bem-sucedida.
// A conexão é fechada imediatamente após o sucesso — o loop Run fará a troca real.
func (r *Runtime) probeNativeNATS(cfg Config) bool {
	server := strings.TrimSpace(cfg.NatsServer)
	if server == "" {
		return false
	}
	natsURL, err := normalizeNATSURL(server)
	if err != nil {
		return false
	}
	authToken, err := netutil.NormalizeAgentToken(cfg.AuthToken)
	if err != nil {
		return false
	}

	opts := []nats.Option{
		nats.Name("discovery-agent-probe-" + cfg.AgentID),
		nats.Timeout(connectAttemptTimeout),
		nats.MaxReconnects(0),
		nats.Token(authToken),
	}
	nc, err := nats.Connect(natsURL, opts...)
	if err != nil {
		r.logf("[transport][nats] probe NATS nativo falhou (%s): %v", natsURL, err)
		return false
	}
	defer nc.Close()
	r.logf("[transport][nats] probe NATS nativo OK (%s)", natsURL)
	return true
}

// â”€â”€â”€ NATS Subjects â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€â”€

func resolveNATSSubjects(cfg Config) (natsSubjects, error) {
	clientID, err := canonicalSubjectSegment("clientId", cfg.ClientID)
	if err != nil {
		return natsSubjects{}, err
	}
	siteID, err := canonicalSubjectSegment("siteId", cfg.SiteID)
	if err != nil {
		return natsSubjects{}, err
	}
	agentID, err := canonicalSubjectSegment("agentId", cfg.AgentID)
	if err != nil {
		return natsSubjects{}, err
	}
	prefix := fmt.Sprintf("tenant.%s.site.%s.agent.%s", clientID, siteID, agentID)
	return natsSubjects{
		ClientID:            clientID,
		SiteID:              siteID,
		AgentID:             agentID,
		CommandAgent:        prefix + ".command",
		CommandSiteFanout:   fmt.Sprintf("tenant.%s.site.%s.agents.command", clientID, siteID),
		CommandClientFanout: fmt.Sprintf("tenant.%s.agents.command", clientID),
		CommandGlobalFanout: "tenant.global.agents.command",
		GlobalPong:          "tenant.global.pong",
		Heartbeat:           prefix + ".heartbeat",
		Result:              prefix + ".result",
		Hardware:            prefix + ".hardware",
		RemoteDebugLog:      prefix + ".remote-debug.log",
		RemoteDebugControl:  prefix + ".remote-debug.control",
		SyncPing:            prefix + ".sync.ping",
		P2PDiscovery:        fmt.Sprintf("tenant.%s.site.%s.p2p.discovery", clientID, siteID),
		P2PEvents:           fmt.Sprintf("tenant.%s.p2p.events", clientID),
		SupportChatServer:   prefix + ".supportchat.server",
		SupportChatAgent:    prefix + ".supportchat.agent",
	}, nil
}

func validateCanonicalNATSContext(cfg Config) error {
	if !guidPattern.MatchString(strings.TrimSpace(cfg.AgentID)) {
		return fmt.Errorf("agentId ausente ou invalido para NATS canônico")
	}
	if _, err := canonicalSubjectSegment("clientId", cfg.ClientID); err != nil {
		return err
	}
	if _, err := canonicalSubjectSegment("siteId", cfg.SiteID); err != nil {
		return err
	}
	return nil
}

func canonicalSubjectSegment(name, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s ausente para subject NATS canônico", name)
	}
	if strings.ContainsAny(value, ".*> \t\r\n") {
		return "", fmt.Errorf("%s invalido para subject NATS canônico", name)
	}
	return value, nil
}

func stripSubjectHyphens(value string) string {
	return strings.ReplaceAll(value, "-", "")
}

func publishJSON(nc *nats.Conn, subject string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return nc.Publish(subject, b)
}

// publishJSONResult publica o RESULTADO de um comando confirmando a entrega no
// servidor.
//
// nc.Publish é assíncrono: enfileira no buffer local e retorna nil mesmo quando
// o servidor vai recusar a mensagem (permissions violation) ou quando a conexão
// já caiu. Sem confirmação, o agente logava "result NATS publicado" e o servidor
// nunca recebia nada — o comando ficava sem completed_at/exit_code no dashboard
// (caso real do debug remoto, 2026-09-24) e o diagnóstico era impossível: cada
// lado jurava ter feito a sua parte. Com o flush a falha vira erro de verdade e
// o chamador manda o resultado para o outbox de reenvio.
//
// Só um erro NOVO é reportado: LastError() devolve nc.err, que é "sticky" (um
// permissions violation antigo, em qualquer subject, permanece até a conexão
// reconectar). Comparar antes/depois evita reprovar todo publish seguinte por
// causa de um erro antigo e alheio a esta mensagem.
func publishJSONResult(nc *nats.Conn, subject string, payload any) error {
	before := nc.LastError()

	if err := publishJSON(nc, subject, payload); err != nil {
		return err
	}
	if err := nc.FlushTimeout(2 * time.Second); err != nil {
		return err
	}

	after := nc.LastError()
	if after != nil && !errors.Is(after, before) {
		return fmt.Errorf("servidor recusou o publish em %q: %w", subject, after)
	}
	return nil
}

func parseP2PDiscoverySnapshot(data []byte) (P2PDiscoverySnapshot, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return P2PDiscoverySnapshot{}, err
	}

	var snapshot P2PDiscoverySnapshot
	if err := decodeP2PDiscoveryField(raw, &snapshot.Sequence, "sequence", "Sequence"); err != nil {
		return P2PDiscoverySnapshot{}, fmt.Errorf("sequence invalido: %w", err)
	}
	if err := decodeP2PDiscoveryField(raw, &snapshot.TTLSeconds, "ttlSeconds", "TTLSeconds"); err != nil {
		return P2PDiscoverySnapshot{}, fmt.Errorf("ttlSeconds invalido: %w", err)
	}
	var peersRaw []map[string]json.RawMessage
	if err := decodeP2PDiscoveryField(raw, &peersRaw, "peers", "Peers"); err != nil {
		return P2PDiscoverySnapshot{}, fmt.Errorf("peers invalido: %w", err)
	}
	if len(peersRaw) == 0 {
		return P2PDiscoverySnapshot{}, fmt.Errorf("snapshot sem peers")
	}

	snapshot.Peers = make([]P2PDiscoveryPeer, 0, len(peersRaw))
	for _, item := range peersRaw {
		var peer P2PDiscoveryPeer
		if err := decodeP2PDiscoveryField(item, &peer.AgentID, "agentId", "AgentID", "AgentId"); err != nil {
			return P2PDiscoverySnapshot{}, fmt.Errorf("agentId invalido: %w", err)
		}
		if err := decodeP2PDiscoveryField(item, &peer.PeerID, "peerId", "PeerID", "PeerId"); err != nil {
			return P2PDiscoverySnapshot{}, fmt.Errorf("peerId invalido: %w", err)
		}
		if err := decodeP2PDiscoveryField(item, &peer.Addrs, "addrs", "Addrs"); err != nil {
			return P2PDiscoverySnapshot{}, fmt.Errorf("addrs invalido: %w", err)
		}
		if err := decodeP2PDiscoveryField(item, &peer.Port, "port", "Port"); err != nil {
			return P2PDiscoverySnapshot{}, fmt.Errorf("port invalido: %w", err)
		}
		peer.AgentID = strings.TrimSpace(peer.AgentID)
		peer.PeerID = strings.TrimSpace(peer.PeerID)
		cleanAddrs := make([]string, 0, len(peer.Addrs))
		for _, addr := range peer.Addrs {
			if trimmed := strings.TrimSpace(addr); trimmed != "" {
				cleanAddrs = append(cleanAddrs, trimmed)
			}
		}
		peer.Addrs = cleanAddrs
		snapshot.Peers = append(snapshot.Peers, peer)
	}
	if snapshot.TTLSeconds <= 0 {
		snapshot.TTLSeconds = 120
	}
	return snapshot, nil
}

func parseGlobalPongMessage(data []byte) (GlobalPongMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return GlobalPongMessage{}, err
	}

	var pong GlobalPongMessage
	if err := decodeP2PDiscoveryField(raw, &pong.EventType, "eventType", "EventType"); err != nil {
		return GlobalPongMessage{}, fmt.Errorf("eventType invalido: %w", err)
	}
	pong.EventType = strings.TrimSpace(pong.EventType)
	if pong.EventType == "" {
		pong.EventType = "pong"
	}
	if !strings.EqualFold(pong.EventType, "pong") {
		return GlobalPongMessage{}, fmt.Errorf("eventType %q invalido para global pong", pong.EventType)
	}
	if err := decodeP2PDiscoveryField(raw, &pong.ServerTimeUTC, "serverTimeUtc", "ServerTimeUtc", "ServerTimeUTC"); err != nil {
		return GlobalPongMessage{}, fmt.Errorf("serverTimeUtc invalido: %w", err)
	}
	pong.ServerTimeUTC = strings.TrimSpace(pong.ServerTimeUTC)
	if err := decodeGlobalPongServerOverloaded(raw, &pong.ServerOverloaded, "serverOverloaded", "ServerOverloaded"); err != nil {
		return GlobalPongMessage{}, fmt.Errorf("serverOverloaded invalido: %w", err)
	}

	return pong, nil
}

func decodeGlobalPongServerOverloaded(raw map[string]json.RawMessage, dest **bool, keys ...string) error {
	for _, key := range keys {
		value, ok := raw[key]
		if !ok {
			continue
		}

		trimmed := bytes.TrimSpace(value)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			*dest = nil
			return nil
		}

		var boolValue bool
		if err := json.Unmarshal(trimmed, &boolValue); err == nil {
			v := boolValue
			*dest = &v
			return nil
		}

		var textValue string
		if err := json.Unmarshal(trimmed, &textValue); err == nil {
			switch strings.ToLower(strings.TrimSpace(textValue)) {
			case "", "null":
				*dest = nil
				return nil
			case "true":
				v := true
				*dest = &v
				return nil
			case "false":
				v := false
				*dest = &v
				return nil
			}
		}

		return fmt.Errorf("valor nao suportado: %s", string(trimmed))
	}

	return nil
}

func decodeP2PDiscoveryField(raw map[string]json.RawMessage, dest any, keys ...string) error {
	for _, key := range keys {
		value, ok := raw[key]
		if !ok {
			continue
		}
		if len(bytes.TrimSpace(value)) == 0 || string(bytes.TrimSpace(value)) == "null" {
			return nil
		}
		return json.Unmarshal(value, dest)
	}
	return nil
}
