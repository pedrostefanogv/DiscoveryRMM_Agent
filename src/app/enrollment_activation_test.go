package app

import (
	"os"
	"path/filepath"
	"testing"

	"discovery/app/enrollment"
)

func TestHandleEnrollmentActivationDeletesInvalidProvisioningFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), enrollment.InviteFileName)
	if err := os.WriteFile(file, []byte("conteudo-invalido-sem-arroba"), 0o600); err != nil {
		t.Fatal(err)
	}

	handled, code := HandleEnrollmentActivation([]string{"--enroll-file", file})
	if !handled || code != 1 {
		t.Fatalf("HandleEnrollmentActivation = (%v, %d), want (true, 1)", handled, code)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("arquivo .dagent invalido deveria ter sido apagado ao abrir: %v", err)
	}
}
