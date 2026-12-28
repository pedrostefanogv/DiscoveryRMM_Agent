package agentconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
)

const (
	heartbeatEvery   = 30 * time.Second
	reconnectBase    = 10 * time.Second
	reconnectJitter  = 5 * time.Second
	handshakeTimeout = 10 * time.Second
	maxOutputBytes   = 1 << 20

	// plannedReconnectDelay é a espera antes de reconectar após um
	// encerramento PLANEJADO do loop (reload de config, troca para o NATS
	// nativo, watchdog de global pong). Transição intencional: volta rápido
	// em vez de pagar o backoff de falha real (reconnectBase+jitter ≈ 10-15s),
	// que mantinha o core fora do ar ~10x o necessário a cada ciclo planejado.
	plannedReconnectDelay = 2 * time.Second

	// transportDownGrace é a carência antes de considerar o transporte NATS
	// realmente indisponível. Absorve reconexões planejadas (reload, troca para
	// o NATS nativo) e blips curtos, que fecham/reabrem a conexão em ~2s — sem
	// essa carência o indicador piscaria offline→online a cada ciclo.
	// Quedas reais são detectadas em 15–45s (ticker do watchdog = 30s), em vez
	// dos ~6 min que o watchdog de global pong levava.
	transportDownGrace = 15 * time.Second

	// nativeNATSRecheckEvery define a cadência com que o agente, quando conectado
	// via NATS sobre WebSocket (wss), tenta voltar ao NATS nativo (nats://).
	// 30 minutos por hora — intervalo conservador para não gerar carga; ajustável no futuro.
	nativeNATSRecheckEvery = 30 * time.Minute

	commandResultDrainEvery = 15 * time.Second
	commandResultDrainLimit = 20
	commandResultRetryBase  = 15 * time.Second
	commandResultRetryMax   = 5 * time.Minute

	connectAttemptTimeout = 5 * time.Second

	commandFanoutDedupeDefaultTTL = 30 * time.Minute
	commandFanoutDedupeMaxTTL     = 24 * time.Hour
	commandFanoutDedupeMinTTL     = 1 * time.Minute

	// Janela de dedupe para comandos de UM agente (reentregues pelo servidor
	// enquanto o agente não confirma). Cobre a janela de retenção da reentrega.
	commandAgentDedupeTTL = 24 * time.Hour
)

var guidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type natsCommandEnvelope struct {
	DispatchID     string `json:"dispatchId"`
	CommandID      string `json:"commandId"`
	CommandType    any    `json:"commandType"`
	TargetScope    string `json:"targetScope"`
	TargetClientID string `json:"targetClientId"`
	TargetSiteID   string `json:"targetSiteId"`
	IssuedAtUTC    string `json:"issuedAtUtc"`
	ExpiresAtUTC   string `json:"expiresAtUtc"`
	IdempotencyKey string `json:"idempotencyKey"`
	Payload        any    `json:"payload"`
}

// AgentHeartbeat is the standardized payload for heartbeats
// sent over NATS transports (nats:// and ws/wss).
type AgentHeartbeat struct {
	AgentId               string   `json:"agentId"`
	ClientId              string   `json:"clientId,omitempty"`
	SiteId                string   `json:"siteId,omitempty"`
	IpAddress             string   `json:"ipAddress,omitempty"`
	Hostname              string   `json:"hostname,omitempty"`
	AgentVersion          string   `json:"agentVersion,omitempty"`
	TimestampUtc          string   `json:"timestampUtc,omitempty"` // RFC3339
	CpuPercent            *float64 `json:"cpuPercent,omitempty"`
	MemoryPercent         *float64 `json:"memoryPercent,omitempty"`
	MemoryTotalGb         *float64 `json:"memoryTotalGb,omitempty"`
	MemoryUsedGb          *float64 `json:"memoryUsedGb,omitempty"`
	DiskPercent           *float64 `json:"diskPercent,omitempty"`
	DiskTotalGb           *float64 `json:"diskTotalGb,omitempty"`
	DiskUsedGb            *float64 `json:"diskUsedGb,omitempty"`
	DiskReadPercent       *float64 `json:"diskReadPercent,omitempty"`
	DiskWritePercent      *float64 `json:"diskWritePercent,omitempty"`
	DiskResponseMs        *float64 `json:"diskResponseMs,omitempty"`
	P2pPeers              *int     `json:"p2pPeers,omitempty"`
	UptimeSeconds         *int64   `json:"uptimeSeconds,omitempty"`
	ProcessCount          *int     `json:"processCount,omitempty"`
	CpuTemperatureCelsius *float64 `json:"cpuTemperatureCelsius,omitempty"`
	// ── Energia (bateria × tomada), ao vivo ──
	// hasBattery=false esconde o bloco de bateria no painel; campo OMITIDO
	// quando o SO não soube responder (agente antigo/leitura incerta).
	HasBattery      *bool `json:"hasBattery,omitempty"`
	BatteryPercent  *int  `json:"batteryPercent,omitempty"`
	BatteryOnAc     *bool `json:"batteryOnAc,omitempty"`
	BatteryCharging *bool `json:"batteryCharging,omitempty"`
	// ── Custo da rede (rede limitada / metered) ──
	NetworkMetered       *bool  `json:"networkMetered,omitempty"`
	NetworkCostType      string `json:"networkCostType,omitempty"`
	NetworkRoaming       *bool  `json:"networkRoaming,omitempty"`
	NetworkOverDataLimit *bool  `json:"networkOverDataLimit,omitempty"`
	NetworkCostSeverity  string `json:"networkCostSeverity,omitempty"`
	// ── NOVOS ──
	PeerID string   `json:"peerId,omitempty"` // libp2p peer ID
	Addrs  []string `json:"addrs,omitempty"`  // IPs roteáveis
	Port   int      `json:"port,omitempty"`   // porta libp2p (41080-41120)
	// UIOnline indica que existe uma UI (companion) conectada ao serviço via
	// IPC — útil para o servidor decidir roteamento de notificações interativas
	// e remote session. Omitido quando o processo não é serviço (UI standalone).
	UIOnline *bool `json:"uiOnline,omitempty"`
	// UIOnlineCount é o número de UIs conectadas ao serviço (agregado). Aditivo:
	// ausente em agentes antigos e fora do modo serviço. Permite ao servidor
	// distinguir "1 UI" de "2+ UIs em sessões diferentes" (A3).
	UIOnlineCount *int `json:"uiOnlineCount,omitempty"`
	// IpcAdminOk indica se o CANAL DE GRAVAÇÃO (named pipe admin) do serviço
	// está ativo. P1.7 do PLANO_CORRECAO_CANAL_ADMIN_IPC.md: sem este campo o
	// servidor não tem como saber que um agente está em modo SOMENTE-LEITURA —
	// foi assim que o incidente de 2026-10-17 passou 24h sem alerta (leituras
	// funcionando, mutações todas falhando).
	//
	// nil = não aplicável (UI standalone / Linux / agente antigo). false = o
	// serviço subiu SEM o pipe admin (mutações indisponíveis). true = canal
	// admin escutando.
	IpcAdminOk *bool `json:"ipcAdminOk,omitempty"`
	// IpcAdminPipe é o caminho do named pipe do canal de gravação. Vai no
	// heartbeat para o diagnóstico remoto não depender do log da máquina.
	IpcAdminPipe string `json:"ipcAdminPipe,omitempty"`
	// LoggedUser é o usuário da sessão interativa (console) reportado a cada
	// heartbeat, usado para exibição e busca de agentes no console web.
	//
	// SEM omitempty de propósito: o campo vazio ("") sinaliza "agent novo, sem
	// sessão interativa"; a ausência do campo sinaliza "agent antigo que não
	// reporta usuário" — o servidor usa isso para decidir entre mostrar "—" e
	// cair para o último usuário conhecido.
	LoggedUser string `json:"loggedUser"`
	// LoggedUserSince é o instante (RFC3339) em que a sessão interativa atual
	// iniciou. Vazio quando não há sessão/agent antigo.
	LoggedUserSince string `json:"loggedUserSince,omitempty"`
	// ── Métricas Linux (Load Average & Swap) ──
	Load1m          *float64 `json:"load1m,omitempty"`
	Load5m          *float64 `json:"load5m,omitempty"`
	Load15m         *float64 `json:"load15m,omitempty"`
	SwapUsedPercent *float64 `json:"swapUsedPercent,omitempty"`
	// ── Sessão Gráfica Linux (Desktop vs Headless) ──
	HasGraphicalSession *bool  `json:"hasGraphicalSession,omitempty"`
	DisplayServer       string `json:"displayServer,omitempty"`
}

