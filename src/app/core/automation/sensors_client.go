package automation

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// Cliente HTTP dos sensores (agent-auth).
//
// Endpoints do contrato (Discovery.Core/DTOs/SensorDtos.cs):
//   POST /api/v1/agent-auth/me/sensors/sync     -> AgentSensorSyncResponse
//   POST /api/v1/agent-auth/me/sensors/samples  -> AgentSensorResultResponse
//
// Mesmos headers canônicos da automação (setAutomationHeaders) e mesmos
// timeouts do policy-sync/callbacks: 45s no sync (payload com scripts) e 30s no
// envio de amostras.
// ─────────────────────────────────────────────────────────────────────────────

const (
	sensorSyncTimeout          = 45 * time.Second
	sensorSamplesTimeout       = 30 * time.Second
	sensorGzipMinPayloadBytes  = 1024
)

// errSensorGzipUnsupported indica que o servidor respondeu HTTP 415 para um
// envio gzip (backend anterior ao suporte de descompressão).
var errSensorGzipUnsupported = errors.New("servidor nao aceita Content-Encoding: gzip (415)")

func gzipSensorPayload(payload []byte) ([]byte, bool) {
	if len(payload) < sensorGzipMinPayloadBytes {
		return payload, false
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(payload); err != nil {
		return payload, false
	}
	if err := gw.Close(); err != nil {
		return payload, false
	}
	if buf.Len() >= len(payload) {
		return payload, false
	}
	return buf.Bytes(), true
}

// errSensorSyncNotFound indica que o servidor não expõe o endpoint de sensores
// (404 — backend anterior ao recurso). Não é falha de rede: o loop de sensores
// fica desabilitado e tenta de novo com backoff longo.
var errSensorSyncNotFound = errors.New("sensor sync indisponivel no servidor (404)")

// sensorBatchRejectedError indica que o servidor RECUSOU o lote por conteúdo
// inválido (HTTP 400). Reenviar o mesmo payload não resolve: o lote é
// descartado pelo agente em vez de virar poison pill na outbox.
type sensorBatchRejectedError struct {
	status  int
	message string
}

func (e *sensorBatchRejectedError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("lote de sensores rejeitado (HTTP %d)", e.status)
	}
	return fmt.Sprintf("lote de sensores rejeitado (HTTP %d): %s", e.status, e.message)
}

// isSensorBatchRejected informa se o erro é rejeição definitiva do lote.
func isSensorBatchRejected(err error) bool {
	var rejected *sensorBatchRejectedError
	return errors.As(err, &rejected)
}

// SyncSensors busca a policy de sensores. Devolve errSensorSyncNotFound (via
// errors.Is) quando o servidor não tem o recurso.
func (c *Client) SyncSensors(ctx context.Context, cfg RuntimeConfig, reqBody SensorSyncRequest, correlationID string) (*SensorSyncResponse, error) {
	baseURL, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("falha ao serializar sensor sync: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, sensorSyncTimeout)
	defer cancel()

	endpoint := baseURL + "/api/v1/agent-auth/me/sensors/sync"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("falha ao criar request de sensor sync: %w", err)
	}
	if err := setAutomationHeaders(req, cfg, correlationID); err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("falha ao chamar sensor sync: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("falha ao ler resposta de sensor sync: %w", err)
	}

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errSensorSyncNotFound
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("nao autorizado (401): verifique token do agente")
	case resp.StatusCode == http.StatusBadRequest:
		return nil, fmt.Errorf("sensor sync rejeitado (400): %s", strings.TrimSpace(string(body)))
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, fmt.Errorf("sensor sync retornou status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result SensorSyncResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("falha ao decodificar resposta de sensor sync: %w", err)
	}
	if result.SensorCount == 0 && len(result.Sensors) > 0 {
		result.SensorCount = len(result.Sensors)
	}
	return &result, nil
}

