//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	JoinStateAzureADJoined = "AzureADJoined"
	JoinStateHybridJoined  = "HybridJoined"
	JoinStateDomainJoined  = "DomainJoined"
	JoinStateWorkgroup     = "Workgroup"
)

// DeviceJoinInfo descreve o ingresso do dispositivo no Entra ID e/ou Active Directory.
type DeviceJoinInfo struct {
	JoinState  string `json:"joinState"`
	DomainName string `json:"domainName,omitempty"`
	TenantID   string `json:"tenantId,omitempty"`
}

// WindowsSessionIdentity representa a identidade Windows resolvida a partir do token de sessão.
type WindowsSessionIdentity struct {
	SessionID   uint32 `json:"sessionId"`
	SID         string `json:"sid"`
	Domain      string `json:"domain"`
	SamAccount  string `json:"samAccount"`
	UPN         string `json:"upn,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	IsSystem    bool   `json:"isSystem"`
	IsLocal     bool   `json:"isLocal"`
}

const (
	netSetupUnknownStatus = 0
	netSetupUnjoined      = 1
	netSetupWorkgroupName = 2
	netSetupDomainName    = 3

	dsregDeviceJoin = 1

	nameSamCompatible = 2
	nameDisplay       = 3
	nameUserPrincipal = 8
)

var (
	modNetapi32                  = windows.NewLazySystemDLL("netapi32.dll")
	procNetGetJoinInformation    = modNetapi32.NewProc("NetGetJoinInformation")
	procNetApiBufferFree         = modNetapi32.NewProc("NetApiBufferFree")
	procNetGetAadJoinInformation = modNetapi32.NewProc("NetGetAadJoinInformation")
	procNetFreeAadJoinInfo       = modNetapi32.NewProc("NetFreeAadJoinInformation")

	modSecur32         = windows.NewLazySystemDLL("secur32.dll")
	procTranslateNameW = modSecur32.NewProc("TranslateNameW")
	procGetUserNameExW = modSecur32.NewProc("GetUserNameExW")
)

type dsregJoinInfo struct {
	joinType              int32
	pJoinCertificate      uintptr
	pszDeviceId           *uint16
	pszIdpDomain          *uint16
	pszTenantId           *uint16
	pszJoinUserEmail      *uint16
	pszTenantDisplayName  *uint16
	pszMdmEnrollmentUrl   *uint16
	pszMdmTermsOfUseUrl   *uint16
	pszMdmComplianceUrl   *uint16
	pszUserSettingSyncUrl *uint16
	pUserInfo             uintptr
}

func classifyJoinState(aadJoined, domainJoined bool) string {
	switch {
	case aadJoined && domainJoined:
		return JoinStateHybridJoined
	case aadJoined:
		return JoinStateAzureADJoined
	case domainJoined:
		return JoinStateDomainJoined
	default:
		return JoinStateWorkgroup
	}
}

// IsWellKnownOrSystemSID rejeita contas de sistema, serviço e grupos built-in (Guard 1).
func IsWellKnownOrSystemSID(sid string) bool {
	s := strings.ToUpper(strings.TrimSpace(sid))
	if s == "" {
		return true
	}
	if s == "S-1-5-18" || s == "S-1-5-19" || s == "S-1-5-20" {
		return true
	}
	for _, prefix := range []string{"S-1-0-", "S-1-1-", "S-1-2-", "S-1-3-", "S-1-5-32-"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return s == "S-1-5-32"
}

// GetDeviceJoinInfo consulta NetGetJoinInformation + NetGetAadJoinInformation
// (com fallback de registro CloudDomainJoin\JoinInfo) para classificar o estado
// de ingresso da máquina.
func GetDeviceJoinInfo() DeviceJoinInfo {
	domainJoined, domainName := queryADJoinInfo()
	aadJoined, tenantID := queryAADJoinInfo()
	if !aadJoined {
		if regAad, regTenant := queryAADJoinFromRegistry(); regAad {
			aadJoined = true
			if tenantID == "" {
				tenantID = regTenant
			}
		}
	}
	return DeviceJoinInfo{
		JoinState:  classifyJoinState(aadJoined, domainJoined),
		DomainName: domainName,
		TenantID:   tenantID,
	}
}

func queryADJoinInfo() (bool, string) {
	var nameBuf *uint16
	var status uint32
	ret, _, _ := procNetGetJoinInformation.Call(
		0,
		uintptr(unsafe.Pointer(&nameBuf)),
		uintptr(unsafe.Pointer(&status)),
	)
	if nameBuf != nil {
		defer func() {
			_, _, _ = procNetApiBufferFree.Call(uintptr(unsafe.Pointer(nameBuf)))
		}()
	}
	if ret != 0 {
		return false, ""
	}
	name := ""
	if nameBuf != nil {
		name = strings.TrimSpace(windows.UTF16PtrToString(nameBuf))
	}
	if status == netSetupDomainName && name != "" {
		return true, name
	}
	return false, name
}

func queryAADJoinInfo() (bool, string) {
	if err := procNetGetAadJoinInformation.Find(); err != nil {
		return false, ""
	}
	var info *dsregJoinInfo
	ret, _, _ := procNetGetAadJoinInformation.Call(0, uintptr(unsafe.Pointer(&info)))
	if info != nil {
		defer func() {
			if procNetFreeAadJoinInfo.Find() == nil {
				_, _, _ = procNetFreeAadJoinInfo.Call(uintptr(unsafe.Pointer(info)))
			}
		}()
	}
	if ret != 0 || info == nil {
		return false, ""
	}
	if info.joinType != dsregDeviceJoin {
		return false, ""
	}
	tenantID := ""
	if info.pszTenantId != nil {
		tenantID = strings.TrimSpace(windows.UTF16PtrToString(info.pszTenantId))
	}
	return true, tenantID
}

func queryAADJoinFromRegistry() (bool, string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\CloudDomainJoin\JoinInfo`, registry.READ)
	if err != nil {
		return false, ""
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(32)
	if err != nil || len(names) == 0 {
		return false, ""
	}
	for _, sub := range names {
		sk, err := registry.OpenKey(k, sub, registry.READ)
		if err != nil {
			continue
		}
		tenantID, _, err := sk.GetStringValue("TenantId")
		sk.Close()
		tenantID = strings.TrimSpace(tenantID)
		if err == nil && tenantID != "" {
			return true, tenantID
		}
	}
	return false, ""
}

