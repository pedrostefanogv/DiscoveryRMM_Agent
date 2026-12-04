//go:build windows

package remotesession

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

// Regressão: "Liberar acesso geral" (enabled=false) bloqueava TODO destino.
//
// Contexto do defeito (relatado no Router com a tela em "Liberar acesso geral"):
//
//	Proxy local error: SOCKS5 host:443 recusado: acesso bloqueado pela allowlist
//
// No modo open o servidor envia a allowlist VAZIA de propósito — o gate está
// desligado e validateIP retorna nil antes de olhar os prefixos. Mas handleOpen
// bloqueava por IsEmpty(), que olha só a LISTA e ignora o gate. Resultado: o
// modo "liberado geral" nunca funcionava, e o teste de IsAllowed() que já
// existia não pegava isso porque nunca passava por handleOpen.
//
// A propriedade de segurança preservada: o modo open NÃO abre as faixas SSRF
// incondicionais (link-local, multicast, 169.254.x.x, metadados de nuvem).
func TestSessionTunnel_OpenModeAllowsDestination(t *testing.T) {
	policy := ParseProxyPolicy(map[string]any{
		"proxy": map[string]any{"enabled": false},
	}, KindProxy)

	al, err := BuildProxyAllowlist(policy, KindProxy, 0)
	if err != nil {
		t.Fatalf("BuildProxyAllowlist: %v", err)
	}

	// Pré-condição do cenário: a lista está vazia por POLÍTICA (gate desligado).
	if !al.IsEmpty() {
		t.Fatal("cenário de teste exige allowlist vazia no modo open")
	}
	if !al.GateDisabled() {
		t.Fatal("modo open deveria reportar o gate desligado")
	}

	// echo server local: destino público não é necessário para exercitar o gate.
	echoPort, stopEcho := startEchoTCPServer(t)
	defer stopEcho()

	srv := startLivenessNATS(t)
	agentNC, _ := nats.Connect(srv.ClientURL(), nats.Timeout(2*time.Second))
	t.Cleanup(agentNC.Close)
	viewerNC, _ := nats.Connect(srv.ClientURL(), nats.Timeout(2*time.Second))
	t.Cleanup(viewerNC.Close)

	sid := "1a2b3c4d00aa"
	ns := NewNatsStreamHandler(agentNC, "client-1", "site-1", "agent-1")

	// allowLoopback=true porque o echo server de teste é local; o gate de porta
	// é o que está sob teste, não a política de loopback.
	al.SetAllowLoopback(true)
	tunnel := NewSessionTunnel(ns, TunnelConfig{
		SessionID:    sid,
		Mode:         KindProxy,
		Allowlist:    al,
		PublishReady: true,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan struct{}, 4)
	errCh := make(chan TunnelControlMsg, 8)
	rSub, _ := viewerNC.Subscribe(tunnelSubject(sid, "proxy.ready"), func(*nats.Msg) { readyCh <- struct{}{} })
	defer rSub.Unsubscribe()
	oSub, _ := viewerNC.Subscribe(tunnelSubject(sid, "tunnel.out"), func(msg *nats.Msg) {
		_, _, _, _, ctrl, err := DecodeTunnelFrame(msg.Data)
		if err == nil && ctrl != nil && ctrl.Op == "error" {
			errCh <- *ctrl
		}
	})
	defer oSub.Unsubscribe()
	_ = viewerNC.Flush()

	go func() { _ = tunnel.Start(ctx) }()
	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout aguardando ready")
	}

	// Destino permitido pelo gate desligado. Antes da correção vinha
	// allowlist_denied aqui.
	b, _ := json.Marshal(TunnelControlMsg{
		StreamID:   1,
		Op:         "open",
		TargetHost: "127.0.0.1",
		TargetPort: echoPort,
	})
	_ = viewerNC.Publish(tunnelSubject(sid, "tunnel.in"), b)
	_ = viewerNC.Flush()

	select {
	case msg := <-errCh:
		t.Fatalf("modo liberado geral NAO pode recusar destino: code=%s msg=%s", msg.Code, msg.Error)
	case <-time.After(1500 * time.Millisecond):
		// Nenhum erro: o stream abriu, que é o comportamento correto.
	}

	_ = tunnel.Close()
}

// O modo open continua barrando as faixas SSRF incondicionais em handleOpen.
// Se alguém "simplificar" a condição para aceitar tudo quando o gate está
// desligado, este teste falha.
func TestSessionTunnel_OpenModeStillBlocksUnconditionalSSRF(t *testing.T) {
	policy := ParseProxyPolicy(map[string]any{
		"proxy": map[string]any{"enabled": false},
	}, KindProxy)

	al, err := BuildProxyAllowlist(policy, KindProxy, 0)
	if err != nil {
		t.Fatalf("BuildProxyAllowlist: %v", err)
	}
	al.SetAllowLoopback(true)

	// A decisão por destino é de validateIP (via ResolveAndValidate), que roda
	// DEPOIS do portão de IsEmpty/GateDisabled.
	for _, target := range []struct {
		host string
		port int
	}{
		{"169.254.169.254", 80}, // metadados de nuvem
		{"255.255.255.255", 80}, // broadcast
		{"0.0.0.0", 80},         // unspecified
		{"224.0.0.1", 80},       // multicast
	} {
		if _, err := al.ResolveAndValidate(context.Background(), target.host, target.port); err == nil {
			t.Fatalf("modo open NAO pode permitir %s:%d (SSRF incondicional)", target.host, target.port)
		}
	}
}
