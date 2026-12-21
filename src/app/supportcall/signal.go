package supportcall

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/agentconn"
	"discovery/app/core/tlsutil"
)

// MaxSignalPayloadBytes limita SDP/candidatos. Uma oferta com duas m-lines
// ocupa poucos KiB; o teto evita que um payload arbitrario use o NATS como
// meio de transporte de dados da chamada.
const MaxSignalPayloadBytes = 64 * 1024

type signalEndpoint struct {
	URL       string
	ProxyPath string
	Timeout   time.Duration
}

type signalToken struct {
	CallID          string
	ParticipantID   string
	Generation      int
	OutboundSubject string
	InboundSubject  string
	InboundPrefix   string
}

type signalSession struct {
	nc        *nats.Conn
	token     *signalToken
	closeOnce sync.Once
}

func (sess *signalSession) close() {
	if sess == nil {
		return
	}
	sess.closeOnce.Do(func() {
		if sess.nc != nil {
			// Close também encerra assinatura, buffer e reconexão.
			sess.nc.Close()
		}
	})
}

func validateSignalPayload(raw []byte) error {
	if len(raw) == 0 {
		return coded("invalid_signal", "A mensagem de sinalização está vazia.")
	}
	if len(raw) > MaxSignalPayloadBytes {
		return coded("signal_too_large", "A mensagem de sinalização excede o limite permitido.")
	}
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") || !json.Valid([]byte(trimmed)) {
		return coded("invalid_signal", "A mensagem de sinalização precisa ser um objeto JSON válido.")
	}
	return nil
}

// participantFromSignalSubject extrai o PARTICIPANTE REMETENTE do subject
// autenticado. O corpo da mensagem não decide quem falou.
// signalInboundPrefix devolve o prefixo fixo do subject curinga (o que vem
// antes do '*'); o '*' fica no MEIO de ".*.out", não no fim.
func signalInboundPrefix(inboundSubject string) string {
	if i := strings.Index(inboundSubject, "*"); i >= 0 {
		return inboundSubject[:i]
	}
	return inboundSubject
}

func participantFromSignalSubject(subject, inboundPrefix string) (string, bool) {
	if inboundPrefix != "" && !strings.HasPrefix(subject, inboundPrefix) {
		return "", false
	}
	rest := strings.TrimPrefix(subject, inboundPrefix)
	if !strings.HasSuffix(rest, ".out") {
		return "", false
	}
	rest = strings.TrimSuffix(rest, ".out")
	if rest == "" || strings.Contains(rest, ".") {
		return "", false
	}
	return rest, true
}

func apiHost(server string) string {
	server = strings.TrimSpace(server)
	if server == "" {
		return ""
	}
	server = strings.TrimPrefix(server, "https://")
	server = strings.TrimPrefix(server, "http://")
	if i := strings.IndexAny(server, "/?#"); i >= 0 {
		server = server[:i]
	}
	return server
}

func signalEndpoints(cfg Config) []signalEndpoint {
	raw := make([]string, 0, 4)
	if v := strings.TrimSpace(cfg.NatsWsServer); v != "" {
		raw = append(raw, v)
	}
	if host := apiHost(cfg.APIServer); host != "" {
		wsScheme := "wss://"
		if strings.EqualFold(strings.TrimSpace(cfg.APIScheme), "http") {
			wsScheme = "ws://"
		}
		raw = append(raw, wsScheme+host+"/nats/")
	}
	if v := strings.TrimSpace(cfg.NatsServer); v != "" {
		raw = append(raw, v)
	}
	if host := apiHost(cfg.APIServer); host != "" {
		raw = append(raw, "nats://"+host+":4222")
	}

	seen := make(map[string]struct{})
	out := make([]signalEndpoint, 0, len(raw))
	for _, candidate := range raw {
		ep, err := agentconn.NormalizeClientEndpoint(candidate)
		if err != nil {
			continue
		}
		key := ep.URL + "\x00" + ep.ProxyPath
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		timeout := 3 * time.Second
		if strings.HasPrefix(strings.ToLower(ep.URL), "ws") {
			timeout = 8 * time.Second
		}
		out = append(out, signalEndpoint{URL: ep.URL, ProxyPath: ep.ProxyPath, Timeout: timeout})
	}
	return out
}

