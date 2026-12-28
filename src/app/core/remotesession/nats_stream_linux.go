//go:build linux

package remotesession

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/sessioncontrol"
)

func stripHyphens(id string) string {
	return strings.ReplaceAll(strings.TrimSpace(id), "-", "")
}

func validSessionIDCharset(id string) bool {
	if id == "" {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F', c == '-':
		default:
			return false
		}
	}
	return true
}

// DefaultMaxPayloadBytes é o padrão (2MB), alinhado ao servidor NATS.
const DefaultMaxPayloadBytes = 2 * 1024 * 1024

// NatsStreamHandler gerencia subjects NATS bidirecionais de sessões remotas no Linux.
type NatsStreamHandler struct {
	nc              *nats.Conn
	tenantID        string
	siteID          string
	agentID         string
	maxPayloadBytes int
	transportSeq    atomic.Uint64
}

func NewNatsStreamHandler(nc *nats.Conn, tenantID, siteID, agentID string) *NatsStreamHandler {
	maxPayload := DefaultMaxPayloadBytes
	if nc != nil {
		if mp := int(nc.MaxPayload()); mp > 0 && mp < maxPayload {
			maxPayload = mp
		}
	}
	return &NatsStreamHandler{
		nc:              nc,
		tenantID:        stripHyphens(tenantID),
		siteID:          stripHyphens(siteID),
		agentID:         stripHyphens(agentID),
		maxPayloadBytes: maxPayload,
	}
}

// EffectiveMaxPayloadBytes retorna o menor limite entre o configurado e nc.MaxPayload().
func (h *NatsStreamHandler) EffectiveMaxPayloadBytes() int {
	limit := DefaultMaxPayloadBytes
	if h != nil && h.maxPayloadBytes > 0 {
		limit = h.maxPayloadBytes
	}
	if h != nil && h.nc != nil {
		if mp := int(h.nc.MaxPayload()); mp > 0 && mp < limit {
			limit = mp
		}
	}
	return limit
}

// BufferedBytes retorna o total de bytes em buffer na conexão NATS (para backpressure).
func (h *NatsStreamHandler) BufferedBytes() (int, error) {
	if h == nil || h.nc == nil {
		return 0, fmt.Errorf("nats connection unavailable")
	}
	return h.nc.Buffered()
}

// FlushTimeout aguarda a drenagem do buffer NATS até o timeout informado.
func (h *NatsStreamHandler) FlushTimeout(timeout time.Duration) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats connection unavailable")
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return h.nc.FlushTimeout(timeout)
}

func (h *NatsStreamHandler) subject(sessionID, suffix string) string {
	if !validSessionIDCharset(sessionID) {
		log.Printf("[remote-session-nats] sessionId com caracteres inválidos (%s) — subject suprimido", suffix)
		return ""
	}
	return fmt.Sprintf("tenant.%s.site.%s.agent.%s.remote.session.%s.%s",
		h.tenantID, h.siteID, h.agentID, stripHyphens(sessionID), suffix)
}

func (h *NatsStreamHandler) PublishEvent(sessionID, eventType string, data any) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "event")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	payload := map[string]any{
		"sessionId": sessionID,
		"eventType": eventType,
		"data":      data,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return h.nc.Publish(subj, raw)
}

func (h *NatsStreamHandler) PublishRawEvent(sessionID string, payload []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "event")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, payload)
}

func (h *NatsStreamHandler) PublishControl(sessionID string, payload []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "control")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, payload)
}

func (h *NatsStreamHandler) SubscribeToControl(sessionID string, handler func([]byte)) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "control")
	if subj == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}
	sub, err := h.nc.Subscribe(subj, func(msg *nats.Msg) {
		handler(msg.Data)
	})
	if err == nil {
		_ = h.nc.Flush()
	}
	return sub, err
}

// ── Terminal ──

func (h *NatsStreamHandler) PublishTermReady(sessionID string, data any) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "term.ready")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return h.nc.Publish(subj, raw)
}

func (h *NatsStreamHandler) PublishTermOutput(sessionID string, data []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "term.out")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, data)
}

