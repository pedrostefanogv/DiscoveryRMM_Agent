//go:build windows

package platform

import (
	"strings"
	"testing"
)

func TestProtectUnprotectUserSecretRoundTrip(t *testing.T) {
	if got, err := ProtectUserSecret(""); err != nil || got != "" {
		t.Fatalf("ProtectUserSecret empty = (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := UnprotectUserSecret("   "); err != nil || got != "" {
		t.Fatalf("UnprotectUserSecret blank = (%q, %v), want (\"\", nil)", got, err)
	}

	secret := "rt_portal_user_secret_123!@#\nlinha2"
	protected, err := ProtectUserSecret(secret)
	if err != nil {
		t.Fatalf("ProtectUserSecret: %v", err)
	}
	if !strings.HasPrefix(protected, "dpapi-user:v1:") {
		t.Fatalf("expected dpapi-user:v1: prefix, got %q", protected)
	}
	if !IsProtectedUserSecret(protected) {
		t.Fatalf("IsProtectedUserSecret should be true")
	}
	if strings.Contains(protected, secret) {
		t.Fatalf("protected output must not contain plaintext")
	}

	recovered, err := UnprotectUserSecret(protected)
	if err != nil {
		t.Fatalf("UnprotectUserSecret: %v", err)
	}
	if recovered != secret {
		t.Fatalf("recovered = %q, want %q", recovered, secret)
	}

	// Machine-scoped DPAPI secrets must NEVER be accepted as CurrentUser secrets.
	machineProtected, err := ProtectSecret(secret)
	if err != nil {
		t.Fatalf("ProtectSecret: %v", err)
	}
	if IsProtectedUserSecret(machineProtected) {
		t.Fatalf("IsProtectedUserSecret must be false for machine dpapi:v1: secret")
	}
	if _, err := UnprotectUserSecret(machineProtected); err == nil {
		t.Fatalf("expected error when passing machine dpapi:v1: secret to UnprotectUserSecret")
	}

	// Vice versa: CurrentUser DPAPI secrets must NEVER be accepted as machine-scoped secrets.
	if IsProtectedSecret(protected) {
		t.Fatalf("IsProtectedSecret must be false for CurrentUser dpapi-user:v1: secret")
	}
	if _, err := UnprotectSecret(protected); err == nil {
		t.Fatalf("expected error when passing CurrentUser dpapi-user:v1: secret to UnprotectSecret")
	}

	if _, err := UnprotectUserSecret("plaintext-without-prefix"); err == nil {
		t.Fatalf("expected error for missing dpapi-user:v1: prefix")
	}
	if _, err := UnprotectUserSecret("dpapi-user:v1:"); err == nil {
		t.Fatalf("expected error for empty payload")
	}
	if _, err := UnprotectUserSecret("dpapi-user:v1:!!!not-base64!!!"); err == nil {
		t.Fatalf("expected error for invalid base64")
	}
	if _, err := UnprotectUserSecret("dpapi-user:v1:YWJjZGVm"); err == nil {
		t.Fatalf("expected error for tampered ciphertext")
	}
}
