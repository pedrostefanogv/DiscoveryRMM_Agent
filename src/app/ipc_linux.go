//go:build linux

package app

// IPC serviço ↔ UI desktop via Unix Domain Socket (Linux).
//
// Contrato: JSON lines (uma mensagem JSON por linha, delimitada por \n)
// sobre /run/discovery-rmm/agent.sock (mesmo protocolo v2 de ipc_windows.go /
// ipc_rpc.go).
//
// Segurança (decisão A3 / SO_PEERCRED):
//   - /run/discovery-rmm é criado pelo systemd com RuntimeDirectoryMode=0755;
//   - o socket é criado com permissão 0666 para que usuários de desktop (UID
//     != 0) consigam conectar ao daemon root;
//   - o servidor autentica o UID/PID do chamador via syscall.GetsockoptUcred
//     (SO_PEERCRED) antes de despachar qualquer mensagem;
//   - usuários não-root (ucred.Uid != 0) passam por allowlist estrita:
//     apenas métodos de leitura/usuário (hello, status, branding,
//     notifications, supportchat:*, criação/interação de chamados e consultas
//     de suporte/knowledge). Qualquer operação administrativa/mutante fora da
//     allowlist exige ucred.Uid == 0 e retorna erro ipc_unauthorized.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"discovery/app/core/buildinfo"
)

// IPCSocketPath é o caminho padrão do Unix Domain Socket do daemon Linux.
const IPCSocketPath = "/run/discovery-rmm/agent.sock"

// IPCProtocolVersion é a versão do contrato JSON-lines (hello / hello_ack).
const IPCProtocolVersion = 2

// IPCRequestTimeout é o fallback de espera por resposta quando o contexto do
// chamador não define deadline.
const IPCRequestTimeout = 30 * time.Second

const (
	ipcServerIdleSweepInterval = 15 * time.Second
	ipcServerIdleTimeout       = 60 * time.Second
	ipcClientReadIdleTimeout   = 45 * time.Second
	ipcRxWatchdogInterval      = 10 * time.Second
	ipcRxWatchdogTimeout       = 30 * time.Second
)

var errIPCAdminConnClosed = errors.New("canal admin encerrado antes da resposta")

// IPCMessageType identifica a mensagem do contrato IPC.
type IPCMessageType string

const (
	IPCMsgHello               IPCMessageType = "hello"
	IPCMsgHelloAck            IPCMessageType = "hello_ack"
	IPCMsgStatus              IPCMessageType = "status"
	IPCMsgEvent               IPCMessageType = "event"
	IPCMsgNotificationRespond IPCMessageType = "notification:respond"
	IPCMsgCommandResult       IPCMessageType = "command_result"
	IPCMsgRemoteSession       IPCMessageType = "remote_session"
	IPCMsgRequest             IPCMessageType = "request"
	IPCMsgResponse            IPCMessageType = "response"
	IPCMsgDiagnosticStacks    IPCMessageType = "diagnostic:stacks"
)

// IPCMessage é o envelope do contrato JSON-lines.
type IPCMessage struct {
	Type          IPCMessageType `json:"type"`
	Payload       map[string]any `json:"payload,omitempty"`
	CorrelationID string         `json:"cid,omitempty"`
	Timestamp     int64          `json:"ts,omitempty"`
}

// NewIPCMessage cria um envelope com timestamp atual.
func NewIPCMessage(t IPCMessageType, payload map[string]any) IPCMessage {
	return IPCMessage{Type: t, Payload: payload, Timestamp: time.Now().UnixMilli()}
}

// EncodeIPCMessage serializa uma mensagem como JSON line (com \n final).
func EncodeIPCMessage(msg IPCMessage) []byte {
	b, err := json.Marshal(msg)
	if err != nil {
		return nil
	}
	return append(b, '\n')
}

// DecodeIPCMessage lê uma linha JSON do reader.
func DecodeIPCMessage(r *bufio.Reader) (IPCMessage, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return IPCMessage{}, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return IPCMessage{}, fmt.Errorf("linha vazia")
	}
	var msg IPCMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return IPCMessage{}, fmt.Errorf("json inválido: %w", err)
	}
	return msg, nil
}

// ── Allowlist estrita para chamadores não-root (UID != 0) ──────────────────

