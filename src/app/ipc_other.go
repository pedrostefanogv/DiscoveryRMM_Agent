//go:build !windows && !linux

package app

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"time"
)

var errIPCAdminConnClosed = errors.New("canal admin encerrado antes da resposta")

const (
	IPCMsgHello               = "hello"
	IPCMsgHelloAck            = "hello_ack"
	IPCMsgStatus              = "status"
	IPCMsgEvent               = "event"
	IPCMsgRemoteSession       = "remote_session"
	IPCMsgNotificationRespond = "notification_respond"
	IPCMsgRequest             = "request"
	IPCMsgResponse            = "response"
	IPCMsgSessionTool         = "session_tool"
	IPCMsgCommandResult       = "command_result"
	IPCMsgDiagnosticStacks    = "diagnostic_stacks"
)

// IPCMessage é o envelope do contrato JSON-lines (stub não-Windows).
type IPCMessage struct {
	Type          string         `json:"type"`
	Payload       map[string]any `json:"payload,omitempty"`
	Timestamp     int64          `json:"ts,omitempty"`
	CorrelationID string         `json:"correlationId,omitempty"`
}

type ipcClientConn struct {
	inFlight atomic.Int64
}

func (*ipcClientConn) touch() {}

func (*IPCServer) clientFor(net.Conn) *ipcClientConn { return nil }

func (*IPCClient) AdminChannelAuthenticated() bool { return false }

func IPCWriteCircuitStats() (int64, int64, bool) { return 0, 0, false }
func IPCWriteBreakerLastError() string     { return "" }

// StartIPCServer é um stub não-Windows.
func StartIPCServer(onMessage func(net.Conn, IPCMessage)) *IPCServer { return nil }

// IPCServer é um stub não-Windows.
type IPCServer struct{}

func (*IPCServer) Broadcast(IPCMessage)                 {}
func (*IPCServer) SendToSession(uint32, IPCMessage) int { return 0 }
func (*IPCServer) RespondTo(net.Conn, IPCMessage)       {}
func (*IPCServer) ClientCount() int                     { return 0 }
func (*IPCServer) UIAuthenticatedCount() int            { return 0 }
func (*IPCServer) AdminChannelActive() bool             { return false }
func (*IPCServer) Close()                               {}

// NewIPCMessage cria um IPCMessage (stub não-Windows).
func NewIPCMessage(msgType string, payload map[string]any) IPCMessage {
	return IPCMessage{
		Type:      msgType,
		Payload:   payload,
		Timestamp: time.Now().UnixMilli(),
	}
}

// IPCClient é um stub não-Windows.
type IPCClient struct {
	pendingRequests map[string]chan map[string]any
}

func NewIPCClient(onMessage func(IPCMessage), onStateChange func(bool)) *IPCClient {
	return &IPCClient{}
}
func (*IPCClient) RunConnectLoop()       {}
func (*IPCClient) Send(IPCMessage) error { return nil }
func (*IPCClient) Request(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, context.Canceled
}
func (*IPCClient) Close()                {}

// IsServicePresent é um stub não-Windows.
func IsServicePresent(time.Duration) bool { return false }

// IPCProtocolVersion é a versão do contrato IPC (stub não-Windows).
const IPCProtocolVersion = 2

// IPCServiceHelloAck é um stub não-Windows.
type IPCServiceHelloAck struct{}

// probeServiceHello é um stub não-Windows.
func probeServiceHello(time.Duration) (IPCServiceHelloAck, bool) { return IPCServiceHelloAck{}, false }

// IsServiceProtocolCompatible é um stub não-Windows.
func IsServiceProtocolCompatible(int) bool { return true }

// ipcActiveSessionProvider é o stub não-Windows (sessão interativa do Windows).
var ipcActiveSessionProvider = func() ipcAuthIdentity { return ipcAuthIdentity{} }

// currentNotificationTarget é um stub não-Windows.
func (*IPCServer) currentNotificationTarget() (ipcAuthIdentity, bool) {
	return ipcAuthIdentity{}, false
}

// authorizeRPC é um stub não-Windows.
func (*IPCServer) authorizeRPC(net.Conn, IPCMessage) (context.Context, error) {
	return context.Background(), nil
}

// recordRequestResult é um stub não-Windows.
func (*IPCServer) recordRequestResult(net.Conn, string, map[string]any) {}

// authorizeRemoteSessionMessage é um stub não-Windows.
func (*IPCServer) authorizeRemoteSessionMessage(net.Conn, map[string]any) error { return nil }

// authorizeNotificationRespond é um stub não-Windows.
func (*IPCServer) authorizeNotificationRespond(net.Conn, map[string]any) bool { return true }
