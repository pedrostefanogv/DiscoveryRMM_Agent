//go:build linux

package remotesession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/netproxy"
	"discovery/app/core/safego"
	"discovery/app/core/sessioncontrol"
	"discovery/app/core/sessionlive"
)

type linuxSessionCloseReasonError struct {
	reason string
	err    error
}

func (e *linuxSessionCloseReasonError) Error() string { return e.err.Error() }
func (e *linuxSessionCloseReasonError) Unwrap() error { return e.err }

// Session representa uma sessão remota ativa no agente Linux headless.
type Session struct {
	ID              string         `json:"sessionId"`
	Kind            string         `json:"kind"`
	Meta            map[string]any `json:"-"`
	StartedAt       time.Time      `json:"startedAtUtc"`
	ExpiresAt       time.Time      `json:"expiresAtUtc"`
	initialDeadline time.Time
	maxDeadline     time.Time
	ttl             time.Duration

	cancel     context.CancelFunc
	stopFn     func()
	banner     SessionBanner
	screenSess *LinuxScreenSession
	live       *sessionlive.Peer
	runner     *sessionlive.Runner
	controlSub *nats.Subscription
	controlSeq atomic.Uint64

	endOnce   sync.Once
	closeOnce sync.Once
	rtc       *linuxWebRtcHandle
}

func (s *Session) notifyEnded(cb func(sessionID, reason string), reason string) {
	if s == nil || cb == nil {
		return
	}
	s.endOnce.Do(func() {
		cb(s.ID, reason)
	})
}

func (s *Session) unsubControl() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		if s.controlSub != nil {
			_ = s.controlSub.Unsubscribe()
		}
	})
}

// Manager gerencia sessões remotas headless no Linux (terminal, files, processes/services, proxy).
type Manager struct {
	mu       sync.RWMutex
	nc       *nats.Conn
	tenantID string
	siteID   string
	agentID  string

	sessions              map[string]*Session
	onStarted             func(sessionID, kind string)
	onEnded               func(sessionID, reason string)
	proxyAuditReporter    func(ctx context.Context, sessionID, host string, port int, allowed bool, reason, mode string) error
	consentPrompt         func(context.Context, ConsentRequest) ConsentDecision
	consentReporter       func(context.Context, string, ConsentDecision) error
	interactiveUser       func() string
	newBanner             func(BannerOptions) (SessionBanner, error)
	sessionStatus         RemoteSessionStatusFetcher
	screenCapturerFactory LinuxScreenCapturerFactory

	consentMu        sync.Mutex
	consentCancel    context.CancelFunc
	consentSessionID string
}

// SetProxyAuditReporter injeta o reporte de destino do proxy ao servidor
// (HTTP agent-auth). Sem ele a auditoria de conexão do proxy fica inativa.
func (m *Manager) SetProxyAuditReporter(fn func(ctx context.Context, sessionID, host string, port int, allowed bool, reason, mode string) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proxyAuditReporter = fn
}

func (m *Manager) SetConsentPrompt(fn func(context.Context, ConsentRequest) ConsentDecision) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.consentPrompt = fn
}

func (m *Manager) SetConsentReporter(fn func(context.Context, string, ConsentDecision) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.consentReporter = fn
}

func (m *Manager) SetInteractiveUser(fn func() string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.interactiveUser = fn
}

func (m *Manager) SetBannerFactory(fn func(BannerOptions) (SessionBanner, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.newBanner = fn
}

func (m *Manager) SetSessionStatusFetcher(fn RemoteSessionStatusFetcher) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessionStatus = fn
}

func (m *Manager) SetScreenCapturerFactory(fn LinuxScreenCapturerFactory) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.screenCapturerFactory = fn
}

// StopByUser encerra a sessão a pedido do usuário local (banner).
func (m *Manager) StopByUser(sessionID, reason string) {
	m.stopSession(sessionID, reason)
}