func (s *Service) signalOptions(ctx context.Context, join Join, token *signalToken, ep signalEndpoint) []nats.Option {
	opts := []nats.Option{
		nats.Name("discovery-supportcall-" + token.CallID + "-" + token.ParticipantID),
		// O broker em modo config usa auth_callout, que DESCarta CONNECT.jwt
		// (fora do operator mode). O console envia o JWT escopado como
		// auth_token; nats.Token reproduz exatamente esse caminho. O nkeySeed
		// do join não é usado (nem logado).
		nats.Token(join.Signal.Jwt),
		nats.Timeout(ep.Timeout),
		nats.ReconnectWait(2 * time.Second),
		nats.MaxReconnects(-1),
		// Sinalização é efêmera: nada de reentregar candidatos antigos depois
		// de uma reconexão. O controlador decide novo join/negociação.
		nats.ReconnectBufSize(-1),
		nats.NoEcho(),
		nats.DisconnectErrHandler(func(_ *nats.Conn, _ error) { s.onSignalDisconnected(token) }),
		nats.ReconnectHandler(func(_ *nats.Conn) { s.onSignalReconnected(token) }),
		nats.ClosedHandler(func(_ *nats.Conn) { s.onSignalClosed(token) }),
	}
	if ep.ProxyPath != "" {
		opts = append(opts, nats.ProxyPath(ep.ProxyPath))
	}
	lowerURL := strings.ToLower(ep.URL)
	if strings.HasPrefix(lowerURL, "wss://") || strings.HasPrefix(lowerURL, "tls://") {
		if tlsCfg := tlsutil.InsecureTLSConfig(); tlsCfg != nil {
			opts = append(opts, nats.Secure(tlsCfg))
		}
	}
	return opts
}

func (s *Service) openSignal(ctx context.Context, join Join, token *signalToken) (*signalSession, error) {
	if s.connectNATS == nil {
		return nil, coded("signaling_unavailable", "O cliente NATS não está disponível.")
	}
	cfg := s.config()
	endpoints := signalEndpoints(cfg)
	if len(endpoints) == 0 {
		return nil, coded("signaling_unavailable", "Nenhum endpoint NATS foi configurado.")
	}
	var lastErr error
	for _, ep := range endpoints {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		nc, err := s.connectNATS(ep.URL, s.signalOptions(ctx, join, token, ep)...)
		if err != nil {
			lastErr = err
			continue
		}
		sub, err := nc.Subscribe(token.InboundSubject, func(msg *nats.Msg) { s.onSignalMessage(token, msg) })
		if err == nil {
			err = nc.FlushTimeout(2 * time.Second)
		}
		if err != nil {
			if sub != nil {
				_ = sub.Unsubscribe()
			}
			nc.Close()
			lastErr = err
			continue
		}
		return &signalSession{nc: nc, token: token}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("nenhum endpoint NATS respondeu")
	}
	return nil, coded("signaling_connect_failed", "Não foi possível abrir a sinalização NATS da chamada.")
}

func (s *Service) onSignalMessage(token *signalToken, msg *nats.Msg) {
	if msg == nil || msg.Subject == "" {
		return
	}
	s.mu.Lock()
	// A identidade da geração fica em s.joined/generation/callID/participantID
	// desde antes do Subscribe (openSignal), então uma mensagem que chegue
	// entre o subscribe e a atribuição de s.signal também é entregue. Depois
	// de troca de geração/leave esses campos já não casam.
	current := s.joined && s.generation == token.Generation && s.callID == token.CallID && s.participantID == token.ParticipantID
	participantID := s.participantID
	s.mu.Unlock()
	if !current {
		return
	}
	from, ok := participantFromSignalSubject(msg.Subject, token.InboundPrefix)
	if !ok || from == "" || from == participantID {
		return
	} // o wildcard inclui o próprio .out
	if err := validateSignalPayload(msg.Data); err != nil {
		return
	}
	event := SignalEvent{
		CallID: token.CallID, ParticipantID: participantID, Generation: token.Generation,
		FromParticipantID: from, Subject: msg.Subject, PayloadJSON: string(msg.Data),
	}
	s.emit(EventSignal, event)
}

func (s *Service) onSignalDisconnected(token *signalToken) {
	s.setSignalStatus(token, SignalReconnecting, false)
}
func (s *Service) onSignalReconnected(token *signalToken) {
	s.setSignalStatus(token, SignalSubscribed, true)
}
func (s *Service) onSignalClosed(token *signalToken) { s.setSignalStatus(token, SignalClosed, false) }

func (s *Service) setSignalStatus(token *signalToken, status string, connected bool) {
	s.mu.Lock()
	if !s.joined || s.signal == nil || s.signal.token != token || s.generation != token.Generation {
		s.mu.Unlock()
		return
	}
	s.signalState = status
	s.signalConnected = connected
	state := s.stateLocked()
	s.mu.Unlock()
	s.emit(EventState, state)
}

// redactedEndpoint é apenas para log: tira userinfo, path e query.
func redactedEndpoint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(NATS)"
	}
	return u.Scheme + "://" + u.Host
}