var linuxUserAllowedExactMethods = map[string]struct{}{
	// Leituras básicas / status / branding / inventário / logs
	"status:pending_counts":  {},
	"branding:get":           {},
	"config:get":             {},
	"debug:get":              {},
	"debug:realtime_status":  {},
	"inventory:snapshot":     {},
	"memory:list":            {},
	"logs:tail":              {},
	"automation:state":       {},
	"sensors:debug_snapshot": {},
	"p2p:peers":              {},
	"p2p:debug_status":       {},
	"p2p:ztc_stats":          {},
	"diag:runtime":           {},
	"files:list":             {},
	"files:download_url":     {},
	"portal:getpolicy":       {},
	// Base de conhecimento (somente leitura)
	"knowledge:list":     {},
	"knowledge:articles": {},
	"knowledge:article":  {},
	"knowledge:pages":    {},
	"knowledge:image":    {},
	"knowledge:refresh":  {},
	// Portal SSO / AD
	"portal:ssostart":    {},
	"portal:ssoexchange": {},
	"portal:ssorefresh":  {},
	"portal:ssologout":   {},
	"portal:adassert":    {},
	// Chamada de suporte
	"supportcall:request": {},
	// Suporte / chamados (leitura + criação/interação do usuário)
	"support:agent_info":                  {},
	"support:agent_info_json":             {},
	"support:tickets":                     {},
	"support:ticket":                      {},
	"support:ticket_fields":               {},
	"support:ticket_answers":              {},
	"support:comments":                    {},
	"support:options":                     {},
	"support:department_fields":           {},
	"support:department_form_schema":      {},
	"support:workflow_states":             {},
	"support:templates":                   {},
	"support:create":                      {},
	"support:ticket_attachment_upload":    {},
	"support:ticket_attachment_download":  {},
	"support:ticket_attachment_settings":  {},
	"support:comment_attachment_upload":   {},
	"support:comment_attachment_download": {},
	"support:comment_attachment_settings": {},
	"support:ticket_attachments_all":      {},
	"support:machine_diagnostic":          {},
	"support:comment_add":                 {},
	"support:comment_add_legacy":          {},
	"support:close":                       {},
	"support:reopen":                      {},
	"support:rate":                        {},
}

// isLinuxUserAllowedMethod informa se um método RPC pode ser chamado por um
// processo não-root (ucred.Uid != 0). Qualquer operação administrativa/mutante
// fora desta allowlist exige UID 0.
func isLinuxUserAllowedMethod(method string, payload map[string]any) bool {
	m := strings.ToLower(strings.TrimSpace(method))
	if m == "" {
		return false
	}
	if _, ok := linuxUserAllowedExactMethods[m]; ok {
		return true
	}
	// store:catalog é permitido apenas para leitura (force != true).
	if m == "store:catalog" {
		if force, ok := payload["force"].(bool); ok && force {
			return false
		}
		return true
	}
	// Prefixos explícitos de usuário: notificações e chat de suporte/IA.
	if strings.HasPrefix(m, "supportchat:") ||
		strings.HasPrefix(m, "chat:") ||
		strings.HasPrefix(m, "notifications:") ||
		strings.HasPrefix(m, "notification:") ||
		strings.HasPrefix(m, "status:") ||
		strings.HasPrefix(m, "branding:") {
		return true
	}
	return false
}

// isLinuxPeerAllowedMessage verifica se uma mensagem de nível superior é
// permitida para o UID autenticado via SO_PEERCRED.
func isLinuxPeerAllowedMessage(uid uint32, msg IPCMessage) bool {
	if uid == 0 {
		return true
	}
	switch msg.Type {
	case IPCMsgHello, IPCMsgStatus, IPCMsgNotificationRespond:
		return true
	case IPCMsgRequest:
		method, _ := msg.Payload["method"].(string)
		return isLinuxUserAllowedMethod(method, msg.Payload)
	default:
		// remote_session, command_result e quaisquer outros tipos exigem root.
		return false
	}
}

// ── Peer credentials (SO_PEERCRED) ─────────────────────────────────────────

// ipcPeerCredValidator é substituível em testes.
var ipcPeerCredValidator = ipcValidateUnixPeerCred

