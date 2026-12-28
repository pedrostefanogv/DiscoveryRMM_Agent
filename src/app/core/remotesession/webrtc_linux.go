//go:build linux

package remotesession

import (
	"encoding/json"
	"log"

	"github.com/nats-io/nats.go"
)

type linuxWebRtcHandle struct {
	stack *WebRtcMediaStack
	sub   *nats.Subscription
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
	policy := ParseWebRtcPolicy(payload["webrtc"])
	if !policy.Enabled || !policy.AllowsKind(kind) {
		return nil
	}

	var stack *WebRtcMediaStack
	stack = NewWebRtcMediaStack(
		sessionID,
		policy,
		nil, // no video/media track in headless Linux
		nil, // control stays on NATS
		nil, // tunnel not wired yet
		onFiles,
		func(state string) {
			log.Printf("[webrtc-linux] sessionId=%s kind=%s state=%s", sessionID, kind, state)
		},
	)
	if onTerminal != nil {
		stack.SetTerminalHandler(onTerminal)
	}
	if onProcesses != nil {
		stack.SetProcessesHandler(onProcesses)
	}

	publishSignal := func(msg map[string]any) {
		if raw, err := json.Marshal(msg); err == nil {
			_ = stream.PublishWebRtcOut(sessionID, raw)
		}
	}

	stack.SetOnLocalCandidate(func(candidate string) {
		publishSignal(map[string]any{
			"kind":      SignalKindCandidate,
			"candidate": candidate,
		})
	})

	sub, err := stream.SubscribeToWebRtcIn(sessionID, func(raw []byte) {
		var env struct {
			Kind      string `json:"kind"`
			SDP       string `json:"sdp"`
			Candidate string `json:"candidate"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return
		}
		switch env.Kind {
		case SignalKindOffer:
			answer, nerr := stack.Negociate(env.SDP)
			if nerr != nil {
				log.Printf("[webrtc-linux] sessionId=%s negociacao falhou: %v", sessionID, nerr)
				publishSignal(map[string]any{
					"kind":   SignalKindError,
					"reason": nerr.Error(),
				})
				return
			}
			publishSignal(map[string]any{
				"kind": SignalKindAnswer,
				"sdp":  answer,
			})
		case SignalKindCandidate:
			if env.Candidate != "" {
				if cerr := stack.AddCandidate(env.Candidate); cerr != nil {
					log.Printf("[webrtc-linux] sessionId=%s add candidate falhou: %v", sessionID, cerr)
				}
			}
		}
	})
	if err != nil {
		log.Printf("[webrtc-linux] sessionId=%s falha ao assinar webrtc.in: %v", sessionID, err)
		stack.Close()
		return nil
	}

	log.Printf("[webrtc-linux] DataChannel WebRTC habilitado para sessionId=%s kind=%s", sessionID, kind)
	return &linuxWebRtcHandle{stack: stack, sub: sub}
}
