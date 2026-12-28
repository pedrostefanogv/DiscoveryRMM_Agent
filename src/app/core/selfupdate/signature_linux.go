//go:build linux

package selfupdate

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

const updatePublicKeyEnvVar = "DISCOVERY_UPDATE_PUBLIC_KEY"

// UpdateEd25519PublicKey pode ser injetada em tempo de build via:
//
//	-ldflags "-X discovery/app/core/selfupdate.UpdateEd25519PublicKey=<hex-ou-base64>"
//
// Também pode ser fornecida em runtime pela variável de ambiente
// DISCOVERY_UPDATE_PUBLIC_KEY (hex ou base64).
var UpdateEd25519PublicKey string

// verifyArtifactSignature valida a assinatura Ed25519 de um artefato Linux.
// Comportamento fail-closed:
//   - Se require for true: chave pública e arquivo .sig são obrigatórios e devem validar.
//   - Se chave pública estiver configurada (env ou build-time): arquivo .sig é obrigatório e deve validar.
//   - Se arquivo .sig existir: chave pública é obrigatória e deve validar.
//   - Se require for false e nem chave nem .sig existirem: retorna nil.
func verifyArtifactSignature(artifactPath, sigPath string, require bool) error {
	if strings.TrimSpace(sigPath) == "" {
		sigPath = artifactPath + ".sig"
	}

	rawKey := strings.TrimSpace(os.Getenv(updatePublicKeyEnvVar))
	if rawKey == "" {
		rawKey = strings.TrimSpace(UpdateEd25519PublicKey)
	}

	_, statErr := os.Stat(sigPath)
	sigExists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("erro ao verificar arquivo de assinatura %s: %w", sigPath, statErr)
	}

	hasKey := rawKey != ""
	if !require && !hasKey && !sigExists {
		return nil
	}

	if !hasKey {
		if require {
			return errors.New("validacao Ed25519 obrigatoria, mas nenhuma chave publica configurada")
		}
		return fmt.Errorf("arquivo de assinatura presente (%s), mas nenhuma chave publica Ed25519 configurada", sigPath)
	}

	pubKey, err := decodeEd25519PublicKey(rawKey)
	if err != nil {
		return fmt.Errorf("chave publica Ed25519 invalida: %w", err)
	}

	if !sigExists {
		return fmt.Errorf("assinatura Ed25519 obrigatoria, mas arquivo ausente: %s", sigPath)
	}

	return verifyEd25519File(artifactPath, sigPath, pubKey)
}

func verifyEd25519File(artifactPath, sigPath string, pubKey ed25519.PublicKey) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return fmt.Errorf("tamanho invalido de chave publica Ed25519: %d (esperado %d)", len(pubKey), ed25519.PublicKeySize)
	}

	sigRaw, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("ler assinatura Ed25519: %w", err)
	}
	sig, err := decodeEd25519Signature(sigRaw)
	if err != nil {
		return fmt.Errorf("assinatura Ed25519 invalida: %w", err)
	}

	data, err := os.ReadFile(artifactPath)
	if err != nil {
		return fmt.Errorf("ler artefato para verificacao Ed25519: %w", err)
	}

	if !ed25519.Verify(pubKey, data, sig) {
		return errors.New("assinatura Ed25519 nao confere com o artefato")
	}
	return nil
}

func decodeEd25519PublicKey(raw string) (ed25519.PublicKey, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("chave publica vazia")
	}

	if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == ed25519.PublicKeySize {
		return ed25519.PublicKey(decoded), nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) == ed25519.PublicKeySize {
		return ed25519.PublicKey(decoded), nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(raw); err == nil && len(decoded) == ed25519.PublicKeySize {
		return ed25519.PublicKey(decoded), nil
	}
	return nil, fmt.Errorf("formato ou tamanho invalido (esperado %d bytes em hex ou base64)", ed25519.PublicKeySize)
}

func decodeEd25519Signature(raw []byte) ([]byte, error) {
	if len(raw) == ed25519.SignatureSize {
		return raw, nil
	}

	text := strings.TrimSpace(string(raw))
	if decoded, err := hex.DecodeString(text); err == nil && len(decoded) == ed25519.SignatureSize {
		return decoded, nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(text); err == nil && len(decoded) == ed25519.SignatureSize {
		return decoded, nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(text); err == nil && len(decoded) == ed25519.SignatureSize {
		return decoded, nil
	}
	return nil, fmt.Errorf("formato ou tamanho invalido (esperado %d bytes brutos, hex ou base64)", ed25519.SignatureSize)
}
