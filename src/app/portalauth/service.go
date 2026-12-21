package portalauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"discovery/app/core/platform"
)

const (
	StatusUnauthenticated = "unauthenticated"
	StatusAuthenticated   = "authenticated"
	StatusExpired         = "expired"

	UserSessionFileName = "user_session.dat"

	defaultInteractiveTimeout = 3 * time.Minute
	defaultSilentTimeout      = 12 * time.Second
	defaultRefreshLeeway      = 90 * time.Second
)

var (
	ErrNoBroker          = errors.New("portal auth broker indisponivel")
	ErrPortalDisabled    = errors.New("portal do cliente desabilitado pela politica")
	ErrNoProvider        = errors.New("nenhum provedor SSO configurado para este cliente")
	ErrNotAuthenticated  = errors.New("usuario final nao autenticado")
	ErrSilentSSOInternal = errors.New("sso silencioso requer interacao")
)

// PolicyProvider espelha um provedor SSO habilitado retornado pelo API Broker.
type PolicyProvider struct {
	ID           string `json:"id"`
	ProviderType string `json:"providerType"`
	DisplayName  string `json:"displayName"`
	IsDefault    bool   `json:"isDefault"`
	Issuer       string `json:"issuer,omitempty"`
}

// PortalPolicy combina a política remota do servidor com o contexto Windows local.
type PortalPolicy struct {
	ClientPortalEnabled          bool             `json:"clientPortalEnabled"`
	AgentUserAuthMode            string           `json:"agentUserAuthMode"`
	AdAgentAssertionEnabled      bool             `json:"adAgentAssertionEnabled"`
	AgentSilentSsoEnabled        bool             `json:"agentSilentSsoEnabled"`
	RequireStrongSsoForApprovals bool             `json:"requireStrongSsoForApprovals"`
	Providers                    []PolicyProvider `json:"providers"`
	JoinState                    string           `json:"joinState,omitempty"`
	WindowsUPN                   string           `json:"windowsUpn,omitempty"`
	WindowsDomain                string           `json:"windowsDomain,omitempty"`
	WindowsDisplayName           string           `json:"windowsDisplayName,omitempty"`
}

// ClientUser representa a identidade autenticada do usuário final no portal/agent.
type ClientUser struct {
	ID          string   `json:"id"`
	ClientID    string   `json:"clientId"`
	Email       string   `json:"email"`
	FullName    string   `json:"fullName"`
	PortalRole  string   `json:"portalRole,omitempty"`
	AuthMethod  string   `json:"authMethod"`
	AMR         []string `json:"amr,omitempty"`
	LastLoginAt string   `json:"lastLoginAt,omitempty"`
}

// AuthState é a visão segura de estado exposta à UI (NUNCA contém accessToken/refreshToken).
type AuthState struct {
	Status       string       `json:"status"`
	Policy       PortalPolicy `json:"policy"`
	User         *ClientUser  `json:"user,omitempty"`
	ExpiresAt    string       `json:"expiresAt,omitempty"`
	LastError    string       `json:"lastError,omitempty"`
	JoinState    string       `json:"joinState,omitempty"`
	CanSilentSSO bool         `json:"canSilentSso"`
	CanAdAssert  bool         `json:"canAdAssert"`
}

// StartSSORequest é enviado ao Broker (via IPC) para iniciar o fluxo PKCE.
type StartSSORequest struct {
	ProviderID          string `json:"providerId"`
	RedirectURI         string `json:"redirectUri"`
	CodeChallenge       string `json:"codeChallenge"`
	CodeChallengeMethod string `json:"codeChallengeMethod"`
	State               string `json:"state,omitempty"`
	LoginHint           string `json:"loginHint,omitempty"`
}

// StartSSOResponse é a resposta do Broker para iniciar navegação ao IdP.
type StartSSOResponse struct {
	BrokerAuthorizeURL string `json:"brokerAuthorizeUrl"`
	TxID               string `json:"txId"`
}

// TokenResponse é a resposta de /exchange, /refresh e /ad-assert.
type TokenResponse struct {
	AccessToken      string     `json:"accessToken"`
	RefreshToken     string     `json:"refreshToken"`
	ExpiresAt        string     `json:"expiresAt"`
	ExpiresInSeconds int        `json:"expiresInSeconds,omitempty"`
	ClientUser       ClientUser `json:"clientUser"`
}

