//go:build windows

package terminal

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ── Run-As do terminal (SYSTEM ↔ Usuário ↔ Usuário Admin ↔ Outro usuário) ──
//
// O shell do terminal remoto suporta quatro identidades no Windows:
//   - RunAsSystem / RunAsInherit: herda a identidade do processo do agente
//     (SYSTEM quando o agent-service roda como serviço).
//   - RunAsUser: token primário do usuário logado (sessão de console física ou
//     RDP ativa). Com UAC ativo, WTSQueryUserToken retorna o token filtrado
//     (Medium IL). Sem usuário disponível: falha fechado (F13).
//   - RunAsAdmin: mesmo usuário logado, porém com o token ELEVADO (High IL)
//     obtido via TokenLinkedToken quando há split token UAC. Se o usuário
//     logado não for administrador, mantém como usuário padrão ("user") e
//     preenche Warning para alertar o operador (sem derrubar o console).
//   - RunAsCustom: logon explícito via LogonUserW com credenciais informadas
//     pelo operador (nunca cacheadas nem logadas).
//
// Segurança:
//   - Para user/admin/system, nenhum token vem do servidor.
//   - Para custom, a senha é usada apenas na chamada LogonUserW e nunca é
//     registrada em log, persistida em disco ou passada em CLI args.

type RunAs string

const (
	RunAsInherit RunAs = ""
	RunAsSystem  RunAs = "system"
	RunAsUser    RunAs = "user"
	RunAsAdmin   RunAs = "admin"
	RunAsCustom  RunAs = "custom"
)

// RunAsCredentials carrega credenciais para spawn como usuário específico (runAs=custom).
// Nunca deve ser serializada em logs ou passada em argumentos de linha de comando.
type RunAsCredentials struct {
	Username string `json:"username"`
	Domain   string `json:"domain,omitempty"`
	Password string `json:"password"`
	Elevate  bool   `json:"elevate"`
}