func ipcValidateUnixPeerCred(conn net.Conn) (ipcAuthIdentity, error) {
	var id ipcAuthIdentity
	if conn == nil {
		return id, fmt.Errorf("conexão nil")
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return id, fmt.Errorf("conexão não é UnixConn")
	}
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		return id, fmt.Errorf("SyscallConn: %w", err)
	}
	var cred *syscall.Ucred
	var credErr error
	ctrlErr := rawConn.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if ctrlErr != nil {
		return id, fmt.Errorf("Control: %w", ctrlErr)
	}
	if credErr != nil {
		return id, fmt.Errorf("GetsockoptUcred(SO_PEERCRED): %w", credErr)
	}
	if cred == nil {
		return id, fmt.Errorf("SO_PEERCRED vazio")
	}
	uid := cred.Uid
	id = ipcAuthIdentity{
		SID:       fmt.Sprintf("uid:%d", uid),
		PID:       uint32(cred.Pid),
		SessionID: uid,
		System:    uid == 0,
		Valid:     true,
		UIImage:   true,
	}
	return id, nil
}

// ── Servidor (lado do daemon systemd) ──────────────────────────────────────

type ipcClientConn struct {
	reader       *bufio.Reader
	writeMu      sync.Mutex
	lastActivity atomic.Int64
	inFlight     atomic.Int64
	connKey      string
	identity     ipcAuthIdentity
	identityOK   bool
	limiter      *ipcRequestLimiter
	helloLimiter *ipcRequestLimiter
	dedup        *ipcDedupCache
}

func (c *ipcClientConn) touch() {
	c.lastActivity.Store(time.Now().UnixMilli())
}

func (c *ipcClientConn) idleFor(now time.Time) time.Duration {
	last := c.lastActivity.Load()
	if last == 0 {
		return 0
	}
	return now.Sub(time.UnixMilli(last))
}

func (c *ipcClientConn) writeTo(conn net.Conn, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := conn.Write(data)
	return err
}

// IPCServer escuta o Unix Domain Socket do daemon e distribui eventos para os
// clientes UI desktop conectados.
type IPCServer struct {
	socketPath string
	listener   net.Listener
	mu         sync.Mutex
	conns      map[net.Conn]*ipcClientConn
	closed     atomic.Bool

	OnMessage func(conn net.Conn, msg IPCMessage)
}

// StartIPCServer inicia o servidor IPC Unix Domain Socket em IPCSocketPath.
func StartIPCServer(onMessage func(net.Conn, IPCMessage)) *IPCServer {
	s, err := startIPCServerAt(IPCSocketPath, onMessage)
	if err != nil {
		log.Printf("[ipc] falha ao iniciar servidor Unix socket em %s: %v", IPCSocketPath, err)
		return nil
	}
	return s
}

func startIPCServerAt(socketPath string, onMessage func(net.Conn, IPCMessage)) (*IPCServer, error) {
	dir := filepath.Dir(socketPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", dir, err)
	}
	// Remove socket residual de execução anterior.
	if err := os.Remove(socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove stale socket %s: %w", socketPath, err)
	}
	l, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen unix %s: %w", socketPath, err)
	}
	// Socket 0666 dentro de diretório 0755; controle de acesso real via SO_PEERCRED.
	if err := os.Chmod(socketPath, 0o666); err != nil {
		_ = l.Close()
		_ = os.Remove(socketPath)
		return nil, fmt.Errorf("chmod 0666 %s: %w", socketPath, err)
	}

	s := &IPCServer{
		socketPath: socketPath,
		listener:   l,
		conns:      make(map[net.Conn]*ipcClientConn),
		OnMessage:  onMessage,
	}
	go s.acceptLoop()
	go s.idleSweepLoop()
	log.Printf("[ipc] servidor Unix socket ativo em %s (mode 0666, auth SO_PEERCRED)", socketPath)
	return s, nil
}

func (s *IPCServer) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if s.closed.Load() {
				return
			}
			log.Printf("[ipc] accept falhou: %v", err)
			time.Sleep(time.Second)
			continue
		}
		if s.ClientCount() >= ipcMaxConnections {
			log.Printf("[ipc] recusando conexão: limite global de %d conexões atingido", ipcMaxConnections)
			_ = conn.Close()
			continue
		}
		go s.handleConn(conn)
	}
}

func (s *IPCServer) idleSweepLoop() {
	ticker := time.NewTicker(ipcServerIdleSweepInterval)
	defer ticker.Stop()
	for range ticker.C {
		if s.closed.Load() {
			return
		}
		s.sweepIdleConns(time.Now())
	}
}

