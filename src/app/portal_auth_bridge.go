package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"discovery/app/portalauth"
	appsupport "discovery/app/support"
)

const portalBrokerIPCTimeout = 20 * time.Second

func (a *App) initPortalAuth(opts AppStartupOptions) {
	if a == nil || opts.ServiceMode {
		return
	}
	a.PortalAuthSvc = portalauth.NewService(portalauth.Options{
		Broker:             &appPortalBrokerClient{app: a},
		OpenSilentWebView:  a.openSilentPortalWebView,
		OpenVisibleWebView: a.openVisiblePortalWebView,
		OnStateChanged:     a.emitPortalAuthChanged,
		Logf:               a.Logs.Append,
	})
}

func (a *App) emitPortalAuthChanged(st portalauth.AuthState) {
	if a == nil {
		return
	}
	nextUID := ""
	if st.User != nil {
		nextUID = strings.TrimSpace(st.User.ID)
	}
	a.portalAuthUserMu.Lock()
	prevUID := a.portalAuthLastUserID
	prevStatus := a.portalAuthLastStatus
	a.portalAuthLastUserID = nextUID
	a.portalAuthLastStatus = st.Status
	a.portalAuthUserMu.Unlock()

	userChangedOrLoggedOut := (prevUID != "" && nextUID != prevUID) ||
		(prevStatus == portalauth.StatusAuthenticated && st.Status != portalauth.StatusAuthenticated)
	if userChangedOrLoggedOut {
		a.supportChatService().ResetForAuthChange()
		a.closeAllSupportChatInviteNotifications()
		if a.ipcClient != nil {
			go func() {
				_, _ = a.ipcCallError("supportchat:reset", nil, supportChatCallWait)
			}()
		}
	}
	if a.app == nil {
		return
	}
	a.app.EmitEvent("portal:auth_changed", st)
}

func (a *App) resetSupportChatForUserTransition() {
	if a == nil {
		return
	}
	a.supportChatService().ResetForAuthChange()
	a.closeAllSupportChatInviteNotifications()
	if a.ipcClient != nil {
		_, _ = a.ipcCallError("supportchat:reset", nil, supportChatCallWait)
	}
}

func (a *App) openSilentPortalWebView(ctx context.Context, authorizeURL string) (func(), error) {
	return a.openPortalAuthWebView(ctx, authorizeURL, true)
}

func (a *App) openVisiblePortalWebView(ctx context.Context, authorizeURL string) (func(), error) {
	return a.openPortalAuthWebView(ctx, authorizeURL, false)
}

func (a *App) openPortalAuthWebView(_ context.Context, authorizeURL string, hidden bool) (func(), error) {
	if a == nil || a.app == nil {
		if hidden {
			return nil, portalauth.ErrSilentSSOInternal
		}
		return nil, errors.New("webview2 indisponivel neste processo")
	}
	urlStr := strings.TrimSpace(authorizeURL)
	if urlStr == "" {
		return nil, errors.New("URL de autorizacao vazia")
	}
	name := fmt.Sprintf("portal-sso-%d", time.Now().UnixNano())
	opts := uiWebviewWindowOptions{
		Name:   name,
		Title:  "Discovery - Autenticacao Corporativa",
		Width:  540,
		Height: 720,
		URL:    urlStr,
		Hidden: hidden,
	}
	if !hidden {
		opts.InitialPosition = uiWindowCentered
		opts.MinWidth = 420
		opts.MinHeight = 520
	}
	win := a.app.NewWebviewWindow(opts)
	if win == nil {
		if hidden {
			return nil, portalauth.ErrSilentSSOInternal
		}
		return nil, errors.New("falha ao criar janela WebView2 de SSO")
	}
	if !hidden {
		win.Show()
		win.Focus()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			win.Close()
		})
	}, nil
}

// StartPortalAuthLifecycle ativa o auto-refresh e tenta SSO silencioso/AD após o
// IPC companion estabilizar — sem bloquear o startup da janela principal.
func (a *App) StartPortalAuthLifecycle(ctx context.Context) {
	if a == nil || a.PortalAuthSvc == nil || a.RuntimeFlags.ServiceMode {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.PortalAuthSvc.StartAutoRefresh(ctx)
	go func() {
		// Pequena janela para o pipe IPC conectar antes de consultar política/SSO.
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return
			}
			if a.ipcClient != nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_, _ = a.PortalAuthSvc.TryTransparentLogin(callCtx)
	}()
}