// ActiveConsoleSessionID devolve a sessão interativa do console (0xFFFFFFFF se indisponível).
func ActiveConsoleSessionID() uint32 {
	return windows.WTSGetActiveConsoleSessionId()
}

// ResolveSessionUserIdentity extrai SID, Domínio, SamAccount, UPN e DisplayName
// exclusivamente a partir do token da sessão Windows (WTSQueryUserToken).
// Requer privilégio SE_TCB_NAME (serviço SYSTEM).
func ResolveSessionUserIdentity(sessionID uint32) (WindowsSessionIdentity, error) {
	if sessionID == 0 || sessionID == 0xFFFFFFFF {
		return WindowsSessionIdentity{}, fmt.Errorf("sessao Windows invalida para resolucao de identidade (%d)", sessionID)
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &token); err != nil {
		return WindowsSessionIdentity{}, fmt.Errorf("WTSQueryUserToken(session=%d): %w", sessionID, err)
	}
	defer token.Close()

	id, err := resolveTokenIdentity(sessionID, token)
	if err != nil {
		return WindowsSessionIdentity{}, err
	}

	if id.DisplayName == "" || id.UPN == "" {
		logonDisplay, logonUPN := querySessionLogonUIData(sessionID)
		if id.DisplayName == "" {
			id.DisplayName = logonDisplay
		}
		if id.UPN == "" && strings.Contains(logonUPN, "@") {
			id.UPN = logonUPN
		}
	}
	if id.DisplayName == "" {
		id.DisplayName = id.SamAccount
	}
	return id, nil
}

// GetCurrentUserIdentity resolve a identidade Windows do processo atual (sessão do usuário).
func GetCurrentUserIdentity() (WindowsSessionIdentity, error) {
	token := windows.GetCurrentProcessToken()
	var sessionID uint32
	pid := uint32(os.Getpid())
	_ = windows.ProcessIdToSessionId(pid, &sessionID)

	id, err := resolveTokenIdentity(sessionID, token)
	if err != nil {
		return WindowsSessionIdentity{}, err
	}
	if id.UPN == "" {
		if upn := getUserNameEx(nameUserPrincipal); strings.Contains(upn, "@") {
			id.UPN = upn
		}
	}
	if id.DisplayName == "" {
		if disp := getUserNameEx(nameDisplay); disp != "" {
			id.DisplayName = disp
		}
	}
	if id.DisplayName == "" {
		id.DisplayName = id.SamAccount
	}
	return id, nil
}