// AgentHeartbeatMetrics is a lightweight struct for collecting
// system metrics to include in heartbeats.
type AgentHeartbeatMetrics struct {
	Hostname              string
	CpuPercent            float64
	MemoryPercent         float64
	MemoryTotalGb         float64
	MemoryUsedGb          float64
	DiskPercent           float64
	DiskTotalGb           float64
	DiskUsedGb            float64
	DiskReadPercent       float64
	DiskWritePercent      float64
	DiskResponseMs        float64
	P2pPeers              int
	UptimeSeconds         int64
	ProcessCount          int
	CpuTemperatureCelsius float64
	// ── NOVOS ── P2P addressing for heartbeat-enriched peer discovery
	PeerID string
	Addrs  []string
	Port   int
	// UIOnline: nil = não aplicável (não é serviço); true/false = estado IPC
	UIOnline *bool
	// UIOnlineCount: quantas UIs conectadas (nil = não aplicável)
	UIOnlineCount *int
	// IpcAdminOk: nil = não aplicável (não é serviço); true/false = estado do
	// canal de gravação (named pipe admin) do serviço. P1.4/P1.7.
	IpcAdminOk *bool
	// IpcAdminPipe: caminho do pipe admin quando conhecido (diagnóstico).
	IpcAdminPipe string
	// LoggedUser: usuário da sessão de console ativa ("DOMINIO\usuario"), vazio
	// quando não há sessão interativa. Coletado nativamente no Windows.
	LoggedUser string
	// LoggedUserSince: início da sessão interativa atual (zero quando
	// desconhecido/sem sessão).
	LoggedUserSince time.Time

	// ── Energia (bateria × tomada) ──
	// Ponteiros de propósito: nil = não reportado/desconhecido. Usar "false"
	// para desconhecido faria o painel esconder o bloco de bateria de um
	// notebook real. Lidos de core/power (mesma fonte do inventário).
	HasBattery      *bool
	BatteryPercent  *int
	BatteryOnAc     *bool
	BatteryCharging *bool

	// ── Custo da rede (rede limitada / metered) ──
	NetworkMetered       *bool
	NetworkCostType      string
	NetworkRoaming       *bool
	NetworkOverDataLimit *bool
	NetworkCostSeverity  string

	// ── Métricas Linux (Load Average & Swap) ──
	Load1m          *float64
	Load5m          *float64
	Load15m         *float64
	SwapUsedPercent *float64

	// ── Sessão Gráfica Linux (Desktop vs Headless) ──
	HasGraphicalSession *bool
	DisplayServer       string
}

