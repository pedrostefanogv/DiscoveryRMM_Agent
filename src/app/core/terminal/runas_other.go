//go:build !windows

package terminal

// RunAs é o pedido de identidade do shell do terminal ("system"/"user"/"admin"/"custom").
// Em não-Windows só existe a identidade herdada do processo do agente — os
// stubs mantêm a API compilável e o comportamento inalterado.
type RunAs string

const (
	RunAsInherit RunAs = ""
	RunAsSystem  RunAs = "system"
	RunAsUser    RunAs = "user"
	RunAsAdmin   RunAs = "admin"
	RunAsCustom  RunAs = "custom"
)

// RunAsCredentials carrega credenciais para spawn como usuário específico (Windows).
type RunAsCredentials struct {
	Username string `json:"username"`
	Domain   string `json:"domain,omitempty"`
	Password string `json:"password"`
	Elevate  bool   `json:"elevate"`
}

// RunAsEffectiveInfo descreve a identidade efetiva após a criação do shell.
type RunAsEffectiveInfo struct {
	RunAs    string `json:"runAs"`
	Elevated bool   `json:"elevated"`
	Identity string `json:"identity,omitempty"`
	Warning  string `json:"warning,omitempty"`
}

// ParseRunAs mapeia qualquer valor para RunAsInherit fora do Windows.
func ParseRunAs(s string) RunAs { return RunAsInherit }

// ValidRunAs aceita os mesmos valores do Windows (validação de contrato).
func ValidRunAs(s string) bool {
	switch s {
	case "", "inherit", "system", "user", "admin", "custom":
		return true
	}
	return false
}

// EffectiveRunAs devolve "inherit" fora do Windows.
func EffectiveRunAs(RunAs) string { return "inherit" }
