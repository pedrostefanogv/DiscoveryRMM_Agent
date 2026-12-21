package enrollment

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testInviteFor(t *testing.T) Invite {
	t.Helper()
	inv, err := ParseInviteCode("tok_abc@https://api.example.com:8443/api/")
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func writeSourceInvite(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), InviteFileName)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestControllerEnrollSuccessOrdersLockAfterCommitAndDeletesAfter(t *testing.T) {
	inv := testInviteFor(t)
	src := writeSourceInvite(t, inv.Code())
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))

	var events []string
	var lockSeenInRegister, lockSeenInCommit, srcSeenInCommit bool

	c := &Controller{
		Store: store,
		Register: func(ctx context.Context, got Invite) (Credentials, error) {
			events = append(events, "register")
			if got != inv {
				t.Fatalf("invite no Register = %+v, want %+v", got, inv)
			}
			lockSeenInRegister, _ = store.Exists()
			return Credentials{AuthToken: "auth-token", AgentID: "agent-1", ClientID: "client-1", SiteID: "site-1", InstanceID: "inst-1", Scheme: "https"}, nil
		},
		Commit: func(ctx context.Context, got Invite, creds Credentials) error {
			events = append(events, "commit")
			lockSeenInCommit, _ = store.Exists()
			_, err := os.Stat(src)
			srcSeenInCommit = err == nil
			if creds.AuthToken != "auth-token" || creds.AgentID != "agent-1" {
				t.Fatalf("creds inesperadas: %+v", creds)
			}
			return nil
		},
	}

	res, err := c.Enroll(context.Background(), inv, src)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if lockSeenInRegister {
		t.Fatal("lock nao podia existir durante o registro")
	}
	if lockSeenInCommit {
		t.Fatal("lock nao podia existir durante o commit")
	}
	if !srcSeenInCommit {
		t.Fatal(".dagent nao podia ser apagado antes do commit")
	}
	if len(events) != 2 || events[0] != "register" || events[1] != "commit" {
		t.Fatalf("ordem = %v", events)
	}
	if locked, err := store.Exists(); err != nil || !locked {
		t.Fatalf("lock deveria existir depois do sucesso: %v %v", locked, err)
	}
	rec, _, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if rec.AgentID != "agent-1" || rec.ServerURL != "https://api.example.com:8443" || rec.InstanceID != "inst-1" || rec.TokenSHA256 != TokenFingerprint("tok_abc") {
		t.Fatalf("registro de lock = %+v", rec)
	}
	if !res.SourceDeleted || res.SourceDeleteErr != nil {
		t.Fatalf("resultado = %+v", res)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf(".dagent deveria ter sido apagado: %v", err)
	}
	if rec.LockedAt == "" {
		t.Fatal("LockedAt vazio")
	}
}

func TestControllerEnrollRefusesWhenLockedBeforeNetwork(t *testing.T) {
	inv := testInviteFor(t)
	src := writeSourceInvite(t, inv.Code())
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))
	if err := store.Write(LockRecord{AgentID: "antigo"}); err != nil {
		t.Fatal(err)
	}
	called := false
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			called = true
			return Credentials{}, errors.New("nao podia chamar Register")
		},
		Commit: func(context.Context, Invite, Credentials) error {
			t.Fatal("Commit nao podia ser chamado")
			return nil
		},
	}
	if _, err := c.Enroll(context.Background(), inv, src); !errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v, want ErrLocked", err)
	}
	if called {
		t.Fatal("Register foi chamado com lock presente (violou bloqueio antes da rede)")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf(".dagent deveria ser apagado mesmo quando bloqueado: %v", err)
	}
}

func TestControllerEnrollFailClosedOnLockCheckError(t *testing.T) {
	inv := testInviteFor(t)
	// Caminho do lock é um diretório: Exists devolve erro (não "inexistente").
	store := testLockStore(t.TempDir())
	called := false
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			called = true
			return Credentials{}, nil
		},
		Commit: func(context.Context, Invite, Credentials) error { return nil },
	}
	if _, err := c.Enroll(context.Background(), inv, ""); err == nil {
		t.Fatal("erro ao verificar lock deveria falhar fechado")
	}
	if called {
		t.Fatal("Register nao podia ser chamado com erro na verificacao do lock")
	}
}