// supportCallAuth extrai, exclusivamente em memória, o token de usuário final e o
// clientUserId da sessão ativa (usado no caminho IPC e no fallback local).
func (a *App) supportCallAuth() appsupport.CallAuth {
	if a == nil || a.PortalAuthSvc == nil {
		return appsupport.CallAuth{}
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tok, uid, ok := a.PortalAuthSvc.ActiveToken(callCtx)
	if !ok || strings.TrimSpace(tok) == "" {
		return appsupport.CallAuth{}
	}
	return appsupport.CallAuth{
		ClientUserAccessToken: tok,
		ClientUserID:          uid,
	}
}

// ── Bindings Wails v3 para o frontend ────────────────────────────────────────

func (a *App) GetPortalAuthState() PortalAuthState {
	if a == nil || a.PortalAuthSvc == nil {
		return PortalAuthState{Status: portalauth.StatusUnauthenticated}
	}
	return a.PortalAuthSvc.State()
}

func (a *App) RefreshPortalPolicy() (PortalAuthState, error) {
	if a == nil || a.PortalAuthSvc == nil {
		return PortalAuthState{Status: portalauth.StatusUnauthenticated}, portalauth.ErrNoBroker
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, portalBrokerIPCTimeout)
	defer cancel()
	_, err := a.PortalAuthSvc.FetchPolicy(callCtx)
	return a.PortalAuthSvc.State(), err
}

func (a *App) TryTransparentPortalLogin() (PortalAuthState, error) {
	if a == nil || a.PortalAuthSvc == nil {
		return PortalAuthState{Status: portalauth.StatusUnauthenticated}, portalauth.ErrNoBroker
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return a.PortalAuthSvc.TryTransparentLogin(callCtx)
}

func (a *App) StartPortalLogin(providerID string) (PortalAuthState, error) {
	if a == nil || a.PortalAuthSvc == nil {
		return PortalAuthState{Status: portalauth.StatusUnauthenticated}, portalauth.ErrNoBroker
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	return a.PortalAuthSvc.LoginInteractive(callCtx, providerID)
}

func (a *App) SwitchPortalUser(providerID string) (PortalAuthState, error) {
	if a == nil || a.PortalAuthSvc == nil {
		return PortalAuthState{Status: portalauth.StatusUnauthenticated}, portalauth.ErrNoBroker
	}
	a.resetSupportChatForUserTransition()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	st, err := a.PortalAuthSvc.SwitchUser(callCtx, providerID)
	if st.Status != portalauth.StatusAuthenticated {
		a.resetSupportChatForUserTransition()
	}
	return st, err
}

func (a *App) LogoutPortalUser() (PortalAuthState, error) {
	if a == nil || a.PortalAuthSvc == nil {
		return PortalAuthState{Status: portalauth.StatusUnauthenticated}, portalauth.ErrNoBroker
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, portalBrokerIPCTimeout)
	defer cancel()
	err := a.PortalAuthSvc.Logout(callCtx)
	a.resetSupportChatForUserTransition()
	return a.PortalAuthSvc.State(), err
}

// ── BrokerClient via Named Pipe IPC (ou chamada local em standalone) ─────────

type appPortalBrokerClient struct {
	app *App
}

func (c *appPortalBrokerClient) callRPC(ctx context.Context, method string, payload map[string]any, out any) error {
	if c == nil || c.app == nil {
		return portalauth.ErrNoBroker
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, portalBrokerIPCTimeout)
		defer cancel()
	}

	var resp map[string]any
	if c.app.ipcClient != nil {
		var err error
		resp, err = c.app.ipcClient.Request(ctx, method, payload)
		if err != nil {
			return err
		}
	} else {
		// Fallback standalone (quando o processo roda sem serviço SYSTEM separado).
		switch method {
		case "portal:getPolicy":
			resp = c.app.ipcRPCPortalGetPolicy(ctx)
		case "portal:ssoStart":
			resp = c.app.ipcRPCPortalSSOStart(payload)
		case "portal:ssoExchange":
			resp = c.app.ipcRPCPortalSSOExchange(payload)
		case "portal:ssoRefresh":
			resp = c.app.ipcRPCPortalSSORefresh(payload)
		case "portal:ssoLogout":
			resp = c.app.ipcRPCPortalSSOLogout(payload)
		case "portal:adAssert":
			return errors.New("ad assertion requer servico Discovery conectado via Named Pipe autenticado")
		default:
			return fmt.Errorf("metodo desconhecido: %s", method)
		}
	}

	if resp == nil {
		return fmt.Errorf("resposta vazia do broker para %s", method)
	}
	if ok, _ := resp["ok"].(bool); !ok {
		errMsg, _ := resp["error"].(string)
		code, _ := resp["code"].(string)
		if strings.TrimSpace(errMsg) == "" {
			errMsg = fmt.Sprintf("erro no broker (%s)", method)
		}
		if code != "" && !strings.Contains(errMsg, code) {
			return fmt.Errorf("%s: %s", code, errMsg)
		}
		return errors.New(errMsg)
	}
	if out == nil {
		return nil
	}
	raw, err := decodeIPCSupportResult(method, resp)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (c *appPortalBrokerClient) GetPolicy(ctx context.Context) (portalauth.PortalPolicy, error) {
	var out portalauth.PortalPolicy
	err := c.callRPC(ctx, "portal:getPolicy", nil, &out)
	return out, err
}

func (c *appPortalBrokerClient) StartSSO(ctx context.Context, req portalauth.StartSSORequest) (portalauth.StartSSOResponse, error) {
	var out portalauth.StartSSOResponse
	err := c.callRPC(ctx, "portal:ssoStart", map[string]any{
		"request": req,
	}, &out)
	return out, err
}

func (c *appPortalBrokerClient) ExchangeSSO(ctx context.Context, code, codeVerifier string) (portalauth.TokenResponse, error) {
	var out portalauth.TokenResponse
	err := c.callRPC(ctx, "portal:ssoExchange", map[string]any{
		"code":         code,
		"codeVerifier": codeVerifier,
	}, &out)
	return out, err
}

func (c *appPortalBrokerClient) RefreshSSO(ctx context.Context, refreshToken string) (portalauth.TokenResponse, error) {
	var out portalauth.TokenResponse
	err := c.callRPC(ctx, "portal:ssoRefresh", map[string]any{
		"refreshToken": refreshToken,
	}, &out)
	return out, err
}

func (c *appPortalBrokerClient) LogoutSSO(ctx context.Context, accessToken, refreshToken string) error {
	return c.callRPC(ctx, "portal:ssoLogout", map[string]any{
		"accessToken":  accessToken,
		"refreshToken": refreshToken,
	}, nil)
}

func (c *appPortalBrokerClient) AdAssert(ctx context.Context) (portalauth.TokenResponse, error) {
	var out portalauth.TokenResponse
	err := c.callRPC(ctx, "portal:adAssert", nil, &out)
	return out, err
}
