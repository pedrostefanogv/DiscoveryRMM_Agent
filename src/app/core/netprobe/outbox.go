package netprobe

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// IngestPath is the API endpoint that receives gzip-compressed telemetry batches.
const IngestPath = "/api/v1/agent-auth/network-probe/ingest"

// PolicyPath is the API endpoint that serves ephemeral probe policies.
const PolicyPath = "/api/v1/agent-auth/network-probe/policy"

// Outbox compresses and ships metric/event/candidate batches to the API.
// It never stores or transmits SNMP credentials.
type Outbox struct {
	httpClient  *http.Client
	baseURL     string
	baseURLFunc func() string
	authHeader  func() string
	agentID     func() string
}

// NewOutbox creates an Outbox targeting baseURL.
func NewOutbox(baseURL string, httpClient *http.Client, authHeader func() string) *Outbox {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Outbox{
		httpClient: httpClient,
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		authHeader: authHeader,
	}
}

func (o *Outbox) resolveBaseURL() string {
	if o == nil {
		return ""
	}
	if o.baseURLFunc != nil {
		if u := strings.TrimRight(strings.TrimSpace(o.baseURLFunc()), "/"); u != "" {
			return u
		}
	}
	return o.baseURL
}

// SetAgentIDFunc configures the dynamic X-Agent-ID provider.
func (o *Outbox) SetAgentIDFunc(fn func() string) {
	if o != nil {
		o.agentID = fn
	}
}

// EncodeGzipBatch serializes and gzip-compresses an IngestBatch.
func EncodeGzipBatch(batch IngestBatch) ([]byte, error) {
	raw, err := json.Marshal(batch)
	if err != nil {
		return nil, fmt.Errorf("falha ao serializar batch de rede: %w", err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return nil, fmt.Errorf("falha ao comprimir batch de rede: %w", err)
	}
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("falha ao finalizar gzip do batch de rede: %w", err)
	}
	return buf.Bytes(), nil
}

// Send posts a gzip-compressed IngestBatch to /api/v1/agent-auth/network-probe/ingest.
func (o *Outbox) Send(ctx context.Context, batch IngestBatch) error {
	baseURL := o.resolveBaseURL()
	if o == nil || baseURL == "" {
		return fmt.Errorf("outbox de rede nao configurado")
	}
	if batch.SentAt.IsZero() {
		batch.SentAt = time.Now().UTC()
	}
	payload, err := EncodeGzipBatch(batch)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+IngestPath, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	if o.authHeader != nil {
		if auth := strings.TrimSpace(o.authHeader()); auth != "" {
			req.Header.Set("Authorization", auth)
		}
	}
	if o.agentID != nil {
		if id := strings.TrimSpace(o.agentID()); id != "" {
			req.Header.Set("X-Agent-ID", id)
		}
	}

	resp, err := o.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ingest de rede retornou HTTP %d", resp.StatusCode)
	}
	return nil
}