func NewManager(nc *nats.Conn) *Manager {
	return &Manager{
		nc:       nc,
		sessions: make(map[string]*Session),
	}
}

func (m *Manager) SetNatsConn(nc *nats.Conn, tenantID, siteID, agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nc = nc
	m.tenantID = tenantID
	m.siteID = siteID
	m.agentID = agentID
}

func (m *Manager) SetCallbacks(onStarted func(sessionID, kind string), onEnded func(sessionID, reason string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onStarted = onStarted
	m.onEnded = onEnded
}

func (m *Manager) ServiceName() string { return "remotesession.Manager(linux)" }

func (m *Manager) Startup(_ context.Context) error { return nil }

func (m *Manager) Shutdown() error {
	m.cancelPendingConsent()
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()

	for _, id := range ids {
		m.stopSession(id, "shutdown")
	}
	return nil
}

func (m *Manager) CountActive() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sessions)
}

func (m *Manager) HasSession(sessionID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.sessions[sessionID]
	return ok
}

func (m *Manager) HandleCommand(ctx context.Context, payload map[string]any) (bool, string) {
	action := strings.ToLower(strings.TrimSpace(toString(payload["action"])))
	sessionID := strings.TrimSpace(toString(payload["sessionId"]))
	kind := ParseRemoteSessionKind(payload["kind"])

	if !validSessionIDCharset(sessionID) {
		return false, "sessionId inválido"
	}

	switch action {
	case "stop":
		m.stopSession(sessionID, "stopped-by-server")
		return true, ""
	case "start", "":
		return m.startSession(ctx, sessionID, kind, payload)
	case "quality":
		return m.handleQuality(sessionID, payload)
	case "bandwidth":
		return m.handleBandwidth(sessionID, payload)
	default:
		return false, fmt.Sprintf("ação remota desconhecida: %s", action)
	}
}

func (m *Manager) handleQuality(sessionID string, payload map[string]any) (bool, string) {
	m.mu.RLock()
	sess, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	if !ok || sess.screenSess == nil {
		return false, "sessão de tela não encontrada"
	}
	qm := sess.screenSess.QualityManager()
	if qm == nil {
		return false, "quality manager indisponível"
	}
	if profile := strings.TrimSpace(toString(payload["quality"])); profile != "" {
		qm.SetProfile(profile)
	}
	if imageQ := toInt(payload["imageQuality"], 0); imageQ > 0 {
		qm.SetImageQuality(imageQ)
	}
	if maxFps, ok := payload["maxFps"]; ok {
		qm.SetMaxFps(toInt(maxFps, 0))
	}
	return true, ""
}

func (m *Manager) handleBandwidth(sessionID string, payload map[string]any) (bool, string) {
	m.mu.RLock()
	sess, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	if !ok || sess.screenSess == nil {
		return false, "sessão de tela não encontrada"
	}
	bg := sess.screenSess.BandwidthGate()
	if bg == nil {
		return false, "bandwidth gate indisponível"
	}
	kbps := toInt(payload["maxKbps"], -1)
	if mode := strings.TrimSpace(toString(payload["mode"])); mode != "" {
		bg.SetMode(BandwidthMode(strings.ToLower(mode)), float64(kbps))
		return true, ""
	}
	if kbps >= 0 {
		bg.SetCeiling(float64(kbps))
	}
	return true, ""
}

type linuxLivenessConfig struct {
	PingIntervalSeconds    int
	MissedPingsBeforeClose int
	InitialGraceSeconds    int
}

func parseLinuxLivenessConfig(raw any) linuxLivenessConfig {
	cfg := linuxLivenessConfig{PingIntervalSeconds: 5, MissedPingsBeforeClose: 3, InitialGraceSeconds: 60}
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

func sameLinuxSessionID(a, b string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
	}
	return norm(a) == norm(b)
}

