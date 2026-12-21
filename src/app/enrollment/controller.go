package enrollment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Credentials são as credenciais definitivas devolvidas pelo registro.
type Credentials struct {
	AuthToken  string
	AgentID    string
	ClientID   string
	SiteID     string
	InstanceID string
	Scheme     string // scheme efetivamente usado (pode ter caído para http)
	Server     string // host[:porta] efetivo
}

// Controller coordena o registro de um convite. A ordem é deliberada:
//
//  1. validar o convite;
//  2. conferir o lock persistente (falha-fechada) ANTES de qualquer rede;
//  3. registrar (rede);
//  4. persistir a configuração com sucesso durável;
//  5. gravar o lock persistente com sucesso durável;
//  6. apagar o arquivo .dagent de origem SEMPRE ao concluir a tentativa
//     (independentemente de sucesso ou falha no registro junto ao servidor).
type Controller struct {
	Store    *LockStore
	Register func(ctx context.Context, inv Invite) (Credentials, error)
	Commit   func(ctx context.Context, inv Invite, creds Credentials) error
	// Remove apaga o arquivo de origem ao fim da tentativa (nil = os.Remove).
	Remove func(path string) error
	Logf   func(format string, args ...any)
	Now    func() time.Time
}

// Result descreve um enrollment concluído.
type Result struct {
	Invite          Invite
	Credentials     Credentials
	LockedAt        time.Time
	SourceFile      string
	SourceDeleted   bool
	SourceDeleteErr error
}

func (c *Controller) logf(format string, args ...any) {
	if c != nil && c.Logf != nil {
		c.Logf(format, args...)
	}
}

func (c *Controller) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now().UTC()
}

// RemoveSourceFile apaga o arquivo .dagent de origem com retries curtos (para
// tolerar bloqueios transitórios de antivírus/Explorer no Windows). Retorna
// deleted=true quando o arquivo foi removido ou já não existia.
func RemoveSourceFile(path string, remove func(string) error) (deleted bool, err error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return false, nil
	}
	if remove == nil {
		remove = os.Remove
	}
	for attempt := 1; attempt <= 5; attempt++ {
		err = remove(p)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		if attempt < 5 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return false, err
}

// Enroll executa o fluxo completo para o convite. sourceFile é o caminho do
// .dagent original (opcional) e é sempre apagado ao final da tentativa,
// independentemente de sucesso ou falha. Um lock existente bloqueia sem tocar a rede.
func (c *Controller) Enroll(ctx context.Context, inv Invite, sourceFile string) (res Result, retErr error) {
	res.SourceFile = sourceFile
	if strings.TrimSpace(sourceFile) != "" {
		defer func() {
			var removeFn func(string) error
			if c != nil {
				removeFn = c.Remove
			}
			deleted, delErr := RemoveSourceFile(sourceFile, removeFn)
			res.SourceDeleted = deleted
			res.SourceDeleteErr = delErr
			if delErr != nil {
				c.logf("[enrollment] aviso: falha ao apagar convite %s: %v", sourceFile, delErr)
			}
		}()
	}

	if c == nil || c.Store == nil || c.Register == nil || c.Commit == nil {
		return res, errors.New("controller de enrollment incompleto")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := inv.Validate(); err != nil {
		return res, err
	}

	// Passo 2: lock ANTES da rede. Erro de leitura/estado do lock é fail-closed.
	locked, err := c.Store.Exists()
	if err != nil {
		return res, fmt.Errorf("verificar vinculo persistente (registro bloqueado): %w", err)
	}
	if locked {
		c.logf("[enrollment] vinculo persistente presente; novo registro bloqueado sem rede")
		return res, ErrLocked
	}

	// Passo 3: registro (única chamada de rede do fluxo).
	c.logf("[enrollment] registrando agente em %s", inv.ServerURL)
	creds, err := c.Register(ctx, inv)
	if err != nil {
		return res, err
	}
	if strings.TrimSpace(creds.AuthToken) == "" || strings.TrimSpace(creds.AgentID) == "" {
		return res, errors.New("registro retornou credenciais incompletas (token/agentId)")
	}
	if strings.TrimSpace(creds.Scheme) == "" {
		creds.Scheme = inv.Scheme
	}
	if strings.TrimSpace(creds.Server) == "" {
		creds.Server = inv.Host
	}

	// Passo 4: o commit (config.json + fsync) PRECISA ter sucesso.
	if err := c.Commit(ctx, inv, creds); err != nil {
		return res, fmt.Errorf("falha ao persistir credenciais do registro: %w", err)
	}

	// Passo 5: lock persistente depois do commit.
	lockedAt := c.now().UTC()
	rec := LockRecord{
		Version:     lockFormatVersion,
		LockedAt:    lockedAt.Format(time.RFC3339),
		AgentID:     strings.TrimSpace(creds.AgentID),
		ServerURL:   inv.ServerURL,
		Source:      "enroll",
		InstanceID:  strings.TrimSpace(creds.InstanceID),
		TokenSHA256: TokenFingerprint(inv.Token),
	}
	if err := c.Store.Write(rec); err != nil {
		return res, fmt.Errorf("registro concluido, mas o lock persistente nao foi gravado: %w", err)
	}

	res.Invite = inv
	res.Credentials = creds
	res.LockedAt = lockedAt
	return res, nil
}
