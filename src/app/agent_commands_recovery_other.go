//go:build !windows && !linux

package app

import "fmt"

// launchAgentServiceRestart é o stub não-Windows: o serviço do agente só
// existe no Windows (SCM). O handler já recusa a variante não-SYSTEM.
func launchAgentServiceRestart() error {
	return fmt.Errorf("recuperação do serviço do agente indisponível fora do Windows")
}
