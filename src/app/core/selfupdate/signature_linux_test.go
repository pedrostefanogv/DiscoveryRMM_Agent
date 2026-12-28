//go:build linux

package selfupdate

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func generateTestEd25519Keypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return pub, priv
}

func TestVerifyArtifactSignature_ValidHexAndBase64(t *testing.T) {
	pub, priv := generateTestEd25519Keypair(t)
	dir := t.TempDir()
	artifact := filepath.Join(dir, "discovery-agent")
	sigPath := artifact + ".sig"
	payload := []byte("\x7fELFfake-linux-binary")
	sig := ed25519.Sign(priv, payload)

	if err := os.WriteFile(artifact, payload, 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	// Raw signature + hex env key
	t.Setenv(updatePublicKeyEnvVar, hex.EncodeToString(pub))
	if err := os.WriteFile(sigPath, sig, 0o600); err != nil {
		t.Fatalf("write raw sig: %v", err)
	}
	if err := verifyArtifactSignature(artifact, sigPath, true); err != nil {
		t.Fatalf("expected valid raw sig with hex key: %v", err)
	}

	// Base64 signature + base64 build-time key
	t.Setenv(updatePublicKeyEnvVar, "")
	origKey := UpdateEd25519PublicKey
	UpdateEd25519PublicKey = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { UpdateEd25519PublicKey = origKey })

	if err := os.WriteFile(sigPath, []byte(base64.StdEncoding.EncodeToString(sig)), 0o600); err != nil {
		t.Fatalf("write base64 sig: %v", err)
	}
	if err := verifyArtifactSignature(artifact, sigPath, true); err != nil {
		t.Fatalf("expected valid base64 sig with build-time key: %v", err)
	}
}

func TestVerifyArtifactSignature_FailClosed(t *testing.T) {
	pub, priv := generateTestEd25519Keypair(t)
	dir := t.TempDir()
	artifact := filepath.Join(dir, "discovery-agent")
	sigPath := artifact + ".sig"
	payload := []byte("\x7fELFfake-linux-binary")

	if err := os.WriteFile(artifact, payload, 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	origKey := UpdateEd25519PublicKey
	UpdateEd25519PublicKey = ""
	t.Cleanup(func() { UpdateEd25519PublicKey = origKey })

	// 1) require=true without key or sig -> fail closed
	t.Setenv(updatePublicKeyEnvVar, "")
	if err := verifyArtifactSignature(artifact, sigPath, true); err == nil {
		t.Fatalf("expected error when require=true and key missing")
	}

	// 2) require=false with neither key nor sig -> allowed
	if err := verifyArtifactSignature(artifact, sigPath, false); err != nil {
		t.Fatalf("expected nil when require=false and neither key nor sig present: %v", err)
	}

	// 3) require=false with key configured but sig missing -> fail closed
	t.Setenv(updatePublicKeyEnvVar, hex.EncodeToString(pub))
	if err := verifyArtifactSignature(artifact, sigPath, false); err == nil {
		t.Fatalf("expected error when key is configured and sig is missing")
	}

	// 4) tampered artifact -> rejected
	sig := ed25519.Sign(priv, payload)
	if err := os.WriteFile(sigPath, sig, 0o600); err != nil {
		t.Fatalf("write sig: %v", err)
	}
	if err := os.WriteFile(artifact, append(payload, 'X'), 0o600); err != nil {
		t.Fatalf("tamper artifact: %v", err)
	}
	if err := verifyArtifactSignature(artifact, sigPath, true); err == nil {
		t.Fatalf("expected error on tampered artifact")
	}

	// 5) sig exists but no key configured -> fail closed even if require=false
	t.Setenv(updatePublicKeyEnvVar, "")
	if err := verifyArtifactSignature(artifact, sigPath, false); err == nil {
		t.Fatalf("expected error when sig file exists without configured public key")
	}

	// 6) malformed key -> fail closed
	t.Setenv(updatePublicKeyEnvVar, "not-a-valid-key")
	if err := verifyArtifactSignature(artifact, sigPath, false); err == nil {
		t.Fatalf("expected error on invalid public key")
	}
}
