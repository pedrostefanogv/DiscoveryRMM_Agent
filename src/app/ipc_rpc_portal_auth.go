package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"discovery/app/core/platform"
	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
	"discovery/app/portalauth"
)

const portalBrokerHTTPTimeout = 15 * time.Second

// Ganchos de identidade OS substituíveis em testes unitários sem alterar o fluxo
// real no Windows.
var (
	portalResolveSessionUserFn = platform.ResolveSessionUserIdentity
	portalResolveCurrentUserFn = platform.GetCurrentUserIdentity
	portalGetDeviceJoinInfoFn  = platform.GetDeviceJoinInfo
)

type portalBrokerAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *portalBrokerAPIError) Error() string {
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("HTTP %d (%s): %s", e.Status, e.Code, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("HTTP %d: %s", e.Status, e.Code)
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

func ipcRPCPortalError(err error) map[string]any {
	if err == nil {
		return map[string]any{"ok": false, "error": "erro desconhecido"}
	}
	var apiErr *portalBrokerAPIError
	if errors.As(err, &apiErr) {
		out := map[string]any{
			"ok":     false,
			"error":  apiErr.Error(),
			"status": apiErr.Status,
		}
		if apiErr.Code != "" {
			out["code"] = apiErr.Code
		}
		return out
	}
	return map[string]any{"ok": false, "error": err.Error()}
}

func (a *App) portalBrokerBaseConfig() (scheme string, server string, token string, agentID string, err error) {
	if a == nil {
		return "", "", "", "", errors.New("app indisponivel")
	}
	cfg := a.getDebugConfigInternal()
	server = strings.TrimSpace(cfg.ApiServer)
	token = strings.TrimSpace(cfg.AuthToken)
	agentID = strings.TrimSpace(cfg.AgentID)
	if server == "" || token == "" {
		return "", "", "", "", errors.New("configuração de servidor API incompleta: preencha apiServer e token")
	}
	scheme = strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
	if scheme != "http" && scheme != "https" {
		scheme = cfg.APIScheme()
	}
	return scheme, server, token, agentID, nil
}

func (a *App) portalBrokerDoJSON(ctx context.Context, method, path string, reqBody any, extraUserToken string, out any) error {
	scheme, server, token, agentID, err := a.portalBrokerBaseConfig()
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, portalBrokerHTTPTimeout)
	defer cancel()

	var bodyReader io.Reader
	if reqBody != nil {
		raw, mErr := json.Marshal(reqBody)
		if mErr != nil {
			return mErr
		}
		bodyReader = bytes.NewReader(raw)
	}

	target := scheme + "://" + server + "/api/v1/agent-auth/me/portal-auth" + path
	req, err := http.NewRequestWithContext(callCtx, method, target, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, token, agentID); err != nil {
		return err
	}
	if uTok := strings.TrimSpace(extraUserToken); uTok != "" {
		req.Header.Set("X-Client-User-Token", "Bearer "+uTok)
	}

	resp, err := tlsutil.NewHTTPClient(portalBrokerHTTPTimeout).Do(req)
	if err != nil {
		return fmt.Errorf("falha ao comunicar com broker (%s): %w", path, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		a.noteServerAuthorizationRefusal(resp, respBody, nil)
		return parsePortalBrokerHTTPError(resp.StatusCode, respBody)
	}

	if out == nil {
		return nil
	}
	trimmed := bytes.TrimSpace(respBody)
	if len(trimmed) == 0 {
		return nil
	}
	// Aceita resposta direta ou envelopada em {"data": ...}.
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(trimmed, &env) == nil && len(bytes.TrimSpace(env.Data)) > 0 {
		return json.Unmarshal(env.Data, out)
	}
	return json.Unmarshal(trimmed, out)
}

func parsePortalBrokerHTTPError(status int, body []byte) error {
	var parsed struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(bytes.TrimSpace(body), &parsed)
	code := strings.TrimSpace(parsed.Code)
	msg := strings.TrimSpace(parsed.Message)
	if msg == "" {
		msg = strings.TrimSpace(parsed.Error)
	}
	if code == "" && parsed.Error != "" && !strings.Contains(parsed.Error, " ") {
		code = strings.TrimSpace(parsed.Error)
	}
	if msg == "" {
		s := strings.TrimSpace(string(body))
		if len(s) > 240 {
			s = s[:240] + "..."
		}
		msg = s
	}
	return &portalBrokerAPIError{
		Status:  status,
		Code:    code,
		Message: msg,
	}
}

func (a *App) ipcRPCPortalGetPolicy(ctx context.Context) map[string]any {
	var policy portalauth.PortalPolicy
	if err := a.portalBrokerDoJSON(ctx, http.MethodGet, "/policy", nil, "", &policy); err != nil {
		return ipcRPCPortalError(err)
	}
	joinInfo := portalGetDeviceJoinInfoFn()
	policy.JoinState = joinInfo.JoinState

	var winID platform.WindowsSessionIdentity
	if auth, ok := ipcAuthFromContext(ctx); ok && auth.SessionID != 0 {
		if resolved, err := portalResolveSessionUserFn(auth.SessionID); err == nil && strings.TrimSpace(resolved.SID) != "" && !resolved.IsSystem {
			winID = resolved
		}
	} else {
		// Leitura via pipe público: tenta o usuário da sessão interativa do console
		// apenas para preencher login_hint / status local (nunca envia authToken nem cria sessão).
		if a != nil && a.ipcServer != nil {
			if target, ok := a.ipcServer.currentNotificationTarget(); ok && target.SessionID != 0 {
				if resolved, err := portalResolveSessionUserFn(target.SessionID); err == nil && strings.TrimSpace(resolved.SID) != "" && !resolved.IsSystem {
					winID = resolved
				}
			}
		}
		if strings.TrimSpace(winID.SID) == "" {
			if sid := platform.ActiveConsoleSessionID(); sid != 0 {
				if resolved, err := portalResolveSessionUserFn(sid); err == nil && strings.TrimSpace(resolved.SID) != "" && !resolved.IsSystem {
					winID = resolved
				}
			}
		}
		if strings.TrimSpace(winID.SID) == "" {
			if resolved, err := portalResolveCurrentUserFn(); err == nil && strings.TrimSpace(resolved.SID) != "" && !resolved.IsSystem {
				winID = resolved
			}
		}
	}

	if strings.TrimSpace(winID.SID) != "" && !winID.IsSystem && !platform.IsWellKnownOrSystemSID(winID.SID) {
		policy.WindowsUPN = strings.TrimSpace(winID.UPN)
		policy.WindowsDomain = strings.TrimSpace(winID.Domain)
		policy.WindowsDisplayName = strings.TrimSpace(winID.DisplayName)
	}
	return ipcRPCResult(policy)
}

func (a *App) ipcRPCPortalSSOStart(payload map[string]any) map[string]any {
	var req portalauth.StartSSORequest
	if raw, ok := payload["request"]; ok && raw != nil {
		if err := ipcRPCDecodeInput(payload, "request", &req); err != nil {
			return ipcRPCError(err)
		}
	} else {
		req = portalauth.StartSSORequest{
			ProviderID:          ipcRPCString(payload, "providerId"),
			RedirectURI:         ipcRPCString(payload, "redirectUri"),
			CodeChallenge:       ipcRPCString(payload, "codeChallenge"),
			CodeChallengeMethod: ipcRPCString(payload, "codeChallengeMethod"),
			State:               ipcRPCString(payload, "state"),
			LoginHint:           ipcRPCString(payload, "loginHint"),
		}
	}
	req.RedirectURI = strings.TrimSpace(req.RedirectURI)
	req.CodeChallenge = strings.TrimSpace(req.CodeChallenge)
	req.CodeChallengeMethod = strings.TrimSpace(req.CodeChallengeMethod)
	if req.RedirectURI == "" || req.CodeChallenge == "" || !strings.EqualFold(req.CodeChallengeMethod, "S256") {
		return ipcRPCError(errors.New("parametros PKCE S256 invalidos"))
	}

	var resp portalauth.StartSSOResponse
	if err := a.portalBrokerDoJSON(context.Background(), http.MethodPost, "/start", req, "", &resp); err != nil {
		return ipcRPCPortalError(err)
	}
	return ipcRPCResult(resp)
}

func (a *App) ipcRPCPortalSSOExchange(payload map[string]any) map[string]any {
	code := ipcRPCString(payload, "code")
	codeVerifier := ipcRPCString(payload, "codeVerifier")
	if code == "" || codeVerifier == "" {
		return ipcRPCError(errors.New("code e codeVerifier sao obrigatorios"))
	}
	body := map[string]string{
		"code":         code,
		"codeVerifier": codeVerifier,
	}
	var resp portalauth.TokenResponse
	if err := a.portalBrokerDoJSON(context.Background(), http.MethodPost, "/exchange", body, "", &resp); err != nil {
		return ipcRPCPortalError(err)
	}
	return ipcRPCResult(resp)
}

func (a *App) ipcRPCPortalSSORefresh(payload map[string]any) map[string]any {
	refreshToken := ipcRPCString(payload, "refreshToken")
	if refreshToken == "" {
		return ipcRPCError(errors.New("refreshToken obrigatorio"))
	}
	body := map[string]string{
		"refreshToken": refreshToken,
	}
	var resp portalauth.TokenResponse
	if err := a.portalBrokerDoJSON(context.Background(), http.MethodPost, "/refresh", body, "", &resp); err != nil {
		return ipcRPCPortalError(err)
	}
	return ipcRPCResult(resp)
}

func (a *App) ipcRPCPortalSSOLogout(payload map[string]any) map[string]any {
	// Sempre descarta conversas em memória (inclusive encerradas) ao encerrar a
	// sessão de usuário final no PC compartilhado, mesmo se o POST remoto falhar.
	a.supportChatService().ResetForAuthChange()
	refreshToken := ipcRPCString(payload, "refreshToken")
	accessToken := ipcRPCString(payload, "accessToken")
	body := map[string]string{}
	if refreshToken != "" {
		body["refreshToken"] = refreshToken
	}
	if err := a.portalBrokerDoJSON(context.Background(), http.MethodPost, "/logout", body, accessToken, nil); err != nil {
		return ipcRPCPortalError(err)
	}
	return ipcRPCResult(map[string]any{"ok": true})
}

func (a *App) ipcRPCPortalADAssert(ctx context.Context, _ map[string]any) map[string]any {
	// Segurança: toda asserção de identidade Windows DEVE vir exclusivamente da
	// sessão autenticada do peer do Named Pipe via WTSQueryUserToken — qualquer
	// campo windowsSid/windowsUpn/windowsDomain enviado no payload é ignorado.
	auth, ok := ipcAuthFromContext(ctx)
	if !ok {
		return map[string]any{
			"ok":    false,
			"error": "unauthorized",
			"code":  "ipc_unauthorized",
		}
	}
	if auth.SessionID == 0 {
		return map[string]any{
			"ok":    false,
			"error": "sessao interativa do usuario invalida para AD assertion",
			"code":  "ad_invalid_session",
		}
	}

	identity, err := portalResolveSessionUserFn(auth.SessionID)
	if err != nil {
		return map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("falha ao consultar token da sessao Windows: %v", err),
			"code":  "ad_session_lookup_failed",
		}
	}
	if strings.TrimSpace(identity.SID) == "" {
		return map[string]any{
			"ok":    false,
			"error": "identidade Windows da sessao nao encontrada",
			"code":  "ad_identity_missing",
		}
	}
	if identity.IsSystem || platform.IsWellKnownOrSystemSID(identity.SID) {
		return map[string]any{
			"ok":    false,
			"error": "conta de sistema ou de servico nao pode afirmar identidade de usuario final",
			"code":  "ad_system_sid_rejected",
		}
	}
	if strings.TrimSpace(auth.SID) != "" && !strings.EqualFold(strings.TrimSpace(auth.SID), strings.TrimSpace(identity.SID)) {
		return map[string]any{
			"ok":    false,
			"error": "divergencia entre SID do pipe autenticado e token da sessao",
			"code":  "ad_sid_mismatch",
		}
	}
	if identity.IsLocal {
		return map[string]any{
			"ok":    false,
			"error": "conta local da maquina nao elegivel para SSO transparente de dominio",
			"code":  "ad_local_account_rejected",
		}
	}

	joinInfo := portalGetDeviceJoinInfoFn()
	if joinInfo.JoinState == "" || strings.EqualFold(joinInfo.JoinState, platform.JoinStateWorkgroup) {
		return map[string]any{
			"ok":    false,
			"error": "dispositivo em workgroup nao elegivel para AD assertion",
			"code":  "ad_workgroup_rejected",
		}
	}

	reqBody := struct {
		WindowsSID  string `json:"windowsSid"`
		Domain      string `json:"domain,omitempty"`
		SamAccount  string `json:"samAccount"`
		UPN         string `json:"upn,omitempty"`
		DisplayName string `json:"displayName,omitempty"`
		JoinState   string `json:"joinState"`
	}{
		WindowsSID:  strings.TrimSpace(identity.SID),
		Domain:      strings.TrimSpace(identity.Domain),
		SamAccount:  strings.TrimSpace(identity.SamAccount),
		UPN:         strings.TrimSpace(identity.UPN),
		DisplayName: strings.TrimSpace(identity.DisplayName),
		JoinState:   joinInfo.JoinState,
	}

	var resp portalauth.TokenResponse
	if err := a.portalBrokerDoJSON(ctx, http.MethodPost, "/ad-assert", reqBody, "", &resp); err != nil {
		return ipcRPCPortalError(err)
	}
	return ipcRPCResult(resp)
}
