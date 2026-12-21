package app

// ── Proxy IPC das requisições HTTP da chamada de suporte ───────────────────
//
// No modo companion (serviço separado), a UI recebe a config REDIGIDA:
// AuthToken vazio, HasAuthToken=true. O token só existe no processo do serviço.
// supportcall.Service do App usa então este transporte em vez do HTTP direto:
// RPC supportcall:request (canal admin) → serviço executa a MESMA requisição
// REST com getDebugConfigInternal() e devolve status+corpo. A UI nunca vê o
// token. Sem ipcClient (standalone), o transport fica nil e o Service usa o
// HTTPClient direto com a config local completa — nenhuma mudança de contrato.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
	"discovery/app/supportcall"
)

const (
	supportCallProxyRPC = "supportcall:request"
	// O maior body legítimo é o heartbeat {"generation":N}; 64 KiB é folga.
	maxSupportCallProxyBody = 64 << 10
)

type supportCallProxyTarget struct {
	Method string
	Path   string // sempre relativo ao APIPrefix, canonicalizado
}

// supportCallProxyTargetFor aplica a allowlist fechada do contrato REST de
// chamadas. Nada de URL arbitrária, query, path traversal ou método novo:
//
//	GET  /current
//	POST /start
//	POST /<callId>/accept|decline|join|heartbeat|leave|end
//
// O callId precisa ser um UUID não-nulo. A saída é o caminho canônico seguro.
func supportCallProxyTargetFor(httpMethod, requestPath string) (supportCallProxyTarget, bool) {
	if httpMethod == http.MethodGet && requestPath == "/current" {
		return supportCallProxyTarget{Method: http.MethodGet, Path: "/current"}, true
	}
	if httpMethod == http.MethodPost && requestPath == "/start" {
		return supportCallProxyTarget{Method: http.MethodPost, Path: "/start"}, true
	}
	if httpMethod != http.MethodPost || !strings.HasPrefix(requestPath, "/") {
		return supportCallProxyTarget{}, false
	}
	parts := strings.Split(strings.TrimPrefix(requestPath, "/"), "/")
	if len(parts) != 2 {
		return supportCallProxyTarget{}, false
	}
	id, err := uuid.Parse(parts[0])
	if err != nil || id == uuid.Nil {
		return supportCallProxyTarget{}, false
	}
	switch parts[1] {
	case "accept", "decline", "join", "heartbeat", "leave", "end":
		return supportCallProxyTarget{Method: http.MethodPost, Path: "/" + id.String() + "/" + parts[1]}, true
	default:
		return supportCallProxyTarget{}, false
	}
}

func (a *App) supportCallProxyClient() *http.Client {
	insecure := tlsutil.AllowInsecureTLS()
	a.supportCallMu.Lock()
	defer a.supportCallMu.Unlock()
	if a.supportCallProxyHTTP != nil && a.supportCallProxyHTTPInsecure == insecure {
		return a.supportCallProxyHTTP
	}
	a.supportCallProxyHTTP = tlsutil.NewHTTPClient(supportcall.DefaultHTTPTimeout)
	a.supportCallProxyHTTPInsecure = insecure
	return a.supportCallProxyHTTP
}

// ipcRPCSupportCallRequest executa NO SERVIÇO a requisição HTTP permitida,
// com a configuração completa (inclusive AuthToken) de getDebugConfigInternal().
// A resposta é SEMPRE status+body (inclusive 4xx/5xx) para a UI aplicar apiError
// e preservar code (config_unavailable, stale_generation, etc.). Nada do body
// de requisição/resposta é logado: join contém JWT/seed e candidates contêm SDP.
func (a *App) ipcRPCSupportCallRequest(ctx context.Context, payload map[string]any) map[string]any {
	if a == nil || payload == nil {
		return map[string]any{"ok": false, "code": "invalid_request", "error": "requisição de chamada inválida"}
	}
	httpMethod, _ := payload["httpMethod"].(string)
	requestPath, _ := payload["path"].(string)
	target, ok := supportCallProxyTargetFor(httpMethod, requestPath)
	if !ok {
		return map[string]any{"ok": false, "code": "invalid_request", "error": "Requisição de chamada fora do contrato permitido."}
	}
	var reqBody []byte
	if raw, exists := payload["bodyJSON"]; exists && raw != nil {
		text, isString := raw.(string)
		if !isString {
			return map[string]any{"ok": false, "code": "invalid_request", "error": "Corpo da requisição de chamada inválido."}
		}
		if len(text) > maxSupportCallProxyBody {
			return map[string]any{"ok": false, "code": "invalid_request", "error": "Corpo da requisição de chamada muito grande."}
		}
		if text != "" {
			reqBody = []byte(text)
		}
	}
	cfg := a.getDebugConfigInternal()
	base, err := supportcall.APIBaseURL(supportcall.Config{
		AgentID: cfg.AgentID, APIScheme: cfg.APIScheme(), APIServer: cfg.ApiServer, AuthToken: cfg.AuthToken,
	})
	if err != nil {
		return supportCallProxyRPCError(err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, supportcall.DefaultHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, target.Method, base+supportcall.APIPrefix+target.Path, bytes.NewReader(reqBody))
	if err != nil {
		return map[string]any{"ok": false, "code": "invalid_request", "error": "Não foi possível montar a requisição da chamada."}
	}
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, strings.TrimSpace(cfg.AuthToken), strings.TrimSpace(cfg.AgentID)); err != nil {
		return supportCallProxyRPCError(&supportcall.CodedError{Code: "config_unavailable", Message: "Não foi possível autenticar a requisição da chamada."})
	}
	resp, err := a.supportCallProxyClient().Do(req)
	if err != nil {
		return map[string]any{"ok": false, "code": "network_error", "error": "Não foi possível falar com o servidor da chamada."}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, supportcall.MaxResponseBytes))
	if err != nil {
		return map[string]any{"ok": false, "code": "network_error", "error": "Não foi possível ler a resposta do servidor da chamada."}
	}
	return map[string]any{"ok": true, "data": map[string]any{"status": resp.StatusCode, "body": string(raw)}}
}