func (s *IPCServer) sweepIdleConns(now time.Time) int {
	s.mu.Lock()
	var idle []net.Conn
	for conn, client := range s.conns {
		if client.inFlight.Load() > 0 {
			continue
		}
		if client.idleFor(now) > ipcServerIdleTimeout {
			idle = append(idle, conn)
		}
	}
	for _, conn := range idle {
		delete(s.conns, conn)
	}
	s.mu.Unlock()

	for _, conn := range idle {
		log.Printf("[ipc] cliente UI ocioso há %s — desconectando", ipcServerIdleTimeout)
		_ = conn.Close()
	}
	return len(idle)
}

func (s *IPCServer) handleConn(conn net.Conn) {
	id, err := ipcPeerCredValidator(conn)
	if err != nil || !id.Valid {
		ipcAuthStats.CallerValidationFail.Add(1)
		log.Printf("[ipc] recusando conexão sem SO_PEERCRED válido: %v", err)
		_ = conn.Close()
		return
	}

	client := &ipcClientConn{
		reader:       bufio.NewReader(conn),
		connKey:      fmt.Sprintf("unix-%d-%d", id.PID, time.Now().UnixNano()),
		identity:     id,
		identityOK:   true,
		limiter:      newIPCRequestLimiter(),
		helloLimiter: newIPCHelloLimiter(),
		dedup:        newIPCDedupCache(),
	}
	client.touch()

	s.mu.Lock()
	if len(s.conns) >= ipcMaxConnections {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	s.conns[conn] = client
	s.mu.Unlock()

	log.Printf("[ipc] cliente conectado: %s", id.String())

	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
		log.Printf("[ipc] cliente desconectado: %s", id.String())
	}()

	for {
		if s.closed.Load() {
			return
		}
		msg, err := DecodeIPCMessage(client.reader)
		if err != nil {
			return
		}
		client.touch()

		if msg.Type == IPCMsgHello {
			release, helloErr := client.helloLimiter.begin()
			if helloErr != nil {
				ipcAuthStats.HelloRateLimited.Add(1)
				return
			}
			release()
			s.sendHelloAck(client, conn)
			continue
		}

		release, limitErr := client.limiter.begin()
		if limitErr != nil {
			code := "ipc_rate_limited"
			if limitErr == errIPCInFlight {
				ipcAuthStats.InFlightLimited.Add(1)
				code = "ipc_inflight_limit"
			} else {
				ipcAuthStats.RateLimited.Add(1)
			}
			s.respondIPCError(client, conn, msg.CorrelationID, code, limitErr.Error())
			continue
		}

		if !isLinuxPeerAllowedMessage(client.identity.SessionID, msg) {
			ipcAuthStats.Unauthorized.Add(1)
			method, _ := msg.Payload["method"].(string)
			logIPCStructured("unauthorized_unix_peer", fmt.Sprintf("type=%s method=%q %s", msg.Type, method, client.identity.String()))
			if msg.Type == IPCMsgRequest {
				s.respondIPCError(client, conn, msg.CorrelationID, "ipc_unauthorized", "unauthorized")
			}
			release()
			continue
		}

		if msg.Type == IPCMsgRequest {
			if cached, duplicate := client.dedup.begin(msg.CorrelationID); duplicate {
				ipcAuthStats.DuplicateCID.Add(1)
				if cached != nil {
					reply := NewIPCMessage(IPCMsgResponse, cached)
					reply.CorrelationID = msg.CorrelationID
					_ = client.writeTo(conn, EncodeIPCMessage(reply))
				}
				release()
				continue
			}
		}

		if s.OnMessage == nil {
			release()
			continue
		}

		if msg.Type == IPCMsgRequest {
			go func() {
				defer release()
				s.OnMessage(conn, msg)
			}()
		} else {
			s.OnMessage(conn, msg)
			release()
		}
	}
}

func (s *IPCServer) sendHelloAck(client *ipcClientConn, conn net.Conn) {
	payload := map[string]any{
		"service":   "DiscoveryAgent",
		"protocol":  IPCProtocolVersion,
		"version":   buildinfo.Version,
		"sessionId": client.identity.SessionID,
		"uid":       client.identity.SessionID,
		"sid":       client.identity.SID,
	}
	if err := client.writeTo(conn, EncodeIPCMessage(NewIPCMessage(IPCMsgHelloAck, payload))); err != nil {
		log.Printf("[ipc] falha ao responder hello_ack: %v", err)
	}
}

