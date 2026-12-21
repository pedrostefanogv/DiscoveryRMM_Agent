package app

import (
	"context"
	"strings"
	"time"

	"discovery/app/supportcall"
)

const supportCallRequestTimeout = 20 * time.Second

// supportCallService devolve (criando na primeira chamada) a ponte das
// chamadas de suporte do companion. O serviço só toca a rede quando um dos
// métodos abaixo é chamado; não inicia polling de toque.
func (a *App) supportCallService() *supportcall.Service {
	a.supportCallMu.Lock()
	defer a.supportCallMu.Unlock()
	if a.supportCallSvc != nil {
		return a.supportCallSvc
	}
	deps := supportcall.Deps{
		Config: func() supportcall.Config {
			cfg := a.getDebugConfigInternal()
			return supportcall.Config{
				AgentID: cfg.AgentID, APIScheme: cfg.APIScheme(), APIServer: cfg.ApiServer,
				AuthToken: cfg.AuthToken, NatsServer: cfg.NatsServer, NatsWsServer: cfg.NatsWsServer,
			}
		},
		Emit: func(name string, data ...any) { a.EmitEvent(name, data...) },
		Logf: func(line string) { a.Logs.Append(line) },
	}
	// Companion: a UI tem a config REDIGIDA (sem AuthToken). O HTTP da chamada
	// vai pelo serviço via IPC (supportcall:request), que usa o token de lá.
	// Standalone (sem ipcClient) continua com o HTTPClient direto do Service.
	if a.ipcClient != nil {
		deps.HTTPTransport = a.supportCallHTTPTransport
	}
	a.supportCallSvc = supportcall.New(deps)
	return a.supportCallSvc
}

func (a *App) supportCallRequestContext() (context.Context, context.CancelFunc) {
	base := a.ctx
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, supportCallRequestTimeout)
}

// SupportCallCurrent consulta a chamada atual do agent (inclui o estado local
// de join/sinalização). É a leitura que a UI deve usar ao abrir a superfície
// de chamada ou após uma notificação.
func (a *App) SupportCallCurrent() (supportcall.State, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Current(ctx)
}

// SupportCallState devolve apenas o último snapshot local, sem HTTP.
func (a *App) SupportCallState() supportcall.State {
	return a.supportCallService().State()
}

// SupportCallStart inicia uma chamada pela pessoa atendida (Agent). O backend
// cria a chamada Active com o Host convidado; o controlador em seguida chama
// SupportCallJoin, como no aceite. A UI nunca deve chamar Start com chamada ativa.
func (a *App) SupportCallStart() (supportcall.Call, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Start(ctx)
}

// SupportCallAccept aceita o toque. O retorno ainda NÃO tem credenciais NATS:
// o controlador deve chamar SupportCallJoin em seguida.
func (a *App) SupportCallAccept(callID string) (supportcall.Call, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Accept(ctx, callID)
}

func (a *App) SupportCallDecline(callID string) (supportcall.Call, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Decline(ctx, callID)
}

// SupportCallJoin faz o join REST, abre a conexão NATS core autenticando com
// o JWT escopado como auth_token (o nkeySeed continua no DTO, mas não é
// usado) e só retorna depois de assinar o subject inbound. O retorno inclui
// os segredos de sinalização para o controller JS; NÃO os logue. Gerações
// antigas têm a conexão fechada antes da nova.
func (a *App) SupportCallJoin(callID string) (supportcall.Join, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Join(ctx, callID)
}

func (a *App) SupportCallHeartbeat(callID string, generation int) (supportcall.Lease, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Heartbeat(ctx, callID, generation)
}

// SupportCallLeave sai como convidado/end-user. Encerrar o chat ou a chamada
// para todos usa SupportCallEnd.
func (a *App) SupportCallLeave(callID string) (supportcall.Call, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().Leave(ctx, callID)
}

func (a *App) SupportCallEnd(callID string) (supportcall.Call, error) {
	ctx, cancel := a.supportCallRequestContext()
	defer cancel()
	return a.supportCallService().End(ctx, callID)
}

// SupportCallPublishSignal publica o JSON no subject outbound da credencial
// atual. A geração é conferida localmente (um controller antigo não publica
// na conexão da geração nova). O envelope/wire é opaco para a ponte: combine
// com o controlador do console (sugestão em supportcall.SignalEnvelope).
func (a *App) SupportCallPublishSignal(callID string, generation int, payloadJSON string) error {
	return a.supportCallService().PublishSignal(callID, generation, payloadJSON)
}

// resetSupportCallBridge encerra a instância atual e permite que uma próxima
// operação crie outra já com a configuração nova (troca de identidade/token).
func (a *App) resetSupportCallBridge() {
	a.supportCallMu.Lock()
	svc := a.supportCallSvc
	a.supportCallSvc = nil
	a.supportCallMu.Unlock()
	if svc != nil {
		svc.Shutdown()
	}
}

// supportCallConnectionChanged indica se uma alteração de configuração pode
// invalidar a credencial ou o endpoint usados pela chamada em andamento.
func supportCallConnectionChanged(before, after DebugConfig) bool {
	return strings.TrimSpace(before.AgentID) != strings.TrimSpace(after.AgentID) ||
		strings.TrimSpace(before.AuthToken) != strings.TrimSpace(after.AuthToken) ||
		strings.TrimSpace(before.ApiServer) != strings.TrimSpace(after.ApiServer) ||
		before.APIScheme() != after.APIScheme() ||
		strings.TrimSpace(before.NatsServer) != strings.TrimSpace(after.NatsServer) ||
		strings.TrimSpace(before.NatsWsServer) != strings.TrimSpace(after.NatsWsServer)
}

// shutdownSupportCallBridge é chamado no shutdown do App, antes de cancelar o
// contexto: fecha a sinalização e tenta deixar a chamada no servidor.
func (a *App) shutdownSupportCallBridge() {
	a.supportCallMu.Lock()
	svc := a.supportCallSvc
	a.supportCallMu.Unlock()
	if svc != nil {
		svc.Shutdown()
	}
}
