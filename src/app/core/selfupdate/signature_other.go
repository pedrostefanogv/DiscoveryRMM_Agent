//go:build !linux

package selfupdate

import "discovery/app/core/platform"

// verifyArtifactSignature delega para Authenticode em plataformas Windows
// (e retorna erro fail-closed em outras plataformas quando require=true).
func verifyArtifactSignature(artifactPath, _ string, require bool) error {
	if !require {
		return nil
	}
	return platform.VerifyAuthenticode(artifactPath)
}