func (s *IPCServer) respondIPCError(client *ipcClientConn, conn net.Conn, cid, code, message string) {
	if client == nil || conn == nil {
		return
	}
	reply := NewIPCMessage(IPCMsgResponse, map[string]any{
		"ok":    false,
		"error": message,
		"code":  code,
	})
	reply.CorrelationID = cid
	if err := client.writeTo(conn, EncodeIPCMessage(reply)); err != nil {
		log.Printf("[ipc] falha ao responder erro IPC: %v", err)
	}
}

// clientFor devolve o estado da conexão (nil-safe).
func (s *IPCServer) clientFor(conn net.Conn) *ipcClientConn {
	if s == nil || conn == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[conn]
}

// authorizeRPC revalida as credenciais SO_PEERCRED e a allowlist antes de
// despachar o RPC. Para métodos permitidos (ou UID 0), anexa ipcRequestAuth ao
// contexto para satisfazer o gate de handleIPCRequest.
func (s *IPCServer) authorizeRPC(conn net.Conn, msg IPCMessage) (context.Context, error) {
	ctx := context.Background()
	method, _ := msg.Payload["method"].(string)
	client := s.clientFor(conn)
	if client == nil || !client.identityOK {
		if ipcRequestRequiresAdmin(method, msg.Payload) {
			return ctx, errIPCTokenMissing
		}
		return ctx, nil
	}
	uid := client.identity.SessionID
	if uid != 0 && !isLinuxUserAllowedMethod(method, msg.Payload) {
		return ctx, errIPCTokenMissing
	}
	return withIPCAuth(ctx, ipcRequestAuth{
		ConnKey:   client.connKey,
		SID:       client.identity.SID,
		PID:       client.identity.PID,
		SessionID: uid,
		Admin:     uid == 0,
	}), nil
}

func (s *IPCServer) recordRequestResult(conn net.Conn, cid string, response map[string]any) {
	if client := s.clientFor(conn); client != nil && client.dedup != nil {
		client.dedup.finish(cid, response)
	}
}

func (s *IPCServer) authorizeRemoteSessionMessage(conn net.Conn, payload map[string]any) error {
	client := s.clientFor(conn)
	if client == nil || !client.identityOK {
		return errIPCTokenMissing
	}
	if client.identity.SessionID != 0 {
		return errIPCWrongChannel
	}
	return ipcRemoteSessionAllowed(client.identity, true, true, payload)
}

func (s *IPCServer) authorizeNotificationRespond(conn net.Conn, payload map[string]any) bool {
	client := s.clientFor(conn)
	if client == nil || !client.identityOK {
		return false
	}
	notificationID, _ := payload["notificationId"].(string)
	return ipcNotificationTargetAllows(notificationID, client.identity)
}

var ipcActiveSessionProvider = func() ipcAuthIdentity { return ipcAuthIdentity{} }

