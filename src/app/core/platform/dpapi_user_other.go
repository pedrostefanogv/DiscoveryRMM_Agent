//go:build !windows

package platform

import (
	"errors"
	"strings"
)

const dpapiUserPrefixV1 = "dpapi-user:v1:"

// IsProtectedUserSecret indica se o valor está encapsulado no formato DPAPI CurrentUser v1.
func IsProtectedUserSecret(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), dpapiUserPrefixV1)
}

// ProtectUserSecret retorna erro fora do Windows (DPAPI é específico do Windows).
func ProtectUserSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	return "", errors.New("DPAPI CurrentUser disponivel apenas no Windows")
}

// UnprotectUserSecret retorna erro fora do Windows (DPAPI é específico do Windows).
func UnprotectUserSecret(protected string) (string, error) {
	if strings.TrimSpace(protected) == "" {
		return "", nil
	}
	return "", errors.New("DPAPI CurrentUser disponivel apenas no Windows")
}
