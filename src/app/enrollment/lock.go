package enrollment

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"discovery/app/core/platform"
)

const (
	// LockFileName é o arquivo do vínculo persistente (separado do config.json).
	LockFileName = "enrollment.lock.json"
	// PendingFileName é o convite pendente gravado por /ENROLL ou pelo helper.
	PendingFileName = "enrollment.pending"
	// PendingSourceFileName guarda o caminho do .dagent original (para apagar
	// somente depois do sucesso durável).
	PendingSourceFileName = "enrollment.pending.source"

	lockEnvelopeFormat = "discovery-enrollment-lock"
	lockFormatVersion  = 1
)

// ErrLocked é devolvido quando o vínculo persistente já existe: nenhum novo
// registro pode ser iniciado (a checagem acontece antes de qualquer rede).
var ErrLocked = errors.New("agente ja vinculado: novo registro bloqueado")

// DefaultLockPath devolve o caminho padrão do lock persistente.
func DefaultLockPath() string {
	return filepath.Join(platform.DataDir(), LockFileName)
}

// DefaultPendingPath devolve o caminho padrão do convite pendente.
func DefaultPendingPath() string {
	return filepath.Join(platform.DataDir(), PendingFileName)
}

// PendingSourcePath devolve o sidecar que guarda o caminho do .dagent original.
func PendingSourcePath(pendingPath string) string {
	return strings.TrimSpace(pendingPath) + ".source"
}

// LockRecord é o conteúdo protegido do lock (não contém segredo: não guardamos
// o token, apenas identidade/URL/origem).
type LockRecord struct {
	Version     int    `json:"version"`
	LockedAt    string `json:"lockedAt,omitempty"`
	AgentID     string `json:"agentId,omitempty"`
	ServerURL   string `json:"serverUrl,omitempty"`
	Source      string `json:"source,omitempty"`
	InstanceID  string `json:"instanceId,omitempty"`
	TokenSHA256 string `json:"tokenSha256,omitempty"`
}

type lockEnvelope struct {
	Format    string `json:"format"`
	Version   int    `json:"version"`
	Protected string `json:"protected"`
}

// LockStore lê/escreve o vínculo persistente. O conteúdo é protegido por DPAPI
// (escopo de máquina) e o arquivo recebe DACL restrita (SYSTEM/Administradores).
type LockStore struct {
	Path      string
	Now       func() time.Time
	Protect   func(string) (string, error)
	Unprotect func(string) (string, error)
	Harden    func(string) error
}

// NewLockStore cria um store para o caminho informado (vazio = default).
func NewLockStore(path string) *LockStore {
	if strings.TrimSpace(path) == "" {
		path = DefaultLockPath()
	}
	return &LockStore{Path: path}
}

func (s *LockStore) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *LockStore) protect(plain string) (string, error) {
	if s != nil && s.Protect != nil {
		return s.Protect(plain)
	}
	if runtime.GOOS == "windows" {
		return platform.ProtectSecret(plain)
	}
	// Fora do Windows não há DPAPI: o lock segue em texto (modo 0600 abaixo).
	return plain, nil
}

func (s *LockStore) unprotect(value string) (string, error) {
	if s != nil && s.Unprotect != nil {
		return s.Unprotect(value)
	}
	if runtime.GOOS == "windows" {
		return platform.UnprotectSecret(value)
	}
	return value, nil
}

func (s *LockStore) harden(path string) error {
	if s != nil && s.Harden != nil {
		return s.Harden(path)
	}
	return platform.HardenSecretFileACL(path)
}

// Exists informa se o lock persistente existe. Qualquer erro que não seja
// "arquivo inexistente" deve ser tratado como bloqueio (fail-closed) pelo caller.
func (s *LockStore) Exists() (bool, error) {
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return false, errors.New("lock store sem caminho")
	}
	info, err := os.Stat(s.Path)
	if err == nil {
		if info.IsDir() {
			return false, fmt.Errorf("lock invertido: %s e diretorio", s.Path)
		}
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Read devolve o registro do lock. found=false quando o arquivo não existe.
func (s *LockStore) Read() (rec LockRecord, found bool, err error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return LockRecord{}, false, nil
		}
		return LockRecord{}, false, err
	}
	var env lockEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return LockRecord{}, true, fmt.Errorf("lock corrompido: %w", err)
	}
	if env.Format != lockEnvelopeFormat {
		return LockRecord{}, true, errors.New("lock com formato desconhecido")
	}
	if strings.TrimSpace(env.Protected) == "" {
		return LockRecord{}, true, errors.New("lock sem payload protegido")
	}
	plain, err := s.unprotect(env.Protected)
	if err != nil {
		return LockRecord{}, true, fmt.Errorf("falha ao decifrar lock: %w", err)
	}
	if err := json.Unmarshal([]byte(plain), &rec); err != nil {
		return LockRecord{}, true, fmt.Errorf("lock com payload invalido: %w", err)
	}
	return rec, true, nil
}