func (s *IPCServer) currentNotificationTarget() (ipcAuthIdentity, bool) {
	if id := ipcActiveSessionProvider(); id.Valid {
		return id, true
	}
	if s == nil {
		return ipcAuthIdentity{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, client := range s.conns {
		if client.identityOK {
			return client.identity, true
		}
	}
	return ipcAuthIdentity{}, false
}

// Broadcast envia uma mensagem para todos os clientes UI conectados.
func (s *IPCServer) Broadcast(msg IPCMessage) {
	if s == nil {
		return
	}
	data := EncodeIPCMessage(msg)
	if data == nil {
		return
	}
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	clients := make([]*ipcClientConn, 0, len(s.conns))
	for conn, client := range s.conns {
		conns = append(conns, conn)
		clients = append(clients, client)
	}
	s.mu.Unlock()

	var failed []net.Conn
	for i, conn := range conns {
		if err := clients[i].writeTo(conn, data); err != nil {
			log.Printf("[ipc] broadcast falhou (removendo): %v", err)
			failed = append(failed, conn)
		}
	}
	if len(failed) > 0 {
		s.mu.Lock()
		for _, conn := range failed {
			delete(s.conns, conn)
		}
		s.mu.Unlock()
		for _, conn := range failed {
			go conn.Close()
		}
	}
}

// SendToSession envia uma mensagem somente às conexões autenticadas cujo UID
// corresponde a sessionID.
func (s *IPCServer) SendToSession(sessionID uint32, msg IPCMessage) int {
	if s == nil {
		return 0
	}
	data := EncodeIPCMessage(msg)
	if data == nil {
		return 0
	}
	s.mu.Lock()
	var conns []net.Conn
	var clients []*ipcClientConn
	for conn, client := range s.conns {
		if !client.identityOK || client.identity.SessionID != sessionID {
			continue
		}
		conns = append(conns, conn)
		clients = append(clients, client)
	}
	s.mu.Unlock()

	sent := 0
	var failed []net.Conn
	for i, conn := range conns {
		if err := clients[i].writeTo(conn, data); err != nil {
			failed = append(failed, conn)
			continue
		}
		sent++
	}
	if len(failed) > 0 {
		s.mu.Lock()
		for _, conn := range failed {
			delete(s.conns, conn)
		}
		s.mu.Unlock()
		for _, conn := range failed {
			go conn.Close()
		}
	}
	return sent
}

// RespondTo envia uma mensagem diretamente ao cliente de origem.
func (s *IPCServer) RespondTo(conn net.Conn, msg IPCMessage) {
	if conn == nil {
		return
	}
	data := EncodeIPCMessage(msg)
	if data == nil {
		return
	}
	s.mu.Lock()
	client, ok := s.conns[conn]
	s.mu.Unlock()
	if !ok {
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_, _ = conn.Write(data)
		return
	}
	if err := client.writeTo(conn, data); err != nil {
		log.Printf("[ipc] reply falhou: %v", err)
	}
}

// ClientCount retorna quantos clientes estão conectados ao socket.
func (s *IPCServer) ClientCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// UIAuthenticatedCount retorna quantos processos UI autenticados estão
// conectados ao daemon.
func (s *IPCServer) UIAuthenticatedCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pids := make(map[uint32]struct{}, len(s.conns))
	unknownPID := 0
	for _, client := range s.conns {
		if !client.identityOK {
			continue
		}
		if client.identity.PID != 0 {
			pids[client.identity.PID] = struct{}{}
		} else {
			unknownPID++
		}
	}
	return len(pids) + unknownPID
}

// AdminChannelActive informa se o socket Unix do servidor está ativo.
// No Linux o mesmo socket atende ambos os fluxos com validação SO_PEERCRED.
func (s *IPCServer) AdminChannelActive() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listener != nil && !s.closed.Load()
}

// Close encerra o servidor, remove o socket e fecha todas as conexões.
func (s *IPCServer) Close() {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return
	}
	if s.listener != nil {
		_ = s.listener.Close()
	}
	if s.socketPath != "" {
		_ = os.Remove(s.socketPath)
	}
	s.mu.Lock()
	for conn := range s.conns {
		_ = conn.Close()
	}
	s.conns = make(map[net.Conn]*ipcClientConn)
	s.mu.Unlock()
}

// ── Cliente (lado da UI desktop) ───────────────────────────────────────────

// IPCClient conecta a UI desktop ao Unix Domain Socket do daemon.
type IPCClient struct {
	socketPath string

	conn    net.Conn
	rx      *bufio.Reader
	mu      sync.Mutex
	writeMu sync.Mutex

	serviceVersion   string
	serviceProtocol  int
	serviceVersionMu sync.Mutex

	closed     atomic.Bool
	reconnectN atomic.Int32

	pendingRequests   map[string]chan IPCMessage
	pendingRequestsMu sync.Mutex
	requestSeq        atomic.Int64

	downCh   chan struct{}
	lastRx   atomic.Int64
	closedCh chan struct{}

	OnMessage     func(msg IPCMessage)
	OnStateChange func(connected bool)
}

// NewIPCClient cria um cliente apontando ao Unix Domain Socket do daemon.
func NewIPCClient(onMessage func(IPCMessage), onStateChange func(bool)) *IPCClient {
	return newIPCClientAt(IPCSocketPath, onMessage, onStateChange)
}

func newIPCClientAt(socketPath string, onMessage func(IPCMessage), onStateChange func(bool)) *IPCClient {
	return &IPCClient{
		socketPath:      socketPath,
		OnMessage:       onMessage,
		OnStateChange:   onStateChange,
		downCh:          make(chan struct{}, 1),
		closedCh:        make(chan struct{}),
		pendingRequests: make(map[string]chan IPCMessage),
	}
}

