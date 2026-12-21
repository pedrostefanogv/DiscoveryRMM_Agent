// Package supportcall contém a ponte nativa (Go) das chamadas de voz/vídeo
// do chat de suporte no lado do agent.
//
// A API REST decide a vida da chamada e dos participantes. As mensagens
// offer/answer/candidate trafegam por NATS CORE efêmero, em subjects emitidos
// pelo join e restritos à chamada. Nada de SDP/ICE é persistido aqui.
package supportcall

import "encoding/json"

const (
	SignalDisconnected = "disconnected"
	SignalConnecting   = "connecting"
	SignalSubscribed   = "subscribed"
	SignalReconnecting = "reconnecting"
	SignalClosed       = "closed"
)

// EventState é emitido quando o estado local/remoto da chamada ou da
// sinalização muda. EventSignal é emitido para cada mensagem recebida de
// outro participante.
const (
	EventState  = "supportcall:state"
	EventSignal = "supportcall:signal"
)

// Config é a visão mínima da configuração do agent usada pelo serviço.
type Config struct {
	AgentID      string
	APIScheme    string
	APIServer    string
	AuthToken    string
	NatsServer   string
	NatsWsServer string
}

// Participant é um participante do roster da chamada.
type Participant struct {
	ID          string  `json:"id"`
	UserID      *string `json:"userId"`
	AgentID     *string `json:"agentId"`
	DisplayName *string `json:"displayName"`
	Role        string  `json:"role"`
	Status      string  `json:"status"`
}

// Call é o SupportCallDto do backend (roster/status/version).
type Call struct {
	ID                string        `json:"id"`
	ChatSessionID     string        `json:"chatSessionId"`
	TicketID          *string       `json:"ticketId"`
	AgentID           string        `json:"agentId"`
	Status            string        `json:"status"`
	Version           int           `json:"version"`
	InitiatedByUserID string        `json:"initiatedByUserId"`
	CreatedAt         string        `json:"createdAt"`
	RingExpiresAt     string        `json:"ringExpiresAt"`
	AcceptedAt        *string       `json:"acceptedAt"`
	StartedAt         *string       `json:"startedAt"`
	EndedAt           *string       `json:"endedAt"`
	EndReason         *string       `json:"endReason"`
	Participants      []Participant `json:"participants"`
}

// IceServer é um servidor ICE entregue pelo join. O credential TURN é
// efêmero; não deve ser logado.
type IceServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// SignalCredentials é a credencial NATS core de curta duração de UM
// participante. Jwt e NkeySeed são segredos: vão para o frontend uma única
// vez, dentro do retorno de join, e nunca para log, estado ou persistência.
// A ponte autentica com Jwt como auth_token (auth_callout); NkeySeed é
// devolvido pelo contrato mas não é usado no Agent.
type SignalCredentials struct {
	Jwt               string   `json:"jwt"`
	NkeySeed          string   `json:"nkeySeed"`
	PublicKey         string   `json:"publicKey"`
	ExpiresAtUtc      string   `json:"expiresAtUtc"`
	PublishSubjects   []string `json:"publishSubjects"`
	SubscribeSubjects []string `json:"subscribeSubjects"`
	OutboundSubject   string   `json:"outboundSubject"`
	InboundSubject    string   `json:"inboundSubject"`
}

// Join é o SupportCallJoinDto: lease/geração/ICE/credencial de sinalização.
type Join struct {
	CallID         string            `json:"callId"`
	ParticipantID  string            `json:"participantId"`
	Role           string            `json:"role"`
	Generation     int               `json:"generation"`
	CallVersion    int               `json:"callVersion"`
	LeaseExpiresAt string            `json:"leaseExpiresAt"`
	IceServers     []IceServer       `json:"iceServers"`
	Signal         SignalCredentials `json:"signal"`
	Call           Call              `json:"call"`
}

// Lease é o SupportCallLeaseDto retornado pelo heartbeat.
type Lease struct {
	CallID         string `json:"callId"`
	ParticipantID  string `json:"participantId"`
	Generation     int    `json:"generation"`
	CallVersion    int    `json:"callVersion"`
	LeaseExpiresAt string `json:"leaseExpiresAt"`
}

// Capabilities espelha SupportCallCapabilitiesDto. A UI só pode oferecer
// iniciar/entrar em chamada quando CallAvailable é true; CallUnavailableReason
// (available, webrtc_disabled, calls_disabled, emergency_disabled) explica a
// dica quando está indisponível.
type Capabilities struct {
	WebRtcEnabled         bool   `json:"webRtcEnabled"`
	CallsEnabled          bool   `json:"callsEnabled"`
	EmergencyDisabled     bool   `json:"emergencyDisabled"`
	CallAvailable         bool   `json:"callAvailable"`
	CallUnavailableReason string `json:"callUnavailableReason"`
	WebRtcSource          string `json:"webRtcSource"`
	CallsSource           string `json:"callsSource"`
}

// State é o SupportCallStateDto enriquecido com o estado LOCAL da ponte.
// joined/participantId/generation/lease/signal só existem quando este
// processo fez join e ainda tem uma conexão de sinalização.
type State struct {
	HasCall          bool          `json:"hasCall"`
	Call             *Call         `json:"call"`
	Capabilities     *Capabilities `json:"capabilities,omitempty"`
	Joined           bool          `json:"joined"`
	ParticipantID    string        `json:"participantId,omitempty"`
	Role             string        `json:"role,omitempty"`
	Generation       int           `json:"generation,omitempty"`
	CallVersion      int           `json:"callVersion,omitempty"`
	LeaseExpiresAt   string        `json:"leaseExpiresAt,omitempty"`
	SignalState      string        `json:"signalState"`
	SignalConnected  bool          `json:"signalConnected"`
	LastErrorCode    string        `json:"lastErrorCode,omitempty"`
	LastErrorMessage string        `json:"lastErrorMessage,omitempty"`
}

// SignalEvent é o payload do evento Wails supportcall:signal. PayloadJSON é
// a mensagem original (JSON pequeno, não interpretada pela ponte). O
// remetente vem do SUBJECT autenticado, nunca de um campo do corpo.
type SignalEvent struct {
	CallID            string `json:"callId"`
	ParticipantID     string `json:"participantId"`
	Generation        int    `json:"generation"`
	FromParticipantID string `json:"fromParticipantId"`
	Subject           string `json:"subject"`
	PayloadJSON       string `json:"payloadJson"`
}

// SignalEnvelope é a forma recomendada para o payload publicado pelo JS.
// A ponte não depende destes campos: ela publica o JSON recebido no subject
// outbound do próprio participante. O destinatário é filtrado pelo
// controlador WebRTC depois de decodificar payload.
type SignalEnvelope struct {
	ToParticipantID string          `json:"toParticipantId"`
	NegotiationID   string          `json:"negotiationId,omitempty"`
	Signal          json.RawMessage `json:"signal"`
}
