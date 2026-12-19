package enrollment

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testLockStore(path string) *LockStore {
	return &LockStore{
		Path:      path,
		Protect:   func(s string) (string, error) { return base64.StdEncoding.EncodeToString([]byte(s)), nil },
		Unprotect: func(s string) (string, error) { b, err := base64.StdEncoding.DecodeString(s); return string(b), err },
		Harden:    func(string) error { return nil },
	}
}

func TestLockStoreExistsWriteReadRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	s := testLockStore(path)

	locked, err := s.Exists()
	if err != nil || locked {
		t.Fatalf("Exists inicial = %v, %v", locked, err)
	}
	if _, found, err := s.Read(); err != nil || found {
		t.Fatalf("Read inicial = %v, %v", found, err)
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	rec := LockRecord{AgentID: "agent-1", ServerURL: "https://api.example.com", Source: "enroll", InstanceID: "inst-1", TokenSHA256: TokenFingerprint("tok")}
	if err := s.Write(rec); err != nil {
		t.Fatalf("Write: %v", err)
	}
	locked, err = s.Exists()
	if err != nil || !locked {
		t.Fatalf("Exists depois = %v, %v", locked, err)
	}
	got, found, err := s.Read()
	if err != nil || !found {
		t.Fatalf("Read = %v, %v", found, err)
	}
	if got.AgentID != "agent-1" || got.ServerURL != "https://api.example.com" || got.Source != "enroll" || got.InstanceID != "inst-1" {
		t.Fatalf("registro = %+v", got)
	}
	if got.LockedAt != now.Format(time.RFC3339) {
		t.Fatalf("LockedAt = %q", got.LockedAt)
	}
	if got.TokenSHA256 == "" || strings.Contains(got.TokenSHA256, "tok") {
		t.Fatalf("fingerprint invalido: %q", got.TokenSHA256)
	}

	if err := s.Remove(); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if locked, _ := s.Exists(); locked {
		t.Fatal("lock deveria ter sido removido")
	}
}

func TestLockStoreDoesNotStorePlaintext(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	s := testLockStore(path)
	if err := s.Write(LockRecord{AgentID: "agente-secreto-123"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "agente-secreto-123") {
		t.Fatalf("conteudo do lock em texto claro: %s", data)
	}
	if !strings.Contains(string(data), lockEnvelopeFormat) {
		t.Fatalf("envelope inesperado: %s", data)
	}
}

func TestLockStoreCorruptIsStillLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	if err := os.WriteFile(path, []byte("nao e json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testLockStore(path)
	locked, err := s.Exists()
	if err != nil || !locked {
		t.Fatalf("Exists = %v, %v", locked, err)
	}
	if _, _, err := s.Read(); err == nil {
		t.Fatal("Read de lock corrompido deveria falhar")
	}
}

func TestLockStoreWriteIsDurableAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockFileName)
	s := testLockStore(path)
	if err := s.Write(LockRecord{AgentID: "a"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".discovery-tmp-") {
			t.Fatalf("temporario residual: %s", e.Name())
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("lock ausente/vazio: %v", err)
	}
}

func TestLockStoreWriteFailsWhenProtectFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), LockFileName)
	s := testLockStore(path)
	s.Protect = func(string) (string, error) { return "", os.ErrPermission }
	if err := s.Write(LockRecord{AgentID: "a"}); err == nil {
		t.Fatal("Write deveria falhar se Protect falhar")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("lock nao deveria existir: %v", statErr)
	}
}

func TestLockStoreExistsFailsOnDirectory(t *testing.T) {
	s := testLockStore(t.TempDir())
	locked, err := s.Exists()
	if err == nil || locked {
		t.Fatalf("Exists em diretorio = %v, %v", locked, err)
	}
}

func TestPendingInviteRoundTrip(t *testing.T) {
	oldHarden := pendingInviteHarden
	pendingInviteHarden = func(string) error { return nil }
	t.Cleanup(func() { pendingInviteHarden = oldHarden })
	dir := t.TempDir()
	p := filepath.Join(dir, PendingFileName)
	// path de origem precisa existir para o sidecar; o conteudo nao importa aqui.
	src := filepath.Join(dir, InviteFileName)
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingInvite(p, "tok@https://api.example.com", src); err != nil {
		// HardenSecretFileACL pode recusar em ambiente de teste sem privilegios;
		// nesse caso o teste ainda valida o formato por tras.
		t.Fatalf("WritePendingInvite: %v", err)
	}
	code, source, found, err := ReadPendingInvite(p)
	if err != nil || !found {
		t.Fatalf("ReadPendingInvite: found=%v err=%v", found, err)
	}
	if code != "tok@https://api.example.com" || source != src {
		t.Fatalf("code=%q source=%q", code, source)
	}
	ClearPendingInvite(p)
	if _, _, found, _ := ReadPendingInvite(p); found {
		t.Fatal("convite pendente deveria ter sido limpo")
	}
	if _, err := os.Stat(PendingSourcePath(p)); !os.IsNotExist(err) {
		t.Fatal("sidecar deveria ter sido removido")
	}
}

func TestPendingInviteMissing(t *testing.T) {
	_, _, found, err := ReadPendingInvite(filepath.Join(t.TempDir(), PendingFileName))
	if err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
}

func TestDecodePendingInviteBytesUTF16(t *testing.T) {
	const want = "tok@https://api.example.com"
	// UTF-16LE com BOM (como alguns caminhos do instalador NSIS podem gravar).
	plain := make([]byte, 0, len(want)*2+2)
	plain = append(plain, 0xFF, 0xFE)
	for _, r := range want {
		plain = append(plain, byte(r), 0)
	}
	if got := decodePendingInviteBytes(plain); got != want {
		t.Fatalf("UTF-16LE BOM = %q", got)
	}
	// UTF-16LE sem BOM (heurística de NULs).
	if got := decodePendingInviteBytes(plain[2:]); got != want {
		t.Fatalf("UTF-16LE sem BOM = %q", got)
	}
	// UTF-8 com BOM + newline.
	utf8data := append([]byte{0xEF, 0xBB, 0xBF}, []byte(want+"\r\n")...)
	if got := decodePendingInviteBytes(utf8data); got != want {
		t.Fatalf("UTF-8 BOM = %q", got)
	}
}