func (m *Manager) sendControl(stream *NatsStreamHandler, sess *Session, typ string, payload map[string]any) {
	if stream == nil || sess == nil {
		return
	}
	seq := sess.controlSeq.Add(1)
	env := sessioncontrol.NewEnvelope(sessioncontrol.RoleAgent, typ, sess.ID, seq, payload)
	raw, err := sessioncontrol.Encode(env, sessioncontrol.RemoteSessionTypes)
	if err != nil {
		log.Printf("[remote-session-linux] falha ao codificar controle %s: %v", typ, err)
		return
	}
	if err := stream.PublishControl(sess.ID, raw); err != nil && typ != "closed" {
		log.Printf("[remote-session-linux] falha ao publicar controle %s: %v", typ, err)
	}
}

func (m *Manager) handleControlFrame(stream *NatsStreamHandler, sess *Session, raw []byte) {
	if sess == nil {
		return
	}
	env, err := sessioncontrol.Decode(raw, sessioncontrol.RemoteSessionTypes)
	if err != nil {
		// Fallback para rtt-ping / ping legado.
		if len(raw) > sessioncontrol.MaxEnvelopeBytes {
			return
		}
		var legacy struct {
			Type string   `json:"type"`
			Ts   *float64 `json:"ts"`
		}
		if jerr := json.Unmarshal(raw, &legacy); jerr != nil {
			return
		}
		switch strings.ToLower(strings.TrimSpace(legacy.Type)) {
		case "rtt-ping":
			if legacy.Ts != nil && stream != nil {
				if pongRaw, merr := json.Marshal(map[string]any{"type": "rtt-pong", "ts": *legacy.Ts}); merr == nil {
					_ = stream.PublishRawEvent(sess.ID, pongRaw)
				}
			}
		case "ping":
			var p map[string]any
			if legacy.Ts != nil {
				p = map[string]any{"ts": *legacy.Ts}
			}
			m.sendControl(stream, sess, "pong", p)
		}
		return
	}

	if env.SessionID != "" && !sameLinuxSessionID(env.SessionID, sess.ID) {
		return
	}
	if env.From == sessioncontrol.RoleAgent {
		return // eco do próprio agente
	}

	if sess.live != nil && env.From == sessioncontrol.RoleViewer && (env.Type == "ping" || env.Type == "pong") {
		sess.live.NotePeerSignal(time.Now().UTC())
	}

	switch env.Type {
	case "ping":
		var replyPayload map[string]any
		if env.Payload != nil {
			if ts, ok := env.Payload["ts"]; ok {
				replyPayload = map[string]any{"ts": ts}
			}
		}
		m.sendControl(stream, sess, "pong", replyPayload)
	case "keyframe":
		if sess.screenSess != nil {
			sess.screenSess.RequestKeyFrame()
		}
	case ControlTypeWebRtcReady:
		if env.From == sessioncontrol.RoleViewer && sess.rtc != nil {
			log.Printf("[webrtc-linux] viewer pronto: reenviando transport_info session=%s", sess.ID)
			sess.rtc.publishTransportInfo()
		}
	}
}

