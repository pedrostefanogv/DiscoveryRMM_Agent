package supportcall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
)

const (
	// APIPrefix é o prefixo REST das chamadas de suporte no backend. O proxy
	// IPC do companion valida caminhos relativos a este contrato.
	APIPrefix = "/api/v1/agent-auth/me/support-chat/calls"
	// DefaultHTTPTimeout é o timeout das requisições HTTP das chamadas. O
	// mesmo valor vale para o cliente direto e para o serviço do proxy IPC.
	DefaultHTTPTimeout = 20 * time.Second
	// MaxResponseBytes limita a leitura da resposta HTTP (2 MiB), tanto no
	// cliente direto quanto no proxy IPC.
	MaxResponseBytes = 2 << 20

	apiPrefix                 = APIPrefix
	defaultHeartbeatEvery     = 30 * time.Second
	defaultHTTPTimeout        = DefaultHTTPTimeout
	defaultShutdownLeave      = 2 * time.Second
	defaultCredentialMargin   = 2 * time.Minute
	defaultCredentialRetry    = 30 * time.Second
	defaultCredentialMinDelay = 5 * time.Second
	// O auth_callout reemite credenciais com teto de 10 min. O console usa o
	// mesmo teto ao agendar a renovação; não confiar em TTL maior que isso.
	maxCredentialWindow = 10 * time.Minute
)

// HTTPTransport é o transporte HTTP alternativo usado pelo companion: recebe
// o método e o caminho RELATIVO ao contrato (ex.: GET "/current" ou POST
// "/<callId>/heartbeat"), o corpo JSON já codificado (nil/[]byte vazio quando
// não há body) e devolve status HTTP + corpo JSON cru. O proxy IPC do App usa
// esta função para executar no SERVIÇO, com o token que só ele tem.
type HTTPTransport func(ctx context.Context, method, path string, body []byte) (status int, responseBody []byte, err error)

// Deps são as dependências injetadas pelo App e pelos testes.
type Deps struct {
	Config func() Config
	Emit   func(name string, data ...any)
	Logf   func(line string)

	HTTPClient *http.Client
	// HTTPTransport, quando não nil, substitui o HTTPClient: o doJSON não
	// resolve baseURL nem usa o AuthToken da UI — delega ao proxy do companheiro.
	HTTPTransport HTTPTransport
	// ConnectNATS é injetável; nil usa nats.Connect. Recebe as opções já
	// montadas com o JWT escopado como auth_token (como o console) — os testes
	// podem substituir apenas o dial.
	ConnectNATS func(url string, opts ...nats.Option) (*nats.Conn, error)
	Now         func() time.Time
	// HeartbeatInterval <= 0 desliga o loop automático (os testes usam valor
	// negativo); zero em produção usa 30 s, bem abaixo do lease de 120 s.
	HeartbeatInterval time.Duration
	// CredentialRefreshMargin é a antecedência do rejoin proativo antes do
	// vencimento do JWT NATS. 0 usa 120 s; negativo desliga. A renovação
	// incrementa a geração no servidor (novo join), como no console.
	CredentialRefreshMargin time.Duration
	// CredentialRefreshRetry é o intervalo entre tentativas após falha
	// transitória do rejoin. 0 usa 30 s; negativo desliga (usa 30 s).
	CredentialRefreshRetry time.Duration
	// CredentialRefreshMinDelay evita tempestade de rejoin com TTL curto.
	// 0 usa 5 s. Os testes injetam valores pequenos.
	CredentialRefreshMinDelay time.Duration
}

// Service mantém em memória a chamada atual e a conexão NATS efêmera do
// participante. Não persiste SDP, ICE, JWT, seed nem histórico de mídia.
type Service struct {
	deps            Deps
	httpClient      *http.Client
	httpTransport   HTTPTransport
	connectNATS     func(url string, opts ...nats.Option) (*nats.Conn, error)
	now             func() time.Time
	heartbeatEvery  time.Duration
	refreshMargin   time.Duration
	refreshRetry    time.Duration
	refreshMinDelay time.Duration

	opMu sync.Mutex   // serializa Current/Join/Heartbeat/Leave/End
	mu   sync.RWMutex // protege apenas o snapshot/estado

	call            *Call
	capabilities    *Capabilities
	joined          bool
	callID          string
	participantID   string
	role            string
	generation      int
	callVersion     int
	leaseExpiresAt  time.Time
	signal          *signalSession
	signalState     string
	signalConnected bool
	hbCancel        context.CancelFunc
	refreshCancel   context.CancelFunc
	lastErr         *CodedError
	closed          bool
	closeOnce       sync.Once
}

