//go:build !windows

package platform

import (
	"errors"
	"strings"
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

// IsWellKnownOrSystemSID rejeita contas de sistema, serviço e grupos built-in.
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

// GetDeviceJoinInfo retorna Workgroup fora do Windows.
func GetDeviceJoinInfo() DeviceJoinInfo {
	return DeviceJoinInfo{JoinState: JoinStateWorkgroup}
}

// ActiveConsoleSessionID retorna 0xFFFFFFFF fora do Windows.
func ActiveConsoleSessionID() uint32 {
	return 0xFFFFFFFF
}

// ResolveSessionUserIdentity retorna erro fora do Windows.
func ResolveSessionUserIdentity(_ uint32) (WindowsSessionIdentity, error) {
	return WindowsSessionIdentity{}, errors.New("identidade de sessao Windows disponivel apenas no Windows")
}

// GetCurrentUserIdentity retorna erro fora do Windows.
func GetCurrentUserIdentity() (WindowsSessionIdentity, error) {
	return WindowsSessionIdentity{}, errors.New("identidade de usuario Windows disponivel apenas no Windows")
}