// BrokerClient abstrai as chamadas autenticadas ao serviço (via IPC).
type BrokerClient interface {
	GetPolicy(ctx context.Context) (PortalPolicy, error)
	StartSSO(ctx context.Context, req StartSSORequest) (StartSSOResponse, error)
	ExchangeSSO(ctx context.Context, code, codeVerifier string) (TokenResponse, error)
	RefreshSSO(ctx context.Context, refreshToken string) (TokenResponse, error)
	LogoutSSO(ctx context.Context, accessToken, refreshToken string) error
	AdAssert(ctx context.Context) (TokenResponse, error)
}

// persistedSession representa o conteúdo gravado em %LOCALAPPDATA%\Discovery\user_session.dat.
// O accessToken NÃO é persistido em disco: apenas o refreshToken cifrado com DPAPI CurrentUser.
type persistedSession struct {
	ClientUserID          string   `json:"clientUserId"`
	ClientID              string   `json:"clientId"`
	Email                 string   `json:"email"`
	FullName              string   `json:"fullName"`
	PortalRole            string   `json:"portalRole,omitempty"`
	AuthMethod            string   `json:"authMethod"`
	AMR                   []string `json:"amr,omitempty"`
	RefreshTokenEncrypted string   `json:"refreshTokenEncrypted"`
	ExpiresAt             string   `json:"expiresAt"`
}

// Options configura o serviço de autenticação do portal no processo do usuário.
type Options struct {
	Broker             BrokerClient
	SessionFilePath    string
	ProtectSecret      func(string) (string, error)
	UnprotectSecret    func(string) (string, error)
	OpenBrowser        func(url string) error
	OpenSilentWebView  func(ctx context.Context, authorizeURL string) (closeFn func(), err error)
	OpenVisibleWebView func(ctx context.Context, authorizeURL string) (closeFn func(), err error)
	Now                func() time.Time
	OnStateChanged     func(AuthState)
	Logf               func(string)
	InteractiveTimeout time.Duration
	SilentTimeout      time.Duration
	RefreshLeeway      time.Duration
}

// Service gerencia a sessão do usuário final no discovery-agent.exe.
type Service struct {
	broker             BrokerClient
	sessionFilePath    string
	protectSecret      func(string) (string, error)
	unprotectSecret    func(string) (string, error)
	openBrowser        func(url string) error
	openSilentWebView  func(ctx context.Context, authorizeURL string) (func(), error)
	openVisibleWebView func(ctx context.Context, authorizeURL string) (func(), error)
	now                func() time.Time
	onStateChanged     func(AuthState)
	logf               func(string)
	interactiveTimeout time.Duration
	silentTimeout      time.Duration
	refreshLeeway      time.Duration

	mu              sync.RWMutex
	status          string
	policy          PortalPolicy
	policyLoaded    bool
	user            *ClientUser
	accessToken     string
	refreshToken    string
	accessExpiresAt time.Time
	lastError       string

	refreshMu sync.Mutex
	loginMu   sync.Mutex
}

// NewService constrói o gerenciador de sessão do portal do usuário final.
func NewService(opts Options) *Service {
	sessionPath := strings.TrimSpace(opts.SessionFilePath)
	if sessionPath == "" {
		sessionPath = filepath.Join(platform.UIDataDir(), UserSessionFileName)
	}
	protectFn := opts.ProtectSecret
	if protectFn == nil {
		protectFn = platform.ProtectUserSecret
	}
	unprotectFn := opts.UnprotectSecret
	if unprotectFn == nil {
		unprotectFn = platform.UnprotectUserSecret
	}
	openBrowserFn := opts.OpenBrowser
	if openBrowserFn == nil {
		openBrowserFn = defaultOpenBrowser
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string) {}
	}
	interactiveTimeout := opts.InteractiveTimeout
	if interactiveTimeout <= 0 {
		interactiveTimeout = defaultInteractiveTimeout
	}
	silentTimeout := opts.SilentTimeout
	if silentTimeout <= 0 {
		silentTimeout = defaultSilentTimeout
	}
	refreshLeeway := opts.RefreshLeeway
	if refreshLeeway <= 0 {
		refreshLeeway = defaultRefreshLeeway
	}
	svc := &Service{
		broker:             opts.Broker,
		sessionFilePath:    sessionPath,
		protectSecret:      protectFn,
		unprotectSecret:    unprotectFn,
		openBrowser:        openBrowserFn,
		openSilentWebView:  opts.OpenSilentWebView,
		openVisibleWebView: opts.OpenVisibleWebView,
		now:                nowFn,
		onStateChanged:     opts.OnStateChanged,
		logf:               logf,
		interactiveTimeout: interactiveTimeout,
		silentTimeout:      silentTimeout,
		refreshLeeway:      refreshLeeway,
		status:             StatusUnauthenticated,
		policy: PortalPolicy{
			AgentUserAuthMode:            "optional",
			RequireStrongSsoForApprovals: true,
			Providers:                    []PolicyProvider{},
		},
	}
	_ = svc.LoadPersistedSession()
	return svc
}

