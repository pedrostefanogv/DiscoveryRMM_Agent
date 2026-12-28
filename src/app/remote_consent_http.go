package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"discovery/app/core/remotesession"
	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
)

var (
	remoteConsentHTTPClientOnce sync.Once
	remoteConsentHTTPClient     *http.Client
)

func getRemoteConsentHTTPClient() *http.Client {
	remoteConsentHTTPClientOnce.Do(func() {
		remoteConsentHTTPClient = tlsutil.NewHTTPClient(10 * time.Second)
	})
	return remoteConsentHTTPClient
}

// fetchRemoteSessionStatusWithEndpoint consulta o estado autoritativo da sessão
// no servidor (agent-auth). Cross-platform (Windows e Linux).
func fetchRemoteSessionStatusWithEndpoint(ctx context.Context, apiBase, token, agentID, sessionID string) (remotesession.RemoteSessionStatus, error) {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	token = strings.TrimSpace(token)
	if apiBase == "" || token == "" {
		return remotesession.RemoteSessionStatus{}, fmt.Errorf("endpoint/token de consentimento indisponível")
	}
	url := apiBase + "/api/v1/agent-auth/me/remote-sessions/" + sessionID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return remotesession.RemoteSessionStatus{}, err
	}
	_ = netutil.SetAgentAuthHeadersWithAgentID(req, token, strings.TrimSpace(agentID))
	resp, err := getRemoteConsentHTTPClient().Do(req)
	if err != nil {
		return remotesession.RemoteSessionStatus{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return remotesession.RemoteSessionStatus{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var body struct {
		Status  string `json:"status"`
		Consent struct {
			Outcome string `json:"outcome"`
		} `json:"consent"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return remotesession.RemoteSessionStatus{}, err
	}
	return remotesession.RemoteSessionStatus{
		Status:         strings.TrimSpace(body.Status),
		ConsentOutcome: strings.TrimSpace(body.Consent.Outcome),
	}, nil
}

// reportRemoteConsentDecisionWithEndpoint envia a decisão de consentimento ao
// servidor (agent-auth) com até 3 tentativas (sem retry em HTTP 409 Conflict).
// Cross-platform (Windows e Linux).
func reportRemoteConsentDecisionWithEndpoint(ctx context.Context, apiBase, token, agentID, sessionID string, decision remotesession.ConsentDecision) error {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	token = strings.TrimSpace(token)
	if apiBase == "" || token == "" {
		return fmt.Errorf("endpoint/token de consentimento indisponível")
	}

	body, err := json.Marshal(map[string]any{
		"accepted":      decision.Accepted,
		"auto":          decision.Auto,
		"outcome":       decision.Outcome,
		"reason":        decision.Reason,
		"promptBackend": decision.PromptBackend,
		"decidedAtUtc":  decision.DecidedAt.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}

	url := apiBase + "/api/v1/agent-auth/me/remote-sessions/" + sessionID + "/consent"
	client := getRemoteConsentHTTPClient()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		req, reqErr := http.NewRequestWithContext(attemptCtx, http.MethodPost, url, bytes.NewReader(body))
		if reqErr != nil {
			cancel()
			return reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		_ = netutil.SetAgentAuthHeadersWithAgentID(req, token, strings.TrimSpace(agentID))
		resp, doErr := client.Do(req)
		cancel()
		if doErr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			// 409 = decisão tardia: não adianta retry (o agente não inicia).
			if resp.StatusCode == http.StatusConflict {
				return lastErr
			}
		} else {
			lastErr = doErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
	return lastErr
}

// reportRemoteSessionStopWithEndpoint notifica o servidor sobre o encerramento
// da sessão iniciado pelo agente (ex.: banner-disconnect, viewer-timeout).
// Cross-platform (Windows e Linux).
func reportRemoteSessionStopWithEndpoint(ctx context.Context, apiBase, token, agentID, sessionID, reason string) error {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	token = strings.TrimSpace(token)
	if apiBase == "" || token == "" {
		return fmt.Errorf("endpoint/token indisponível")
	}
	body, err := json.Marshal(map[string]any{"reason": reason})
	if err != nil {
		return err
	}
	url := apiBase + "/api/v1/agent-auth/me/remote-sessions/" + sessionID + "/stop"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	_ = netutil.SetAgentAuthHeadersWithAgentID(req, token, strings.TrimSpace(agentID))
	resp, err := getRemoteConsentHTTPClient().Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