func supportCallProxyRPCError(err error) map[string]any {
	code := supportcall.ErrorCode(err)
	message := strings.TrimSpace(err.Error())
	var codedErr *supportcall.CodedError
	if errors.As(err, &codedErr) && codedErr != nil && strings.TrimSpace(codedErr.Message) != "" {
		message = strings.TrimSpace(codedErr.Message)
	}
	if code == "" {
		code = "support_call_proxy_error"
	}
	return map[string]any{"ok": false, "code": code, "error": message}
}

// supportCallHTTPTransport é o HTTPTransport do Service na UI companion.
// Usa a MESMA requisição RPC e respeita o deadline do chamador (inclusive os
// 2s de shutdown/leave); sem deadline explícito limita a 20s como o HTTP
// direto. IPCClient.Request devolve o payload também em ok:false — preservamos
// aí o code de domínio (config_unavailable, etc.) como CodedError para doJSON.
func (a *App) supportCallHTTPTransport(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	if a == nil || a.ipcClient == nil {
		return 0, nil, errors.New("ipc indisponível para a chamada de suporte")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, supportcall.DefaultHTTPTimeout)
		defer cancel()
	}
	payload := map[string]any{"httpMethod": method, "path": path}
	if len(body) > 0 {
		payload["bodyJSON"] = string(body)
	}
	resp, err := a.ipcClient.Request(ctx, supportCallProxyRPC, payload)
	if resp != nil {
		return decodeSupportCallProxyResponse(resp)
	}
	if err == nil {
		err = errors.New("sem resposta do serviço para a chamada")
	}
	return 0, nil, err
}

// decodeSupportCallProxyResponse converte o payload RPC em status+corpo. Em
// ok:false com code, devolve *supportcall.CodedError para supportcall.doJSON
// propagar o código (ex.: config_unavailable) em vez de virar network_error.
func decodeSupportCallProxyResponse(resp map[string]any) (int, []byte, error) {
	if resp == nil {
		return 0, nil, errors.New("resposta IPC vazia do serviço de chamadas")
	}
	if ok, _ := resp["ok"].(bool); !ok {
		message, _ := resp["error"].(string)
		if strings.TrimSpace(message) == "" {
			message = "o serviço recusou a requisição da chamada"
		}
		if code, _ := resp["code"].(string); strings.TrimSpace(code) != "" {
			return 0, nil, &supportcall.CodedError{Code: strings.TrimSpace(code), Message: strings.TrimSpace(message)}
		}
		return 0, nil, errors.New(strings.TrimSpace(message))
	}
	data, _ := resp["data"].(map[string]any)
	if data == nil {
		return 0, nil, errors.New("resposta IPC sem dados HTTP da chamada")
	}
	status := 0
	switch value := data["status"].(type) {
	case float64:
		status = int(value)
	case int:
		status = value
	case int64:
		status = int(value)
	case json.Number:
		if parsed, err := value.Int64(); err == nil {
			status = int(parsed)
		}
	}
	if status < 100 || status > 599 {
		return 0, nil, fmt.Errorf("status HTTP inválido no proxy da chamada: %d", status)
	}
	body, ok := data["body"].(string)
	if !ok {
		return 0, nil, errors.New("corpo HTTP inválido no proxy da chamada")
	}
	return status, []byte(body), nil
}
