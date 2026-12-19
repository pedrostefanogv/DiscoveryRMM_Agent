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
//  6. só então apagar o arquivo .dagent de origem.
//
// Em qualquer falha antes do passo 6 o arquivo de origem permanece no disco.
type Controller struct {
	Store    *LockStore
	Register func(ctx context.Context, inv Invite) (Credentials, error)
	Commit   func(ctx context.Context, inv Invite, creds Credentials) error
	// Remove apaga o arquivo de origem após sucesso durável (nil = os.Remove).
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

// Enroll executa o fluxo completo para o convite. sourceFile é o caminho do
// .dagent original (opcional). Um lock existente bloqueia sem tocar a rede.
func (c *Controller) Enroll(ctx context.Context, inv Invite, sourceFile string) (Result, error) {
	if c == nil || c.Store == nil || c.Register == nil || c.Commit == nil {
		return Result{}, errors.New("controller de enrollment incompleto")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := inv.Validate(); err != nil {
		return Result{}, err
	}

	// Passo 2: lock ANTES da rede. Erro de leitura/estado do lock é fail-closed.
	locked, err := c.Store.Exists()
	if err != nil {
		return Result{}, fmt.Errorf("verificar vinculo persistente (registro bloqueado): %w", err)
	}
	if locked {
		c.logf("[enrollment] vinculo persistente presente; novo registro bloqueado sem rede")
		return Result{}, ErrLocked
	}

	// Passo 3: registro (única chamada de rede do fluxo).
	c.logf("[enrollment] registrando agente em %s", inv.ServerURL)
	creds, err := c.Register(ctx, inv)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(creds.AuthToken) == "" || strings.TrimSpace(creds.AgentID) == "" {
		return Result{}, errors.New("registro retornou credenciais incompletas (token/agentId)")
	}
	if strings.TrimSpace(creds.Scheme) == "" {
		creds.Scheme = inv.Scheme
	}
	if strings.TrimSpace(creds.Server) == "" {
		creds.Server = inv.Host
	}

	// Passo 4: o commit (config.json + fsync) PRECISA ter sucesso.
	if err := c.Commit(ctx, inv, creds); err != nil {
		return Result{}, fmt.Errorf("falha ao persistir credenciais do registro: %w", err)
	}

	// Passo 5: lock persistente depois do commit. Se falhar, o .dagent NÃO é
	// apagado (o operador pode tentar de novo; o estado fica explícito no log).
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
		return Result{}, fmt.Errorf("registro concluido, mas o lock persistente nao foi gravado (convite preservado): %w", err)
	}

	res := Result{Invite: inv, Credentials: creds, LockedAt: lockedAt, SourceFile: sourceFile}

	// Passo 6: só agora o arquivo .dagent é apagado.
	if strings.TrimSpace(sourceFile) != "" {
		remove := c.Remove
		if remove == nil {
			remove = os.Remove
		}
		var err error
		for attempt := 1; attempt <= 5; attempt++ {
			err = remove(sourceFile)
			if err == nil || errors.Is(err, os.ErrNotExist) {
				break
			}
			if attempt < 5 {
				time.Sleep(100 * time.Millisecond)
			}
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				res.SourceDeleted = true
			} else {
				res.SourceDeleteErr = err
				c.logf("[enrollment] aviso: falha ao apagar convite %s apos sucesso: %v", sourceFile, err)
			}
		} else {
			res.SourceDeleted = true
		}
	}
	return res, nil
}