func (m *Manager) startSession(ctx context.Context, sessionID, kind string, payload map[string]any) (bool, string) {
	m.mu.RLock()
	nc, tenantID, siteID, agentID := m.nc, m.tenantID, m.siteID, m.agentID
	onStarted, onEnded := m.onStarted, m.onEnded
	bannerFactory := m.newBanner
	screenFactory := m.screenCapturerFactory
	m.mu.RUnlock()

	if nc == nil || tenantID == "" || siteID == "" || agentID == "" {
		return false, "conexão NATS indisponível para sessão remota"
	}

	rights := ParseRemoteSessionRights(payload["rights"])

	switch kind {
	case "rdp", "registry":
		return false, fmt.Sprintf("sessão %q não suportada em host Linux", kind)
	case KindScreen, KindAll:
		if screenFactory == nil {
			return false, "captura de tela Linux não disponível neste host"
		}
		// Consentimento obrigatório (fail-closed) para screen/all antes de abrir sessão.
		if ok, reason := m.runConsentGate(ctx, sessionID, payload); !ok {
			return false, reason
		}
	case KindProxy:
		if rights.Has(RightsNoProxy) {
			log.Printf("[remote-session-linux] startSession: proxy bloqueado por rights (NoProxy) sessionId=%s", sessionID)
			return false, "proxy bloqueado por restrição da sessão (NoProxy)"
		}
	case "terminal", "files", "processes", "services":
	default:
		return false, fmt.Sprintf("tipo de sessão remota não suportado no Linux: %q", kind)
	}

	// Encerra sessão anterior com o mesmo ID se existir.
	m.stopSession(sessionID, "replaced")

	now := time.Now().UTC()
	expiresAt, _ := time.Parse(time.RFC3339, toString(payload["expiresAtUtc"]))
	if expiresAt.IsZero() || !expiresAt.After(now) {
		expiresAt = now.Add(30 * time.Minute)
	}
	expiresAt = expiresAt.UTC()

	maxExpiresAt, _ := time.Parse(time.RFC3339, toString(payload["maxExpiresAtUtc"]))
	if maxExpiresAt.IsZero() || !maxExpiresAt.After(now) {
		maxExpiresAt = expiresAt
	}
	maxExpiresAt = maxExpiresAt.UTC()
	// Teto absoluto defensivo para evitar sessões/PTYs zumbis indefinidos.
	if maxCap := now.Add(24 * time.Hour); maxExpiresAt.After(maxCap) {
		maxExpiresAt = maxCap
	}

	renewalTTL := expiresAt.Sub(now)
	if renewalTTL <= 0 {
		renewalTTL = 30 * time.Minute
	}

	liveness := parseLinuxLivenessConfig(payload["liveness"])
	livePeer := sessionlive.NewPeer(sessionlive.Config{
		Interval:               time.Duration(liveness.PingIntervalSeconds) * time.Second,
		MissesAllowed:          liveness.MissedPingsBeforeClose,
		InitialGrace:           time.Duration(liveness.InitialGraceSeconds) * time.Second,
		MaxDeadline:            maxExpiresAt,
		CloseWithoutPeerSignal: false,
	}, now)

	stream := NewNatsStreamHandler(nc, tenantID, siteID, agentID)
	sctx, cancel := context.WithDeadline(context.Background(), maxExpiresAt)

	sess := &Session{
		ID:              sessionID,
		Kind:            kind,
		Meta:            payload,
		StartedAt:       now,
		ExpiresAt:       expiresAt,
		initialDeadline: expiresAt,
		maxDeadline:     maxExpiresAt,
		ttl:             renewalTTL,
		cancel:          cancel,
		live:            livePeer,
	}

	// Canal .control: ping/pong de liveness no envelope tipado (sessioncontrol).
	ctrlSub, cerr := stream.SubscribeToControl(sessionID, func(raw []byte) {
		m.handleControlFrame(stream, sess, raw)
	})
	if cerr != nil {
		cancel()
		_ = stream.PublishEvent(sessionID, "error", map[string]string{
			"scope": "control",
			"error": cerr.Error(),
		})
		_ = stream.PublishEvent(sessionID, "closed", map[string]string{"reason": "subscribe-control-failed"})
		return false, "subscribe control: " + cerr.Error()
	}
	sess.controlSub = ctrlSub

	var runFn func() error
	var rtc *linuxWebRtcHandle
	switch kind {
	case KindScreen, KindAll:
		deps, derr := screenFactory(sctx, sessionID, payload)
		if derr != nil {
			sess.unsubControl()
			cancel()
			_ = stream.PublishEvent(sessionID, "error", map[string]string{
				"scope": "screen",
				"error": derr.Error(),
			})
			_ = stream.PublishEvent(sessionID, "closed", map[string]string{"reason": "screen-init-failed"})
			return false, "iniciar captura de tela Linux: " + derr.Error()
		}
		ss := NewLinuxScreenSession(sessionID, stream, deps)
		sess.screenSess = ss
		rtc = attachLinuxWebRtcWithControl(stream, sessionID, kind, payload, ss.HandleWebRtcInput, nil, nil, nil)
		sess.rtc = rtc
		if rtc != nil {
			ss.SetWebRtcSendFrame(rtc.SendMediaFrame)
		}
		if bannerCfg := ParseBannerConfig(payload); bannerCfg != nil && bannerCfg.Enabled && bannerFactory != nil {
			if b, berr := bannerFactory(BannerOptions{
				SessionID:       sessionID,
				Operator:        bannerCfg.Operator,
				Text:            bannerCfg.Text,
				BrandName:       bannerCfg.BrandName,
				AccentColor:     bannerCfg.AccentColor,
				AllowDisconnect: bannerCfg.AllowDisconnect,
			}); berr == nil {
				sess.banner = b
			}
		}
		sess.stopFn = ss.Stop
		runFn = func() error { return ss.Start(sctx) }
	case "terminal":
		shellKind := toString(payload["shell"])
		st := NewSessionTerminalLinux(sessionID, stream, shellKind)
		cols := toInt(payload["termCols"], 120)
		rows := toInt(payload["termRows"], 40)
		st.SetInitialSize(cols, rows)
		rtc = attachLinuxWebRtc(stream, sessionID, kind, payload, nil, st.HandleWebRtcInput, nil)
		sess.rtc = rtc
		if rtc != nil {
			st.SetWebRtcSend(func(b []byte) bool {
				return rtc.stack.Send(WebRtcChannelTerminal, b)
			})
		}
		sess.stopFn = st.Stop
		runFn = func() error { return st.Start(sctx) }
	case "files":
		rootPath := toString(payload["rootPath"])
		sf := NewSessionFiles(sessionID, stream, rootPath)
		rtc = attachLinuxWebRtc(stream, sessionID, kind, payload, sf.HandleWebRtcRequest, nil, nil)
		sess.rtc = rtc
		if rtc != nil {
			sf.SetWebRtcSend(func(b []byte) bool {
				return rtc.stack.Send(WebRtcChannelFiles, b)
			})
		}
		sess.stopFn = sf.Stop
		runFn = func() error { return sf.Start(sctx) }
	case "processes", "services":
		sp := NewSessionProcesses(sessionID, stream)
		rtc = attachLinuxWebRtc(stream, sessionID, kind, payload, nil, nil, func(reqData []byte) {
			resp := sp.HandleRequest(reqData)
			if resp == nil {
				return
			}
			if rtc == nil || !rtc.stack.Send(WebRtcChannelProcesses, resp) {
				_ = stream.PublishProcResp(sessionID, resp)
			}
		})
		sess.rtc = rtc
		sess.stopFn = sp.Stop
		runFn = func() error { return sp.Start(sctx) }
	case KindProxy:
		policy := ParseProxyPolicy(payload, KindProxy)
		allowlist, err := BuildProxyAllowlist(policy, KindProxy, 0)
		if err != nil {
			sess.unsubControl()
			cancel()
			_ = stream.PublishEvent(sessionID, "error", map[string]string{
				"scope": "proxy",
				"error": err.Error(),
			})
			_ = stream.PublishEvent(sessionID, "closed", map[string]string{"reason": "policy-invalid"})
			return false, "política de proxy inválida: " + err.Error()
		}

		var (
			proxyMu      sync.Mutex
			proxyStopped bool
			httpProxy    *netproxy.Proxy
			proxySub     *nats.Subscription
			tunnel       *SessionTunnel
		)
		cleanupProxy := func() {
			proxyMu.Lock()
			proxyStopped = true
			hp := httpProxy
			sub := proxySub
			tn := tunnel
			httpProxy = nil
			proxySub = nil
			tunnel = nil
			proxyMu.Unlock()

			if hp != nil {
				_ = hp.Close()
			}
			if sub != nil {
				_ = sub.Unsubscribe()
			}
			if tn != nil {
				_ = tn.Close()
			}
		}

		sess.stopFn = func() {
			cancel()
			cleanupProxy()
		}

		runFn = func() error {
			defer cleanupProxy()

			m.mu.RLock()
			reporter := m.proxyAuditReporter
			m.mu.RUnlock()

			hp := netproxy.NewProxyWithConfig(allowlist, netproxy.ProxyConfig{
				MaxResponseBytes:      policy.MaxResponseBytes,
				NatsMaxPayloadBytes:   stream.EffectiveMaxPayloadBytes(),
				InsecureTLSSkipVerify: policy.InsecureSkipVerify,
				Audit: func(host string, port int, allowed bool, reason, mode string) {
					m.mu.RLock()
					r := m.proxyAuditReporter
					m.mu.RUnlock()
					if r == nil {
						r = reporter
					}
					if r == nil {
						return
					}
					safego.Go(func() {
						auditCtx, auditCancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer auditCancel()
						if err := r(auditCtx, sessionID, host, port, allowed, reason, mode); err != nil {
							log.Printf("[remote-session-proxy-linux] auditoria de destino %s:%d falhou: %v", host, port, err)
						}
					}, nil)
				},
			})

			proxyMu.Lock()
			if proxyStopped {
				proxyMu.Unlock()
				_ = hp.Close()
				return sctx.Err()
			}
			httpProxy = hp
			proxyMu.Unlock()

			tn := NewSessionTunnel(stream, TunnelConfig{
				SessionID: sessionID,
				Mode:      KindProxy,
				Allowlist: allowlist,
			})

			proxyMu.Lock()
			if proxyStopped {
				proxyMu.Unlock()
				_ = tn.Close()
				return sctx.Err()
			}
			tunnel = tn
			proxyMu.Unlock()

			sub, subErr := stream.SubscribeToProxyReqStream(sessionID, func(reqData []byte, emit func([]byte) error) {
				_ = hp.HandleRequestStream(sctx, reqData, emit)
			})
			if subErr != nil {
				log.Printf("[remote-session-proxy-linux] ERRO ao subscrever proxy.req sessao %s: %v", sessionID, subErr)
				_ = stream.PublishEvent(sessionID, "error", map[string]string{
					"scope": "proxy",
					"error": subErr.Error(),
				})
				return &linuxSessionCloseReasonError{reason: "subscribe-proxy-failed", err: subErr}
			}

			proxyMu.Lock()
			if proxyStopped {
				proxyMu.Unlock()
				_ = sub.Unsubscribe()
				return sctx.Err()
			}
			proxySub = sub
			proxyMu.Unlock()

			if err := tn.Subscribe(sctx); err != nil {
				log.Printf("[remote-session-proxy-linux] ERRO ao subscrever tunnel.in sessao %s: %v", sessionID, err)
				_ = stream.PublishEvent(sessionID, "error", map[string]string{
					"scope": "tunnel",
					"error": err.Error(),
				})
				return &linuxSessionCloseReasonError{reason: "subscribe-tunnel-failed", err: err}
			}

			_ = stream.PublishProxyReady(sessionID, map[string]any{
				"status":           "ready",
				"mode":             KindProxy,
				"http":             true,
				"ws":               true,
				"tunnel":           true,
				"protocolVersion":  1,
				"allowLoopback":    policy.AllowLoopback,
				"maxResponseBytes": policy.MaxResponseBytes,
			})

			return tn.Run(sctx)
		}
	}

	sess.runner = sessionlive.NewRunner(livePeer, sessionlive.RunnerOptions{
		OnTick: func(context.Context) {
			m.tickLiveness(stream, sess)
		},
		OnPeerLost: func(reason string) {
			log.Printf("[remote-session-linux] viewer ausente (%s): encerrando sessão %s", reason, sessionID)
			m.stopSession(sessionID, "viewer-timeout")
		},
		Logf: func(line string) {
			log.Printf("[remote-session-linux-live] %s", line)
		},
	})

	m.mu.Lock()
	m.sessions[sessionID] = sess
	m.mu.Unlock()

	_ = stream.PublishEvent(sessionID, "started", map[string]any{
		"sessionId": sessionID,
		"kind":      kind,
		"transport": "nats",
	})

	if onStarted != nil {
		onStarted(sessionID, kind)
	}

	go sess.runner.Run(sctx)

	go func() {
		closeReason := "ended"
		defer func() {
			if sess.runner != nil {
				sess.runner.Stop()
			}
			if sess.banner != nil {
				sess.banner.Close()
			}
			if rtc != nil {
				rtc.close()
			}
			sess.unsubControl()
			cancel()

			removed := false
			m.mu.Lock()
			if cur, ok := m.sessions[sessionID]; ok && cur == sess {
				delete(m.sessions, sessionID)
				removed = true
			}
			m.mu.Unlock()

			if removed {
				m.sendControl(stream, sess, "closed", map[string]any{"reason": closeReason})
				_ = stream.PublishEvent(sessionID, "closed", map[string]any{"reason": closeReason})
			}
			sess.notifyEnded(onEnded, closeReason)
		}()
		if err := runFn(); err != nil && sctx.Err() == nil {
			var reasonErr *linuxSessionCloseReasonError
			if errors.As(err, &reasonErr) && reasonErr.reason != "" {
				closeReason = reasonErr.reason
			}
			log.Printf("[remote-session-linux] sessão %s (%s) encerrada com erro: %v", sessionID, kind, err)
		}
	}()

	return true, ""
}