type natsResultEnvelope struct {
	DispatchID   string `json:"dispatchId,omitempty"`
	CommandID    string `json:"commandId,omitempty"`
	AgentID      string `json:"agentId,omitempty"`
	ExitCode     int    `json:"exitCode"`
	Output       string `json:"output,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

type natsDashboardEvent struct {
	EventType    string         `json:"eventType"`
	Data         map[string]any `json:"data,omitempty"`
	TimestampUtc string         `json:"timestampUtc"`
	ClientId     string         `json:"clientId,omitempty"`
	SiteId       string         `json:"siteId,omitempty"`
}

type P2PDiscoveryPeer struct {
	AgentID string   `json:"agentId"`
	PeerID  string   `json:"peerId"`
	Addrs   []string `json:"addrs"`
	Port    int      `json:"port"`
}

type P2PDiscoverySnapshot struct {
	Sequence   uint64             `json:"sequence"`
	ClientID   string             `json:"clientId,omitempty"`
	TTLSeconds int                `json:"ttlSeconds"`
	Peers      []P2PDiscoveryPeer `json:"peers"`
	ReceivedAt time.Time          `json:"-"`
}

// SyncPing representa um evento de invalidação de sync recebido pelo agent.
type SyncPing struct {
	EventID          string `json:"eventId"`
	AgentID          string `json:"agentId"`
	EventType        string `json:"eventType"`
	Resource         string `json:"resource"`
	ScopeType        string `json:"scopeType"`
	ScopeID          string `json:"scopeId"`
	InstallationType string `json:"installationType"`
	Revision         string `json:"revision"`
	Reason           string `json:"reason"`
	ChangedAtUTC     string `json:"changedAtUtc"`
	CorrelationID    string `json:"correlationId"`
}

// GlobalPongMessage representa sinalizacao global de liveness do servidor.
type GlobalPongMessage struct {
	EventType        string `json:"eventType"`
	ServerTimeUTC    string `json:"serverTimeUtc"`
	ServerOverloaded *bool  `json:"serverOverloaded"`
	ReceivedAt       time.Time
}

// PeerEventMessage representa um evento peer.online recebido via NATS.
type PeerEventMessage struct {
	EventType   string   `json:"eventType"`
	ClientID    string   `json:"clientId"`
	SiteID      string   `json:"siteId"`
	AgentID     string   `json:"agentId"`
	PeerID      string   `json:"peerId"`
	Addrs       []string `json:"addrs"`
	Port        int      `json:"port"`
	GeneratedAt string   `json:"generatedAtUtc"`
}

// Config is the backend communication configuration sourced from Debug settings.
type Config struct {
	ApiScheme                string
	ApiServer                string
	NatsServer               string
	NatsWsServer             string
	NatsServerHost           string
	NatsServerHostInternal   string
	NatsUseWssExternal       bool
	EnforceTLSHashValidation bool
	HandshakeEnabled         bool
	ApiTLSCertHash           string
	NatsTLSCertHash          string
	AuthToken                string
	AgentID                  string
	AgentVersion             string
	ClientID                 string
	SiteID                   string
	HeartbeatInterval        int // segundos; 0 = usar padrão (30s)
}

type natsSubjects struct {
	ClientID            string
	SiteID              string
	AgentID             string
	CommandAgent        string
	CommandSiteFanout   string
	CommandClientFanout string
	CommandGlobalFanout string
	GlobalPong          string
	Heartbeat           string
	Result              string
	Hardware            string
	RemoteDebugLog      string
	// RemoteDebugControl e o canal unico de controle do debug remoto: o agente
	// PUBLICA pong/closed e ASSINA ping/setLevel no MESMO subject.
	RemoteDebugControl string
	SyncPing           string
	P2PDiscovery       string
	P2PEvents          string
	// SupportChatServer e o canal SERVIDOR -> AGENT do chat de suporte
	// (consumer JetStream duravel: replay sem perda apos reconexao/restart).
	SupportChatServer string
	// SupportChatAgent e o canal AGENT -> SERVIDOR (mensagens do usuario final
	// e resposta ao convite), publicado com js.Publish para ter PubAck.
	SupportChatAgent string
}

// Options defines dependencies injected by the app layer.
type Options struct {
	LoadConfig             func() Config
	Logf                   func(format string, args ...any)
	OnSyncPing             func(SyncPing)
	OnGlobalPong           func(GlobalPongMessage)
	OnP2PDiscoverySnapshot func(P2PDiscoverySnapshot)
	HandleCommand          func(parent context.Context, cmdType string, payload any) (handled bool, exitCode int, output string, errText string)
	// HandleSupportChatEnvelope recebe um envelope do chat de suporte vindo do
	// servidor (canal servidor -> agent). Erro devolve o Ack (reentrega).
	HandleSupportChatEnvelope func(parent context.Context, data []byte) error
	OnCommandOutput           func(cmdType string, output string, errText string)

	GetHeartbeatMetrics           func() AgentHeartbeatMetrics
	OnP2PEvent                    func(PeerEventMessage)
	OnNatsConnected               func(nc *nats.Conn, cfg Config)        // chamado após conexão NATS estabelecida
	OnConnectivityChange          func(connected bool, transport string) // chamado quando online<->offline muda
	EnqueueCommandResultOutbox    func(transport, dispatchID, commandID string, exitCode int, output, errText, sendError string) error
	ListDueCommandResultOutbox    func(transport string, now time.Time, limit int) ([]CommandResultOutboxItem, error)
	MarkSentCommandResultOutbox   func(id int64) error
	RescheduleCommandResultOutbox func(id int64, attempts int, nextAttemptAt time.Time, lastError string) error

	// LoadCommandDedupe devolve as chaves de dedupe de comando persistidas
	// (gravadas por PersistCommandDedupe) que ainda estão vigentes. Opcional:
	// quando nil o dedupe continua apenas em memória — e um reboot no meio de
	// um comando de energia apaga o histórico (ver CommandDedupeEntry).
	LoadCommandDedupe func() []CommandDedupeEntry
	// PersistCommandDedupe grava/renova uma entrada de dedupe de comando.
	// Opcional. Só chaves de comando endereçado a UM agente são persistidas.
	PersistCommandDedupe func(CommandDedupeEntry) error
	// DeleteCommandDedupe remove uma entrada de dedupe (memória + disco).
	// Opcional. Usado quando uma execução falha de forma recuperável: manter a
	// reserva faria a reentrega seguinte ser suprimida em vez de tentar de novo
	// (ver releaseCommandDedupe).
	DeleteCommandDedupe func(key string) error
	// DescribeDecommission func() string reporta, para o log de diagnóstico, se
	// existe um descomissionamento pendente/interrompido nesta máquina.
	// Opcional: sem ele o watchdog só mostra contadores de mensagens.
	//
	// Motivo: um agente que precisa se desinstalar e não consegue (uninstaller
	// ausente, sem elevação) ficava invisível no log — não havia NENHUMA linha
	// de descomissionamento para o operador correlacionar com o painel. Este
	// relatório transforma "agente nunca recebeu o comando" em algo diagnosticável
	// pelo log do próprio host.
	DescribeDecommission func() string
}

// CommandDedupeEntry é uma entrada do dedupe de comandos do agent pronta para
// ser persistida entre execuções do processo.
//
// Motivo: um comando de energia (restart/shutdown) reinicia a máquina no meio
// da execução. O dedupe em memória morre junto com o processo, então a
// reentrega do servidor (PendingCommandRedeliveryService, janela de 24h)
// reexecutava o reboot a cada reentrega — loop de reinício observado em
// produção (54 reboots em ~5h por um único comando). Persistir a chave com o
// mesmo TTL de 24h fecha esse ciclo mesmo se o result não chegar ao servidor.
type CommandDedupeEntry struct {
	Key       string
	ExpiresAt time.Time
	Result    *CommandResultSnapshot
}

// CommandResultSnapshot é o resultado já publicado de um comando, guardado no
// dedupe persistido para ser republicado numa reentrega SEM reexecutar.
type CommandResultSnapshot struct {
	DispatchID   string
	CommandID    string
	AgentID      string
	ExitCode     int
	Output       string
	ErrorMessage string
}

func (s CommandResultSnapshot) toEnvelope() natsResultEnvelope {
	return natsResultEnvelope{
		DispatchID:   s.DispatchID,
		CommandID:    s.CommandID,
		AgentID:      s.AgentID,
		ExitCode:     s.ExitCode,
		Output:       s.Output,
		ErrorMessage: s.ErrorMessage,
	}
}

func resultSnapshotFromEnvelope(env natsResultEnvelope) *CommandResultSnapshot {
	return &CommandResultSnapshot{
		DispatchID:   env.DispatchID,
		CommandID:    env.CommandID,
		AgentID:      env.AgentID,
		ExitCode:     env.ExitCode,
		Output:       env.Output,
		ErrorMessage: env.ErrorMessage,
	}
}

type CommandResultOutboxItem struct {
	ID           int64
	DispatchID   string
	CommandID    string
	ExitCode     int
	Output       string
	ErrorMessage string
	Attempts     int
}

// Status is a point-in-time snapshot of the agent connection state.
type Status struct {
	Connected bool   `json:"connected"`
	AgentID   string `json:"agentId"`
	Server    string `json:"server"`
	LastEvent string `json:"lastEvent"`
	Transport string `json:"transport,omitempty"`
}

type fanoutDedupeRecord struct {
	ExpiresAt time.Time
	Result    *natsResultEnvelope
}

// Runtime manages the long-lived agent connection and command processing loop.
type Runtime struct {
	opts Options

	statMu   sync.RWMutex
	statSnap Status

	// transportDownSince guarda (unix nanos) quando o transporte NATS caiu;
	// 0 = conectado. Usado para dar a carência antes de marcar offline.
	transportDownSince atomic.Int64

	dedupeMu     sync.Mutex
	fanoutDedupe map[string]fanoutDedupeRecord
	// dedupeLoaded garante uma única leitura do dedupe persistido (lazy, na
	// primeira mensagem): o carregamento depende do banco local, que sobe
	// depois do Runtime em modo serviço.
	dedupeLoaded bool

	// forceHeartbeatCh is a channel used by ForceHeartbeat() to trigger
	// an immediate heartbeat send in the active connection event loop.
	forceHeartbeatCh chan chan struct{}
	// reloadCh requests the active session loop to reconnect with fresh config.
	reloadCh chan struct{}

	// ── Diagnóstico de descomissionamento ──
	// Último estado reportado por DescribeDecommission. Serve para registrar a
	// transição, não o estado repetido: o watchdog roda a cada 30s e um pedido
	// preso pode durar dias (ver logDecommissionStateDiagnostic).
	decommissionStateMu   sync.Mutex
	decommissionStateLast string

	// ── Diagnóstico de mensagens de entrada ──
	// Contadores atômicos de mensagens NATS RECEBIDAS por categoria. Ajudam a
	// detectar falha silenciosa de recebimento (agente conectado/publica, mas
	// não recebe nada do servidor). Zerados a cada reconexão.
	msgRxGlobalPong atomic.Int64
	msgRxSyncPing   atomic.Int64
	msgRxCommand    atomic.Int64
	msgRxP2P        atomic.Int64

	// connectedAt marca quando a sessão NATS atual conectou, para cálculo de
	// "tempo sem receber mensagens" no diagnóstico.
	connectedAtMu sync.RWMutex
	connectedAt   time.Time
}

func NewRuntime(opts Options) *Runtime {
	return &Runtime{
		opts:             opts,
		forceHeartbeatCh: make(chan chan struct{}, 4),
		reloadCh:         make(chan struct{}, 1),
		fanoutDedupe:     make(map[string]fanoutDedupeRecord),
	}
}

// ForceHeartbeat triggers an immediate heartbeat send in the active
// connection event loop. It waits for the send to complete (or timeout).
// Returns true if the heartbeat was sent, false if no connection is active
// or the event loop is too busy to accept the request.
func (r *Runtime) ForceHeartbeat() bool {
	done := make(chan struct{}, 1)
	// Em vez de default imediato (que retorna falso-negativo quando o event
	// loop está temporariamente bloqueado em nc.Publish lento), usa um
	// timeout curto de 2s para aguardar o event loop consumir o pedido.
	// Se o buffer do canal encher (4 heartbeats pendentes), o timeout
	// dispara e retorna false — sinalizando corretamente sobrecarga.
	select {
	case r.forceHeartbeatCh <- done:
		select {
		case <-done:
			return true
		case <-time.After(10 * time.Second):
			r.logf("[heartbeat][force] timeout aguardando envio do heartbeat forçado (10s)")
			return false
		}
	case <-time.After(2 * time.Second):
		r.logf("[heartbeat][force] timeout aguardando event loop consumir pedido (2s) — sessao possivelmente sobrecarregada ou inativa")
		return false
	}
}

// GetStatus returns a snapshot of the current connection state.
func (r *Runtime) GetStatus() Status {
	r.statMu.RLock()
	defer r.statMu.RUnlock()
	return r.statSnap
}

func (r *Runtime) setStatus(connected bool, event string) {
	r.statMu.Lock()
	wasConnected := r.statSnap.Connected
	prevTransport := r.statSnap.Transport
	r.statSnap.Connected = connected
	r.statSnap.LastEvent = event
	if !connected {
		r.statSnap.Transport = ""
		if wasConnected {
			r.logf("[heartbeat][status] conexao perdida: %s — heartbeats serao suspensos ate reconexao", event)
		}
	}
	r.statMu.Unlock()
	// Notifica FORA do lock: o callback OnConnectivityChange pode reler o
	// status (GetStatus()/RLock) ou chamar outras rotinas; fazê-lo com o lock
	// segurado causaria deadlock (self-lock).
	// Em offline, reporta o transporte que ESTAVA ativo (o evento
	// agent:connectivity passa a carregar "nats-wss" em vez de string vazia —
	// diagnóstico do flicker do indicador em homologação).
	r.notifyConnectivityChange(wasConnected, connected, prevTransport)
}

func (r *Runtime) setStatusConnected(agentID, server, transport string) {
	r.statMu.Lock()
	wasConnected := r.statSnap.Connected
	r.statSnap.Connected = true
	r.statSnap.AgentID = agentID
	r.statSnap.Server = server
	r.statSnap.LastEvent = "conectado"
	r.statSnap.Transport = transport
	// Nova sessão conectada: zera o relógio da carência de transporte.
	r.clearTransportDown()
	// Zera contadores de diagnóstico e marca o momento da nova sessão.
	r.markSessionConnected()
	r.statMu.Unlock()
	// Notifica FORA do lock (ver comentário em setStatus).
	r.notifyConnectivityChange(wasConnected, true, transport)
}

// notifyConnectivityChange chama o callback OnConnectivityChange apenas quando
// o estado online/offline realmente mudou, evitando eventos redundantes a cada
// heartbeat. NÃO deve ser chamado com r.statMu travado: o callback pode reler
// o status (GetStatus → RLock), o que causaria deadlock se o lock estivesse
// segurado.
func (r *Runtime) notifyConnectivityChange(wasConnected, nowConnected bool, transport string) {
	if wasConnected == nowConnected {
		return
	}
	if r.opts.OnConnectivityChange != nil {
		r.opts.OnConnectivityChange(nowConnected, transport)
	}
}

// markTransportDown registra o início de uma queda de transporte (mantém o
// primeiro horário: CompareAndSwap só grava quando ainda não havia queda).
func (r *Runtime) markTransportDown() {
	now := time.Now().UnixNano()
	if now == 0 {
		now = 1
	}
	r.transportDownSince.CompareAndSwap(0, now)
}

// clearTransportDown marca o transporte como conectado novamente.
func (r *Runtime) clearTransportDown() {
	r.transportDownSince.Store(0)
}

// transportDownBeyondGrace informa se o transporte está caído além da carência.
// downSinceUnixNano == 0 significa conectado.
func transportDownBeyondGrace(now time.Time, downSinceUnixNano int64, grace time.Duration) bool {
	if downSinceUnixNano == 0 {
		return false
	}
	return now.Sub(time.Unix(0, downSinceUnixNano)) > grace
}

// isPlannedReconnect informa se o erro que encerrou a sessão faz parte da
// operação normal do loop de conexão: reload de configuração, troca
// programada para o NATS nativo (recheck de 30min) ou reconexão forçada pelo
// watchdog de global pong. Nesses casos o Run reconecta em seguida com uma
// espera curta (plannedReconnectDelay ≈ 2s) e o indicador de status NÃO deve
// passar por offline — marcar offline aqui fazia a página de Status piscar
// online→offline→online a cada ciclo (flicker reportado em homologação).
func isPlannedReconnect(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	planned := []string{
		"reload solicitado",
		"NATS nativo disponivel",
		"watchdog global pong",
	}
	for _, p := range planned {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// markReconnecting registra uma reconexão planejada PRESERVANDO o estado
// Connected atual (sem emitir evento offline). Atualiza apenas LastEvent
// para diagnóstico e loga de forma explícita quando o indicador é mantido
// online. Se a rodada seguinte de tentativas falhar por completo, o Run
// marca offline normalmente (setStatus(false) com o erro real).
func (r *Runtime) markReconnecting(reason string) {
	r.statMu.Lock()
	wasConnected := r.statSnap.Connected
	r.statSnap.LastEvent = "reconectando (planejado): " + reason
	r.statMu.Unlock()
	if wasConnected {
		r.logf("[heartbeat][status] reconexao planejada (%s) — indicador mantido online; reconectando em seguida", reason)
	}
}

// BuildHeartbeatWithMetrics monta o payload de heartbeat com métricas
// injetadas, sem passar pelo Runtime completo.
//
// Existe para TESTE de contrato do payload (ex.: presença de ipcAdminOk —
// P1.7 do PLANO_CORRECAO_CANAL_ADMIN_IPC.md). Sem ele, verificar que o campo
// chega ao JSON exigiria subir um Runtime inteiro com NATS.
func BuildHeartbeatWithMetrics(cfg Config, ipAddr string, m AgentHeartbeatMetrics) AgentHeartbeat {
	r := &Runtime{}
	r.opts.GetHeartbeatMetrics = func() AgentHeartbeatMetrics { return m }
	return r.collectHeartbeat(cfg, ipAddr)
}

// collectHeartbeat assembles a standardized AgentHeartbeat payload using
// the current config, IP address, and optional system metrics callback.
func (r *Runtime) collectHeartbeat(cfg Config, ipAddr string) AgentHeartbeat {
	hb := AgentHeartbeat{
		AgentId:      cfg.AgentID,
		ClientId:     cfg.ClientID,
		SiteId:       cfg.SiteID,
		IpAddress:    ipAddr,
		AgentVersion: cfg.AgentVersion,
		TimestampUtc: time.Now().UTC().Format(time.RFC3339),
	}
	if r.opts.GetHeartbeatMetrics != nil {
		m := r.opts.GetHeartbeatMetrics()
		if m.Hostname != "" {
			hb.Hostname = m.Hostname
		}
		hb.CpuPercent = nonNegFloatPtr(m.CpuPercent)
		hb.MemoryPercent = nonNegFloatPtr(m.MemoryPercent)
		hb.MemoryTotalGb = positiveFloatPtr(m.MemoryTotalGb)
		hb.MemoryUsedGb = positiveFloatPtr(m.MemoryUsedGb)
		hb.DiskPercent = nonNegFloatPtr(m.DiskPercent)
		hb.DiskTotalGb = positiveFloatPtr(m.DiskTotalGb)
		hb.DiskUsedGb = positiveFloatPtr(m.DiskUsedGb)
		hb.DiskReadPercent = nonNegFloatPtr(m.DiskReadPercent)
		hb.DiskWritePercent = nonNegFloatPtr(m.DiskWritePercent)
		hb.DiskResponseMs = nonNegFloatPtr(m.DiskResponseMs)
		hb.P2pPeers = &m.P2pPeers
		hb.UptimeSeconds = &m.UptimeSeconds
		hb.ProcessCount = &m.ProcessCount
		hb.CpuTemperatureCelsius = nonNegFloatPtr(m.CpuTemperatureCelsius)
		// Energia: cópia direta dos ponteiros — nil continua omitido no JSON.
		hb.HasBattery = m.HasBattery
		hb.BatteryPercent = m.BatteryPercent
		hb.BatteryOnAc = m.BatteryOnAc
		hb.BatteryCharging = m.BatteryCharging
		// Custo de rede (metered): cópia direta dos campos.
		hb.NetworkMetered = m.NetworkMetered
		hb.NetworkCostType = m.NetworkCostType
		hb.NetworkRoaming = m.NetworkRoaming
		hb.NetworkOverDataLimit = m.NetworkOverDataLimit
		hb.NetworkCostSeverity = m.NetworkCostSeverity
		// P2P addressing enriquecido no heartbeat
		if m.PeerID != "" {
			hb.PeerID = m.PeerID
		}
		if len(m.Addrs) > 0 {
			hb.Addrs = m.Addrs
		}
		if m.Port > 0 {
			hb.Port = m.Port
		}
		// UI online (companion conectada via IPC) — apenas no modo serviço.
		if m.UIOnline != nil {
			hb.UIOnline = m.UIOnline
		}
		if m.UIOnlineCount != nil {
			hb.UIOnlineCount = m.UIOnlineCount
		}
		// Canal de gravação (P1.4/P1.7): heartbeat carrega a CAPACIDADE para o
		// portal alertar agentes em somente-leitura sem depender do log local.
		if m.IpcAdminOk != nil {
			hb.IpcAdminOk = m.IpcAdminOk
		}
		if pipe := strings.TrimSpace(m.IpcAdminPipe); pipe != "" {
			hb.IpcAdminPipe = pipe
		}
		// Usuário logado (sessão interativa/console). Sempre presente (mesmo
		// vazio) para o servidor distinguir "sem sessão" de "agent antigo".
		// Cap defensivo em runes para não cortar UTF-8.
		user := strings.TrimSpace(m.LoggedUser)
		if runes := []rune(user); len(runes) > 256 {
			user = string(runes[:256])
		}
		hb.LoggedUser = user
		if !m.LoggedUserSince.IsZero() {
			hb.LoggedUserSince = m.LoggedUserSince.UTC().Format(time.RFC3339)
		}
		// Métricas Linux (Load Average & Swap): cópia direta dos ponteiros — nil omitido no JSON.
		hb.Load1m = m.Load1m
		hb.Load5m = m.Load5m
		hb.Load15m = m.Load15m
		hb.SwapUsedPercent = m.SwapUsedPercent
		hb.HasGraphicalSession = m.HasGraphicalSession
		hb.DisplayServer = m.DisplayServer
	}
	return hb
}

// heartbeatLogPayload serializa o payload para facilitar auditoria no log.
func heartbeatLogPayload(hb AgentHeartbeat) string {
	b, err := json.Marshal(hb)
	if err != nil {
		return fmt.Sprintf("{\"marshalError\":%q}", err.Error())
	}
	return string(b)
}

// heartbeatLogFields detalha todos os campos do heartbeat para auditoria.
func heartbeatLogFields(hb AgentHeartbeat) string {
	return fmt.Sprintf(
		"agentId=%q clientId=%s siteId=%s ipAddress=%s hostname=%s agentVersion=%s timestampUtc=%s cpuPercent=%s memoryPercent=%s memoryTotalGb=%s memoryUsedGb=%s diskPercent=%s diskTotalGb=%s diskUsedGb=%s diskReadPercent=%s diskWritePercent=%s diskResponseMs=%s p2pPeers=%s uptimeSeconds=%s processCount=%s cpuTemperatureCelsius=%s",
		hb.AgentId,
		heartbeatOptionalQuotedString(hb.ClientId),
		heartbeatOptionalQuotedString(hb.SiteId),
		heartbeatOptionalQuotedString(hb.IpAddress),
		heartbeatOptionalQuotedString(hb.Hostname),
		heartbeatOptionalQuotedString(hb.AgentVersion),
		heartbeatOptionalQuotedString(hb.TimestampUtc),
		heartbeatOptionalFloatValue(hb.CpuPercent),
		heartbeatOptionalFloatValue(hb.MemoryPercent),
		heartbeatOptionalFloatValue(hb.MemoryTotalGb),
		heartbeatOptionalFloatValue(hb.MemoryUsedGb),
		heartbeatOptionalFloatValue(hb.DiskPercent),
		heartbeatOptionalFloatValue(hb.DiskTotalGb),
		heartbeatOptionalFloatValue(hb.DiskUsedGb),
		heartbeatOptionalFloatValue(hb.DiskReadPercent),
		heartbeatOptionalFloatValue(hb.DiskWritePercent),
		heartbeatOptionalFloatValue(hb.DiskResponseMs),
		heartbeatOptionalIntValue(hb.P2pPeers),
		heartbeatOptionalInt64Value(hb.UptimeSeconds),
		heartbeatOptionalIntValue(hb.ProcessCount),
		heartbeatOptionalFloatValue(hb.CpuTemperatureCelsius),
	)
}

func heartbeatOptionalQuotedString(v string) string {
	if strings.TrimSpace(v) == "" {
		return "<omitido>"
	}
	return fmt.Sprintf("%q", v)
}

func heartbeatOptionalFloatValue(v *float64) string {
	if v == nil {
		return "<omitido>"
	}
	return fmt.Sprintf("%v", *v)
}

func heartbeatOptionalIntValue(v *int) string {
	if v == nil {
		return "<omitido>"
	}
	return fmt.Sprintf("%d", *v)
}

func heartbeatOptionalInt64Value(v *int64) string {
	if v == nil {
		return "<omitido>"
	}
	return fmt.Sprintf("%d", *v)
}

// nonNegFloatPtr retorna ponteiro para v se v >= 0; nil (omitir do JSON)
// se v < 0 (sentinel usado para indicar métrica não coletada).
func nonNegFloatPtr(v float64) *float64 {
	if v >= 0 {
		return &v
	}
	return nil
}

// positiveFloatPtr retorna um ponteiro para v se v > 0; nil caso contrário.
func positiveFloatPtr(v float64) *float64 {
	if v > 0 {
		return &v
	}
	return nil
}

func isCanonicalDashboardEventType(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "AgentHeartbeat", "AgentStatusChanged", "CommandCompleted", "AgentHardwareReported", "AgentConnected", "AgentDisconnected":
		return true
	default:
		return false
	}
}

func dashboardFieldString(data map[string]any, key string) string {
	if data == nil {
		return ""
	}
	value, ok := data[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func (r *Runtime) logContractViolation(field, expected, received, source string) {
	r.logf("[CONTRACT_VIOLATION] component=Agent field=%s expected='%s' received='%s' source=%s", strings.TrimSpace(field), strings.TrimSpace(expected), strings.TrimSpace(received), strings.TrimSpace(source))
}

func (r *Runtime) newNATSDashboardEvent(cfg Config, eventType string, data map[string]any) (natsDashboardEvent, bool) {
	eventType = strings.TrimSpace(eventType)
	if !isCanonicalDashboardEventType(eventType) {
		r.logContractViolation("eventType", "enum(6)", eventType, "nats")
		return natsDashboardEvent{}, false
	}

	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		r.logContractViolation("clientId", "present", "missing", "nats")
		return natsDashboardEvent{}, false
	}

	siteID := strings.TrimSpace(cfg.SiteID)
	if siteID == "" {
		r.logContractViolation("siteId", "present", "missing", "nats")
		return natsDashboardEvent{}, false
	}

	if strings.TrimSpace(dashboardFieldString(data, "agentId")) == "" {
		r.logContractViolation("data.agentId", "Guid", "missing", "nats")
		return natsDashboardEvent{}, false
	}

	if (eventType == "AgentConnected" || eventType == "AgentDisconnected") && strings.TrimSpace(dashboardFieldString(data, "transport")) == "" {
		r.logContractViolation("data.transport", "nats|nats-ws|nats-wss", "missing", "nats")
	}

	return natsDashboardEvent{
		EventType:    eventType,
		Data:         data,
		TimestampUtc: time.Now().UTC().Format(time.RFC3339),
		ClientId:     clientID,
		SiteId:       siteID,
	}, true
}

func (r *Runtime) publishDashboardEventNATS(nc *nats.Conn, subject string, cfg Config, eventType string, data map[string]any) bool {
	event, ok := r.newNATSDashboardEvent(cfg, eventType, data)
	if !ok {
		return false
	}
	if err := publishJSON(nc, subject, event); err != nil {
		r.logf("falha ao publicar dashboard event NATS (subject=%s eventType=%s): %v", subject, strings.TrimSpace(eventType), err)
		return false
	}
	return true
}

// Reload asks the active session loop to reconnect with updated config.
func (r *Runtime) Reload() {
	select {
	case r.reloadCh <- struct{}{}:
	default:
	}
}

// Run starts the resilient connection loop and blocks until ctx is canceled.
func (r *Runtime) Run(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}

		cfg := r.opts.LoadConfig()
		cfg.ApiScheme = strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
		cfg.ApiServer = strings.TrimSpace(cfg.ApiServer)
		cfg.NatsServer = strings.TrimSpace(cfg.NatsServer)
		cfg.NatsWsServer = strings.TrimSpace(cfg.NatsWsServer)
		cfg.NatsServerHost = strings.TrimSpace(cfg.NatsServerHost)
		cfg.NatsServerHostInternal = strings.TrimSpace(cfg.NatsServerHostInternal)
		cfg.ApiTLSCertHash = normalizeTLSCertHash(cfg.ApiTLSCertHash)
		cfg.NatsTLSCertHash = normalizeTLSCertHash(cfg.NatsTLSCertHash)
		cfg.AuthToken = strings.TrimSpace(cfg.AuthToken)
		cfg.AgentID = strings.TrimSpace(cfg.AgentID)
		cfg.ClientID = strings.TrimSpace(cfg.ClientID)
		cfg.SiteID = strings.TrimSpace(cfg.SiteID)

		// Aplica o host interno (LAN) como override no host do endpoint NATS nativo.
		// O host interno é o caminho canônico para NATS nativo quando o agente está
		// na mesma rede do servidor. O host externo (NatsServerHost) é usado apenas
		// para WSS e não deve sobrescrever o endpoint nativo.
		nativeHostOverride := cfg.NatsServerHostInternal
		if nativeHostOverride == "" {
			nativeHostOverride = cfg.NatsServerHost
		}
		if nativeHostOverride != "" {
			if overridden, err := rewriteNATSHost(cfg.NatsServer, nativeHostOverride); err != nil {
				r.logf("[transport][nats] host override invalido (natsServerHost=%s): %v", nativeHostOverride, err)
			} else if overridden != "" && overridden != cfg.NatsServer {
				r.logf("[transport][nats] host override aplicado para nats://")
				cfg.NatsServer = overridden
			}
		}

		if derivedNATS, derivedWSS := autoDeriveNATSEndpoints(&cfg); derivedNATS || derivedWSS {
			if derivedNATS {
				r.logf("[transport][nats] auto-derivado: %s", cfg.NatsServer)
			}
			if derivedWSS {
				r.logf("[transport][nats-wss] auto-derivado: %s", cfg.NatsWsServer)
			}
		}

		if cfg.ApiServer != "" && cfg.ApiScheme != "http" && cfg.ApiScheme != "https" {
			r.logf("configuracao de agente ignorada: apiScheme invalido — heartbeats suspensos")
			cfg.ApiServer = ""
		}

		if err := validateTransportSecurity(cfg); err != nil {
			r.logf("configuracao de agente insegura: %v — heartbeats suspensos ate nova tentativa", err)
			r.waitOrStop(ctx, reconnectBase)
			continue
		}

		if cfg.ApiServer == "" && cfg.NatsServer == "" {
			r.logf("configuracao de agente ausente: nenhum servidor configurado — heartbeats suspensos ate nova tentativa")
			r.waitOrStop(ctx, reconnectBase)
			continue
		}

		if !hasCanonicalNATSContext(cfg) {
			r.logf("[transport][nats] contexto canônico incompleto: clientId/siteId ausentes — aguardando sincronizacao de configuracao")
			r.waitOrStop(ctx, reconnectBase)
			continue
		}

		r.logf("tentando conexao (fallback) com agentId=%s", cfg.AgentID)

		err := r.runSession(ctx, cfg)
		if err != nil && ctx.Err() == nil {
			r.logf("sessao encerrada: %v", err)
			// Reconexão planejada (reload, troca para NATS nativo, watchdog de
			// pong): mantém o indicador online e reconecta em ~2s — é uma
			// transição intencional, não uma falha de rede. O backoff completo
			// (10-15s) nesses casos mantinha o core em limbo ~10x o necessário
			// e alimentava a percepção de intermitência do indicador.
			// Offline só acontece quando TODAS as tentativas falham (erro não
			// planejado) ou o contexto é cancelado.
			if isPlannedReconnect(err) {
				r.markReconnecting(err.Error())
				r.waitOrStop(ctx, plannedReconnectDelay)
				continue
			}
			r.setStatus(false, "sessao encerrada: "+err.Error())
		} else if ctx.Err() != nil {
			r.setStatus(false, "contexto cancelado")
		}
		r.waitReconnectWithJitter(ctx)
	}
}

func hasCanonicalNATSContext(cfg Config) bool {
	return strings.TrimSpace(cfg.ClientID) != "" && strings.TrimSpace(cfg.SiteID) != ""
}

func (r *Runtime) runSession(ctx context.Context, cfg Config) error {
	// Ordem de fallback (WSS PRIMEIRO — decisão do produto 2026-10-14):
	//   1. NATS sobre WebSocket (ws/wss) — é o transporte exposto atrás do
	//      nginx/Cloudflare; a porta 4222 bruta normalmente está bloqueada e
	//      custava ~3-8s de timeout em toda sessão/reconexão.
	//   2. WSS derivado do apiServer (wss://host:443/nats/)
	//   3. NATS nativo (nats://) — fallback para instalações em LAN
	//   4. NATS nativo derivado do apiServer (nats://host:4222)
	var attempts []func() error
	var labels []string
	seen := map[string]struct{}{}

	// Extrai host da API para usar como fallback nos endpoints NATS.
	apiHost := extractHostFromServer(cfg.ApiServer)

	addNATSAttempt := func(server, label string) {
		server = strings.TrimSpace(server)
		if server == "" {
			return
		}
		normalized, err := normalizeNATSURL(server)
		if err != nil {
			r.logf("[transport][nats] endpoint ignorado (%s): %v", label, err)
			return
		}
		if _, exists := seen[normalized]; exists {
			return
		}
		seen[normalized] = struct{}{}
		labels = append(labels, label)
		transport := natsTransportLabel(normalized)
		attempts = append(attempts, func() error {
			return r.runNATSSession(ctx, cfg, normalized, transport, connectAttemptTimeout)
		})
	}

	addNATSAttempt(cfg.NatsWsServer, "nats-ws/wss")

	if apiHost != "" {
		if fallbackWSS, err := buildExternalNATSWSSURL(apiHost); err == nil {
			addNATSAttempt(fallbackWSS, "nats-wss (api-fallback)")
			r.logf("[transport][nats-wss] fallback via apiServer: %s", fallbackWSS)
		}
	}

	addNATSAttempt(cfg.NatsServer, "nats")

	if apiHost != "" {
		// Host atrás do Cloudflare: o NATS nativo bruto (nats://host:4222) nunca
		// conecta (o Cloudflare só encaminha HTTP/HTTPS) — o dial custa um i/o
		// timeout inteiro em toda sessão/reconexão. Pula e deixa o WSS cuidar.
		if isLikelyCloudflareHost(apiHost) {
			r.logf("[transport][nats] fallback nativo pulado (apiServer=%s atrás do Cloudflare — porta 4222 não é encaminhada)", apiHost)
		} else {
			fallbackNats := "nats://" + net.JoinHostPort(apiHost, "4222")
			addNATSAttempt(fallbackNats, "nats (api-fallback)")
			r.logf("[transport][nats] fallback via apiServer: %s", fallbackNats)
		}
	}

	if len(attempts) == 0 {
		r.logf("[heartbeat][session] nenhum transporte configurado — heartbeats nao serao enviados ate que uma configuracao valida seja recebida")
		return fmt.Errorf("nenhum transporte configurado")
	}

	var lastErr error
	for i, attempt := range attempts {
		err := attempt()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
		r.logf("[transport][fallback] %s falhou: %v", labels[i], err)
	}
	return lastErr
}

func natsTransportLabel(server string) string {
	normalized, err := normalizeNATSURL(server)
	if err != nil {
		return "nats"
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return "nats"
	}
	switch strings.ToLower(strings.TrimSpace(u.Scheme)) {
	case "ws":
		return "nats-ws"
	case "wss":
		return "nats-wss"
	default:
		return "nats"
	}
}

// extractHostFromServer extrai apenas o host (sem porta) de um endereco de servidor.
// Ex: "192.168.1.142" → "192.168.1.142"
// Ex: "192-168-1-142.nip.io:443" → "192-168-1-142.nip.io"
func extractHostFromServer(server string) string {
	server = strings.TrimSpace(server)
	if server == "" {
		return ""
	}
	// Remove scheme se presente
	if strings.Contains(server, "://") {
		if u, err := url.Parse(server); err == nil {
			server = strings.TrimSpace(u.Host)
		}
	}
	// Remove porta se presente
	if h, _, err := net.SplitHostPort(server); err == nil {
		return strings.TrimSpace(h)
	}
	return strings.Trim(strings.TrimSpace(server), "[]")
}

// autoDeriveNATSEndpoints derives NATS endpoints from NatsServerHost and NatsServerHostInternal.
//
// Regras de derivação:
//   - NATS nativo (nats://host:4222): sempre derivado a partir do host disponível
//     (interno primeiro, externo como fallback), independente de público/privado.
//     O agente tenta conectar via nativo primeiro; se falhar (DNS, porta bloqueada),
//     o fallback para WSS ocorre naturalmente via runSession.
//   - WSS é sempre derivável a partir do host externo (NatsServerHost) quando NatsWsServer
//     estiver vazio. Se não houver host externo, usa o interno como fallback
//     (retrocompatibilidade).
func autoDeriveNATSEndpoints(cfg *Config) (derivedNATS bool, derivedWSS bool) {
	if cfg == nil {
		return false, false
	}
	host := strings.TrimSpace(cfg.NatsServerHost)
	internalHost := strings.TrimSpace(cfg.NatsServerHostInternal)
	if host == "" && internalHost == "" {
		return false, false
	}

	// WSS: deriva do host externo (fallback interno).
	wssHost := host
	if wssHost == "" {
		wssHost = internalHost
	}
	if cfg.NatsWsServer == "" && wssHost != "" {
		if wssURL, err := buildExternalNATSWSSURL(wssHost); err == nil {
			cfg.NatsWsServer = wssURL
			derivedWSS = true
		}
	}

	// NATS nativo: sempre deriva, independente de público/privado.
	// O runSession já tenta nats:// primeiro; se falhar, cai para WSS.
	nativeHost := internalHost
	if nativeHost == "" {
		nativeHost = host
	}
	if cfg.NatsServer == "" && nativeHost != "" {
		if nativeURL := deriveNativeNATSServerFromHost(nativeHost); nativeURL != "" {
			cfg.NatsServer = nativeURL
			derivedNATS = true
		}
	}

	return derivedNATS, derivedWSS
}

// isLocalOrPrivateHost retorna true para hosts que tipicamente expõem NATS nativo
// na porta 4222 em ambientes LAN/lab: localhost, loopback, e ranges privados IPv4.
// Hosts remotos públicos (ex.: tngplacas.com.br) não entram nesta categoria —
// para eles, o caminho canônico é WSS na porta 443.
func isLocalOrPrivateHost(rawHost string) bool {
	host := strings.TrimSpace(strings.Trim(rawHost, "[]"))
	if host == "" {
		return false
	}
	lower := strings.ToLower(host)
	if lower == "localhost" {
		return true
	}
	// Loopback IPv4/IPv6
	if strings.HasPrefix(lower, "127.") || lower == "::1" {
		return true
	}
	// Ranges privados IPv4 (RFC 1918): 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16
	if strings.HasPrefix(lower, "10.") ||
		strings.HasPrefix(lower, "192.168.") ||
		isPrivate172Range(lower) {
		return true
	}
	// Link-local APIPA (169.254.x.x) — não é roteável, mas pode ser lab local
	if strings.HasPrefix(lower, "169.254.") {
		return true
	}
	// Sem suporte a DNS reverso aqui: hostnames como "tngplacas.com.br"
	// são tratados como remotos públicos por padrão.
	return false
}

// isPrivate172Range reports whether an IPv4 address falls within the RFC 1918
// private block 172.16.0.0/12 (172.16.0.0 – 172.31.255.255). Addresses in
// 172.32.0.0/12 and beyond are public and must NOT be treated as private.
func isPrivate172Range(host string) bool {
	rest := strings.TrimPrefix(strings.TrimSpace(host), "172.")
	if rest == host {
		return false
	}
	firstOctetStr, _, ok := strings.Cut(rest, ".")
	if !ok {
		return false
	}
	firstOctet, err := strconv.Atoi(firstOctetStr)
	if err != nil {
		return false
	}
	return firstOctet >= 16 && firstOctet <= 31
}

func deriveNativeNATSServerFromHost(rawHost string) string {
	host := strings.TrimSpace(rawHost)
	if host == "" {
		return ""
	}
	if strings.Contains(host, "://") {
		if parsed, err := url.Parse(host); err == nil && strings.TrimSpace(parsed.Host) != "" {
			host = strings.TrimSpace(parsed.Host)
		}
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = strings.TrimSpace(h)
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return ""
	}
	return "nats://" + net.JoinHostPort(host, "4222")
}

// sendHeartbeatNATS sends a single heartbeat on the NATS connection.
func (r *Runtime) sendHeartbeatNATS(nc *nats.Conn, subject string, cfg Config, ipAddr string) {
	hb := r.collectHeartbeat(cfg, ipAddr)
	data, err := json.Marshal(hb)
	if err != nil {
		r.logf("[heartbeat][nats] falha ao serializar heartbeat (subject=%s): %v", subject, err)
		return
	}
	if err := nc.Publish(subject, data); err != nil {
		r.logf("[heartbeat][nats] falha ao publicar heartbeat (subject=%s): %v payload=%s", subject, err, string(data))
		return
	}
	r.logf("[heartbeat][nats] heartbeat publicado (subject=%s agentId=%s cpu=%s mem=%s disk=%s p2pPeers=%s)",
		subject,
		hb.AgentId,
		heartbeatOptionalFloatValue(hb.CpuPercent),
		heartbeatOptionalFloatValue(hb.MemoryPercent),
		heartbeatOptionalFloatValue(hb.DiskPercent),
		heartbeatOptionalIntValue(hb.P2pPeers),
	)
}

// runNATSSession está definida em runtime_nats.go
// resolveNATSSubjects, validateCanonicalNATSContext, canonicalSubjectSegment e publishJSON também.

func (r *Runtime) reportTLSMismatch(cfg Config, target, observedHash string) {
	apiScheme := strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
	apiServer := strings.TrimSpace(cfg.ApiServer)
	authToken := strings.TrimSpace(cfg.AuthToken)
	agentID := strings.TrimSpace(cfg.AgentID)
	if apiServer == "" || authToken == "" || agentID == "" {
		r.logf("[security][%s] tls-mismatch nao enviado: contexto incompleto", strings.TrimSpace(target))
		return
	}
	if apiScheme != "http" && apiScheme != "https" {
		r.logf("[security][%s] tls-mismatch nao enviado: apiScheme invalido", strings.TrimSpace(target))
		return
	}

	body, _ := json.Marshal(map[string]string{
		"target":       strings.TrimSpace(target),
		"observedHash": normalizeTLSCertHash(observedHash),
	})
	endpoint := apiScheme + "://" + apiServer + "/api/v1/agent-auth/me/tls-mismatch"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		r.logf("[security][%s] falha ao montar tls-mismatch: %v", strings.TrimSpace(target), err)
		return
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, authToken, agentID); err != nil {
		r.logf("[security][%s] tls-mismatch nao enviado: %v", strings.TrimSpace(target), err)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req = req.WithContext(ctx)

	r.logf("[security][%s] enviando tls-mismatch para %s", strings.TrimSpace(target), endpoint)
	resp, err := tlsutil.NewHTTPClient(5 * time.Second).Do(req)
	if err != nil {
		r.logf("[security][%s] falha ao enviar tls-mismatch: %v", strings.TrimSpace(target), err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		r.logf("[security][%s] tls-mismatch retornou HTTP %s", strings.TrimSpace(target), resp.Status)
		return
	}
	r.logf("[security][%s] tls-mismatch enviado com sucesso", strings.TrimSpace(target))
}

func FetchNATSInfo(server string, timeout time.Duration, authToken string) (string, error) {
	natsURL, err := normalizeNATSURL(server)
	if err != nil {
		return "", err
	}

	u, err := url.Parse(natsURL)
	if err != nil {
		return "", err
	}
	if u.Scheme == "ws" || u.Scheme == "wss" {
		opts := []nats.Option{
			nats.Timeout(timeout),
		}
		if strings.EqualFold(strings.TrimSpace(u.Scheme), "wss") {
			if tlsCfg := tlsutil.InsecureTLSConfig(); tlsCfg != nil {
				opts = append(opts, nats.Secure(tlsCfg))
			}
		}
		if strings.TrimSpace(authToken) != "" {
			opts = append(opts, nats.Token(strings.TrimSpace(authToken)))
		}
		nc, err := nats.Connect(natsURL, opts...)
		if err != nil {
			return "", fmt.Errorf("falha ao conectar no NATS WS: %w", err)
		}
		defer nc.Close()
		return fmt.Sprintf("conectado via %s", nc.ConnectedUrl()), nil
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":4222"
	}

	conn, err := net.DialTimeout("tcp", host, timeout)
	if err != nil {
		return "", fmt.Errorf("falha ao conectar em %s: %w", host, err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))

	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("falha ao ler INFO do NATS: %w", err)
	}
	line := strings.TrimSpace(string(buf[:n]))
	if line == "" {
		return "", fmt.Errorf("resposta INFO vazia do NATS")
	}

	if strings.HasPrefix(line, "INFO ") {
		jsonPart := strings.TrimSpace(strings.TrimPrefix(line, "INFO "))
		var info any
		if json.Unmarshal([]byte(jsonPart), &info) == nil {
			pretty, _ := json.MarshalIndent(info, "", "  ")
			return string(pretty), nil
		}
	}

	return line, nil
}

func (r *Runtime) executeCommand(parent context.Context, cmdType string, payload any) (int, string, string) {
	cmdType = normalizeCommandType(cmdType)
	if r.opts.HandleCommand != nil {
		handled, exitCode, output, errText := r.opts.HandleCommand(parent, cmdType, payload)
		if handled {
			r.emitCommandOutput(cmdType, output, errText)
			return exitCode, output, errText
		}
	}

	exitCode, output, errText := executeCommand(parent, cmdType, payload)
	r.emitCommandOutput(cmdType, output, errText)
	return exitCode, output, errText
}

func (r *Runtime) emitCommandOutput(cmdType, output, errText string) {
	if r.opts.OnCommandOutput == nil {
		return
	}
	r.opts.OnCommandOutput(normalizeCommandType(cmdType), output, errText)
}

func (r *Runtime) enqueueCommandResultOutbox(transport, dispatchID, cmdID string, exitCode int, output, errText string, sendErr error) {
	if r.opts.EnqueueCommandResultOutbox == nil {
		return
	}
	errMsg := ""
	if sendErr != nil {
		errMsg = sendErr.Error()
	}
	if err := r.opts.EnqueueCommandResultOutbox(strings.TrimSpace(transport), strings.TrimSpace(dispatchID), strings.TrimSpace(cmdID), exitCode, output, errText, errMsg); err != nil {
		r.logf("falha ao enfileirar CommandResult offline transport=%s dispatchId=%s cmdId=%s: %v", strings.TrimSpace(transport), strings.TrimSpace(dispatchID), strings.TrimSpace(cmdID), err)
		return
	}
	r.logf("CommandResult enfileirado para retry offline transport=%s dispatchId=%s cmdId=%s", strings.TrimSpace(transport), strings.TrimSpace(dispatchID), strings.TrimSpace(cmdID))
}

func (r *Runtime) drainCommandResultOutbox(ctx context.Context, transport string, sendFn func(item CommandResultOutboxItem) error) {
	if r.opts.ListDueCommandResultOutbox == nil || r.opts.MarkSentCommandResultOutbox == nil || r.opts.RescheduleCommandResultOutbox == nil {
		return
	}
	items, err := r.opts.ListDueCommandResultOutbox(strings.TrimSpace(transport), time.Now(), commandResultDrainLimit)
	if err != nil {
		r.logf("falha ao listar outbox command_result transport=%s: %v", strings.TrimSpace(transport), err)
		return
	}
	for _, item := range items {
		select {
		case <-ctx.Done():
			return
		default:
		}

		if err := sendFn(item); err != nil {
			attempt := item.Attempts + 1
			nextAttemptAt := time.Now().Add(commandResultRetryBackoff(attempt))
			if resErr := r.opts.RescheduleCommandResultOutbox(item.ID, attempt, nextAttemptAt, err.Error()); resErr != nil {
				r.logf("falha ao reagendar outbox command_result id=%d transport=%s: %v", item.ID, strings.TrimSpace(transport), resErr)
				continue
			}
			r.logf("retry command_result reagendado id=%d transport=%s tentativa=%d erro=%v", item.ID, strings.TrimSpace(transport), attempt, err)
			continue
		}

		if err := r.opts.MarkSentCommandResultOutbox(item.ID); err != nil {
			r.logf("falha ao marcar envio outbox command_result id=%d transport=%s: %v", item.ID, strings.TrimSpace(transport), err)
			continue
		}
		r.logf("command_result reenviado com sucesso id=%d transport=%s cmdId=%s", item.ID, strings.TrimSpace(transport), item.CommandID)
	}
}

func commandResultRetryBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		attempt = 1
	}
	backoff := commandResultRetryBase
	for i := 1; i < attempt; i++ {
		backoff *= 2
		if backoff >= commandResultRetryMax {
			backoff = commandResultRetryMax
			break
		}
	}
	jitter := time.Duration(rand.Intn(2000)) * time.Millisecond
	return backoff + jitter
}

func (r *Runtime) waitReconnectWithJitter(ctx context.Context) {
	d := reconnectBase + time.Duration(rand.Intn(int(reconnectJitter.Milliseconds()+1)))*time.Millisecond
	r.logf("reconectando em %s", d.Round(time.Millisecond))
	r.waitOrStop(ctx, d)
}

func (r *Runtime) waitOrStop(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-r.reloadCh:
		if !t.Stop() {
			<-t.C
		}
	case <-t.C:
	}
}

func (r *Runtime) logf(format string, args ...any) {
	if r.opts.Logf != nil {
		r.opts.Logf(format, args...)
	}
}

// markSessionConnected registra o momento da conexão da sessão NATS atual e
// zera os contadores de mensagens recebidas (deve ser chamado ao conectar).
func (r *Runtime) markSessionConnected() {
	r.msgRxGlobalPong.Store(0)
	r.msgRxSyncPing.Store(0)
	r.msgRxCommand.Store(0)
	r.msgRxP2P.Store(0)
	r.connectedAtMu.Lock()
	r.connectedAt = time.Now().UTC()
	r.connectedAtMu.Unlock()
}

// logDiagnosticReport emite um relatório de saúde de mensagens de entrada.
// Útil para detectar falha silenciosa de recebimento (agente publica heartbeat
// mas não recebe nada do servidor). Fornece uma snapshot clara para o log.
func (r *Runtime) logDiagnosticReport(reason string) {
	pong := r.msgRxGlobalPong.Load()
	sync := r.msgRxSyncPing.Load()
	cmd := r.msgRxCommand.Load()
	p2p := r.msgRxP2P.Load()

	r.connectedAtMu.RLock()
	age := "— (nunca conectado)"
	if !r.connectedAt.IsZero() {
		d := time.Since(r.connectedAt)
		age = d.Round(time.Second).String()
	}
	r.connectedAtMu.RUnlock()

	total := pong + sync + cmd + p2p
	if total == 0 {
		r.logf("[DIAG][nats] %s: NENHUMA mensagem de entrada recebida desde a conexao (tempo=%s). "+
			"pong=%d sync_ping=%d comandos=%d p2p=%d — verificar permissao de SUBSCRIBE/"+
			"entrega de subject no servidor NATS (heartbeat de saida esta OK)", reason, age, pong, sync, cmd, p2p)
		return
	}
	r.logf("[DIAG][nats] %s: recebimento ativo (tempo=%s). pong=%d sync_ping=%d comandos=%d p2p=%d",
		reason, age, pong, sync, cmd, p2p)
}

// logDecommissionStateDiagnostic reporta se existe um descomissionamento pendente
// ou interrompido nesta máquina.
//
// Sem isto o operador via apenas "comandos=0" e não tinha como saber se o pedido
// de desinstalação chegou e falhou, ou se nunca chegou. A distinção é o que
// permite agir: o primeiro caso é falha local (uninstaller/elevação); o segundo
// é entrega (subject/permissão do NATS).
//
// Só registra quando o estado MUDA. O watchdog roda a cada 30s e um pedido preso
// pode durar dias: repetir a mesma linha a cada ciclo encheria o log de ruído e
// consumiria a retenção do logs.db sem acrescentar informação. A primeira
// observação sempre sai (o estado anterior começa vazio).
func (r *Runtime) logDecommissionStateDiagnostic() {
	if r.opts.DescribeDecommission == nil {
		return
	}

	state := strings.TrimSpace(r.opts.DescribeDecommission())

	r.decommissionStateMu.Lock()
	changed := state != r.decommissionStateLast
	r.decommissionStateLast = state
	r.decommissionStateMu.Unlock()

	if !changed || state == "" {
		return
	}
	r.logf("[DIAG][decommission] %s", state)
}

func (r *Runtime) emitSyncPing(ping SyncPing) {
	if strings.TrimSpace(ping.Resource) == "" {
		return
	}
	r.logf("sync ping recebido: resource=%s installationType=%s revision=%s eventId=%s", ping.Resource, ping.InstallationType, ping.Revision, ping.EventID)
	if r.opts.OnSyncPing != nil {
		r.opts.OnSyncPing(ping)
	}
}

func (r *Runtime) emitGlobalPong(pong GlobalPongMessage) {
	state := "null"
	if pong.ServerOverloaded != nil {
		if *pong.ServerOverloaded {
			state = "true"
		} else {
			state = "false"
		}
	}
	r.logf("global pong recebido: eventType=%s serverOverloaded=%s serverTimeUtc=%s", strings.TrimSpace(pong.EventType), state, strings.TrimSpace(pong.ServerTimeUTC))
	if r.opts.OnGlobalPong != nil {
		r.opts.OnGlobalPong(pong)
	}
}

// validateTransportSecurity enforces secure transport in non-local endpoints.
// A local dev override exists via DISCOVERY_ALLOW_INSECURE_TRANSPORT.