func (h *NatsStreamHandler) SubscribeToTermInput(sessionID string, handler func([]byte)) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "term.in")
	if subj == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}
	sub, err := h.nc.Subscribe(subj, func(msg *nats.Msg) {
		handler(msg.Data)
	})
	if err == nil {
		_ = h.nc.Flush()
	}
	return sub, err
}

// ── Files ──

func (h *NatsStreamHandler) SubscribeToFilesReq(sessionID string, handler func([]byte) []byte) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats indisponível")
	}
	reqSubj := h.subject(sessionID, "files.req")
	respSubj := h.subject(sessionID, "files.resp")
	if reqSubj == "" || respSubj == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}
	sub, err := h.nc.Subscribe(reqSubj, func(msg *nats.Msg) {
		resp := handler(msg.Data)
		if resp == nil {
			return
		}
		if err := h.nc.Publish(respSubj, resp); err != nil {
			log.Printf("[remote-session-nats] PublishFilesResp erro: %v", err)
		}
	})
	if err == nil {
		_ = h.nc.Flush()
	}
	return sub, err
}

func (h *NatsStreamHandler) PublishFilesResp(sessionID string, data []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "files.resp")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, data)
}

func (h *NatsStreamHandler) PublishFilesData(sessionID string, frame []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "files.data")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, frame)
}

func (h *NatsStreamHandler) PublishFilesReady(sessionID string, data any) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "files.ready")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return h.nc.Publish(subj, raw)
}

func (h *NatsStreamHandler) PublishFilesProgress(sessionID string, data any) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "files.progress")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return h.nc.Publish(subj, raw)
}

// ── Processes & Services ──

func (h *NatsStreamHandler) SubscribeToProcReq(sessionID string, handler func([]byte) []byte) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats indisponível")
	}
	reqSubj := h.subject(sessionID, "proc.req")
	respSubj := h.subject(sessionID, "proc.resp")
	if reqSubj == "" || respSubj == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}
	sub, err := h.nc.Subscribe(reqSubj, func(msg *nats.Msg) {
		resp := handler(msg.Data)
		if resp == nil {
			return
		}
		if err := h.nc.Publish(respSubj, resp); err != nil {
			log.Printf("[remote-session-nats] PublishProcResp erro: %v", err)
		}
	})
	if err == nil {
		_ = h.nc.Flush()
	}
	return sub, err
}

func (h *NatsStreamHandler) PublishProcReady(sessionID string, data any) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "proc.ready")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return h.nc.Publish(subj, raw)
}

func (h *NatsStreamHandler) PublishProcResp(sessionID string, data []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "proc.resp")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, data)
}

// ── Proxy HTTP/WS & Tunnel TCP/SSH ──

// SubscribeToProxyReqStream subscreve a requisições de proxy HTTP/WebSocket com
// concorrência limitada e suporte a múltiplas respostas (streaming/WS) em .proxy.resp.
func (h *NatsStreamHandler) SubscribeToProxyReqStream(sessionID string, handler func([]byte, func([]byte) error)) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats connection unavailable")
	}
	pattern := h.subject(sessionID, "proxy.req")
	respSubj := h.subject(sessionID, "proxy.resp")
	if pattern == "" || respSubj == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}

	const maxConcurrentProxyReqs = 16
	sem := make(chan struct{}, maxConcurrentProxyReqs)

	sub, err := h.nc.Subscribe(pattern, func(msg *nats.Msg) {
		dataCopy := make([]byte, len(msg.Data))
		copy(dataCopy, msg.Data)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			handler(dataCopy, func(frame []byte) error {
				if frame == nil {
					return nil
				}
				return h.PublishProxyResp(sessionID, frame)
			})
		}()
	})
	if err != nil {
		log.Printf("[remote-session-nats] SubscribeToProxyReqStream erro: pattern=%s err=%v", pattern, err)
	} else {
		_ = h.nc.Flush()
		log.Printf("[remote-session-nats] SubscribeToProxyReqStream ok: pattern=%s", pattern)
	}
	return sub, err
}