// RunAsEffectiveInfo descreve a identidade efetiva do console criado.
type RunAsEffectiveInfo struct {
	RunAs    string `json:"runAs"`
	Elevated bool   `json:"elevated"`
	Identity string `json:"identity,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

// ParseRunAs converte a string recebida do servidor (session.Meta["runAs"])
// em RunAs. Valores inválidos são mapeados para RunAsInherit.
func ParseRunAs(s string) RunAs {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "system":
		return RunAsSystem
	case "user":
		return RunAsUser
	case "admin":
		return RunAsAdmin
	case "custom":
		return RunAsCustom
	default:
		return RunAsInherit // "", "inherit", desconhecidos
	}
}

// ValidRunAs reporta se a string é um valor reconhecido de runAs.
func ValidRunAs(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "inherit", "system", "user", "admin", "custom":
		return true
	}
	return false
}

const (
	tokenPrimary          = 1 // TokenType
	securityImpersonation = 2 // SECURITY_IMPERSONATION
	maximumAllowed        = 0x02000000

	// TOKEN_ELEVATION_TYPE
	tokenElevationTypeDefault = 1
	tokenElevationTypeFull    = 2
	tokenElevationTypeLimited = 3

	// LogonUserW
	logon32LogonInteractive = 2
	logon32ProviderDefault  = 0
)

var (
	wtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")
	advapi32 = windows.NewLazySystemDLL("advapi32.dll")
	userenv  = windows.NewLazySystemDLL("userenv.dll")

	procWTSQueryUserToken       = wtsapi32.NewProc("WTSQueryUserToken")
	procDuplicateTokenEx        = advapi32.NewProc("DuplicateTokenEx")
	procLogonUserW              = advapi32.NewProc("LogonUserW")
	procCreateEnvironmentBlock  = userenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock = userenv.NewProc("DestroyEnvironmentBlock")
)

// resolveUserTokenFn é injetável em teste para RunAsUser.
var resolveUserTokenFn = resolveUserToken

// resolveAdminTokenFn é injetável em teste para RunAsAdmin.
var resolveAdminTokenFn = resolveAdminUserToken

type userTokenCacheEntry struct {
	tok            windows.Token
	session        uint32
	ident          string
	effectiveRunAs string
	elevated       bool
	warning        string
	expires        time.Time
}

var (
	userTokenMu    sync.Mutex
	userTokenCache = map[RunAs]*userTokenCacheEntry{}
)

const userTokenCacheTTL = 30 * time.Second

// runAsResolution é o resultado da resolução de identidade para uma sessão.
type runAsResolution struct {
	tok            windows.Token // 0 = herdado (SYSTEM/usuário do agente)
	closeTok       func()        // fecha o token quando NÃO vem do cache
	identity       string        // "DOMINIO\usuario" ou "NT AUTHORITY\SYSTEM"
	effectiveRunAs string        // "user" | "admin" | "system" | "custom" | "inherit"
	elevated       bool          // true quando elevado (Admin/SYSTEM)
	warning        string        // aviso não-fatal (ex.: user não é admin -> mantido como user)
}

func (r runAsResolution) info() RunAsEffectiveInfo {
	return RunAsEffectiveInfo{
		RunAs:    r.effectiveRunAs,
		Elevated: r.elevated,
		Identity: r.identity,
		Warning:  r.warning,
	}
}

// resolveRunAs traduz o pedido em token (sem credenciais customizadas).
func resolveRunAs(ra RunAs) (runAsResolution, error) {
	return resolveRunAsWithCreds(ra, nil)
}

// resolveRunAsWithCreds traduz o pedido em token, aceitando credenciais
// explícitas quando ra == RunAsCustom.
func resolveRunAsWithCreds(ra RunAs, creds *RunAsCredentials) (runAsResolution, error) {
	switch ra {
	case RunAsCustom:
		return resolveCustomUserToken(creds)

	case RunAsAdmin:
		if !isProcessSystem() {
			ident := currentProcessUserName()
			if isCurrentProcessElevated() {
				return runAsResolution{
					identity:       ident,
					effectiveRunAs: "admin",
					elevated:       true,
				}, nil
			}
			return runAsResolution{
				identity:       ident,
				effectiveRunAs: "user",
				elevated:       false,
				warning:        "O agente não está em modo serviço SYSTEM; o console foi mantido como usuário padrão.",
			}, nil
		}
		entry, err := cachedTokenEntry(RunAsAdmin)
		if err != nil || entry == nil || entry.tok == 0 {
			log.Printf("[terminal] runAs=admin NEGADO (fail-closed): nenhuma sessão de usuário ativa: %v", err)
			return runAsResolution{}, fmt.Errorf("runAs=admin indisponivel: nenhuma sessao de usuario ativa: %w", err)
		}
		return runAsResolution{
			tok:            entry.tok,
			closeTok:       nil, // cache é o dono do handle
			identity:       entry.ident,
			effectiveRunAs: entry.effectiveRunAs,
			elevated:       entry.elevated,
			warning:        entry.warning,
		}, nil

	case RunAsUser:
		if !isProcessSystem() {
			return runAsResolution{
				identity:       currentProcessUserName(),
				effectiveRunAs: "user",
				elevated:       isCurrentProcessElevated(),
			}, nil
		}
		entry, err := cachedTokenEntry(RunAsUser)
		if err != nil || entry == nil || entry.tok == 0 {
			log.Printf("[terminal] runAs=user NEGADO (fail-closed): nenhuma sessão de usuário ativa: %v — sessão de terminal NÃO nasce como SYSTEM", err)
			return runAsResolution{}, fmt.Errorf("runAs=user indisponivel: nenhuma sessao de usuario ativa: %w", err)
		}
		return runAsResolution{
			tok:            entry.tok,
			closeTok:       nil, // cache é o dono do handle
			identity:       entry.ident,
			effectiveRunAs: "user",
			elevated:       entry.elevated,
		}, nil

	default:
		ident := currentProcessUserName()
		if ident == "" && isProcessSystem() {
			ident = `NT AUTHORITY\SYSTEM`
		}
		return runAsResolution{
			identity:       ident,
			effectiveRunAs: EffectiveRunAs(ra),
			elevated:       isProcessSystem() || isCurrentProcessElevated(),
		}, nil
	}
}

// cachedTokenEntry devolve a entrada em cache para RunAsUser ou RunAsAdmin.
// O CALLER NÃO fecha o handle retornado — o cache é o dono.
func cachedTokenEntry(mode RunAs) (*userTokenCacheEntry, error) {
	userTokenMu.Lock()
	defer userTokenMu.Unlock()
	if cur := userTokenCache[mode]; cur != nil && time.Now().Before(cur.expires) {
		return cur, nil
	}

	var next *userTokenCacheEntry
	var err error
	if mode == RunAsAdmin {
		next, err = resolveAdminTokenFn()
	} else {
		tok, session, ident, rerr := resolveUserTokenFn()
		if rerr != nil {
			err = rerr
		} else if tok != 0 {
			next = &userTokenCacheEntry{
				tok:            tok,
				session:        session,
				ident:          cleanAccountName(ident),
				effectiveRunAs: "user",
				elevated:       tok.IsElevated(),
			}
		}
	}

	if err != nil || next == nil || next.tok == 0 {
		if old := userTokenCache[mode]; old != nil && old.tok != 0 {
			_ = old.tok.Close()
		}
		delete(userTokenCache, mode)
		return nil, err
	}

	if old := userTokenCache[mode]; old != nil && old.tok != 0 {
		_ = old.tok.Close()
	}
	next.expires = time.Now().Add(userTokenCacheTTL)
	userTokenCache[mode] = next
	return next, nil
}

// resetUserTokenCache invalida o cache (teste/força nova resolução).
func resetUserTokenCache() {
	userTokenMu.Lock()
	for k, e := range userTokenCache {
		if e != nil && e.tok != 0 {
			_ = e.tok.Close()
		}
		delete(userTokenCache, k)
	}
	userTokenMu.Unlock()
}

// cleanAccountName remove o prefixo legado "user " quando presente (mantido por
// compatibilidade com testes/mocks antigos de resolveUserTokenFn).
func cleanAccountName(s string) string {
	return strings.TrimPrefix(s, "user ")
}

// resolveUserToken resolve o token primário (padrão/filtrado) do usuário logado.
func resolveUserToken() (windows.Token, uint32, string, error) {
	var lastErr error
	if session := windows.WTSGetActiveConsoleSessionId(); session != 0xFFFFFFFF && session != 0 {
		if tok, s, ident, err := resolveTokenForSession(session); err == nil {
			return tok, s, ident, nil
		} else {
			lastErr = err
		}
	}
	for _, session := range enumerateActiveWTSSessions() {
		if tok, s, ident, err := resolveTokenForSession(session); err == nil {
			return tok, s, ident, nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("nenhuma sessao de usuario ativa (console ou RDP)")
	}
	return 0, 0, "", lastErr
}

// resolveAdminUserToken resolve o token primário ELEVADO do usuário logado.
// Se o usuário logado não for administrador, devolve o token padrão com
// effectiveRunAs="user" e Warning (sem derrubar o console).
func resolveAdminUserToken() (*userTokenCacheEntry, error) {
	var lastErr error
	trySession := func(session uint32) (*userTokenCacheEntry, error) {
		if session == 0xFFFFFFFF || session == 0 {
			return nil, errors.New("sessao invalida")
		}
		imp, err := queryWTSImpersonationToken(session)
		if err != nil {
			return nil, err
		}
		defer func() { _ = imp.Close() }()

		primary, elevated, warn, err := elevateOrKeepUserToken(
			imp,
			"O usuário logado não possui privilégios de administrador. O console foi mantido como usuário padrão.",
		)
		if err != nil {
			return nil, err
		}
		ident := tokenUserName(primary)
		if ident == "" {
			ident = fmt.Sprintf("session %d", session)
		}
		eff := "user"
		if elevated {
			eff = "admin"
		}
		return &userTokenCacheEntry{
			tok:            primary,
			session:        session,
			ident:          ident,
			effectiveRunAs: eff,
			elevated:       elevated,
			warning:        warn,
		}, nil
	}

	if session := windows.WTSGetActiveConsoleSessionId(); session != 0xFFFFFFFF && session != 0 {
		if e, err := trySession(session); err == nil {
			return e, nil
		} else {
			lastErr = err
		}
	}
	for _, session := range enumerateActiveWTSSessions() {
		if e, err := trySession(session); err == nil {
			return e, nil
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("nenhuma sessao de usuario ativa (console ou RDP)")
	}
	return nil, lastErr
}

func queryWTSImpersonationToken(session uint32) (windows.Token, error) {
	var raw uintptr
	r1, _, callErr := procWTSQueryUserToken.Call(
		uintptr(session),
		uintptr(unsafe.Pointer(&raw)),
	)
	if r1 == 0 {
		return 0, fmt.Errorf("WTSQueryUserToken(%d): %v", session, callErr)
	}
	return windows.Token(raw), nil
}

// duplicatePrimaryToken duplica um token de impersonação ou primário em TokenPrimary.
func duplicatePrimaryToken(src windows.Token) (windows.Token, error) {
	var primary windows.Token
	r1, _, callErr := procDuplicateTokenEx.Call(
		uintptr(src),
		uintptr(maximumAllowed),
		0,
		uintptr(securityImpersonation),
		uintptr(tokenPrimary),
		uintptr(unsafe.Pointer(&primary)),
	)
	if r1 == 0 || primary == 0 {
		return 0, fmt.Errorf("DuplicateTokenEx: %v", callErr)
	}
	return primary, nil
}

// elevateOrKeepUserToken tenta obter o token primário ELEVADO a partir de src:
//   - TokenElevationTypeFull: já elevado -> duplica src.
//   - TokenElevationTypeLimited (UAC split token): obtém GetLinkedToken() -> duplica.
//   - TokenElevationTypeDefault: se IsElevated() -> duplica; senão (não-admin),
//     mantém token padrão e retorna elevated=false + nonAdminWarning.
func elevateOrKeepUserToken(src windows.Token, nonAdminWarning string) (windows.Token, bool, string, error) {
	elevType, err := tokenElevationType(src)
	if err == nil {
		switch elevType {
		case tokenElevationTypeFull:
			p, derr := duplicatePrimaryToken(src)
			if derr != nil {
				return 0, false, "", derr
			}
			return p, true, "", nil

		case tokenElevationTypeLimited:
			linked, lerr := src.GetLinkedToken()
			if lerr == nil && linked != 0 {
				defer func() { _ = linked.Close() }()
				p, derr := duplicatePrimaryToken(linked)
				if derr == nil && p.IsElevated() {
					return p, true, "", nil
				}
				if p != 0 {
					_ = p.Close()
				}
			}
			// Fallback para token padrão com aviso caso GetLinkedToken falhe.
			p, derr := duplicatePrimaryToken(src)
			if derr != nil {
				return 0, false, "", derr
			}
			return p, p.IsElevated(), nonAdminWarning, nil
		}
	}

	// TokenElevationTypeDefault (UAC desabilitado ou conta não-admin)
	p, derr := duplicatePrimaryToken(src)
	if derr != nil {
		return 0, false, "", derr
	}
	if p.IsElevated() {
		return p, true, "", nil
	}
	return p, false, nonAdminWarning, nil
}

func tokenElevationType(tok windows.Token) (uint32, error) {
	var elevType uint32
	var retLen uint32
	err := windows.GetTokenInformation(
		tok,
		windows.TokenElevationType,
		(*byte)(unsafe.Pointer(&elevType)),
		uint32(unsafe.Sizeof(elevType)),
		&retLen,
	)
	if err != nil {
		return 0, err
	}
	return elevType, nil
}

// parseLogonCredentials separa usuário e domínio para LogonUserW:
//   - domain explícito: usa (user, domain)
//   - "DOMINIO\usuario": usa (usuario, DOMINIO)
//   - "usuario@dominio" (UPN): usa (usuario@dominio, "") -> LogonUserW exige NULL para domain!
//   - "usuario": usa (usuario, ".") -> conta local
func parseLogonCredentials(username, domain string) (user string, dom string, isUPN bool) {
	u := strings.TrimSpace(username)
	d := strings.TrimSpace(domain)
	if d != "" {
		return u, d, false
	}
	if idx := strings.IndexByte(u, '\\'); idx > 0 && idx < len(u)-1 {
		return u[idx+1:], u[:idx], false
	}
	if strings.Contains(u, "@") {
		return u, "", true
	}
	return u, ".", false
}

// resolveCustomUserToken autentica o usuário informado via LogonUserW.
// Nunca loga a senha e nunca coloca o token em cache.
func resolveCustomUserToken(creds *RunAsCredentials) (runAsResolution, error) {
	if creds == nil || strings.TrimSpace(creds.Username) == "" || creds.Password == "" {
		return runAsResolution{}, errors.New("credenciais incompletas para runAs=custom")
	}
	if !isProcessSystem() {
		return runAsResolution{}, errors.New("executar como outro usuário requer o agente rodando como serviço SYSTEM")
	}

	user, dom, isUPN := parseLogonCredentials(creds.Username, creds.Domain)
	userPtr, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return runAsResolution{}, fmt.Errorf("usuario invalido: %w", err)
	}
	var domPtr *uint16
	if !isUPN && dom != "" {
		domPtr, err = windows.UTF16PtrFromString(dom)
		if err != nil {
			return runAsResolution{}, fmt.Errorf("dominio invalido: %w", err)
		}
	}
	passPtr, err := windows.UTF16PtrFromString(creds.Password)
	if err != nil {
		return runAsResolution{}, fmt.Errorf("senha invalida: %w", err)
	}

	var logonTok windows.Token
	r1, _, callErr := procLogonUserW.Call(
		uintptr(unsafe.Pointer(userPtr)),
		uintptr(unsafe.Pointer(domPtr)),
		uintptr(unsafe.Pointer(passPtr)),
		uintptr(logon32LogonInteractive),
		uintptr(logon32ProviderDefault),
		uintptr(unsafe.Pointer(&logonTok)),
	)
	if r1 == 0 || logonTok == 0 {
		return runAsResolution{}, formatLogonError(callErr)
	}

	var finalTok windows.Token
	var elevated bool
	var warn string
	if creds.Elevate {
		var eerr error
		finalTok, elevated, warn, eerr = elevateOrKeepUserToken(
			logonTok,
			"Autenticado com sucesso, mas este usuário não possui privilégios de administrador. O console foi iniciado sem elevação.",
		)
		_ = logonTok.Close()
		if eerr != nil {
			return runAsResolution{}, fmt.Errorf("preparando token elevado: %w", eerr)
		}
	} else {
		finalTok = logonTok
		elevated = finalTok.IsElevated()
	}

	ident := tokenUserName(finalTok)
	if ident == "" {
		if dom != "" && dom != "." {
			ident = dom + `\` + user
		} else {
			ident = user
		}
	}

	return runAsResolution{
		tok:            finalTok,
		closeTok:       func() { _ = finalTok.Close() },
		identity:       ident,
		effectiveRunAs: "custom",
		elevated:       elevated,
		warning:        warn,
	}, nil
}

func formatLogonError(err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uint32(errno) {
		case 1326: // ERROR_LOGON_FAILURE
			return errors.New("falha de autenticação: usuário ou senha inválidos")
		case 1327: // ERROR_ACCOUNT_RESTRICTION
			return errors.New("conta com restrição de logon (ex.: senha em branco não permitida)")
		case 1328: // ERROR_INVALID_LOGON_HOURS
			return errors.New("logon não permitido neste horário para esta conta")
		case 1330: // ERROR_PASSWORD_EXPIRED
			return errors.New("a senha desta conta expirou")
		case 1331: // ERROR_ACCOUNT_DISABLED
			return errors.New("esta conta está desativada")
		case 1907: // ERROR_PASSWORD_MUST_CHANGE
			return errors.New("o usuário precisa alterar a senha antes do logon")
		case 1909: // ERROR_ACCOUNT_LOCKED_OUT
			return errors.New("esta conta está bloqueada")
		case 1314: // ERROR_PRIVILEGE_NOT_HELD
			return errors.New("o serviço do agente não possui privilégio para autenticar outro usuário")
		}
	}
	return fmt.Errorf("falha ao autenticar usuário: %v", err)
}

// resolveTokenForSession devolve o token primário (padrão) do usuário dono da sessão WTS.
func resolveTokenForSession(session uint32) (windows.Token, uint32, string, error) {
	if session == 0xFFFFFFFF || session == 0 {
		return 0, session, "", errors.New("sessao invalida")
	}
	impersonation, err := queryWTSImpersonationToken(session)
	if err != nil {
		return 0, session, "", err
	}
	defer func() { _ = impersonation.Close() }()

	primary, err := duplicatePrimaryToken(impersonation)
	if err != nil {
		return 0, session, "", err
	}

	ident := "user (session " + fmt.Sprint(session) + ")"
	if name := tokenUserName(primary); name != "" {
		ident = "user " + name
	}
	return primary, session, ident, nil
}

// enumerateActiveWTSSessions lista as sessões WTS com estado Active (exceto sessão 0).
func enumerateActiveWTSSessions() []uint32 {
	var info *windows.WTS_SESSION_INFO
	var count uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &info, &count); err != nil {
		stdLog("[terminal] WTSEnumerateSessions falhou: %v", err)
		return nil
	}
	if info == nil || count == 0 {
		return nil
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))

	const wtsStateActive = 0 // WTSActive
	entrySize := unsafe.Sizeof(windows.WTS_SESSION_INFO{})
	out := make([]uint32, 0, count)
	for i := uint32(0); i < count; i++ {
		entry := (*windows.WTS_SESSION_INFO)(unsafe.Pointer(uintptr(unsafe.Pointer(info)) + uintptr(i)*entrySize))
		if entry.State == wtsStateActive && entry.SessionID != 0 {
			out = append(out, entry.SessionID)
		}
	}
	return out
}

// tokenUserName resolve domain\user do token (auditoria no log).
func tokenUserName(tok windows.Token) string {
	user, err := tok.GetTokenUser()
	if err != nil || user == nil {
		return ""
	}
	domain, acct, _, err := user.User.Sid.LookupAccount("")
	if err != nil {
		return ""
	}
	if domain != "" {
		return domain + "\\" + acct
	}
	return acct
}

func currentProcessUserName() string {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return ""
	}
	defer func() { _ = tok.Close() }()
	return tokenUserName(tok)
}

func isCurrentProcessElevated() bool {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer func() { _ = tok.Close() }()
	return tok.IsElevated()
}

// EffectiveRunAs devolve a identidade EFETIVA que uma sessão com o pedido
// informado vai usar — campo "runAs" do term.ready (aditivo).
func EffectiveRunAs(ra RunAs) string {
	switch ra {
	case RunAsUser:
		return "user"
	case RunAsAdmin:
		return "admin"
	case RunAsCustom:
		return "custom"
	case RunAsSystem:
		return "system"
	default:
		return "inherit"
	}
}

// isProcessSystem reporta se o token do processo atual é LOCAL SYSTEM (S-1-5-18).
func isProcessSystem() bool {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer func() { _ = tok.Close() }()
	user, err := tok.GetTokenUser()
	if err != nil || user == nil {
		return false
	}
	return user.User.Sid.String() == "S-1-5-18"
}

// userEnvironmentBlock devolve o bloco de ambiente UTF-16 do usuário.
func userEnvironmentBlock(tok windows.Token) (unsafe.Pointer, error) {
	if tok == 0 {
		return nil, errors.New("token vazio")
	}
	var block unsafe.Pointer
	r1, _, callErr := procCreateEnvironmentBlock.Call(
		uintptr(unsafe.Pointer(&block)),
		uintptr(tok),
		0, // bInherit = FALSE
	)
	if r1 == 0 || block == nil {
		return nil, fmt.Errorf("CreateEnvironmentBlock: %v", callErr)
	}
	return block, nil
}

// destroyEnvironmentBlock libera o bloco criado por userEnvironmentBlock.
func destroyEnvironmentBlock(block unsafe.Pointer) {
	if block != nil {
		_, _, _ = procDestroyEnvironmentBlock.Call(uintptr(block))
	}
}

// userEnvironmentSlice devolve o ambiente do usuário como []string ("KEY=VALUE").
func userEnvironmentSlice(tok windows.Token) ([]string, error) {
	block, err := userEnvironmentBlock(tok)
	if err != nil {
		return nil, err
	}
	defer destroyEnvironmentBlock(block)
	all := (*[1 << 20]uint16)(block)[:]
	var entries []string
	for i := 0; i < len(all); {
		j := i
		for j < len(all) && all[j] != 0 {
			j++
		}
		if j == i {
			break
		}
		u := make([]uint16, j-i)
		copy(u, all[i:j])
		entries = append(entries, windows.UTF16ToString(u))
		i = j + 1
	}
	return entries, nil
}
