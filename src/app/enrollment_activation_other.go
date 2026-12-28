//go:build !windows && !linux

package app

import "errors"

func elevateEnrollmentProcess(args []string) (int, error) {
	return 1, errors.New("enrollment com elevacao UAC disponivel apenas no Windows")
}

func restartAgentServiceForEnrollment() error {
	return errors.New("servico DiscoveryAgent disponivel apenas no Windows")
}