func TestControllerEnrollRegisterFailureLeavesNoLock(t *testing.T) {
	inv := testInviteFor(t)
	src := writeSourceInvite(t, inv.Code())
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))
	commitCalled := false
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			return Credentials{}, errors.New("HTTP 409")
		},
		Commit: func(context.Context, Invite, Credentials) error {
			commitCalled = true
			return nil
		},
	}
	if _, err := c.Enroll(context.Background(), inv, src); err == nil {
		t.Fatal("Enroll deveria falhar")
	}
	if commitCalled {
		t.Fatal("Commit nao podia rodar apos falha de registro")
	}
	if locked, _ := store.Exists(); locked {
		t.Fatal("lock nao podia existir apos falha de registro")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf(".dagent deveria ser apagado mesmo apos falha de registro: %v", err)
	}
}

func TestControllerEnrollCommitFailureLeavesNoLockAndDeletesInvite(t *testing.T) {
	inv := testInviteFor(t)
	src := writeSourceInvite(t, inv.Code())
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			return Credentials{AuthToken: "t", AgentID: "a"}, nil
		},
		Commit: func(context.Context, Invite, Credentials) error { return errors.New("disco cheio") },
	}
	if _, err := c.Enroll(context.Background(), inv, src); err == nil || !strings.Contains(err.Error(), "disco cheio") {
		t.Fatalf("err = %v", err)
	}
	if locked, _ := store.Exists(); locked {
		t.Fatal("lock nao podia existir apos falha de commit")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf(".dagent deveria ser apagado mesmo apos falha de commit: %v", err)
	}
}

func TestControllerEnrollLockWriteFailureDeletesInvite(t *testing.T) {
	inv := testInviteFor(t)
	src := writeSourceInvite(t, inv.Code())
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))
	store.Protect = func(string) (string, error) { return "", errors.New("dpapi indisponivel") }
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			return Credentials{AuthToken: "t", AgentID: "a"}, nil
		},
		Commit: func(context.Context, Invite, Credentials) error { return nil },
	}
	_, err := c.Enroll(context.Background(), inv, src)
	if err == nil {
		t.Fatal("Enroll deveria falhar quando o lock nao pode ser gravado")
	}
	if locked, _ := store.Exists(); locked {
		t.Fatal("lock nao podia existir se a gravacao falhou")
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf(".dagent deveria ser apagado mesmo quando o lock falha: %v", err)
	}
}

func TestControllerEnrollDeleteFailureKeepsLockAndReports(t *testing.T) {
	inv := testInviteFor(t)
	src := writeSourceInvite(t, inv.Code())
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			return Credentials{AuthToken: "t", AgentID: "a"}, nil
		},
		Commit: func(context.Context, Invite, Credentials) error { return nil },
		Remove: func(string) error { return errors.New("compartilhamento em uso") },
	}
	res, err := c.Enroll(context.Background(), inv, src)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if res.SourceDeleted || res.SourceDeleteErr == nil {
		t.Fatalf("resultado = %+v", res)
	}
	if locked, _ := store.Exists(); !locked {
		t.Fatal("lock deveria permanecer mesmo com falha ao apagar convite")
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf(".dagent deveria permanecer: %v", err)
	}
}

func TestControllerEnrollMissingSourceIsNotAnError(t *testing.T) {
	inv := testInviteFor(t)
	store := testLockStore(filepath.Join(t.TempDir(), LockFileName))
	c := &Controller{
		Store: store,
		Register: func(context.Context, Invite) (Credentials, error) {
			return Credentials{AuthToken: "t", AgentID: "a"}, nil
		},
		Commit: func(context.Context, Invite, Credentials) error { return nil },
	}
	res, err := c.Enroll(context.Background(), inv, filepath.Join(t.TempDir(), "ausente.dagent"))
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if !res.SourceDeleted || res.SourceDeleteErr != nil {
		t.Fatalf("resultado = %+v", res)
	}
}