// PublishProxyReady notifica o viewer que a sessão de proxy está pronta
// (subscrições em proxy.req e tunnel.in ativas).
func (h *NatsStreamHandler) PublishProxyReady(sessionID string, data any) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats connection unavailable")
	}
	subj := h.subject(sessionID, "proxy.ready")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	log.Printf("[remote-session-nats] PublishProxyReady: subject=%s", subj)
	return h.nc.Publish(subj, payload)
}

// PublishProxyResp publica um frame de resposta de proxy HTTP/WS em .proxy.resp.
func (h *NatsStreamHandler) PublishProxyResp(sessionID string, data []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats connection unavailable")
	}
	subj := h.subject(sessionID, "proxy.resp")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, data)
}

// SubscribeToTunnelIn subscreve ao canal de entrada do túnel TCP/SSH (.tunnel.in).
func (h *NatsStreamHandler) SubscribeToTunnelIn(sessionID string, handler func([]byte)) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats connection unavailable")
	}
	pattern := h.subject(sessionID, "tunnel.in")
	if pattern == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}
	sub, err := h.nc.Subscribe(pattern, func(msg *nats.Msg) {
		handler(msg.Data)
	})
	if err != nil {
		log.Printf("[remote-session-nats] SubscribeToTunnelIn erro: pattern=%s err=%v", pattern, err)
	} else {
		_ = h.nc.Flush()
		log.Printf("[remote-session-nats] SubscribeToTunnelIn ok: pattern=%s", pattern)
	}
	return sub, err
}

// PublishTunnelOut publica dados binários (0x01) ou controle JSON (0x7B) no canal .tunnel.out.
func (h *NatsStreamHandler) PublishTunnelOut(sessionID string, data []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats connection unavailable")
	}
	subj := h.subject(sessionID, "tunnel.out")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, data)
}

// ── WebRTC Signaling (.webrtc.in / .webrtc.out) ──

func (h *NatsStreamHandler) SubscribeToWebRtcIn(sessionID string, handler func([]byte)) (*nats.Subscription, error) {
	if h == nil || h.nc == nil {
		return nil, fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "webrtc.in")
	if subj == "" {
		return nil, fmt.Errorf("sessionId inválido")
	}
	sub, err := h.nc.Subscribe(subj, func(msg *nats.Msg) {
		handler(msg.Data)
	})
	if err == nil {
		_ = h.nc.Flush()
	}
	return sub, err
}

func (h *NatsStreamHandler) PublishWebRtcOut(sessionID string, data []byte) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "webrtc.out")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	return h.nc.Publish(subj, data)
}

const (
	ControlTypeWebRtcReady   = "webrtcReady"
	ControlTypeTransportInfo = "transport_info"
)

// TransportInfo espelha o contrato JSON de manager.go (Windows) para o selo
// NATS/WebRTC do console web.
type TransportInfo struct {
	State     string `json:"state"`
	Requested string `json:"requested"`
	Active    string `json:"active"`
	Reason    string `json:"reason,omitempty"`
}

func (h *NatsStreamHandler) PublishTransportInfo(sessionID string, info TransportInfo) error {
	if h == nil || h.nc == nil {
		return fmt.Errorf("nats indisponível")
	}
	subj := h.subject(sessionID, "control")
	if subj == "" {
		return fmt.Errorf("sessionId inválido")
	}
	seq := h.transportSeq.Add(1)
	env := sessioncontrol.NewEnvelope(
		sessioncontrol.RoleAgent,
		ControlTypeTransportInfo,
		sessionID,
		seq,
		map[string]any{"transport": info},
	)
	payload, err := sessioncontrol.Encode(env, sessioncontrol.RemoteSessionTypes)
	if err != nil {
		info.Reason = ""
		env = sessioncontrol.NewEnvelope(
			sessioncontrol.RoleAgent,
			ControlTypeTransportInfo,
			sessionID,
			seq,
			map[string]any{"transport": info},
		)
		payload, err = sessioncontrol.Encode(env, sessioncontrol.RemoteSessionTypes)
		if err != nil {
			return err
		}
	}
	return h.nc.Publish(subj, payload)
}