// Write grava o lock de forma durável (fsync) e com ACL restrita. Só deve ser
// chamado DEPOIS que o registro/configuração foram efetivados com sucesso.
func (s *LockStore) Write(rec LockRecord) error {
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return errors.New("lock store sem caminho")
	}
	if rec.Version <= 0 {
		rec.Version = lockFormatVersion
	}
	if strings.TrimSpace(rec.LockedAt) == "" {
		rec.LockedAt = s.now().UTC().Format(time.RFC3339)
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("serializar lock: %w", err)
	}
	protected, err := s.protect(string(payload))
	if err != nil {
		return fmt.Errorf("proteger lock via DPAPI: %w", err)
	}
	data, err := json.MarshalIndent(lockEnvelope{
		Format:    lockEnvelopeFormat,
		Version:   lockFormatVersion,
		Protected: protected,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("serializar envelope do lock: %w", err)
	}
	if err := writeFileAtomicDurable(s.Path, data, 0o600, s.harden); err != nil {
		return fmt.Errorf("gravar lock persistente: %w", err)
	}
	return nil
}

// Remove apaga o lock. Uso restrito a reset administrativo/testes.
func (s *LockStore) Remove() error {
	if s == nil || strings.TrimSpace(s.Path) == "" {
		return nil
	}
	if err := os.Remove(s.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// LockExists consulta o lock no caminho padrão.
func LockExists() (bool, error) {
	return (&LockStore{Path: DefaultLockPath()}).Exists()
}

// TokenFingerprint devolve o SHA-256 hex do token (para diagnóstico/lock).
func TokenFingerprint(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// WritePendingInvite grava o convite pendente (texto puro) e, opcionalmente, o
// caminho do .dagent original no sidecar. O conteúdo do convite é secreto: o
// arquivo recebe ACL restrita.
// pendingInviteHarden é injetável em testes (o processo de teste roda em IL
// médio e perde acesso ao arquivo depois da DACL SYSTEM/Admins).
var pendingInviteHarden = platform.HardenSecretFileACL

func WritePendingInvite(pendingPath, code, sourceFile string) error {
	p := strings.TrimSpace(pendingPath)
	if p == "" {
		return errors.New("caminho de convite pendente vazio")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return ErrEmptyInvite
	}
	if err := writeFileAtomicDurable(p, []byte(code), 0o600, pendingInviteHarden); err != nil {
		return fmt.Errorf("gravar convite pendente: %w", err)
	}
	src := strings.TrimSpace(sourceFile)
	if src != "" {
		if err := writeFileAtomicDurable(PendingSourcePath(p), []byte(src), 0o600, nil); err != nil {
			return fmt.Errorf("gravar origem do convite pendente: %w", err)
		}
	} else {
		_ = os.Remove(PendingSourcePath(p))
	}
	return nil
}

// ReadPendingInvite lê o convite pendente e o caminho da origem (se houver).
// found=false quando não existe convite pendente.
func ReadPendingInvite(pendingPath string) (code, sourceFile string, found bool, err error) {
	p := strings.TrimSpace(pendingPath)
	if p == "" {
		return "", "", false, nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", false, nil
		}
		return "", "", false, err
	}
	code = decodePendingInviteBytes(data)
	if src, serr := os.ReadFile(PendingSourcePath(p)); serr == nil {
		sourceFile = strings.TrimSpace(string(src))
	}
	return code, sourceFile, true, nil
}

// decodePendingInviteBytes aceita UTF-8 (com/sem BOM) e UTF-16LE (com BOM ou
// sem BOM). O instalador NSIS (Unicode) pode gravar o pending em UTF-16LE.
func decodePendingInviteBytes(data []byte) string {
	if len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE {
		return decodeUTF16LE(data[2:])
	}
	if len(data) >= 4 {
		nuls := 0
		for i := 1; i < len(data); i += 2 {
			if data[i] == 0 {
				nuls++
			}
		}
		if nuls >= len(data)/4 {
			return decodeUTF16LE(data)
		}
	}
	return strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
}

func decodeUTF16LE(data []byte) string {
	words := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		words = append(words, binary.LittleEndian.Uint16(data[i:i+2]))
	}
	return strings.TrimSpace(string(utf16.Decode(words)))
}

// ClearPendingInvite remove o convite pendente e o sidecar de origem.
func ClearPendingInvite(pendingPath string) {
	p := strings.TrimSpace(pendingPath)
	if p == "" {
		return
	}
	_ = os.Remove(p)
	_ = os.Remove(PendingSourcePath(p))
}

// writeFileAtomicDurable grava via arquivo temporário no mesmo diretório, com
// fsync, ACL opcional e rename atômico. É a definição de "sucesso durável" do
// fluxo de convite (usada para config, lock e arquivo pendente).
func writeFileAtomicDurable(path string, data []byte, perm os.FileMode, harden func(string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("criar diretorio %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".discovery-tmp-*")
	if err != nil {
		return fmt.Errorf("criar temporario: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("escrever temporario: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fsync temporario: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("fechar temporario: %w", err)
	}
	if perm != 0 {
		_ = os.Chmod(tmpName, perm)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("renomear temporario: %w", err)
	}
	cleanup = false
	// A ACL restrita (SYSTEM/Administradores) é aplicada DEPOIS do rename: o
	// processo que chama em contexto não elevado ainda precisa do direito de
	// DELETE sobre o temporário para renomeá-lo. Em produção o caminho é
	// sempre executado pelo serviço (SYSTEM) ou pelo auxiliar elevado.
	if harden != nil {
		if err := harden(path); err != nil {
			return fmt.Errorf("aplicar ACL restrita: %w", err)
		}
	}
	// fsync do diretório é best-effort: no Windows não é exigido/aberto com sucesso.
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