// New cria o serviço. Nada de rede é tocado até o primeiro método.
func New(deps Deps) *Service {
	client := deps.HTTPClient
	if client == nil {
		client = tlsutil.NewHTTPClient(defaultHTTPTimeout)
	}
	connect := deps.ConnectNATS
	if connect == nil {
		connect = nats.Connect
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	hb := deps.HeartbeatInterval
	if hb == 0 {
		hb = defaultHeartbeatEvery
	}
	margin := deps.CredentialRefreshMargin
	if margin == 0 {
		margin = defaultCredentialMargin
	}
	retry := deps.CredentialRefreshRetry
	if retry <= 0 {
		retry = defaultCredentialRetry
	}
	minDelay := deps.CredentialRefreshMinDelay
	if minDelay <= 0 {
		minDelay = defaultCredentialMinDelay
	}
	return &Service{
		deps: deps, httpClient: client, httpTransport: deps.HTTPTransport, connectNATS: connect, now: now, heartbeatEvery: hb,
		refreshMargin: margin, refreshRetry: retry, refreshMinDelay: minDelay,
		signalState: SignalDisconnected,
	}
}

func (s *Service) config() Config {
	if s.deps.Config == nil {
		return Config{}
	}
	return s.deps.Config()
}

func (s *Service) logf(format string, args ...any) {
	if s.deps.Logf != nil {
		s.deps.Logf(fmt.Sprintf(format, args...))
	}
}

func (s *Service) emit(name string, data ...any) {
	if s.deps.Emit != nil {
		s.deps.Emit(name, data...)
	}
}

func cloneCall(c *Call) *Call {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Participants = append([]Participant(nil), c.Participants...)
	return &cp
}

func cloneCapabilities(c *Capabilities) *Capabilities {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

func errorFields(err error) (string, string) {
	if err == nil {
		return "", ""
	}
	var codedErr *CodedError
	if errors.As(err, &codedErr) {
		return codedErr.Code, codedErr.Message
	}
	msg := strings.TrimSpace(err.Error())
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	return "error", msg
}

func (s *Service) stateLocked() State {
	st := State{
		HasCall: s.call != nil, Call: cloneCall(s.call), Capabilities: cloneCapabilities(s.capabilities), Joined: s.joined,
		ParticipantID: s.participantID, Role: s.role, Generation: s.generation,
		CallVersion: s.callVersion, LeaseExpiresAt: formatTime(s.leaseExpiresAt),
		SignalState: s.signalState, SignalConnected: s.signalConnected,
	}
	if st.SignalState == "" {
		st.SignalState = SignalDisconnected
	}
	if !s.leaseExpiresAt.IsZero() {
		st.LeaseExpiresAt = s.leaseExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	if s.lastErr != nil {
		st.LastErrorCode, st.LastErrorMessage = s.lastErr.Code, s.lastErr.Message
	}
	return st
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseLeaseTime(raw string) time.Time {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
	}
	if err != nil {
		return time.Time{}
	}
	return t
}

// State devolve o snapshot local sem tocar na rede.
func (s *Service) State() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stateLocked()
}

func (s *Service) emitState() { s.emit(EventState, s.State()) }

func (s *Service) recordErrorLocked(err error) {
	if err == nil {
		s.lastErr = nil
		return
	}
	code, msg := errorFields(err)
	s.lastErr = &CodedError{Code: code, Message: msg}
}

// APIBaseURL valida a configuração mínima e resolve a base HTTP da API. É a
// MESMA regra usada pelo doJSON direto (standalone) e pelo proxy IPC no serviço.
func APIBaseURL(cfg Config) (string, error) {
	if strings.TrimSpace(cfg.APIServer) == "" || strings.TrimSpace(cfg.AuthToken) == "" || strings.TrimSpace(cfg.AgentID) == "" {
		return "", coded("config_unavailable", "A configuração da API do agent está indisponível.")
	}
	scheme := strings.ToLower(strings.TrimSpace(cfg.APIScheme))
	if scheme != "http" && scheme != "https" {
		scheme = "https"
	}
	server := strings.TrimSpace(cfg.APIServer)
	server = strings.TrimPrefix(server, "https://")
	server = strings.TrimPrefix(server, "http://")
	server = strings.TrimRight(server, "/")
	return scheme + "://" + server, nil
}

func (s *Service) baseURL() (string, error) {
	return APIBaseURL(s.config())
}

func (s *Service) doJSON(ctx context.Context, method, path string, body any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.httpTransport != nil {
		// Companion: a UI tem a config REDIGIDA (sem token). O transporte IPC
		// executa a mesma requisição no SERVIÇO, que tem o token. Nada de
		// baseURL/auth aqui — e o proxy só aceita method/path do contrato.
		var payload []byte
		if body != nil {
			var err error
			payload, err = json.Marshal(body)
			if err != nil {
				return err
			}
		}
		status, raw, err := s.httpTransport(ctx, method, path, payload)
		if err != nil {
			var codedErr *CodedError
			if errors.As(err, &codedErr) && codedErr != nil {
				return codedErr
			}
			return coded("network_error", "Não foi possível falar com o servidor da chamada.")
		}
		return decodeSupportCallHTTPResponse(status, raw, out)
	}
	base, err := s.baseURL()
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+apiPrefix+path, reader)
	if err != nil {
		return coded("invalid_request", "Não foi possível montar a requisição da chamada.")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cfg := s.config()
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, strings.TrimSpace(cfg.AuthToken), strings.TrimSpace(cfg.AgentID)); err != nil {
		return coded("config_unavailable", "Não foi possível autenticar a requisição da chamada.")
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return coded("network_error", "Não foi possível falar com o servidor da chamada.")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return apiError(resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	limited := io.LimitReader(resp.Body, MaxResponseBytes)
	if err := json.NewDecoder(limited).Decode(out); err != nil {
		return coded("invalid_response", "O servidor devolveu uma resposta inválida para a chamada.")
	}
	return nil
}

// decodeSupportCallHTTPResponse decodifica a resposta (status+corpo) devolvida
// pelo proxy IPC exatamente como o cliente direto: erros HTTP 4xx/5xx passam
// por apiError (preservam code/stale_generation) e sucesso 2xx decodifica JSON.
func decodeSupportCallHTTPResponse(status int, raw []byte, out any) error {
	if len(raw) > MaxResponseBytes {
		raw = raw[:MaxResponseBytes]
	}
	if status < 200 || status >= 300 {
		return apiError(status, raw)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(out); err != nil {
		return coded("invalid_response", "O servidor devolveu uma resposta inválida para a chamada.")
	}
	return nil
}

type apiCurrent struct {
	HasCall      bool          `json:"hasCall"`
	Call         *Call         `json:"call"`
	Capabilities *Capabilities `json:"capabilities,omitempty"`
}

// Current consulta a chamada atual e reconcilia o estado local: se ela sumiu,
// encerrou ou não está mais ativa, a conexão NATS é fechada.
func (s *Service) Current(ctx context.Context) (State, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return State{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	var cur apiCurrent
	if err := s.doJSON(ctx, http.MethodGet, "/current", nil, &cur); err != nil {
		return State{}, err
	}

	s.mu.Lock()
	var drop bool
	// Capabilities vêm sempre de Current, inclusive quando não há chamada:
	// é o que permite ao botão Ligar do compositor aparecer/habilitar sozinho.
	s.capabilities = cloneCapabilities(cur.Capabilities)
	if cur.HasCall && cur.Call != nil {
		s.call = cur.Call
		drop = s.joined && (cur.Call.Status != "Active" || s.callID != cur.Call.ID)
	} else {
		s.call = nil
		drop = s.joined
	}
	s.mu.Unlock()
	if drop {
		s.detachSignal(nil)
	}
	s.emitState()
	return s.State(), nil
}

// Start inicia a chamada pelo lado da pessoa atendida (o Agent é o EndUser).
// O backend cria a chamada Active com o Host (Owner) ainda Invited; o
// controlador deve em seguida chamar Join, exatamente como no aceite.
// A resposta pode ser uma chamada já aberta (idempotência do /start).
func (s *Service) Start(ctx context.Context) (Call, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return Call{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	var call Call
	if err := s.doJSON(ctx, http.MethodPost, "/start", nil, &call); err != nil {
		return Call{}, err
	}
	s.mu.Lock()
	s.call = &call
	s.recordErrorLocked(nil)
	s.mu.Unlock()
	s.emitState()
	return call, nil
}

func (s *Service) Accept(ctx context.Context, callID string) (Call, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return Call{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	if strings.TrimSpace(callID) == "" {
		return Call{}, coded("invalid_call", "Chamada inválida.")
	}
	var call Call
	if err := s.doJSON(ctx, http.MethodPost, "/"+url.PathEscape(callID)+"/accept", nil, &call); err != nil {
		return Call{}, err
	}
	s.mu.Lock()
	s.call = &call
	s.recordErrorLocked(nil)
	s.mu.Unlock()
	s.emitState()
	return call, nil
}

func (s *Service) Decline(ctx context.Context, callID string) (Call, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return Call{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	if strings.TrimSpace(callID) == "" {
		return Call{}, coded("invalid_call", "Chamada inválida.")
	}
	var call Call
	if err := s.doJSON(ctx, http.MethodPost, "/"+url.PathEscape(callID)+"/decline", nil, &call); err != nil {
		return Call{}, err
	}
	s.mu.Lock()
	s.call = &call
	same := s.joined && s.callID == callID
	s.recordErrorLocked(nil)
	s.mu.Unlock()
	if same {
		s.detachSignal(nil)
	}
	s.emitState()
	return call, nil
}

// detachSignal encerra a conexão NATS e o heartbeat locais. Idempotente.
func (s *Service) detachSignal(err error) bool {
	s.mu.Lock()
	sess := s.signal
	cancel := s.hbCancel
	cancelRefresh := s.refreshCancel
	had := s.joined || sess != nil || cancel != nil || cancelRefresh != nil
	s.signal = nil
	s.hbCancel = nil
	s.refreshCancel = nil
	s.joined = false
	s.participantID = ""
	s.role = ""
	s.generation = 0
	s.callVersion = 0
	s.leaseExpiresAt = time.Time{}
	s.signalState = SignalDisconnected
	s.signalConnected = false
	s.callID = ""
	s.recordErrorLocked(err)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cancelRefresh != nil {
		cancelRefresh()
	}
	if sess != nil {
		sess.close()
	}
	return had
}

func validateJoinResult(callID string, join Join) error {
	// NkeySeed continua vindo no contrato, mas não é mais usado para autenticar
	// (o auth_callout descarta CONNECT.jwt); por isso não é requisito da ponte.
	if join.CallID == "" || join.CallID != callID || join.ParticipantID == "" || join.Generation <= 0 ||
		join.Signal.Jwt == "" || join.Signal.OutboundSubject == "" || join.Signal.InboundSubject == "" {
		return coded("invalid_response", "O join da chamada não devolveu os dados de sinalização esperados.")
	}
	return nil
}

// Join cria uma nova geração/lease, troca a credencial NATS e só então
// devolve o resultado ao frontend. A resposta contém JWT/seed — é o ÚNICO
// ponto em que esses segredos saem do serviço, e eles nunca são logados. O
// JWT vira auth_token da conexão; o seed não é usado pela ponte.
func (s *Service) Join(ctx context.Context, callID string) (Join, error) {
	return s.joinInternal(ctx, callID, false)
}

func (s *Service) joinInternal(ctx context.Context, callID string, isRefresh bool) (Join, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return Join{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	if strings.TrimSpace(callID) == "" {
		return Join{}, coded("invalid_call", "Chamada inválida.")
	}
	var join Join
	if err := s.doJSON(ctx, http.MethodPost, "/"+url.PathEscape(callID)+"/join", nil, &join); err != nil {
		return Join{}, err
	}
	if err := validateJoinResult(callID, join); err != nil {
		return Join{}, err
	}

	token := &signalToken{
		CallID: join.CallID, ParticipantID: join.ParticipantID, Generation: join.Generation,
		OutboundSubject: join.Signal.OutboundSubject, InboundSubject: join.Signal.InboundSubject,
		InboundPrefix: signalInboundPrefix(join.Signal.InboundSubject),
	}
	lease := parseLeaseTime(join.LeaseExpiresAt)

	if isRefresh {
		// Renovação proativa: abre a nova conexão NATS ANTES de derrubar a
		// anterior. Se falhar transitoriamente, mantém a sinalização atual
		// viva e não envia /leave, permitindo retry no credentialRefreshLoop.
		sess, err := s.openSignal(ctx, join, token)
		if err != nil {
			return Join{}, err
		}
		s.mu.Lock()
		if s.closed || !s.joined || s.callID != callID {
			s.mu.Unlock()
			sess.close()
			return Join{}, coded("not_joined", "Este agent não está inscrito na chamada.")
		}
		oldSess := s.signal
		oldHbCancel := s.hbCancel
		oldRefreshCancel := s.refreshCancel
		s.call = &join.Call
		s.joined = true
		s.callID = join.CallID
		s.participantID = join.ParticipantID
		s.role = join.Role
		s.generation = join.Generation
		s.callVersion = join.CallVersion
		s.leaseExpiresAt = lease
		s.signal = sess
		s.signalState = SignalSubscribed
		s.signalConnected = true
		s.hbCancel = nil
		s.refreshCancel = nil
		s.lastErr = nil
		s.mu.Unlock()
		if oldHbCancel != nil {
			oldHbCancel()
		}
		if oldRefreshCancel != nil {
			oldRefreshCancel()
		}
		if oldSess != nil {
			oldSess.close()
		}
		s.startHeartbeat(join.CallID, join.Generation)
		s.startCredentialRefresh(join.CallID, join.Generation, join.Signal.ExpiresAtUtc)
		s.emitState()
		s.logf("[supportcall] refresh join call=%s generation=%d role=%s", join.CallID, join.Generation, join.Role)
		return join, nil
	}

	// A API já incrementou a geração e invalidou a credencial NATS anterior.
	// Fechar a conexão antiga aqui também impede que mensagens atrasadas da
	// geração antiga cheguem ao WebView como se fossem da nova.
	s.detachSignal(nil)
	s.mu.Lock()
	s.call = &join.Call
	s.joined = true
	s.callID = join.CallID
	s.participantID = join.ParticipantID
	s.role = join.Role
	s.generation = join.Generation
	s.callVersion = join.CallVersion
	s.leaseExpiresAt = lease
	s.signalState = SignalConnecting
	s.signalConnected = false
	s.lastErr = nil
	s.mu.Unlock()
	s.emitState()

	sess, err := s.openSignal(ctx, join, token)
	if err != nil {
		s.mu.Lock()
		// Nada mudou de geração desde o join (opMu está retido).
		s.signal = nil
		s.joined = false
		s.callID = ""
		s.participantID = ""
		s.role = ""
		s.generation = 0
		s.callVersion = 0
		s.leaseExpiresAt = time.Time{}
		s.signalState = SignalDisconnected
		s.signalConnected = false
		s.recordErrorLocked(err)
		s.mu.Unlock()
		s.emitState()
		// O lease já existe no servidor; tentar devolvê-lo para não deixar
		// um participante fantasma por até 120 s. Falha aqui é best-effort.
		leaveCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownLeave)
		var ignored Call
		_ = s.doJSON(leaveCtx, http.MethodPost, "/"+url.PathEscape(callID)+"/leave", nil, &ignored)
		cancel()
		return Join{}, err
	}

	s.mu.Lock()
	s.signal = sess
	s.signalState = SignalSubscribed
	s.signalConnected = true
	s.mu.Unlock()
	s.startHeartbeat(join.CallID, join.Generation)
	s.startCredentialRefresh(join.CallID, join.Generation, join.Signal.ExpiresAtUtc)
	s.emitState()
	s.logf("[supportcall] join call=%s generation=%d role=%s", join.CallID, join.Generation, join.Role)
	return join, nil
}

func (s *Service) startHeartbeat(callID string, generation int) {
	if s.heartbeatEvery <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.hbCancel = cancel
	s.mu.Unlock()
	interval := s.heartbeatEvery
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				hbCtx, hbCancel := context.WithTimeout(context.Background(), defaultHTTPTimeout)
				_, err := s.Heartbeat(hbCtx, callID, generation)
				hbCancel()
				if err == nil {
					continue
				}
				if isTerminalLeaseError(err) {
					return
				}
				// Falha transitória: só desiste quando o último lease conhecido venceu.
				s.mu.Lock()
				stillCurrent := s.joined && s.callID == callID && s.generation == generation
				deadline := s.leaseExpiresAt
				s.mu.Unlock()
				if stillCurrent && !deadline.IsZero() && s.now().After(deadline) {
					s.failLease(callID, generation, coded("lease_expired", "O lease da chamada expirou; entre novamente."))
					return
				}
			}
		}
	}()
}

// credentialRefreshDelay espelha a política do console: renova antes do
// vencimento com margem, mas nunca espera além do vencimento quando o TTL é
// curto (75% do restante). Retorna -1 quando a renovação está desligada.
func credentialRefreshDelay(now time.Time, expiresRaw string, margin time.Duration) time.Duration {
	if margin < 0 {
		return -1
	}
	expires, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(expiresRaw))
	if err != nil {
		expires, err = time.Parse(time.RFC3339, strings.TrimSpace(expiresRaw))
	}
	if err != nil {
		expires = now.Add(maxCredentialWindow)
	}
	if cap := now.Add(maxCredentialWindow); expires.After(cap) {
		expires = cap
	}
	remaining := expires.Sub(now)
	if remaining <= 0 {
		return 0
	}
	if remaining > margin {
		if d := remaining - margin; d > 0 {
			return d
		}
	}
	// TTL curto: 75% do restante. O piso é aplicado pelo chamador.
	return remaining * 3 / 4
}

func (s *Service) startCredentialRefresh(callID string, generation int, expiresRaw string) {
	if s.refreshMargin < 0 {
		return
	}
	delay := credentialRefreshDelay(s.now(), expiresRaw, s.refreshMargin)
	if delay < s.refreshMinDelay {
		delay = s.refreshMinDelay
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.refreshCancel = cancel
	s.mu.Unlock()
	go s.credentialRefreshLoop(ctx, callID, generation, delay)
}

// credentialRefreshLoop chama um novo join antes do JWT vencer. O join
// incrementa geração/lease e abre outra conexão NATS com o novo auth_token;
// a malha WebRTC não é recriada por esta camada. Em erro transitório mantém
// a conexão antiga e tenta de novo; em erro terminal derruba a sinalização.
func (s *Service) credentialRefreshLoop(ctx context.Context, callID string, generation int, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if ctx.Err() != nil || s.isClosed() {
			return
		}
		_, err := s.joinInternal(ctx, callID, true)
		if err == nil {
			return // o Join vitorioso agendou a próxima renovação
		}
		if ctx.Err() != nil {
			return
		}
		if isTerminalLeaseError(err) {
			s.failLease(callID, generation, err)
			return
		}
		s.mu.Lock()
		still := s.joined && s.callID == callID && s.generation == generation
		s.mu.Unlock()
		if !still {
			return // o join pode ter invalidado a geração antes de falhar
		}
		timer.Reset(s.refreshRetry)
	}
}

func (s *Service) isClosed() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

// Heartbeat renova o lease. Geração antiga nunca chama a API; erro terminal
// (stale_generation/lease_expired/call_ended/etc.) fecha a sinalização local
// e publica o estado para o controlador WebRTC encerrar a mídia.
func (s *Service) Heartbeat(ctx context.Context, callID string, generation int) (Lease, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return Lease{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	s.mu.Lock()
	joined := s.joined
	current := joined && s.callID == callID && s.generation == generation
	s.mu.Unlock()
	if !current {
		if joined {
			return Lease{}, coded("stale_generation", "Esta sessão da chamada foi substituída por outra mais recente.")
		}
		return Lease{}, coded("not_joined", "Este agent não está inscrito na chamada.")
	}
	var lease Lease
	err := s.doJSON(ctx, http.MethodPost, "/"+url.PathEscape(callID)+"/heartbeat", map[string]any{"generation": generation}, &lease)
	if err != nil {
		if isTerminalLeaseError(err) {
			s.failLease(callID, generation, err)
		}
		return Lease{}, err
	}
	s.mu.Lock()
	if s.joined && s.callID == callID && s.generation == generation {
		s.leaseExpiresAt = parseLeaseTime(lease.LeaseExpiresAt)
		s.callVersion = lease.CallVersion
		if s.call != nil {
			s.call.Version = lease.CallVersion
		}
		s.recordErrorLocked(nil)
	}
	s.mu.Unlock()
	s.emitState()
	return lease, nil
}

func (s *Service) failLease(callID string, generation int, err error) {
	s.mu.Lock()
	if !s.joined || s.callID != callID || s.generation != generation {
		s.mu.Unlock()
		return
	}
	sess := s.signal
	cancel := s.hbCancel
	cancelRefresh := s.refreshCancel
	s.signal = nil
	s.hbCancel = nil
	s.refreshCancel = nil
	s.joined = false
	s.participantID = ""
	s.role = ""
	s.generation = 0
	s.callVersion = 0
	s.leaseExpiresAt = time.Time{}
	s.callID = ""
	s.signalState = SignalDisconnected
	s.signalConnected = false
	s.recordErrorLocked(err)
	state := s.stateLocked()
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cancelRefresh != nil {
		cancelRefresh()
	}
	if sess != nil {
		sess.close()
	}
	s.emit(EventState, state)
}

// finish chama leave/end. Depois de uma tentativa explícita de sair, a
// sinalização local é sempre fechada (mesmo se a rede falhar): o servidor
// expira o lease e a mídia local não fica vazando.
func (s *Service) finish(ctx context.Context, callID, action string) (Call, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed {
		return Call{}, coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	if strings.TrimSpace(callID) == "" {
		return Call{}, coded("invalid_call", "Chamada inválida.")
	}
	var call Call
	err := s.doJSON(ctx, http.MethodPost, "/"+url.PathEscape(callID)+"/"+action, nil, &call)
	s.mu.Lock()
	if call.ID != "" {
		s.call = &call
	}
	same := s.joined && s.callID == callID
	s.recordErrorLocked(err)
	s.mu.Unlock()
	if same {
		s.detachSignal(err)
	} // detachSignal preserva o erro recebido
	s.emitState()
	return call, err
}

func (s *Service) Leave(ctx context.Context, callID string) (Call, error) {
	return s.finish(ctx, callID, "leave")
}

func (s *Service) End(ctx context.Context, callID string) (Call, error) {
	return s.finish(ctx, callID, "end")
}

// PublishSignal publica no único subject que a credencial NATS deste
// participante permite. O payload é JSON pequeno e opaco para a ponte; a
// geração da chamada é conferida localmente e a credencial expirada/geração
// substituída não tem mais conexão viva. Não adquire opMu para não ficar
// bloqueada por requisições HTTP lentas (Current/Heartbeat/Join).
func (s *Service) PublishSignal(callID string, generation int, payloadJSON string) error {
	if err := validateSignalPayload([]byte(payloadJSON)); err != nil {
		return err
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return coded("closed", "A ponte de chamadas já foi encerrada.")
	}
	if !s.joined || s.signal == nil || s.callID != callID {
		s.mu.RUnlock()
		return coded("not_joined", "Este agent não está inscrito na chamada.")
	}
	if s.generation != generation {
		s.mu.RUnlock()
		return coded("stale_generation", "Esta sessão da chamada foi substituída por outra mais recente.")
	}
	if !s.signalConnected {
		s.mu.RUnlock()
		return coded("signal_disconnected", "A sinalização NATS não está conectada.")
	}
	sess := s.signal
	outbound := sess.token.OutboundSubject
	s.mu.RUnlock()
	if err := sess.nc.Publish(outbound, []byte(payloadJSON)); err != nil {
		return coded("signal_publish_failed", "Não foi possível publicar a mensagem de sinalização.")
	}
	return nil
}

// Shutdown encerra a ponte (uso no shutdown/logout do companion). Idempotente.
func (s *Service) Shutdown() {
	s.closeOnce.Do(func() {
		s.opMu.Lock()
		defer s.opMu.Unlock()
		s.mu.Lock()
		s.closed = true
		callID := s.callID
		joined := s.joined
		s.mu.Unlock()
		s.detachSignal(nil)
		if joined && callID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), defaultShutdownLeave)
			var ignored Call
			_ = s.doJSON(ctx, http.MethodPost, "/"+url.PathEscape(callID)+"/leave", nil, &ignored)
			cancel()
		}
		s.emitState()
	})
}

// Close é alias de Shutdown para consumidores que preferem a nomenclatura de recurso.
func (s *Service) Close() { s.Shutdown() }
