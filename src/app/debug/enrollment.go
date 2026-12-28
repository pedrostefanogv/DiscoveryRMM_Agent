package debug

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"discovery/app/core/platform"
	"discovery/app/enrollment"
)

// ── Vínculo persistente e convite (task-2) ───────────────────────────────
//
// O lock fica em arquivo PRÓPRIO (enrollment.lock.json), separado de
// config.json: update in-place e reparo não o apagam. Ele registra que esta
// instalação já foi vinculada e, a partir daí, nenhum novo registro pode ser
// iniciado — a checagem vem ANTES de qualquer chamada de rede.

func (s *Service) enrollmentDataDir() string {
	if s != nil && strings.TrimSpace(s.enrollmentDir) != "" {
		return s.enrollmentDir
	}
	return platform.DataDir()
}

func (s *Service) enrollmentLockPath() string {
	return filepath.Join(s.enrollmentDataDir(), enrollment.LockFileName)
}

func (s *Service) enrollmentPendingPath() string {
	return filepath.Join(s.enrollmentDataDir(), enrollment.PendingFileName)
}

func (s *Service) enrollmentLockStore() *enrollment.LockStore {
	return enrollment.NewLockStore(s.enrollmentLockPath())
}

// enrollmentLocked consulta o vínculo persistente (erro = tratar como travado).
func (s *Service) enrollmentLocked() (bool, error) {
	return s.enrollmentLockStore().Exists()
}

// writeEnrollmentLock persiste o vínculo. Só deve ser chamado depois do
// sucesso durável (config persistido / credenciais validadas).
func (s *Service) writeEnrollmentLock(rec enrollment.LockRecord) error {
	return s.enrollmentLockStore().Write(rec)
}

// tryPendingEnrollmentInvite consome o convite pendente gravado pelo instalador
// (/ENROLL=) ou pelo auxiliar elevado (.dagent / deep link). Retorna true
// quando existia um convite pendente — nesse caso o fluxo legado de deploy
// token não deve rodar nesta inicialização.
func (s *Service) tryPendingEnrollmentInvite(ctx context.Context) bool {
	if s.tryLinuxEnrollJSON(ctx) {
		return true
	}
	pending := s.enrollmentPendingPath()
	code, sourceFile, found, err := enrollment.ReadPendingInvite(pending)
	if err != nil {
		s.logf("[enrollment] falha ao ler convite pendente: " + err.Error())
		// Fail-closed: nao cair no bootstrap legado enquanto o convite pode existir.
		return true
	}
	if !found {
		return false
	}
	if strings.TrimSpace(sourceFile) != "" {
		defer func() {
			if _, delErr := enrollment.RemoveSourceFile(sourceFile, nil); delErr != nil {
				s.logf(fmt.Sprintf("[enrollment] aviso: falha ao apagar arquivo de provisionamento %s: %v", sourceFile, delErr))
			}
		}()
	}

	inv, perr := enrollment.ParseInviteText(code)
	if perr != nil {
		s.logf("[enrollment] convite pendente invalido: " + perr.Error())
		enrollment.ClearPendingInvite(pending)
		// O pending invalido foi descartado; o bootstrap legado pode seguir neste boot.
		return false
	}

	locked, lockErr := s.enrollmentLocked()
	if lockErr != nil {
		s.logf("[enrollment] falha ao verificar vinculo persistente (convite recusado): " + lockErr.Error())
		return true
	}
	if locked {
		s.logf("[enrollment] vinculo persistente presente: convite pendente recusado sem rede")
		enrollment.ClearPendingInvite(pending)
		return true
	}

	// Credenciais já existentes também caracterizam vínculo (instalação antiga
	// anterior ao lock): não permitir que um convite novo sobrescreva a identidade.
	if inst, _, loadErr := s.loadInstallerConfig(); loadErr == nil &&
		strings.TrimSpace(inst.AuthToken) != "" && strings.TrimSpace(inst.AgentID) != "" {
		s.logf("[enrollment] agente ja possui credenciais: convite pendente recusado sem rede")
		enrollment.ClearPendingInvite(pending)
		return true
	}

	res, err := s.enrollFromInvite(ctx, inv, sourceFile)
	if err != nil {
		s.logf("[enrollment] falha ao processar convite pendente: " + err.Error())
		// O convite fica pendente para nova tentativa em próximo boot (o .dagent
		// de origem não é apagado em falha).
		return true
	}
	s.logf("[enrollment] agente vinculado via convite: agentId=" + res.Credentials.AgentID)
	enrollment.ClearPendingInvite(pending)
	return true
}