func (m *Manager) tickLiveness(stream *NatsStreamHandler, sess *Session) {
	if sess == nil || sess.live == nil {
		return
	}
	now := time.Now().UTC()
	m.sendControl(stream, sess, "ping", nil)

	if sess.live.ExceededMaxDeadline(now) {
		log.Printf("[remote-session-linux] teto de sessão atingido (max-duration): sessionId=%s", sess.ID)
		m.stopSession(sess.ID, "max-duration")
		return
	}
	if !sess.live.PeerSeen() {
		if now.After(sess.initialDeadline) {
			log.Printf("[remote-session-linux] prazo original expirado sem sinal do viewer: sessionId=%s", sess.ID)
			m.stopSession(sess.ID, "expired")
		}
		return
	}
	if next := sess.live.Deadline(now, sess.ttl); !next.IsZero() {
		m.mu.Lock()
		if cur, ok := m.sessions[sess.ID]; ok && cur == sess {
			sess.ExpiresAt = next
		}
		m.mu.Unlock()
	}
}

func (m *Manager) stopSession(sessionID, reason string) {
	if m.cancelPendingConsentFor(sessionID) {
		log.Printf("[remote-session-linux] consentimento pendente cancelado por stop (%s) sessionId=%s", reason, sessionID)
	}

	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if ok {
		delete(m.sessions, sessionID)
	}
	nc, tenantID, siteID, agentID := m.nc, m.tenantID, m.siteID, m.agentID
	onEnded := m.onEnded
	m.mu.Unlock()

	if !ok {
		return
	}
	if sess.runner != nil {
		sess.runner.Stop()
	}
	if sess.banner != nil {
		sess.banner.Close()
	}
	if nc != nil && tenantID != "" && siteID != "" && agentID != "" {
		stream := NewNatsStreamHandler(nc, tenantID, siteID, agentID)
		m.sendControl(stream, sess, "closed", map[string]any{"reason": reason})
		_ = stream.PublishEvent(sessionID, "closed", map[string]any{"reason": reason})
	}
	sess.unsubControl()
	if sess.cancel != nil {
		sess.cancel()
	}
	if sess.stopFn != nil {
		sess.stopFn()
	}
	sess.notifyEnded(onEnded, reason)
}
