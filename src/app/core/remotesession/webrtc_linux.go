//go:build linux

package remotesession

import (
	"log"
	"sync"
	"sync/atomic"

	"github.com/nats-io/nats.go"
)

type linuxWebRtcHandle struct {
	mu        sync.RWMutex
	sessionID string
	kind      string
	policy    WebRtcPolicy
	stream    *NatsStreamHandler
	stack     *WebRtcMediaStack
	sub       *nats.Subscription
	state     string
	reason    string
	gen       atomic.Int64
}

func (h *linuxWebRtcHandle) transportInfo() TransportInfo {
	if h == nil {
		return TransportInfo{
			State:     "nats",
			Requested: "nats",
			Active:    "nats",
		}
	}
	h.mu.RLock()
	state := h.state
	reason := h.reason
	h.mu.RUnlock()
	active := "nats"
	if state == "webrtc" {
		active = "webrtc"
	}
	return TransportInfo{
		State:     state,
		Requested: "webrtc",
		Active:    active,
		Reason:    reason,
	}
}

func (h *linuxWebRtcHandle) publishTransportInfo() {
	if h == nil || h.stream == nil {
		return
	}
	_ = h.stream.PublishTransportInfo(h.sessionID, h.transportInfo())
}

func (h *linuxWebRtcHandle) setState(state, reason string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.state = state
	h.reason = reason
	h.mu.Unlock()
	h.publishTransportInfo()
}

func (h *linuxWebRtcHandle) SendMediaFrame(data []byte) bool {
	if h == nil || h.stack == nil || len(data) == 0 {
		return false
	}
	h.mu.RLock()
	connected := h.state == "webrtc"
	h.mu.RUnlock()
	if !connected {
		return false
	}
	// WebRTC conectado: envia pelo DataChannel; em caso de congestão/backpressure
	// descarta o frame em vez de transbordar fora de ordem para NATS.
	_ = h.stack.Send(WebRtcChannelMedia, data)
	return true
}

func (h *linuxWebRtcHandle) close() {
	if h == nil {
		return
	}
	if h.sub != nil {
		_ = h.sub.Unsubscribe()
	}
	if h.stack != nil {
		h.stack.Close()
	}
}

func attachLinuxWebRtc(
	stream *NatsStreamHandler,
	sessionID string,
	kind string,
	payload map[string]any,
	onFiles func([]byte),
	onTerminal func([]byte),
	onProcesses func([]byte),
) *linuxWebRtcHandle {
	return attachLinuxWebRtcWithControl(stream, sessionID, kind, payload, nil, onFiles, onTerminal, onProcesses)
}

func attachLinuxWebRtcWithControl(
	stream *NatsStreamHandler,
	sessionID string,
	kind string,
	payload map[string]any,
	onControl func([]byte),
	onFiles func([]byte),
	onTerminal func([]byte),
	onProcesses func([]byte),
) *linuxWebRtcHandle {
	policy := ParseWebRtcPolicy(payload["webrtc"])
	if !policy.Enabled {
		log.Printf("[webrtc-linux] sessionId=%s kind=%s desabilitado pela política (raw=%v)", sessionID, kind, payload["webrtc"] != nil)
		return nil
	}
	if !policy.AllowsKind(kind) {
		log.Printf("[webrtc-linux] sessionId=%s kind=%s não autorizado em policy.Kinds=%v", sessionID, kind, policy.Kinds)
		return nil
	}

	handle := &linuxWebRtcHandle{
		sessionID: sessionID,
		kind:      kind,
		policy:    policy,
		stream:    stream,
		state:     "nats",
	}

	stack := NewWebRtcMediaStack(
		sessionID,
		policy,
		nil,       // frames enviados via DataChannel "media" (SendMediaFrame)
		onControl, // DataChannel "control" -> input handler (screen/all)
		nil,       // tunnel not wired yet
		onFiles,
		func(state string) {
			log.Printf("[webrtc-linux] sessionId=%s kind=%s state=%s", sessionID, kind, state)
			switch state {
			case "connected":
				handle.setState("webrtc", "")
			case "failed", "closed":
				handle.setState("webrtc-fallback", "webrtc-"+state)
			case "disconnected":
				handle.setState("nats", "webrtc-disconnected")
			default:
				handle.setState("nats", "")
			}
		},
	)
	if onTerminal != nil {
		stack.SetTerminalHandler(onTerminal)
	}
	if onProcesses != nil {
		stack.SetProcessesHandler(onProcesses)
	}
	handle.stack = stack

	publishSignal := func(frame SignalFrame) {
		raw, err := EncodeSignalFrame(frame)
		if err != nil {
			log.Printf("[webrtc-linux] sessionId=%s encode signal erro: %v", sessionID, err)
			return
		}
		if err := stream.PublishWebRtcOut(sessionID, raw); err != nil {
			log.Printf("[webrtc-linux] sessionId=%s publish webrtc.out erro: %v", sessionID, err)
		}
	}

	stack.SetOnLocalCandidate(func(candidate string) {
		publishSignal(SignalFrame{
			Kind:       SignalKindCandidate,
			Candidate:  candidate,
			Generation: int(handle.gen.Load()),
		})
	})

	sub, err := stream.SubscribeToWebRtcIn(sessionID, func(raw []byte) {
		frame, derr := DecodeSignalFrame(raw)
		if derr != nil {
			log.Printf("[webrtc-linux] sessionId=%s decode signal erro: %v", sessionID, derr)
			return
		}
		switch frame.Kind {
		case SignalKindOffer:
			if frame.Generation > 0 {
				handle.gen.Store(int64(frame.Generation))
			}
			handle.setState("nats", "")
			answer, nerr := stack.Negociate(frame.SDP)
			if nerr != nil {
				log.Printf("[webrtc-linux] sessionId=%s negociacao falhou: %v", sessionID, nerr)
				handle.setState("webrtc-fallback", nerr.Error())
				publishSignal(SignalFrame{
					Kind:       SignalKindError,
					Reason:     nerr.Error(),
					Generation: int(handle.gen.Load()),
				})
				return
			}
			publishSignal(SignalFrame{
				Kind:       SignalKindAnswer,
				SDP:        answer,
				Generation: int(handle.gen.Load()),
			})
		case SignalKindCandidate:
			if frame.Candidate != "" {
				if cerr := stack.AddCandidate(frame.Candidate); cerr != nil {
					log.Printf("[webrtc-linux] sessionId=%s add candidate falhou: %v", sessionID, cerr)
				}
			}
		case SignalKindError:
			log.Printf("[webrtc-linux] sessionId=%s erro do viewer: %s", sessionID, frame.Reason)
			handle.setState("webrtc-fallback", frame.Reason)
		}
	})
	if err != nil {
		log.Printf("[webrtc-linux] sessionId=%s falha ao assinar webrtc.in: %v", sessionID, err)
		stack.Close()
		return nil
	}
	handle.sub = sub

	log.Printf("[webrtc-linux] DataChannel WebRTC habilitado para sessionId=%s kind=%s iceServers=%d", sessionID, kind, len(policy.IceServers))
	handle.publishTransportInfo()
	return handle
}