// SetWebViewLaunchers registra callbacks do Wails/WebView2 após a inicialização da UI.
func (s *Service) SetWebViewLaunchers(
	silent func(ctx context.Context, authorizeURL string) (func(), error),
	visible func(ctx context.Context, authorizeURL string) (func(), error),
) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.openSilentWebView = silent
	s.openVisibleWebView = visible
	s.mu.Unlock()
}

// SetStateListener registra callback para mudanças de estado.
func (s *Service) SetStateListener(fn func(AuthState)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onStateChanged = fn
	s.mu.Unlock()
}

// State retorna uma cópia segura do estado atual (sem segredos).
func (s *Service) State() AuthState {
	if s == nil {
		return AuthState{Status: StatusUnauthenticated}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

func (s *Service) snapshotLocked() AuthState {
	var userCopy *ClientUser
	if s.user != nil {
		u := *s.user
		if len(s.user.AMR) > 0 {
			u.AMR = append([]string(nil), s.user.AMR...)
		}
		userCopy = &u
	}
	pol := s.policy
	if pol.Providers != nil {
		pol.Providers = append([]PolicyProvider(nil), pol.Providers...)
	} else {
		pol.Providers = []PolicyProvider{}
	}
	if strings.TrimSpace(pol.AgentUserAuthMode) == "" {
		pol.AgentUserAuthMode = "optional"
	}
	expiresAt := ""
	if !s.accessExpiresAt.IsZero() {
		expiresAt = s.accessExpiresAt.UTC().Format(time.RFC3339)
	}
	canSilent := pol.ClientPortalEnabled && pol.AgentSilentSsoEnabled &&
		(pol.JoinState == platform.JoinStateAzureADJoined || pol.JoinState == platform.JoinStateHybridJoined || pol.JoinState == platform.JoinStateDomainJoined) &&
		pickOIDCProvider(pol.Providers, "") != nil
	canAdAssert := pol.ClientPortalEnabled && len(pol.Providers) == 0 && pol.AdAgentAssertionEnabled &&
		(pol.JoinState == platform.JoinStateDomainJoined || pol.JoinState == platform.JoinStateHybridJoined)
	return AuthState{
		Status:       s.status,
		Policy:       pol,
		User:         userCopy,
		ExpiresAt:    expiresAt,
		LastError:    s.lastError,
		JoinState:    pol.JoinState,
		CanSilentSSO: canSilent,
		CanAdAssert:  canAdAssert,
	}
}

func (s *Service) notifyStateLocked() (AuthState, func(AuthState)) {
	return s.snapshotLocked(), s.onStateChanged
}

func (s *Service) emitState(state AuthState, cb func(AuthState)) {
	if cb != nil {
		cb(state)
	}
}

// FetchPolicy consulta a política efetiva do agente no serviço/API.
func (s *Service) FetchPolicy(ctx context.Context) (PortalPolicy, error) {
	if s == nil || s.broker == nil {
		return PortalPolicy{}, ErrNoBroker
	}
	pol, err := s.broker.GetPolicy(ctx)
	if err != nil {
		return PortalPolicy{}, err
	}
	if pol.Providers == nil {
		pol.Providers = []PolicyProvider{}
	}
	if strings.TrimSpace(pol.AgentUserAuthMode) == "" {
		pol.AgentUserAuthMode = "optional"
	}
	s.mu.Lock()
	s.policy = pol
	s.policyLoaded = true
	st, cb := s.notifyStateLocked()
	s.mu.Unlock()
	s.emitState(st, cb)
	return pol, nil
}

// LoadPersistedSession carrega o refresh token cifrado via DPAPI CurrentUser de user_session.dat.
// Falha fechado se o arquivo não pertencer ao usuário Windows atual ou estiver corrompido.
func (s *Service) LoadPersistedSession() error {
	if s == nil {
		return nil
	}
	raw, err := os.ReadFile(s.sessionFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var saved persistedSession
	if err := json.Unmarshal(raw, &saved); err != nil {
		s.logf("[portalauth] user_session.dat corrompido; ignorando")
		return err
	}
	if strings.TrimSpace(saved.RefreshTokenEncrypted) == "" || strings.TrimSpace(saved.ClientUserID) == "" {
		return errors.New("sessao persistida incompleta")
	}
	refreshToken, err := s.unprotectSecret(saved.RefreshTokenEncrypted)
	if err != nil {
		// Outro usuário em PC compartilhado ou blob corrompido: falha fechado.
		s.logf("[portalauth] falha ao decifrar user_session.dat via DPAPI CurrentUser: " + err.Error())
		return err
	}
	if strings.TrimSpace(refreshToken) == "" {
		return errors.New("refresh token decifrado vazio")
	}
	var expiresAt time.Time
	if ts := strings.TrimSpace(saved.ExpiresAt); ts != "" {
		if parsed, perr := time.Parse(time.RFC3339, ts); perr == nil {
			expiresAt = parsed
		}
	}
	s.mu.Lock()
	s.refreshToken = refreshToken
	s.accessToken = "" // Access token nunca vem do disco; exige refresh.
	s.accessExpiresAt = expiresAt
	s.user = &ClientUser{
		ID:         saved.ClientUserID,
		ClientID:   saved.ClientID,
		Email:      saved.Email,
		FullName:   saved.FullName,
		PortalRole: saved.PortalRole,
		AuthMethod: saved.AuthMethod,
		AMR:        append([]string(nil), saved.AMR...),
	}
	// Permanece em StatusExpired até ActiveToken/RefreshNow validar o refresh token com o Broker.
	if s.status != StatusAuthenticated {
		s.status = StatusExpired
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) persistSessionLocked() error {
	if s.user == nil || strings.TrimSpace(s.refreshToken) == "" {
		return nil
	}
	enc, err := s.protectSecret(s.refreshToken)
	if err != nil {
		return fmt.Errorf("proteger refresh token DPAPI CurrentUser: %w", err)
	}
	payload := persistedSession{
		ClientUserID:          s.user.ID,
		ClientID:              s.user.ClientID,
		Email:                 s.user.Email,
		FullName:              s.user.FullName,
		PortalRole:            s.user.PortalRole,
		AuthMethod:            s.user.AuthMethod,
		AMR:                   append([]string(nil), s.user.AMR...),
		RefreshTokenEncrypted: enc,
		ExpiresAt:             s.accessExpiresAt.UTC().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.sessionFilePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := s.sessionFilePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.sessionFilePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *Service) removePersistedSession() {
	if s == nil || strings.TrimSpace(s.sessionFilePath) == "" {
		return
	}
	_ = os.Remove(s.sessionFilePath)
}

func (s *Service) applyTokenResponse(tok TokenResponse) (AuthState, error) {
	if strings.TrimSpace(tok.AccessToken) == "" {
		return s.State(), errors.New("resposta do broker sem accessToken")
	}
	expiresAt := s.parseTokenExpiry(tok)

	s.mu.Lock()
	u := tok.ClientUser
	s.user = &u
	s.accessToken = strings.TrimSpace(tok.AccessToken)
	if rt := strings.TrimSpace(tok.RefreshToken); rt != "" {
		s.refreshToken = rt
	}
	s.accessExpiresAt = expiresAt
	s.status = StatusAuthenticated
	s.lastError = ""
	if err := s.persistSessionLocked(); err != nil {
		// Falha ao persistir refresh token não invalida o token em memória,
		// mas registra aviso (ex.: ambiente não-Windows em testes sem mock).
		s.logf("[portalauth] aviso ao persistir user_session.dat: " + err.Error())
	}
	st, cb := s.notifyStateLocked()
	s.mu.Unlock()
	s.emitState(st, cb)
	return st, nil
}

func (s *Service) parseTokenExpiry(tok TokenResponse) time.Time {
	if raw := strings.TrimSpace(tok.ExpiresAt); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t
		}
	}
	if tok.ExpiresInSeconds > 0 {
		return s.now().Add(time.Duration(tok.ExpiresInSeconds) * time.Second)
	}
	return s.now().Add(15 * time.Minute)
}

// ActiveToken devolve o accessToken em memória e o clientUserId, renovando via
// refreshToken automaticamente quando necessário.
func (s *Service) ActiveToken(ctx context.Context) (accessToken, clientUserID string, ok bool) {
	if s == nil {
		return "", "", false
	}
	now := s.now()
	s.mu.RLock()
	tok := s.accessToken
	uid := ""
	if s.user != nil {
		uid = s.user.ID
	}
	rt := s.refreshToken
	exp := s.accessExpiresAt
	status := s.status
	s.mu.RUnlock()

	if status == StatusAuthenticated && tok != "" && (exp.IsZero() || exp.Sub(now) > s.refreshLeeway) {
		return tok, uid, true
	}
	if rt == "" {
		return "", "", false
	}
	if _, err := s.RefreshNow(ctx); err != nil {
		return "", "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.status != StatusAuthenticated || s.accessToken == "" || s.user == nil {
		return "", "", false
	}
	return s.accessToken, s.user.ID, true
}

// RefreshNow renova a sessão atual com singleflight mutex (evita corrida de rotação).
func (s *Service) RefreshNow(ctx context.Context) (AuthState, error) {
	if s == nil || s.broker == nil {
		return AuthState{Status: StatusUnauthenticated}, ErrNoBroker
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	now := s.now()
	s.mu.RLock()
	tok := s.accessToken
	rt := s.refreshToken
	exp := s.accessExpiresAt
	status := s.status
	authMethod := ""
	if s.user != nil {
		authMethod = s.user.AuthMethod
	}
	s.mu.RUnlock()

	if status == StatusAuthenticated && tok != "" && !exp.IsZero() && exp.Sub(now) > s.refreshLeeway {
		return s.State(), nil
	}
	if rt == "" {
		return s.State(), ErrNotAuthenticated
	}

	resp, err := s.broker.RefreshSSO(ctx, rt)
	if err != nil {
		if authMethod == "ad_agent_asserted" {
			// Para ad_agent_asserted expirado, tenta re-asserção se a política ainda permitir.
			if pol, polErr := s.FetchPolicy(ctx); polErr == nil && pol.ClientPortalEnabled && len(pol.Providers) == 0 && pol.AdAgentAssertionEnabled {
				if adResp, adErr := s.broker.AdAssert(ctx); adErr == nil {
					return s.applyTokenResponse(adResp)
				}
			}
		}
		s.expireSession(err.Error())
		return s.State(), err
	}
	return s.applyTokenResponse(resp)
}

func (s *Service) expireSession(reason string) {
	s.mu.Lock()
	s.accessToken = ""
	s.refreshToken = ""
	s.accessExpiresAt = time.Time{}
	s.status = StatusExpired
	s.lastError = strings.TrimSpace(reason)
	st, cb := s.notifyStateLocked()
	s.mu.Unlock()
	s.removePersistedSession()
	s.emitState(st, cb)
}

// StartAutoRefresh executa um ticker em background para renovar o access token antes de vencer.
func (s *Service) StartAutoRefresh(ctx context.Context) {
	if s == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.mu.RLock()
				hasRT := s.refreshToken != ""
				needsRefresh := hasRT && (s.accessToken == "" || s.accessExpiresAt.IsZero() || s.accessExpiresAt.Sub(s.now()) <= s.refreshLeeway)
				s.mu.RUnlock()
				if needsRefresh {
					rCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
					_, _ = s.RefreshNow(rCtx)
					cancel()
				}
			}
		}
	}()
}

// TryTransparentLogin aplica a ordem estrita de precedência do Agent:
// 1. Sessão persistida (DPAPI CurrentUser) -> refresh
// 2. Entra PRT / OIDC (WebView2 silencioso)
// 3. IdP federado (se configurado, nunca cai em ad_agent_asserted)
// 4. ad_agent_asserted (APENAS se nenhum provedor SSO criptográfico estiver configurado)
// 5. Machine Fallback (StatusUnauthenticated)
func (s *Service) TryTransparentLogin(ctx context.Context) (AuthState, error) {
	if s == nil || s.broker == nil {
		return AuthState{Status: StatusUnauthenticated}, ErrNoBroker
	}

	if tok, _, ok := s.ActiveToken(ctx); ok && tok != "" {
		_, _ = s.FetchPolicy(ctx)
		return s.State(), nil
	}

	pol, err := s.FetchPolicy(ctx)
	if err != nil {
		return s.State(), err
	}
	if !pol.ClientPortalEnabled {
		return s.State(), nil
	}

	// Precedência: se houver provedores criptográficos configurados, tenta SSO silencioso
	// (Entra PRT / Hybrid AD via WebView2) e NUNCA faz fallback para ad_agent_asserted.
	if len(pol.Providers) > 0 {
		oidcProv := pickOIDCProvider(pol.Providers, "")
		canSilent := oidcProv != nil && pol.AgentSilentSsoEnabled &&
			(pol.JoinState == platform.JoinStateAzureADJoined ||
				pol.JoinState == platform.JoinStateHybridJoined ||
				pol.JoinState == platform.JoinStateDomainJoined)

		if canSilent {
			s.mu.RLock()
			hasSilentRunner := s.openSilentWebView != nil
			s.mu.RUnlock()
			if hasSilentRunner {
				if st, silentErr := s.loginWithOptions(ctx, oidcProv.ID, loginFlowOptions{
					silent:    true,
					loginHint: pol.WindowsUPN,
				}); silentErr == nil {
					return st, nil
				} else {
					s.logf("[portalauth] SSO silencioso nao concluiu sem interacao: " + silentErr.Error())
				}
			}
		}
		return s.State(), nil
	}

	// Guard 2: ad_agent_asserted somente quando NÃO há provedor SSO criptográfico configurado.
	if pol.AdAgentAssertionEnabled && (pol.JoinState == platform.JoinStateDomainJoined || pol.JoinState == platform.JoinStateHybridJoined) {
		resp, adErr := s.broker.AdAssert(ctx)
		if adErr != nil {
			s.logf("[portalauth] ad_agent_asserted recusado: " + adErr.Error())
			s.mu.Lock()
			s.lastError = adErr.Error()
			st, cb := s.notifyStateLocked()
			s.mu.Unlock()
			s.emitState(st, cb)
			return st, adErr
		}
		return s.applyTokenResponse(resp)
	}

	return s.State(), nil
}

// LoginInteractive inicia fluxo interativo Broker + loopback 127.0.0.1:0 + PKCE S256.
func (s *Service) LoginInteractive(ctx context.Context, providerID string) (AuthState, error) {
	if s == nil || s.broker == nil {
		return AuthState{Status: StatusUnauthenticated}, ErrNoBroker
	}
	pol, err := s.FetchPolicy(ctx)
	if err != nil {
		return s.State(), err
	}
	if !pol.ClientPortalEnabled {
		return s.State(), ErrPortalDisabled
	}
	if len(pol.Providers) == 0 {
		// Sem provedor SSO: se ad_agent_asserted estiver habilitado em domínio AD, permite assert explícito.
		if pol.AdAgentAssertionEnabled && (pol.JoinState == platform.JoinStateDomainJoined || pol.JoinState == platform.JoinStateHybridJoined) {
			resp, adErr := s.broker.AdAssert(ctx)
			if adErr != nil {
				return s.State(), adErr
			}
			return s.applyTokenResponse(resp)
		}
		return s.State(), ErrNoProvider
	}
	selected := pickProvider(pol.Providers, providerID)
	if selected == nil {
		return s.State(), ErrNoProvider
	}
	return s.loginWithOptions(ctx, selected.ID, loginFlowOptions{
		silent:    false,
		loginHint: pol.WindowsUPN,
	})
}

// SwitchUser encerra a sessão atual e abre fluxo interativo para trocar de conta.
func (s *Service) SwitchUser(ctx context.Context, providerID string) (AuthState, error) {
	_ = s.Logout(ctx)
	pol, err := s.FetchPolicy(ctx)
	if err != nil {
		return s.State(), err
	}
	if !pol.ClientPortalEnabled {
		return s.State(), ErrPortalDisabled
	}
	if len(pol.Providers) == 0 {
		return s.State(), ErrNoProvider
	}
	selected := pickProvider(pol.Providers, providerID)
	if selected == nil {
		return s.State(), ErrNoProvider
	}
	return s.loginWithOptions(ctx, selected.ID, loginFlowOptions{
		silent:       false,
		forceSelect:  true,
		useBrowserIf: true,
	})
}

// Logout revoga a sessão no Broker (best-effort) e remove os dados locais do usuário atual.
func (s *Service) Logout(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	accessTok := s.accessToken
	refreshTok := s.refreshToken
	s.accessToken = ""
	s.refreshToken = ""
	s.accessExpiresAt = time.Time{}
	s.user = nil
	s.status = StatusUnauthenticated
	s.lastError = ""
	st, cb := s.notifyStateLocked()
	s.mu.Unlock()

	s.removePersistedSession()
	s.emitState(st, cb)

	if s.broker != nil && (accessTok != "" || refreshTok != "") {
		lCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return s.broker.LogoutSSO(lCtx, accessTok, refreshTok)
	}
	return nil
}

type loginFlowOptions struct {
	silent       bool
	forceSelect  bool
	useBrowserIf bool
	loginHint    string
}

func (s *Service) loginWithOptions(ctx context.Context, providerID string, opts loginFlowOptions) (AuthState, error) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()

	codeVerifier, codeChallenge, err := generatePKCE()
	if err != nil {
		return s.State(), fmt.Errorf("gerar PKCE: %w", err)
	}
	stateNonce, err := randomURLToken(24)
	if err != nil {
		return s.State(), fmt.Errorf("gerar state: %w", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return s.State(), fmt.Errorf("abrir listener loopback: %w", err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", addr.Port)

	type callbackResult struct {
		code string
		err  error
	}
	resultCh := make(chan callbackResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		gotState := q.Get("state")
		if len(gotState) != len(stateNonce) || subtle.ConstantTimeCompare([]byte(gotState), []byte(stateNonce)) != 1 {
			writeLoopbackHTML(w, http.StatusBadRequest, "Falha de autenticacao", "Parametro state invalido.")
			select {
			case resultCh <- callbackResult{err: errors.New("state PKCE invalido no callback")}:
			default:
			}
			return
		}
		if errCode := strings.TrimSpace(q.Get("error")); errCode != "" {
			desc := strings.TrimSpace(q.Get("error_description"))
			msg := errCode
			if desc != "" {
				msg = errCode + ": " + desc
			}
			writeLoopbackHTML(w, http.StatusBadRequest, "Autenticacao nao concluida", msg)
			select {
			case resultCh <- callbackResult{err: fmt.Errorf("%s", msg)}:
			default:
			}
			return
		}
		code := strings.TrimSpace(q.Get("code"))
		if code == "" {
			writeLoopbackHTML(w, http.StatusBadRequest, "Falha de autenticacao", "Codigo de autorizacao ausente.")
			select {
			case resultCh <- callbackResult{err: errors.New("codigo de autorizacao ausente no callback")}:
			default:
			}
			return
		}
		writeLoopbackHTML(w, http.StatusOK, "Login concluido", "Autenticacao concluida com sucesso. Voce pode fechar esta janela e retornar ao Discovery.")
		select {
		case resultCh <- callbackResult{code: code}:
		default:
		}
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		_ = ln.Close()
	}()

	startResp, err := s.broker.StartSSO(ctx, StartSSORequest{
		ProviderID:          providerID,
		RedirectURI:         redirectURI,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: "S256",
		State:               stateNonce,
		LoginHint:           strings.TrimSpace(opts.loginHint),
	})
	if err != nil {
		return s.State(), err
	}
	authURL := strings.TrimSpace(startResp.BrokerAuthorizeURL)
	if authURL == "" {
		return s.State(), errors.New("brokerAuthorizeUrl vazio")
	}

	if opts.silent {
		authURL = appendQueryParam(authURL, "prompt", "none")
	} else if opts.forceSelect {
		authURL = appendQueryParam(authURL, "prompt", "select_account")
	}

	timeout := s.interactiveTimeout
	if opts.silent {
		timeout = s.silentTimeout
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, timeout)
	defer cancelWait()

	var closeWebView func()
	defer func() {
		if closeWebView != nil {
			closeWebView()
		}
	}()

	s.mu.RLock()
	silentRunner := s.openSilentWebView
	visibleRunner := s.openVisibleWebView
	browserRunner := s.openBrowser
	s.mu.RUnlock()

	if opts.silent {
		if silentRunner == nil {
			return s.State(), ErrSilentSSOInternal
		}
		cf, runErr := silentRunner(waitCtx, authURL)
		if runErr != nil {
			return s.State(), runErr
		}
		closeWebView = cf
	} else if visibleRunner != nil && !opts.useBrowserIf {
		cf, runErr := visibleRunner(waitCtx, authURL)
		if runErr != nil {
			// Fallback limpo para o navegador padrão se WebView2 falhar ao abrir.
			if err := browserRunner(authURL); err != nil {
				return s.State(), fmt.Errorf("abrir navegador/WebView2: %w", err)
			}
		} else {
			closeWebView = cf
		}
	} else {
		if err := browserRunner(authURL); err != nil {
			return s.State(), fmt.Errorf("abrir navegador para login SSO: %w", err)
		}
	}

	var code string
	select {
	case res := <-resultCh:
		if res.err != nil {
			return s.State(), res.err
		}
		code = res.code
	case <-waitCtx.Done():
		if opts.silent {
			return s.State(), ErrSilentSSOInternal
		}
		return s.State(), fmt.Errorf("tempo esgotado aguardando conclusao do login SSO: %w", waitCtx.Err())
	}

	tokResp, err := s.broker.ExchangeSSO(ctx, code, codeVerifier)
	if err != nil {
		return s.State(), err
	}
	return s.applyTokenResponse(tokResp)
}

func generatePKCE() (verifier, challenge string, err error) {
	verifier, err = randomURLToken(48)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomURLToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pickProvider(providers []PolicyProvider, id string) *PolicyProvider {
	id = strings.TrimSpace(id)
	if id != "" {
		for i := range providers {
			if strings.EqualFold(strings.TrimSpace(providers[i].ID), id) {
				p := providers[i]
				return &p
			}
		}
		return nil
	}
	for i := range providers {
		if providers[i].IsDefault {
			p := providers[i]
			return &p
		}
	}
	if len(providers) > 0 {
		p := providers[0]
		return &p
	}
	return nil
}

func pickOIDCProvider(providers []PolicyProvider, id string) *PolicyProvider {
	if id != "" {
		p := pickProvider(providers, id)
		if p != nil && strings.EqualFold(p.ProviderType, "oidc") {
			return p
		}
	}
	for i := range providers {
		if providers[i].IsDefault && strings.EqualFold(providers[i].ProviderType, "oidc") {
			p := providers[i]
			return &p
		}
	}
	for i := range providers {
		if strings.EqualFold(providers[i].ProviderType, "oidc") {
			p := providers[i]
			return &p
		}
	}
	return nil
}

func appendQueryParam(rawURL, key, value string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	if q.Get(key) == "" {
		q.Set(key, value)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func writeLoopbackHTML(w http.ResponseWriter, status int, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="pt-BR"><head><meta charset="utf-8"><title>%s</title><style>body{font-family:system-ui,sans-serif;background:#0f172a;color:#f8fafc;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}main{max-width:440px;padding:28px;border-radius:12px;background:#1e293b;border:1px solid #334155;text-align:center}h1{font-size:18px;margin:0 0 10px}p{font-size:14px;color:#cbd5e1;margin:0;line-height:1.5}</style></head><body><main><h1>%s</h1><p>%s</p></main></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(message))
}

func defaultOpenBrowser(targetURL string) error {
	u, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("URL invalida para abrir no navegador")
	}
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u.String()).Start()
	case "darwin":
		return exec.Command("open", u.String()).Start()
	default:
		return exec.Command("xdg-open", u.String()).Start()
	}
}
