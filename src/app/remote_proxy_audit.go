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

	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
)

var (
	remoteProxyAuditClientOnce sync.Once
	remoteProxyAuditClient     *http.Client
)

func getRemoteProxyAuditClient() *http.Client {
	remoteProxyAuditClientOnce.Do(func() {
		remoteProxyAuditClient = tlsutil.NewHTTPClient(10 * time.Second)
	})
	return remoteProxyAuditClient
}

// reportRemoteProxyDestinationWithEndpoint informa ao servidor uma tentativa de
// acesso do proxy a um destino (permitida ou barrada pela allowlist).
// Best-effort: falha de auditoria nunca deve bloquear a navegação do operador.
func reportRemoteProxyDestinationWithEndpoint(ctx context.Context, apiBase, token, agentID, sessionID, host string, port int, allowed bool, reason, mode string) error {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	token = strings.TrimSpace(token)
	if apiBase == "" || token == "" {
		return fmt.Errorf("endpoint/token indisponivel")
	}

	body, err := json.Marshal(map[string]any{
		"host":    host,
		"port":    port,
		"allowed": allowed,
		"reason":  reason,
		"mode":    mode,
	})
	if err != nil {
		return err
	}

	url := apiBase + "/api/v1/agent-auth/me/remote-sessions/" + sessionID + "/proxy-destination"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	_ = netutil.SetAgentAuthHeadersWithAgentID(req, token, strings.TrimSpace(agentID))
	resp, err := getRemoteProxyAuditClient().Do(req)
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
