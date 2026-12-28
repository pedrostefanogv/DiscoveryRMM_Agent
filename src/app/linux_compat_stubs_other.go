//go:build !windows

package app

import (
	"context"
	"sync"

	"discovery/app/core/notifyui"
	"discovery/app/core/remotesession"
)

type remoteSessionWorkerEntry struct {
	done chan struct{}
}

var remoteSessionWorkers = struct {
	mu   sync.Mutex
	byID map[string]*remoteSessionWorkerEntry
}{byID: map[string]*remoteSessionWorkerEntry{}}

// NativePreflightResult é o stub não-Windows.
type NativePreflightResult struct {
	Success      bool   `json:"success"`
	Error        string `json:"error,omitempty"`
	CheckedAtUTC string `json:"checkedAtUtc,omitempty"`
}

func configureRemoteConsentRuntime(_, _, _ string)          {}
func configureRemoteConsentBrand(_ string)                  {}
func configureRemoteConsentBrandColor(_ string)             {}
func workerAPIBase(_ WorkerDebugConfig) string              { return "" }
func wireRemoteConsentManager(_ *remotesession.Manager)     {}
func reportAgentInitiatedCloseIfNeeded(_, _ string)         {}

// WorkerDebugConfig é o stub não-Windows de WorkerDebugConfig.
type WorkerDebugConfig struct {
	ApiScheme                string
	ApiServer                string
	NatsServer               string
	NatsWsServer             string
	NatsCurrentURL           string
	AuthToken                string
	AgentID                  string
	AllowInsecureTLS         bool
	NatsServerHost           string
	NatsServerHostInternal   string
	NatsUseWssExternal       bool
	EnforceTLSHashValidation bool
	HandshakeEnabled         bool
	ApiTLSCertHash           string
	NatsTLSCertHash          string
}

func (a *App) showNativePowerCountdown(_ string, _ int, _ string, _ bool) string {
	return ""
}

func detectRunningCloseProcesses(_ []string) []notifyui.ProcessItem {
	return nil
}

func stopRemoteSessionWorker(_ string) {}
func injectWorkerRuntimeHints(_ *App, _ map[string]any) {}
func spawnRemoteSessionWorker(_ context.Context, _ map[string]any) error { return nil }
func (a *App) handleCompanionRemoteSession(_ map[string]any) {}
func (a *App) GetDebugHTTPURL() string { return "" }
