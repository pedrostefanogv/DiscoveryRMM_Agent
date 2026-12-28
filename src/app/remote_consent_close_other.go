//go:build !windows && !linux

package app

func reportAgentInitiatedCloseIfNeeded(_, _ string) {}
