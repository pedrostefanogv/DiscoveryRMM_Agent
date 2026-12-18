// Package sessioncontrol define o contrato unico de controle para canais de
// sessao interativos (debug remoto, acesso remoto: tela/terminal/arquivos/
// processos/proxy).
//
// O MESMO subject carrega liveness (ping/pong) e comandos do dominio; a
// allow-list de tipos e FECHADA e definida pelo chamador (TypeSet), para que
// cada dominio execute apenas o que conhece. Como o subject tem pub+sub nos
// dois sentidos, cada lado descarta frames com o proprio "from" (o eco e
// esperado).
//
// O codec era exclusivo do remote debug; foi extraido para ser compartilhado
// sem duplicar a validacao (tamanho, tipo, papel, sessionId).
package sessioncontrol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Papeis que podem emitir mensagens pelo canal de controle.
const (
	RoleViewer = "viewer"
	RoleAgent  = "agent"
	RoleServer = "server"
)

// MaxEnvelopeBytes limita o tamanho de um frame de controle.
const MaxEnvelopeBytes = 512

// Envelope e o contrato unico de controle entre navegador (viewer), servidor e
// agente.
type Envelope struct {
	Version      int            `json:"v"`
	Type         string         `json:"type"`
	SessionID    string         `json:"sessionId,omitempty"`
	From         string         `json:"from,omitempty"`
	Sequence     uint64         `json:"sequence,omitempty"`
	TimestampUTC string         `json:"timestampUtc,omitempty"`
	Payload      map[string]any `json:"payload,omitempty"`
}

// TypeSet e a allow-list fechada de tipos de um dominio.
type TypeSet map[string]struct{}

// NewTypeSet cria uma allow-list a partir dos tipos informados.
func NewTypeSet(types ...string) TypeSet {
	set := make(TypeSet, len(types))
	for _, t := range types {
		set[t] = struct{}{}
	}
	return set
}

// Has informa se o tipo pertence a allow-list.
func (s TypeSet) Has(typ string) bool {
	if s == nil {
		return false
	}
	_, ok := s[typ]
	return ok
}

// Tipos do remote debug (canal .remote-debug.control).
var RemoteDebugTypes = NewTypeSet("ping", "pong", "setLevel", "levelChanged", "closed")

// Tipos do acesso remoto (canal .remote-session.<id>.control).
//
// inputLock/inputLockChanged = bloqueio (KVM lock) da entrada da máquina
// remota: comando do viewer e estado autoritativo devolvido pelo agent.
//
// transport_info = estado do transporte (nats/webrtc/webrtc-fallback) publicado
// pelo agent. PRECISA estar na allow-list: o codec valida o tipo na CODIFICAÇÃO,
// então sem isto o agent não consegue emitir o selo pelo envelope tipado — foi o
// que motivou a publicação no formato legado {"action":...}, que o decoder do
// console REJEITA (ele exige "type"). O resultado era o selo preso em NATS.
//
// webrtcReady = handshake de prontidão do viewer: ele avisa que assinou
// .webrtc.out e criou o peer, e o agent responde reenviando o transport_info
// corrente. Elimina a corrida de "o agent publica antes de o viewer assinar".
var RemoteSessionTypes = NewTypeSet(
	"ping", "pong", "keyframe", "closed",
	"inputLock", "inputLockChanged",
	"transport_info", "webrtcReady",
	// Válvula de escape do caminho de vídeo RTP (2026-12-18). O track de vídeo
	// pode ficar "vivo" (conectado, amostras saindo) sem que o browser consiga
	// decodificar: o operador via o primeiro quadro congelado e o HUD em 0 FPS
	// para sempre. video_suspend/video_resume são o comando do viewer para
	// voltar/retomar o pipeline de frames; video_ready é a prova POSITIVA de
	// que ele decodificou um quadro (o watchdog de egresso do agent usa isso).
	"video_suspend", "video_resume", "video_ready",
)

// IsRole valida o campo from contra os papeis conhecidos.
func IsRole(role string) bool {
	switch role {
	case RoleViewer, RoleAgent, RoleServer:
		return true
	default:
		return false
	}
}

// NewEnvelope cria um envelope com versao, timestamp e papel fixados.
func NewEnvelope(from, typ, sessionID string, seq uint64, payload map[string]any) Envelope {
	return Envelope{
		Version:      1,
		Type:         typ,
		SessionID:    sessionID,
		From:         from,
		Sequence:     seq,
		TimestampUTC: time.Now().UTC().Format(time.RFC3339Nano),
		Payload:      payload,
	}
}

func validateSessionID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("sessionId ausente no envelope de controle")
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if b < 0x20 || b == 0x7f || b == '*' || b == '>' {
			return "", fmt.Errorf("sessionId invalido no envelope de controle")
		}
	}
	for _, r := range id {
		if unicode.IsSpace(r) {
			return "", fmt.Errorf("sessionId invalido no envelope de controle")
		}
	}
	return id, nil
}

// Encode serializa o envelope validando tipo (allow-list), sessionId e tamanho.
func Encode(env Envelope, allowed TypeSet) ([]byte, error) {
	if env.Version == 0 {
		env.Version = 1
	}
	if !allowed.Has(env.Type) {
		return nil, fmt.Errorf("tipo de controle invalido: %q", env.Type)
	}
	sessionID, err := validateSessionID(env.SessionID)
	if err != nil {
		return nil, err
	}
	env.SessionID = sessionID
	payload, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	if len(payload) > MaxEnvelopeBytes {
		return nil, fmt.Errorf("envelope de controle excede %d bytes (%d)", MaxEnvelopeBytes, len(payload))
	}
	return payload, nil
}

// Decode desserializa e valida um frame de controle recebido.
// Erros: payload vazio/grande, JSON invalido, tipo fora da allow-list, from
// desconhecido ou sessionId ausente/invalido.
func Decode(raw []byte, allowed TypeSet) (Envelope, error) {
	if len(raw) == 0 {
		return Envelope{}, fmt.Errorf("payload de controle vazio")
	}
	if len(raw) > MaxEnvelopeBytes {
		return Envelope{}, fmt.Errorf("envelope de controle excede %d bytes (%d)", MaxEnvelopeBytes, len(raw))
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, fmt.Errorf("JSON de controle invalido: %w", err)
	}
	if !allowed.Has(env.Type) {
		return Envelope{}, fmt.Errorf("tipo de controle invalido: %q", env.Type)
	}
	if env.From == "" || !IsRole(env.From) {
		return Envelope{}, fmt.Errorf("from invalido: %q", env.From)
	}
	sessionID, err := validateSessionID(env.SessionID)
	if err != nil {
		return Envelope{}, err
	}
	env.SessionID = sessionID
	env.Version = 1
	return env, nil
}

// IsControlSubject verifica se o subject termina no sufixo canonico informado.
func IsControlSubject(subject, suffix string) bool {
	return strings.HasSuffix(strings.TrimSpace(subject), suffix)
}
