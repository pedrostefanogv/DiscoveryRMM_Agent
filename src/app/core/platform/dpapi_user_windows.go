//go:build windows

package platform

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const dpapiUserPrefixV1 = "dpapi-user:v1:"

var dpapiUserEntropyV1 = []byte("discovery-rmm-enduser-dpapi-v1")

// IsProtectedUserSecret indica se o valor está encapsulado no formato DPAPI CurrentUser v1.
func IsProtectedUserSecret(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), dpapiUserPrefixV1)
}

// ProtectUserSecret cifra um segredo do usuário final usando Windows DPAPI no
// escopo CurrentUser (CRYPTPROTECT_UI_FORBIDDEN, SEM CRYPTPROTECT_LOCAL_MACHINE),
// garantindo que outro usuário Windows no mesmo PC compartilhado não consiga decifrar.
func ProtectUserSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	raw := []byte(plaintext)
	inBlob := windows.DataBlob{
		Size: uint32(len(raw)),
		Data: &raw[0],
	}
	entropyBlob := windows.DataBlob{
		Size: uint32(len(dpapiUserEntropyV1)),
		Data: &dpapiUserEntropyV1[0],
	}
	var outBlob windows.DataBlob
	// Apenas CRYPTPROTECT_UI_FORBIDDEN (sem CRYPTPROTECT_LOCAL_MACHINE):
	// vincula a chave DPAPI exclusivamente ao perfil do usuário Windows atual.
	flags := uint32(windows.CRYPTPROTECT_UI_FORBIDDEN)
	if err := windows.CryptProtectData(&inBlob, nil, &entropyBlob, 0, nil, flags, &outBlob); err != nil {
		return "", fmt.Errorf("dpapi-user CryptProtectData falhou: %w", err)
	}
	defer func() {
		if outBlob.Data != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
		}
	}()
	cipherBytes := make([]byte, int(outBlob.Size))
	copy(cipherBytes, unsafe.Slice(outBlob.Data, int(outBlob.Size)))
	return dpapiUserPrefixV1 + base64.StdEncoding.EncodeToString(cipherBytes), nil
}

// UnprotectUserSecret decifra um segredo protegido por ProtectUserSecret.
// Falha fechado se o prefixo dpapi-user:v1: estiver ausente ou o payload estiver corrompido.
func UnprotectUserSecret(protected string) (string, error) {
	trimmed := strings.TrimSpace(protected)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, dpapiUserPrefixV1) {
		return "", errors.New("segredo DPAPI CurrentUser invalido: prefixo dpapi-user:v1 ausente")
	}
	encoded := strings.TrimPrefix(trimmed, dpapiUserPrefixV1)
	if encoded == "" {
		return "", errors.New("segredo DPAPI CurrentUser invalido: payload vazio")
	}
	cipherBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("segredo DPAPI CurrentUser invalido (base64): %w", err)
	}
	if len(cipherBytes) == 0 {
		return "", errors.New("segredo DPAPI CurrentUser invalido: ciphertext vazio")
	}
	inBlob := windows.DataBlob{
		Size: uint32(len(cipherBytes)),
		Data: &cipherBytes[0],
	}
	entropyBlob := windows.DataBlob{
		Size: uint32(len(dpapiUserEntropyV1)),
		Data: &dpapiUserEntropyV1[0],
	}
	var outBlob windows.DataBlob
	if err := windows.CryptUnprotectData(&inBlob, nil, &entropyBlob, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &outBlob); err != nil {
		return "", fmt.Errorf("dpapi-user CryptUnprotectData falhou: %w", err)
	}
	defer func() {
		if outBlob.Data != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.Data)))
		}
	}()
	plainBytes := make([]byte, int(outBlob.Size))
	copy(plainBytes, unsafe.Slice(outBlob.Data, int(outBlob.Size)))
	return string(plainBytes), nil
}