// Connect tenta conectar ao socket do daemon imediatamente e envia hello.
func (c *IPCClient) Connect(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	conn, err := net.DialTimeout("unix", c.socketPath, timeout)
	if err != nil {
		return false
	}

	c.mu.Lock()
	old := c.conn
	c.conn = conn
	rx := bufio.NewReader(conn)
	c.rx = rx
	c.lastRx.Store(time.Now().UnixMilli())
	c.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	select {
	case <-c.downCh:
	default:
	}

	// Envia hello para obter versão/protocolo do daemon.
	_ = c.sendOn(conn, NewIPCMessage(IPCMsgHello, map[string]any{
		"pid":      os.Getpid(),
		"protocol": IPCProtocolVersion,
	}))

	if c.OnStateChange != nil {
		c.OnStateChange(true)
	}
	go c.readLoop(conn, rx)
	return true
}

func (c *IPCClient) sendOn(conn net.Conn, msg IPCMessage) error {
	if conn == nil {
		return fmt.Errorf("não conectado ao serviço")
	}
	data := EncodeIPCMessage(msg)
	if data == nil {
		return fmt.Errorf("falha ao serializar mensagem IPC")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := conn.Write(data)
	return err
}

// RunConnectLoop mantém a conexão com backoff exponencial (2s→60s).
func (c *IPCClient) RunConnectLoop() {
	backoff := 2 * time.Second
	go c.runRxWatchdog()
	for {
		if c.closed.Load() {
			return
		}
		if c.Connect(3 * time.Second) {
			n := c.reconnectN.Add(1)
			log.Printf("[ipc] conectado ao daemon em %s (tentativa %d)", c.socketPath, n)
			backoff = 2 * time.Second
			<-c.downCh
		} else {
			n := c.reconnectN.Add(1)
			log.Printf("[ipc] daemon indisponível em %s (tentativa %d)", c.socketPath, n)
		}
		if c.closed.Load() {
			return
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 60*time.Second {
			backoff = 60 * time.Second
		}
	}
}

func (c *IPCClient) runRxWatchdog() {
	ticker := time.NewTicker(ipcRxWatchdogInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.closedCh:
			return
		case <-ticker.C:
			if c.closed.Load() {
				return
			}
			c.mu.Lock()
			conn := c.conn
			last := c.lastRx.Load()
			c.mu.Unlock()
			if conn != nil && time.Since(time.UnixMilli(last)) > ipcRxWatchdogTimeout {
				log.Printf("[ipc] watchdog: sem mensagens há %s — reconectando", ipcRxWatchdogTimeout)
				_ = conn.Close()
			}
		}
	}
}

func (c *IPCClient) readLoop(conn net.Conn, rx *bufio.Reader) {
	defer func() {
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
			c.rx = nil
		}
		c.mu.Unlock()
		_ = conn.Close()
		if c.OnStateChange != nil {
			c.OnStateChange(false)
		}
		select {
		case c.downCh <- struct{}{}:
		default:
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(ipcClientReadIdleTimeout))
		msg, err := DecodeIPCMessage(rx)
		c.lastRx.Store(time.Now().UnixMilli())
		if err != nil {
			return
		}
		if msg.Type == IPCMsgHelloAck {
			c.recordServiceHandshake(helloAckFromPayload(msg.Payload))
			continue
		}
		if msg.Type == IPCMsgResponse && msg.CorrelationID != "" {
			c.pendingRequestsMu.Lock()
			ch, ok := c.pendingRequests[msg.CorrelationID]
			if ok {
				delete(c.pendingRequests, msg.CorrelationID)
			}
			c.pendingRequestsMu.Unlock()
			if ok {
				select {
				case ch <- msg:
				default:
				}
			}
			continue
		}
		if c.OnMessage != nil {
			c.OnMessage(msg)
		}
	}
}

func (c *IPCClient) recordServiceHandshake(ack IPCServiceHelloAck) {
	if c == nil {
		return
	}
	version := strings.TrimSpace(ack.Version)
	protocol := ack.Protocol
	if protocol <= 0 {
		protocol = 1
	}
	c.serviceVersionMu.Lock()
	c.serviceVersion = version
	c.serviceProtocol = protocol
	c.serviceVersionMu.Unlock()
}

// ServiceHandshake devolve a última versão/protocolo reportados pelo daemon.
func (c *IPCClient) ServiceHandshake() (version string, protocol int, ok bool) {
	if c == nil {
		return "", 0, false
	}
	c.serviceVersionMu.Lock()
	defer c.serviceVersionMu.Unlock()
	return c.serviceVersion, c.serviceProtocol, c.serviceVersion != ""
}