func resolveTokenIdentity(sessionID uint32, token windows.Token) (WindowsSessionIdentity, error) {
	tokenUser, err := token.GetTokenUser()
	if err != nil {
		return WindowsSessionIdentity{}, fmt.Errorf("GetTokenUser: %w", err)
	}
	if tokenUser.User.Sid == nil {
		return WindowsSessionIdentity{}, errors.New("token sem SID de usuario")
	}
	sidStr := strings.TrimSpace(tokenUser.User.Sid.String())
	samAccount, domain, _, lookupErr := tokenUser.User.Sid.LookupAccount("")
	if lookupErr != nil {
		return WindowsSessionIdentity{}, fmt.Errorf("LookupAccount(%s): %w", sidStr, lookupErr)
	}
	samAccount = strings.TrimSpace(samAccount)
	domain = strings.TrimSpace(domain)
	computerName := localComputerNetBIOSName()
	isLocal := isLocalOrWorkgroupDomain(domain, computerName)
	isSys := IsWellKnownOrSystemSID(sidStr)

	id := WindowsSessionIdentity{
		SessionID:  sessionID,
		SID:        sidStr,
		Domain:     domain,
		SamAccount: samAccount,
		IsSystem:   isSys,
		IsLocal:    isLocal,
	}

	if !isLocal && !isSys && domain != "" && samAccount != "" {
		sam := domain + `\` + samAccount
		if upn := translateAccountName(sam, nameSamCompatible, nameUserPrincipal); strings.Contains(upn, "@") {
			id.UPN = upn
		}
		if disp := translateAccountName(sam, nameSamCompatible, nameDisplay); disp != "" {
			id.DisplayName = disp
		}
	}
	return id, nil
}

func isLocalOrWorkgroupDomain(domain, computerName string) bool {
	d := strings.TrimSpace(domain)
	if d == "" {
		return true
	}
	if computerName != "" && strings.EqualFold(d, computerName) {
		return true
	}
	switch strings.ToUpper(d) {
	case "WORKGROUP", "NT AUTHORITY", "BUILTIN", "WINDOW MANAGER", "FONT DRIVER HOST":
		return true
	}
	return false
}

func localComputerNetBIOSName() string {
	var buf [64]uint16
	size := uint32(len(buf))
	if err := windows.GetComputerNameEx(windows.ComputerNameNetBIOS, &buf[0], &size); err == nil && size > 0 {
		return strings.TrimSpace(windows.UTF16ToString(buf[:size]))
	}
	host, _ := os.Hostname()
	return strings.TrimSpace(host)
}

func translateAccountName(name string, fromFormat, toFormat uint32) string {
	if err := procTranslateNameW.Find(); err != nil {
		return ""
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var size uint32
	ret, _, _ := procTranslateNameW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(fromFormat),
		uintptr(toFormat),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	if ret == 0 && size == 0 {
		return ""
	}
	if size == 0 || size > 4096 {
		return ""
	}
	buf := make([]uint16, size)
	ret, _, _ = procTranslateNameW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(fromFormat),
		uintptr(toFormat),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

func getUserNameEx(format uint32) string {
	if err := procGetUserNameExW.Find(); err != nil {
		return ""
	}
	var size uint32
	_, _, _ = procGetUserNameExW.Call(uintptr(format), 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 || size > 4096 {
		return ""
	}
	buf := make([]uint16, size)
	ret, _, _ := procGetUserNameExW.Call(uintptr(format), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ret == 0 {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

func querySessionLogonUIData(sessionID uint32) (displayName, upn string) {
	path := fmt.Sprintf(`SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\LogonUI\SessionData\%d`, sessionID)
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.READ)
	if err != nil {
		return "", ""
	}
	defer k.Close()
	if v, _, err := k.GetStringValue("LoggedOnDisplayName"); err == nil {
		displayName = strings.TrimSpace(v)
	}
	if v, _, err := k.GetStringValue("LoggedOnUser"); err == nil {
		upn = strings.TrimSpace(v)
	}
	return displayName, upn
}
