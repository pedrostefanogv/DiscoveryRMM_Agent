//go:build linux

package hardwareid

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-tpm/tpm2"
	"github.com/google/go-tpm/tpm2/transport/linuxtpm"
)

func TestHashEKPublicRSA(t *testing.T) {
	modulus := []byte{0x01, 0x02, 0x03, 0x04}
	pub := &tpm2.TPMTPublic{
		Type: tpm2.TPMAlgRSA,
		Unique: tpm2.NewTPMUPublicID(
			tpm2.TPMAlgRSA,
			&tpm2.TPM2BPublicKeyRSA{Buffer: modulus},
		),
	}

	gotHash, gotAlg, err := hashEKPublic(pub)
	if err != nil {
		t.Fatalf("hashEKPublic(RSA) returned unexpected error: %v", err)
	}
	wantSum := sha256.Sum256(modulus)
	wantHash := hex.EncodeToString(wantSum[:])
	if gotAlg != "RSA" || gotHash != wantHash {
		t.Errorf("hashEKPublic(RSA) = (%q, %q), want (%q, %q)", gotHash, gotAlg, wantHash, "RSA")
	}
}

func TestHashEKPublicECC(t *testing.T) {
	x := []byte{0xAA, 0xBB}
	y := []byte{0xCC, 0xDD}
	pub := &tpm2.TPMTPublic{
		Type: tpm2.TPMAlgECC,
		Unique: tpm2.NewTPMUPublicID(
			tpm2.TPMAlgECC,
			&tpm2.TPMSECCPoint{
				X: tpm2.TPM2BECCParameter{Buffer: x},
				Y: tpm2.TPM2BECCParameter{Buffer: y},
			},
		),
	}

	gotHash, gotAlg, err := hashEKPublic(pub)
	if err != nil {
		t.Fatalf("hashEKPublic(ECC) returned unexpected error: %v", err)
	}
	wantSum := sha256.Sum256(append(append([]byte{}, x...), y...))
	wantHash := hex.EncodeToString(wantSum[:])
	if gotAlg != "ECC" || gotHash != wantHash {
		t.Errorf("hashEKPublic(ECC) = (%q, %q), want (%q, %q)", gotHash, gotAlg, wantHash, "ECC")
	}
}

func TestHashEKPublicUnsupportedAlgorithm(t *testing.T) {
	pub := &tpm2.TPMTPublic{Type: tpm2.TPMAlgKeyedHash}
	if _, _, err := hashEKPublic(pub); err == nil {
		t.Fatal("hashEKPublic(KeyedHash) expected error, got nil")
	}
}

func TestClassifyTPMOpenError(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantPart string
	}{
		{"not exist", os.ErrNotExist, "TPM não encontrado"},
		{"permission", os.ErrPermission, "sem permissão"},
		{"not device", linuxtpm.ErrFileIsNotDevice, "não é um dispositivo"},
		{"generic", errors.New("boom"), "abrir TPM via"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTPMOpenError("/dev/tpmrm0", tc.err)
			if got == nil {
				t.Fatalf("classifyTPMOpenError returned nil for %v", tc.err)
			}
			if !errors.Is(got, tc.err) {
				t.Errorf("classifyTPMOpenError(%v) does not wrap original error: %v", tc.err, got)
			}
			if !strings.Contains(got.Error(), tc.wantPart) {
				t.Errorf("classifyTPMOpenError(%v) = %q, want substring %q", tc.err, got.Error(), tc.wantPart)
			}
		})
	}
}

func TestReadTPMEndorsementKeyMissingDevice(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "tpmrm0")
	_, _, err := readTPMEndorsementKey(missing)
	if err == nil {
		t.Fatal("expected error for missing TPM device, got nil")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected os.ErrNotExist, got %v", err)
	}
}

func TestReadTPMEndorsementKeyRegularFileRejected(t *testing.T) {
	regular := filepath.Join(t.TempDir(), "not-a-device")
	if err := os.WriteFile(regular, []byte("x"), 0600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	_, _, err := readTPMEndorsementKey(regular)
	if err == nil {
		t.Fatal("expected error for regular file, got nil")
	}
	if !errors.Is(err, linuxtpm.ErrFileIsNotDevice) {
		t.Errorf("expected linuxtpm.ErrFileIsNotDevice, got %v", err)
	}
}