// AdminChannelAuthenticated informa se há conexão ativa ao socket Unix com
// privilégio administrativo (UID 0). No Linux as permissões por método são
// aplicadas via SO_PEERCRED no daemon; clientes não-root operam em modo usuário.
func (c *IPCClient) AdminChannelAuthenticated() bool {
	if c == nil || os.Geteuid() != 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

// Send envia uma mensagem ao daemon.
func (c *IPCClient) Send(msg IPCMessage) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	return c.sendOn(conn, msg)
}

// Request envia um request RPC ao daemon e aguarda a resposta.
func (c *IPCClient) Request(ctx context.Context, method string, payload map[string]any) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cp := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		cp[k] = v
	}
	cp["method"] = method

	cid := fmt.Sprintf("r-%d-%d", time.Now().UnixNano(), c.requestSeq.Add(1))
	ch := make(chan IPCMessage, 1)
	c.pendingRequestsMu.Lock()
	c.pendingRequests[cid] = ch
	c.pendingRequestsMu.Unlock()
	defer func() {
		c.pendingRequestsMu.Lock()
		delete(c.pendingRequests, cid)
		c.pendingRequestsMu.Unlock()
	}()

	reqMsg := IPCMessage{
		Type:          IPCMsgRequest,
		Payload:       cp,
		CorrelationID: cid,
		Timestamp:     time.Now().UnixMilli(),
	}
	if err := c.Send(reqMsg); err != nil {
		return nil, err
	}

	timeout := IPCRequestTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = time.Until(deadline)
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if ok, _ := resp.Payload["ok"].(bool); !ok {
			errMsg, _ := resp.Payload["error"].(string)
			return resp.Payload, fmt.Errorf("ipc request %s falhou: %s", method, errMsg)
		}
		return resp.Payload, nil
	case <-timer.C:
		return nil, fmt.Errorf("ipc request %s timeout (%s)", method, timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close encerra o cliente e o loop de reconexão.
func (c *IPCClient) Close() {
	if c == nil || !c.closed.CompareAndSwap(false, true) {
		return
	}
	close(c.closedCh)
	c.mu.Lock()
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
	c.mu.Unlock()
}

// IPCServiceHelloAck carrega a resposta do handshake do daemon.
type IPCServiceHelloAck struct {
	Service   string    `json:"service"`
	Protocol  int       `json:"protocol"`
	Version   string    `json:"version,omitempty"`
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

func helloAckFromPayload(payload map[string]any) IPCServiceHelloAck {
	var ack IPCServiceHelloAck
	ack.Service, _ = payload["service"].(string)
	ack.Protocol = 1
	switch v := payload["protocol"].(type) {
	case float64:
		ack.Protocol = int(v)
	case int:
		ack.Protocol = v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			ack.Protocol = n
		}
	}
	ack.Version, _ = payload["version"].(string)
	ack.Token, _ = payload["token"].(string)
	return ack
}

// IsServicePresent faz um probe rápido de handshake no Unix Domain Socket.
func IsServicePresent(timeout time.Duration) bool {
	_, ok := probeServiceHello(timeout)
	return ok
}

func probeServiceHello(timeout time.Duration) (IPCServiceHelloAck, bool) {
	return probeServiceHelloAt(IPCSocketPath, timeout)
}

func probeServiceHelloAt(socketPath string, timeout time.Duration) (IPCServiceHelloAck, bool) {
	var ack IPCServiceHelloAck
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	conn, err := net.DialTimeout("unix", socketPath, timeout)
	if err != nil {
		return ack, false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write(EncodeIPCMessage(NewIPCMessage(IPCMsgHello, map[string]any{
		"pid":      os.Getpid(),
		"protocol": IPCProtocolVersion,
	}))); err != nil {
		return ack, false
	}
	msg, err := DecodeIPCMessage(bufio.NewReader(conn))
	if err != nil || msg.Type != IPCMsgHelloAck {
		return ack, false
	}
	ack = helloAckFromPayload(msg.Payload)
	return ack, IsServiceProtocolCompatible(ack.Protocol)
}

// IsServiceProtocolCompatible informa se o protocolo reportado é compatível.
func IsServiceProtocolCompatible(protocol int) bool {
	return protocol >= 1 && protocol <= IPCProtocolVersion
}

// IPCWriteCircuitStats / IPCWriteBreakerLastError não usam pipe admin separado
// no Linux (controle via SO_PEERCRED no daemon).
func IPCWriteCircuitStats() (int64, int64, bool) { return 0, 0, false }
func IPCWriteBreakerLastError() string           { return "" }
