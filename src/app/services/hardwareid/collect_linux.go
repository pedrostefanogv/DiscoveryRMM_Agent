//go:build linux

package hardwareid

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/go-tpm/tpm2"
	"github.com/google/go-tpm/tpm2/transport"
	"github.com/google/go-tpm/tpm2/transport/linuxtpm"
)

const (
	defaultTPMDevicePath = "/dev/tpmrm0"
	tpmOperationTimeout  = 10 * time.Second
)

// isPlaceholderHardwareUUID rejeita UUIDs DMI/SMBIOS genéricos gravados por
// BIOS/hypervisors mal configurados (todos zeros, todos Fs ou textos OEM)
// para que a coleta caia no fallback (/etc/machine-id).
func isPlaceholderHardwareUUID(raw string) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return true
	}
	switch v {
	case "00000000-0000-0000-0000-000000000000",
		"ffffffff-ffff-ffff-ffff-ffffffffffff",
		"not settable",
		"not present",
		"to be filled by o.e.m.",
		"default string",
		"none",
		"unknown":
		return true
	}
	stripped := strings.ReplaceAll(v, "-", "")
	if stripped == "" {
		return true
	}
	if strings.Trim(stripped, "0") == "" || strings.Trim(stripped, "f") == "" {
		return true
	}
	return false
}

func readFirstNonEmpty(paths ...string) string {
	for _, p := range paths {
		if raw, err := os.ReadFile(p); err == nil {
			if v := strings.TrimSpace(string(raw)); v != "" && !isPlaceholderHardwareUUID(v) {
				return v
			}
		}
	}
	return ""
}

// collect coleta a Endorsement Key (EK) opcional do TPM 2.0 via /dev/tpmrm0 e
// o SMBIOS UUID via DMI (/sys/class/dmi/id/product_uuid) com fallback para
// /etc/machine-id no Linux. Falhas de TPM são registradas em TPMEKError sem
// impedir a coleta do SMBIOS UUID.
func collect() Info {
	info := Info{}

	// 1) TPM 2.0 Endorsement Key (EK) via /dev/tpmrm0 (opcional no Linux)
	ek, ekAlg, err := readTPMEndorsementKey(defaultTPMDevicePath)
	if err != nil {
		info.TPMEKError = err.Error()
	} else {
		info.TPMEK = ek
		info.TPMEKAlg = ekAlg
		info.TPMEKAvailable = true
	}

	// 2) SMBIOS UUID (com fallback para machine-id)
	uuid := readFirstNonEmpty(
		"/sys/class/dmi/id/product_uuid",
		"/etc/machine-id",
		"/var/lib/dbus/machine-id",
	)
	if uuid != "" {
		info.SMBIOSUUID = uuid
		info.SMBIOSUUIDAvailable = true
	} else {
		info.SMBIOSUUIDError = "SMBIOS UUID / machine-id indisponível"
	}

	return info
}

// readTPMEndorsementKey abre o TPM 2.0 via dispositivo de resource manager
// (normalmente /dev/tpmrm0), cria a EK com o template RSA padrão e devolve o
// hash SHA-256 da chave pública com timeout de segurança.
func readTPMEndorsementKey(path string) (hashHex, alg string, err error) {
	type result struct {
		hash string
		alg  string
		err  error
	}

	done := make(chan result, 1)
	ready := make(chan func(), 1)
	go func() {
		tpmDev, openErr := linuxtpm.Open(path)
		if openErr != nil {
			done <- result{err: classifyTPMOpenError(path, openErr)}
			return
		}

		var closeOnce sync.Once
		safeClose := func() {
			closeOnce.Do(func() {
				_ = tpmDev.Close()
			})
		}
		ready <- safeClose

		hash, a, readErr := readEKFromTransport(tpmDev)
		safeClose()
		done <- result{hash: hash, alg: a, err: readErr}
	}()

	var closer func()
	timer := time.NewTimer(tpmOperationTimeout)
	defer timer.Stop()
	for {
		select {
		case r := <-done:
			return r.hash, r.alg, r.err
		case c := <-ready:
			closer = c
			ready = nil
		case <-timer.C:
			if closer != nil {
				closer()
			}
			return "", "", fmt.Errorf("timeout ao acessar o TPM em %s (%s)", path, tpmOperationTimeout)
		}
	}
}

func classifyTPMOpenError(path string, err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("TPM não encontrado (%s): %w", path, err)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("sem permissão para acessar TPM (%s): %w", path, err)
	case errors.Is(err, linuxtpm.ErrFileIsNotDevice):
		return fmt.Errorf("caminho de TPM não é um dispositivo (%s): %w", path, err)
	default:
		return fmt.Errorf("abrir TPM via %s: %w", path, err)
	}
}

func readEKFromTransport(tpmDev transport.TPM) (hashHex, alg string, err error) {
	// Cria a EK na hierarquia de Endorsement usando o mesmo template RSA padrão
	// do Windows para manter hash determinístico e consistente entre plataformas.
	rsp, err := tpm2.CreatePrimary{
		PrimaryHandle: tpm2.TPMRHEndorsement,
		InPublic:      tpm2.New2B(tpm2.RSAEKTemplate),
	}.Execute(tpmDev)
	if err != nil {
		return "", "", fmt.Errorf("criar EK (CreatePrimary): %w", err)
	}
	defer func() {
		_, _ = tpm2.FlushContext{FlushHandle: rsp.ObjectHandle}.Execute(tpmDev)
	}()

	pub, err := rsp.OutPublic.Contents()
	if err != nil {
		return "", "", fmt.Errorf("decodificar chave pública da EK: %w", err)
	}
	return hashEKPublic(pub)
}

// hashEKPublic calcula o SHA-256 da chave pública da EK no mesmo formato usado
// em collect_windows.go (módulo para RSA; X||Y para ECC).
func hashEKPublic(pub *tpm2.TPMTPublic) (hashHex, alg string, err error) {
	var pubBytes []byte
	switch pub.Type {
	case tpm2.TPMAlgRSA:
		rsaPub, err := pub.Unique.RSA()
		if err != nil {
			return "", "", fmt.Errorf("extrair chave RSA da EK: %w", err)
		}
		pubBytes = rsaPub.Buffer
		alg = "RSA"
	case tpm2.TPMAlgECC:
		eccPub, err := pub.Unique.ECC()
		if err != nil {
			return "", "", fmt.Errorf("extrair chave ECC da EK: %w", err)
		}
		pubBytes = append(append([]byte{}, eccPub.X.Buffer...), eccPub.Y.Buffer...)
		alg = "ECC"
	default:
		return "", "", fmt.Errorf("algoritmo de EK não suportado: %v", pub.Type)
	}

	sum := sha256.Sum256(pubBytes)
	return hex.EncodeToString(sum[:]), alg, nil
}
