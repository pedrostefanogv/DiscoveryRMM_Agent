//go:build windows

package remotesession

import (
	"encoding/json"
	"strings"

	"discovery/app/core/sessioncontrol"
)

// Tipos de controle aceitos no canal .control da sessao remota. O mesmo canal
// carrega liveness (ping/pong), keyframe de tela e o aviso de encerramento.
const (
	ControlTypePing     = "ping"
	ControlTypePong     = "pong"
	ControlTypeKeyframe = "keyframe"
	ControlTypeClosed   = "closed"
	// ControlTypeInputLock é o comando do viewer para bloquear/destravar a
	// entrada (teclado/mouse) da máquina remota. Payload:
	// {locked, leaseSeconds?, maxSeconds?, query?}.
	ControlTypeInputLock = "inputLock"
	// ControlTypeInputLockChanged é o estado autoritativo publicado pelo agent
	// (também em resposta a query e em toda liberação automática).
	ControlTypeInputLockChanged = "inputLockChanged"
	// ControlTypeTransportInfo é o estado do transporte (nats | webrtc |
	// webrtc-fallback) publicado pelo agent no .control. Payload:
	// {"transport":{state,requested,active,reason,hasStun,hasTurn,relayOnly}}.
	//
	// O tipo PRECISA estar na allow-list do codec (sessioncontrol.
	// RemoteSessionTypes): sem isso o agente publicava no formato legado
	// {"action":"transport_info"}, que o decoder do console rejeita — ele exige o
	// campo "type". Era essa incompatibilidade que prendia o selo em "NATS"
	// mesmo com o peer connection conectado.
	ControlTypeTransportInfo = "transport_info"
	// ControlTypeWebRtcReady é o handshake de prontidão do viewer: ele avisa que
	// já assinou .webrtc.out e criou o peer, e o agent responde reenviando o
	// transport_info corrente. É idempotente e existe para fechar a corrida de
	// "o agent publica o estado antes de o viewer estar escutando".
	ControlTypeWebRtcReady = "webrtcReady"
	// ControlTypeViewerCapabilities informa os decoders WebCodecs suportados
	// pelo navegador (ex.: ["av1","h264"]) para habilitar vídeo HW via NATS.
	ControlTypeViewerCapabilities = "viewer_capabilities"
	// ControlTypeVideoSuspend manda o agent PARAR de enviar a tela pelo track
	// RTP e voltar imediatamente ao pipeline de frames (WebP/JPEG pelo data
	// channel/NATS). É a válvula de escape que faltava: sem ela, um stream
	// H.264 que o browser não decodifica deixava a tela congelada no último
	// quadro, sem log e sem fallback.
	ControlTypeVideoSuspend = "video_suspend"
	// ControlTypeVideoResume autoriza o agent a voltar a usar o track RTP
	// (arma um IDR novo no próximo sample).
	ControlTypeVideoResume = "video_resume"
	// ControlTypeVideoReady é a prova POSITIVA de que o viewer decodificou o
	// primeiro quadro do track RTP. Enquanto ela (ou um RTCP Receiver Report)
	// não chega, o watchdog de egresso suspende o vídeo por conta própria.
	ControlTypeVideoReady = "video_ready"
	// ControlTypeRttPing mede RTT real fim-a-fim sem clock skew entre viewer e agente.
	ControlTypeRttPing = "rtt_ping"
	// ControlTypeViewport informa dimensões CSS/DPR da janela do operador para
	// viewport-aware downscaling (modo Auto).
	ControlTypeViewport = "viewport"
)

// DecodeRemoteSessionControl decodifica um frame recebido no .control.
//
// Aceita o envelope tipado (ping/pong/keyframe/closed) e, para compatibilidade
// com viewers antigos de tela, o formato legado {"action":"keyframe"}. O
// envelope legado nao carrega sessionId: ele e aceito por chegar no subject
// literal da propria sessao.
func DecodeRemoteSessionControl(data []byte) (sessioncontrol.Envelope, error) {
	env, err := sessioncontrol.Decode(data, sessioncontrol.RemoteSessionTypes)
	if err == nil {
		return env, nil
	}

	// Limite vale tambem para o formato legado — sem isto um payload grande
	// cairia no fallback e driblaria o codec.
	if len(data) > sessioncontrol.MaxEnvelopeBytes {
		return sessioncontrol.Envelope{}, err
	}

	var legacy struct {
		Type          string   `json:"type"`
		Action        string   `json:"action"`
		Ts            *float64 `json:"ts"`
		VideoDecoders []string `json:"videoDecoders"`
		MoveRects     *bool    `json:"moveRects"`
		Width         *int     `json:"width"`
		Height        *int     `json:"height"`
		Dpr           *float64 `json:"dpr"`
		ScaleMode     string   `json:"scaleMode"`
	}
	if jerr := json.Unmarshal(data, &legacy); jerr == nil {
		if strings.EqualFold(strings.TrimSpace(legacy.Type), "rtt-ping") && legacy.Ts != nil {
			return sessioncontrol.NewEnvelope(
				sessioncontrol.RoleViewer,
				ControlTypeRttPing,
				"",
				0,
				map[string]any{"ts": *legacy.Ts},
			), nil
		}
		// Grafias do viewer: o caminho histórico usa "keyframe" e os novos usam
		// "video-suspend"/"video_ready". Normalizamos hífen/espaço para "_"
		// para que as duas formas caiam no MESMO tipo tipado.
		action := strings.ToLower(strings.TrimSpace(legacy.Action))
		normalized := strings.NewReplacer("-", "_", " ", "_").Replace(action)
		switch normalized {
		case ControlTypeKeyframe:
			return sessioncontrol.NewEnvelope(sessioncontrol.RoleViewer, ControlTypeKeyframe, "", 0, nil), nil
		case ControlTypeVideoSuspend, ControlTypeVideoResume, ControlTypeVideoReady:
			return sessioncontrol.NewEnvelope(sessioncontrol.RoleViewer, normalized, "", 0, nil), nil
		}
		if normalized == ControlTypeViewerCapabilities {
			payload := map[string]any{"videoDecoders": legacy.VideoDecoders}
			if legacy.MoveRects != nil {
				payload["moveRects"] = *legacy.MoveRects
			}
			return sessioncontrol.NewEnvelope(
				sessioncontrol.RoleViewer,
				ControlTypeViewerCapabilities,
				"",
				0,
				payload,
			), nil
		}
		if normalized == ControlTypeViewport && legacy.Width != nil && legacy.Height != nil {
			payload := map[string]any{
				"width":     *legacy.Width,
				"height":    *legacy.Height,
				"scaleMode": legacy.ScaleMode,
			}
			if legacy.Dpr != nil {
				payload["dpr"] = *legacy.Dpr
			}
			return sessioncontrol.NewEnvelope(
				sessioncontrol.RoleViewer,
				ControlTypeViewport,
				"",
				0,
				payload,
			), nil
		}
	}
	return sessioncontrol.Envelope{}, err
}

// encodeRemoteSessionControl serializa um frame emitido pelo agente, validando
// o tipo contra a allow-list do dominio.
func encodeRemoteSessionControl(env sessioncontrol.Envelope) ([]byte, error) {
	return sessioncontrol.Encode(env, sessioncontrol.RemoteSessionTypes)
}