// enrollFromInvite executa o registro a partir de um convite já normalizado:
// lock (antes da rede) → registro → config durável → lock durável → apaga .dagent.
func (s *Service) enrollFromInvite(ctx context.Context, inv enrollment.Invite, sourceFile string) (enrollment.Result, error) {
	inst, path, err := s.loadInstallerConfig()
	if err != nil {
		// Sem config ainda (instalador genérico recém-copiado): parte de zero e
		// deixa persistInstallerConfig gravar no caminho canônico (ProgramData).
		inst = InstallerConfig{}
		path = ""
	}

	ctrl := &enrollment.Controller{
		Store: s.enrollmentLockStore(),
		Register: func(ctx context.Context, inv enrollment.Invite) (enrollment.Credentials, error) {
			token, agentID, clientID, siteID, resolvedScheme, err := s.registerAgentFromDeployToken(ctx, inv.Scheme, inv.Host, inv.Token, true)
			if err != nil {
				return enrollment.Credentials{}, err
			}
			return enrollment.Credentials{
				AuthToken: token,
				AgentID:   agentID,
				ClientID:  clientID,
				SiteID:    siteID,
				Scheme:    resolvedScheme,
				Server:    inv.Host,
			}, nil
		},
		Commit: func(ctx context.Context, inv enrollment.Invite, creds enrollment.Credentials) error {
			return s.persistInviteEnrollment(inst, path, inv, creds)
		},
		Logf: func(format string, args ...any) { s.logf(fmt.Sprintf(format, args...)) },
	}

	res, err := ctrl.Enroll(ctx, inv, sourceFile)
	if err != nil {
		return res, err
	}

	scheme := strings.TrimSpace(res.Credentials.Scheme)
	if scheme == "" {
		scheme = inv.Scheme
	}
	server := strings.TrimSpace(res.Credentials.Server)
	if server == "" {
		server = inv.Host
	}
	s.ApplyRuntimeConnectionConfig(scheme, server, res.Credentials.AuthToken, res.Credentials.AgentID, inst.NatsServer, inst.NatsWsServer)
	if s.agentConn != nil {
		s.agentConn.Reload()
	}
	s.syncVaultAfterBootstrap()
	return res, nil
}

// persistInviteEnrollment grava as credenciais do convite em config.json e limpa
// o deploy token de cópias antigas (origem/override). O erro é propagado para o
// Controller NÃO gravar o lock nem apagar o .dagent.
func (s *Service) persistInviteEnrollment(base InstallerConfig, basePath string, inv enrollment.Invite, creds enrollment.Credentials) error {
	inst := base
	scheme := strings.TrimSpace(creds.Scheme)
	if scheme == "" {
		scheme = inv.Scheme
	}
	server := strings.TrimSpace(creds.Server)
	if server == "" {
		server = inv.Host
	}
	if scheme == "" || server == "" {
		return fmt.Errorf("credenciais do convite sem scheme/server")
	}

	inst.ApiScheme = scheme
	inst.ApiServer = server
	inst.AuthToken = strings.TrimSpace(creds.AuthToken)
	inst.AgentID = strings.TrimSpace(creds.AgentID)
	inst.APIKey = ""
	if v := strings.TrimSpace(creds.ClientID); v != "" {
		inst.ClientID = v
	}
	if v := strings.TrimSpace(creds.SiteID); v != "" {
		inst.SiteID = v
	}
	insecure := scheme == "http"
	inst.ApiInsecure = &insecure

	writePath, err := persistInstallerConfig(basePath, inst)
	if err != nil {
		return err
	}
	if writePath != basePath && strings.TrimSpace(basePath) != "" {
		if scrubErr := scrubInstallerConfigSource(basePath, inst); scrubErr != nil {
			s.logf("[enrollment] aviso: falha ao limpar deploy token no config de origem: " + scrubErr.Error())
		}
	}
	if overridePath := findInstallerOverridePath(); overridePath != "" && overridePath != basePath {
		if scrubErr := scrubInstallerConfigSource(overridePath, inst); scrubErr != nil {
			s.logf("[enrollment] aviso: falha ao limpar deploy token no override: " + scrubErr.Error())
		}
	}
	return nil
}
