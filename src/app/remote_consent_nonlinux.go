//go:build !linux

package app

import "discovery/app/core/remotesession"

func wireLinuxRemoteConsentManager(_ *remotesession.Manager, _ func() (apiBase, token, agentID string)) {
}