// ReportSensorSamples envia um lote de amostras (≤100).
//
// 400 vira sensorBatchRejectedError (definitivo); o resto é retentável pelo
// spool durável (sensor_pending_samples).
func (c *Client) ReportSensorSamples(ctx context.Context, cfg RuntimeConfig, batch SensorResultBatch, correlationID string) (*SensorResultResponse, error) {
	return c.ReportSensorSamplesWithOptions(ctx, cfg, batch, correlationID, false)
}

// ReportSensorSamplesWithOptions envia um lote de amostras com compressão gzip
// opcional quando o servidor anunciou suporte em SensorSyncResponse.SupportsGzip.
// Se o servidor responder 415 (Unsupported Media Type), reenvia uma vez sem
// compressão e devolve errSensorGzipUnsupported somente se o fallback também
// não resolver.
func (c *Client) ReportSensorSamplesWithOptions(ctx context.Context, cfg RuntimeConfig, batch SensorResultBatch, correlationID string, allowGzip bool) (*SensorResultResponse, error) {
	baseURL, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if len(batch.Samples) == 0 {
		return &SensorResultResponse{}, nil
	}
	if strings.TrimSpace(batch.AgentID) == "" {
		batch.AgentID = cfg.AgentID
	}

	rawPayload, err := json.Marshal(batch)
	if err != nil {
		return nil, fmt.Errorf("falha ao serializar amostras de sensores: %w", err)
	}

	requestBody := rawPayload
	compressed := false
	if allowGzip && !c.sensorGzipRejected.Load() {
		requestBody, compressed = gzipSensorPayload(rawPayload)
	}

	result, statusCode, respBody, reqErr := c.postSensorSamples(ctx, cfg, baseURL, requestBody, compressed, correlationID)
	if compressed && statusCode == http.StatusUnsupportedMediaType {
		c.sensorGzipRejected.Store(true)
		result, statusCode, respBody, reqErr = c.postSensorSamples(ctx, cfg, baseURL, rawPayload, false, correlationID)
		if reqErr == nil {
			return result, nil
		}
		_ = respBody
		return nil, fmt.Errorf("%w: %v", errSensorGzipUnsupported, reqErr)
	}
	return result, reqErr
}

func (c *Client) postSensorSamples(ctx context.Context, cfg RuntimeConfig, baseURL string, bodyBytes []byte, compressed bool, correlationID string) (*SensorResultResponse, int, []byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, sensorSamplesTimeout)
	defer cancel()

	endpoint := baseURL + "/api/v1/agent-auth/me/sensors/samples"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, nil, fmt.Errorf("falha ao criar request de amostras de sensores: %w", err)
	}
	if err := setAutomationHeaders(req, cfg, correlationID); err != nil {
		return nil, 0, nil, err
	}
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("falha ao enviar amostras de sensores: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, nil, fmt.Errorf("falha ao ler resposta de amostras de sensores: %w", err)
	}

	switch {
	case resp.StatusCode == http.StatusUnsupportedMediaType:
		return nil, resp.StatusCode, body, fmt.Errorf("amostras de sensores: tipo de midia/encoding nao suportado (415)")
	case resp.StatusCode == http.StatusBadRequest:
		return nil, resp.StatusCode, body, &sensorBatchRejectedError{status: resp.StatusCode, message: strings.TrimSpace(string(body))}
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, resp.StatusCode, body, fmt.Errorf("nao autorizado (401): verifique token do agente")
	case resp.StatusCode == http.StatusNotFound:
		return nil, resp.StatusCode, body, fmt.Errorf("amostras de sensores: endpoint nao encontrado (404)")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, resp.StatusCode, body, fmt.Errorf("amostras de sensores retornou status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result SensorResultResponse
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &result); err != nil {
			return nil, resp.StatusCode, body, fmt.Errorf("falha ao decodificar resposta de amostras de sensores: %w", err)
		}
	}
	return &result, resp.StatusCode, body, nil
}
