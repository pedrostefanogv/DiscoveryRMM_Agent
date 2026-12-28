//go:build linux

package sysctrl

import (
	"fmt"
	"strings"
)

// ServiceAction é a ação solicitada pelo console.
type ServiceAction string

const (
	ActionStart   ServiceAction = "start"
	ActionStop    ServiceAction = "stop"
	ActionRestart ServiceAction = "restart"
	ActionEnable  ServiceAction = "enable"
	ActionDisable ServiceAction = "disable"
)

// ParseServiceAction valida a ação de controle de serviço.
func ParseServiceAction(raw string) (ServiceAction, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "start":
		return ActionStart, true
	case "stop":
		return ActionStop, true
	case "restart":
		return ActionRestart, true
	case "enable":
		return ActionEnable, true
	case "disable":
		return ActionDisable, true
	default:
		return "", false
	}
}

const (
	ProductTypeWorkstation = "LinuxWorkstation"
	ProductTypeServerNT    = "LinuxServer"
	ProductTypeLanmanNT    = "LinuxServer"
	ProductTypeUnknown     = "unknown"
)

var alwaysDeniedLinuxServices = map[string]string{
	"discovery-agent":          "é o serviço do próprio Discovery RMM Agent; pará-lo desconecta o host",
	"discovery-service":        "é o serviço do próprio Discovery RMM Agent; pará-lo desconecta o host",
	"sshd":                     "serviço SSH; pará-lo pode isolar permanentemente o servidor",
	"ssh":                      "serviço SSH; pará-lo pode isolar permanentemente o servidor",
	"dbus":                     "barramento D-Bus; pará-lo derruba o gerenciamento systemd",
	"dbus-broker":              "barramento D-Bus; pará-lo derruba o gerenciamento systemd",
	"systemd-journald":         "journald é o sistema de auditoria/logs do SO",
	"systemd-journald-dev-log": "journald é o sistema de auditoria/logs do SO",
	"systemd-journald-audit":   "journald é o sistema de auditoria/logs do SO",
	"systemd-udevd":            "udevd gerencia dispositivos do kernel",
	"systemd-logind":           "logind gerencia sessões de usuário",
	"networkmanager":           "parar a rede desconecta o servidor do RMM",
	"systemd-networkd":         "parar a rede desconecta o servidor do RMM",
	"networking":               "parar a rede desconecta o servidor do RMM",
}

func normalizeLinuxServiceName(raw string) string {
	n := strings.ToLower(strings.TrimSpace(raw))
	for _, suffix := range []string{".service", ".socket"} {
		if strings.HasSuffix(n, suffix) {
			n = strings.TrimSuffix(n, suffix)
			break
		}
	}
	// Units de template (ex.: sshd@10.0.0.1:22, sshd@, dbus@): normaliza pelo prefixo.
	if idx := strings.IndexByte(n, '@'); idx >= 0 {
		n = n[:idx]
	}
	return n
}

type ServiceGuardPolicy struct{}

func DefaultServiceGuardPolicy() ServiceGuardPolicy { return ServiceGuardPolicy{} }

type ServiceGuardDecision struct {
	Allowed     bool
	ServiceName string
	MatchedList string
	Reason      string
}

type ServiceActionResult struct {
	Executed bool
	Decision ServiceGuardDecision
	Err      error
}

// DetectProductType identifica o perfil do host Linux.
func DetectProductType() string {
	return ProductTypeServerNT
}

// EvaluateServiceAction aplica postura fail-closed para serviços críticos do Linux.
func EvaluateServiceAction(_ ServiceGuardPolicy, serviceName string, action ServiceAction, _ string) ServiceGuardDecision {
	clean := strings.TrimSpace(serviceName)
	switch action {
	case ActionStart, ActionStop, ActionRestart, ActionEnable, ActionDisable:
	default:
		return ServiceGuardDecision{
			Allowed:     false,
			ServiceName: clean,
			MatchedList: "validation",
			Reason:      fmt.Sprintf("ação não suportada: %q", action),
		}
	}
	if clean == "" || strings.HasPrefix(clean, "-") {
		return ServiceGuardDecision{
			Allowed:     false,
			ServiceName: clean,
			MatchedList: "validation",
			Reason:      "nome do serviço vazio ou inválido",
		}
	}
	norm := normalizeLinuxServiceName(clean)
	if norm == "" {
		return ServiceGuardDecision{
			Allowed:     false,
			ServiceName: clean,
			MatchedList: "validation",
			Reason:      "nome do serviço vazio",
		}
	}
	if action != ActionStart && action != ActionEnable {
		if reason, denied := alwaysDeniedLinuxServices[norm]; denied {
			return ServiceGuardDecision{
				Allowed:     false,
				ServiceName: clean,
				MatchedList: "alwaysDeniedLinux",
				Reason:      reason,
			}
		}
	}
	return ServiceGuardDecision{
		Allowed:     true,
		ServiceName: clean,
		MatchedList: "linuxDefault",
		Reason:      fmt.Sprintf("ação %q autorizada para unit %q", action, clean),
	}
}

// ApplyServiceAction avalia o guard e aplica a ação no systemd.
func ApplyServiceAction(serviceName string, action ServiceAction, productType string) ServiceActionResult {
	decision := EvaluateServiceAction(DefaultServiceGuardPolicy(), serviceName, action, productType)
	result := ServiceActionResult{Decision: decision}
	if !decision.Allowed {
		return result
	}

	var err error
	switch action {
	case ActionStart:
		err = StartService(decision.ServiceName)
	case ActionStop:
		err = StopService(decision.ServiceName)
	case ActionRestart:
		err = RestartService(decision.ServiceName)
	case ActionEnable:
		err = EnableService(decision.ServiceName)
	case ActionDisable:
		err = DisableService(decision.ServiceName)
	default:
		err = fmt.Errorf("ação não suportada: %s", action)
	}
	if err != nil {
		result.Err = err
		return result
	}
	result.Executed = true
	return result
}
