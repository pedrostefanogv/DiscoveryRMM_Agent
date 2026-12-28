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

// NatsStreamHandler gerencia subjects NATS bidirecionais de sessões remotas no Linux.
type NatsStreamHandler struct {
	nc           *nats.Conn
	tenantID     string
	siteID       string
	agentID      string
	transportSeq atomic.Uint64
}

func NewNatsStreamHandler(nc *nats.Conn, tenantID, siteID, agentID string) *NatsStreamHandler {
	return &NatsStreamHandler{
		nc:       nc,
		tenantID: stripHyphens(tenantID),
		siteID:   stripHyphens(siteID),
		agentID:  stripHyphens(agentID),
	}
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
