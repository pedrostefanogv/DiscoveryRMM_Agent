package debug

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"discovery/app/core/platform"
	"discovery/app/enrollment"
)

type linuxEnrollFile struct {
	ServerURL        string `json:"serverUrl"`
	DeployToken      string `json:"deployToken"`
	Enrollment       string `json:"enrollment"`
	AutoProvisioning bool   `json:"autoProvisioning"`
}

// tryLinuxEnrollJSON consome /etc/discovery-rmm/enroll.json gravado pelo
// install.sh no Linux. Retorna true se o arquivo existia e foi tratado.
func (s *Service) tryLinuxEnrollJSON(ctx context.Context) bool {
	enrollPath := filepath.Join(platform.ConfigDir(), "enroll.json")
	raw, err := os.ReadFile(enrollPath)
	if err != nil {
		return false
	}

	var ef linuxEnrollFile
	if err := json.Unmarshal(raw, &ef); err != nil {
		s.logf("[enrollment] enroll.json inválido: " + err.Error())
		return true
	}

	inviteCode := strings.TrimSpace(ef.Enrollment)
	if inviteCode == "" && strings.TrimSpace(ef.DeployToken) != "" {
		tok := strings.TrimSpace(ef.DeployToken)
		srv := strings.TrimSpace(ef.ServerURL)
		if strings.Contains(tok, "@") {
			inviteCode = tok
		} else if srv != "" {
			inviteCode = tok + "@" + srv
		}
	}

	if inviteCode == "" {
		if ef.AutoProvisioning {
			s.logf("[enrollment] enroll.json em modo autoProvisioning (zero-touch) — removendo arquivo temporário")
			_ = os.Remove(enrollPath)
			return false
		}
		return false
	}

	inv, perr := enrollment.ParseInviteText(inviteCode)
	if perr != nil {
		s.logf("[enrollment] enroll.json com convite inválido: " + perr.Error())
		return true
	}

	locked, lockErr := s.enrollmentLocked()
	if lockErr != nil {
		s.logf("[enrollment] falha ao verificar vínculo persistente (enroll.json recusado): " + lockErr.Error())
		return true
	}
	if locked {
		s.logf("[enrollment] vínculo persistente presente: descartando enroll.json")
		_ = os.Remove(enrollPath)
		return true
	}

	if inst, _, loadErr := s.loadInstallerConfig(); loadErr == nil &&
		strings.TrimSpace(inst.AuthToken) != "" && strings.TrimSpace(inst.AgentID) != "" {
		s.logf("[enrollment] agente já possui credenciais: descartando enroll.json")
		_ = os.Remove(enrollPath)
		return true
	}

	// Não passar enrollPath como sourceFile: Controller.Enroll remove sourceFile
	// incondicionalmente no defer mesmo em erro transitório de rede, o que deixaria
	// o host sem enroll.json no primeiro boot caso a API esteja temporariamente indisponível.
	res, err := s.enrollFromInvite(ctx, inv, "")
	if err != nil {
		if errors.Is(err, enrollment.ErrLocked) {
			s.logf("[enrollment] vínculo persistente presente durante registro: descartando enroll.json")
			_ = os.Remove(enrollPath)
			return true
		}
		s.logf("[enrollment] falha ao registrar via enroll.json (preservado para retry): " + err.Error())
		return true
	}
	s.logf("[enrollment] agente Linux vinculado via enroll.json: agentId=" + res.Credentials.AgentID)
	_ = os.Remove(enrollPath)
	return true
}
