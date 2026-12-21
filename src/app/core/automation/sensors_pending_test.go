package automation

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/core/database"
	"discovery/app/core/testutil"
)

// ─────────────────────────────────────────────────────────────────────────────
// Testes do spool DURÁVEL unificado de amostras de sensores (sensor_pending_samples).
//
// Cobre:
//   - persistência -> restart -> drenagem FIFO online sem duplicar nem poluir outbox
//   - concorrência (4 goroutines gravando ao mesmo tempo sem race nos IDs)
//   - multi-alvo compartilhando o mesmo RunID (dedup composta)
//   - backoff exponencial offline + wakeup ao reconectar
//   - >250 lotes/amostras represadas drenando em lotes de 100
//   - retenção por idade (7d) e tamanho (20000)
//   - fallback em RAM quando o banco falha ou é nil
//   - compressão gzip quando o servidor anuncia SupportsGzip
// ─────────────────────────────────────────────────────────────────────────────

const pendingTestAgentID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

func pendingTestService(t *testing.T, db *database.DB) *Service {
	t.Helper()
	service := NewService(func() RuntimeConfig {
		return RuntimeConfig{AgentID: pendingTestAgentID, BaseURL: "http://127.0.0.1:1", Token: "mdz_test"}
	}, func(string) {})
	if db != nil {
		service.SetDB(db)
	}
	return service
}

func pendingTestSample(sensorID, runID string) SensorResult {
	return pendingTestSampleTarget(sensorID, "C:", runID)
}

func pendingTestSampleTarget(sensorID, targetKey, runID string) SensorResult {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return SensorResult{
		SensorID:   sensorID,
		TargetKey:  targetKey,
		RunID:      runID,
		StartedAt:  now,
		FinishedAt: now,
		Measure:    SensorMeasure{FreePercent: sensorFloat(42)},
	}
}

func persistedRunIDs(t *testing.T, db *database.DB) []string {
	t.Helper()
	rows, err := db.ListPendingSensorSamples(pendingTestAgentID, 0)
	if err != nil {
		t.Fatalf("list pendentes: %v", err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		var result SensorResult
		if err := json.Unmarshal(row.Payload, &result); err != nil {
			t.Fatalf("payload ilegivel: %v", err)
		}
		out = append(out, result.RunID)
	}
	return out
}

// ── (a) TESTE CENTRAL: persistir offline -> restart -> manter no spool -> drenar FIFO quando online ──
func TestSensorPendingSurvivesRestart(t *testing.T) {
	dir := testutil.TempDir(t)
	db1, err := database.Open(dir)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}

	service1 := pendingTestService(t, db1)
	service1.enqueueSensorResults([]SensorResult{
		pendingTestSample("s1", "run-1"),
		pendingTestSample("s1", "run-2"),
		pendingTestSample("s2", "run-3"),
	})
	if got := persistedRunIDs(t, db1); len(got) != 3 {
		t.Fatalf("persistidas no processo 1 = %v, want 3 amostras", got)
	}
	if err := db1.Close(); err != nil {
		t.Fatalf("close db1: %v", err)
	}

	// Processo 2: MESMO banco, inicialmente offline.
	db2, err := database.Open(dir)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	t.Cleanup(func() { db2.Close() })
	service2 := pendingTestService(t, db2)
	service2.restorePendingSensorSamples()

	// Offline: flush mantém tudo em sensor_pending_samples e NÃO polui automation_callback_queue.
	service2.flushSensorSamples(context.Background())

	queued, err := db2.CountPendingAutomationCallbacks(pendingTestAgentID)
	if err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if queued != 0 {
		t.Fatalf("lotes na automation_callback_queue = %d, want 0 (spool unificado)", queued)
	}
	if got := persistedRunIDs(t, db2); len(got) != 3 {
		t.Fatalf("amostras no spool apos falha offline = %v, want 3", got)
	}
	snap := service2.SensorDebugSnapshot()
	if snap.Engine.PendingSamples != 3 {
		t.Fatalf("PendingSamples no debug = %d, want 3", snap.Engine.PendingSamples)
	}
	if !snap.Engine.FlushBackoffActive {
		t.Fatal("esperava FlushBackoffActive=true apos falha offline")
	}

	// Agora servidor volta online e aceita as amostras.
	var received []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			gz, gzErr := gzip.NewReader(r.Body)
			if gzErr != nil {
				t.Errorf("gzip reader: %v", gzErr)
				http.Error(w, "bad gzip", http.StatusBadRequest)
				return
			}
			defer gz.Close()
			body = gz
		}
		var batch SensorResultBatch
		if decErr := json.NewDecoder(body).Decode(&batch); decErr != nil {
			t.Errorf("decode batch: %v", decErr)
		}
		mu.Lock()
		for _, s := range batch.Samples {
			received = append(received, s.RunID)
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"accepted":3,"rejected":[]}`))
	}))
	defer server.Close()

	service2.getConfig = func() RuntimeConfig {
		return RuntimeConfig{AgentID: pendingTestAgentID, BaseURL: server.URL, Token: "mdz_test"}
	}
	// Simula fim do backoff / wakeup de reconexão.
	service2.sensorMu.Lock()
	service2.sensorFlushBackoffUntil = time.Time{}
	service2.sensorSupportsGzip = true
	service2.sensorMu.Unlock()

	service2.flushSensorSamples(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 3 || received[0] != "run-1" || received[1] != "run-2" || received[2] != "run-3" {
		t.Fatalf("recebidas = %v, want [run-1 run-2 run-3] (FIFO)", received)
	}
	if got := persistedRunIDs(t, db2); len(got) != 0 {
		t.Fatalf("spool apos entrega online = %v, want vazio", got)
	}
}

// (a2) restorePendingSensorSamples é idempotente e não duplica em memória.
func TestSensorPendingRestoreIsIdempotent(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	service := pendingTestService(t, db)
	service.enqueueSensorResults([]SensorResult{pendingTestSample("s1", "run-1")})
	service.restorePendingSensorSamples()
	service.restorePendingSensorSamples()

	snap := service.SensorDebugSnapshot()
	if snap.Engine.PendingSamples != 1 {
		t.Fatalf("PendingSamples apos 2 restores = %d, want 1", snap.Engine.PendingSamples)
	}
}

// (a3) Concorrência: 4 goroutines enfileirando ao mesmo tempo preservam todas as amostras sem race.
func TestSensorPendingConcurrentEnqueue(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	service := pendingTestService(t, db)
	const workers = 4
	const perWorker = 25
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				service.enqueueSensorResults([]SensorResult{
					pendingTestSampleTarget("disk", "C:", "w"+string(rune('A'+worker))+"-r"+time.Now().Format("150405.000000000")),
				})
			}
		}(w)
	}
	wg.Wait()

	total, err := db.CountPendingSensorSamples(pendingTestAgentID)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if total != workers*perWorker {
		t.Fatalf("total persistido = %d, want %d", total, workers*perWorker)
	}
}

// (a4) Multi-alvo no mesmo RunID (DiskSpace C:, D:, E:) não é descartado pela dedup.
func TestSensorPendingMultiTargetDedupInFallback(t *testing.T) {
	service := pendingTestService(t, nil)
	service.enqueueSensorResults([]SensorResult{
		pendingTestSampleTarget("disk-1", "C:", "same-run"),
		pendingTestSampleTarget("disk-1", "D:", "same-run"),
		pendingTestSampleTarget("disk-1", "E:", "same-run"),
		pendingTestSampleTarget("disk-1", "C:", "same-run"), // duplicata real
	})

	service.sensorMu.Lock()
	n := len(service.sensorPending)
	service.sensorMu.Unlock()
	if n != 3 {
		t.Fatalf("fallback multi-alvo = %d, want 3 (C:, D:, E:)", n)
	}
}

// (a5) Drenagem pós-offline com >250 amostras envia em lotes FIFO de 100 e usa gzip.
func TestSensorPendingDrainsMultipleBatchesWithGzip(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	var sawGzip atomic.Bool
	var batchCount atomic.Int32
	var totalReceived atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body io.Reader = r.Body
		if r.Header.Get("Content-Encoding") == "gzip" {
			sawGzip.Store(true)
			gz, gzErr := gzip.NewReader(r.Body)
			if gzErr != nil {
				http.Error(w, "bad gzip", http.StatusBadRequest)
				return
			}
			defer gz.Close()
			body = gz
		}
		var batch SensorResultBatch
		if err := json.NewDecoder(body).Decode(&batch); err != nil {
			t.Errorf("decode: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		batchCount.Add(1)
		totalReceived.Add(int32(len(batch.Samples)))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"accepted":100,"rejected":[]}`))
	}))
	defer server.Close()

	service := NewService(func() RuntimeConfig {
		return RuntimeConfig{AgentID: pendingTestAgentID, BaseURL: server.URL, Token: "mdz_test"}
	}, func(string) {})
	service.SetDB(db)
	service.sensorMu.Lock()
	service.sensorSupportsGzip = true
	service.sensorMu.Unlock()

	const total = 250
	samples := make([]SensorResult, 0, total)
	for i := 0; i < total; i++ {
		s := pendingTestSample("s1", "r-"+string(rune('0'+(i%10)))+"-"+strings.Repeat("x", 30))
		samples = append(samples, s)
	}
	service.enqueueSensorResults(samples)

	service.flushSensorSamples(context.Background())

	if totalReceived.Load() != total {
		t.Fatalf("totalReceived = %d, want %d", totalReceived.Load(), total)
	}
	if batchCount.Load() != 3 {
		t.Fatalf("batchCount = %d, want 3 (100+100+50)", batchCount.Load())
	}
	if !sawGzip.Load() {
		t.Fatal("esperava envio comprimido com Content-Encoding: gzip")
	}
	if got := persistedRunIDs(t, db); len(got) != 0 {
		t.Fatalf("spool apos drenagem = %d linhas, want 0", len(got))
	}
}

// ── (b) Poda por IDADE ──
func TestSensorPendingPruneByAgeOnPersist(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	old := database.SensorPendingSample{
		SensorID:  "s1",
		Payload:   []byte(`{"runId":"antiga"}`),
		CreatedAt: time.Now().Add(-8 * 24 * time.Hour),
	}
	if _, err := db.SavePendingSensorSamples(pendingTestAgentID, []database.SensorPendingSample{old}); err != nil {
		t.Fatalf("save antiga: %v", err)
	}

	service := pendingTestService(t, db)
	service.enqueueSensorResults([]SensorResult{pendingTestSample("s1", "nova")})

	got := persistedRunIDs(t, db)
	if len(got) != 1 || got[0] != "nova" {
		t.Fatalf("persistidas = %v, want apenas a nova (a de 8 dias deveria ter sido podada)", got)
	}
}

// ── (c) Poda por TAMANHO ──
func TestSensorPendingPruneBySizeRetention(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if sensorPendingMaxSamples != 20000 || sensorPendingRetentionDays != 7 {
		t.Fatalf("retencao = %d dias / %d amostras, want 7 / 20000", sensorPendingRetentionDays, sensorPendingMaxSamples)
	}

	now := time.Now()
	batch := []database.SensorPendingSample{
		{SensorID: "s1", Payload: []byte(`{"runId":"r1"}`), CreatedAt: now},
		{SensorID: "s1", Payload: []byte(`{"runId":"r2"}`), CreatedAt: now},
	}
	if _, err := db.SavePendingSensorSamples(pendingTestAgentID, batch); err != nil {
		t.Fatalf("save: %v", err)
	}
	removed, err := db.PrunePendingSensorSamples(pendingTestAgentID, time.Time{}, 2)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if removed != 0 {
		t.Fatalf("removidas = %d, want 0", removed)
	}
	if _, err := db.SavePendingSensorSamples(pendingTestAgentID, []database.SensorPendingSample{
		{SensorID: "s1", Payload: []byte(`{"runId":"r3"}`), CreatedAt: now},
	}); err != nil {
		t.Fatalf("save 3: %v", err)
	}
	removed, err = db.PrunePendingSensorSamples(pendingTestAgentID, time.Time{}, 2)
	if err != nil {
		t.Fatalf("prune 2: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removidas = %d, want 1", removed)
	}
	got := persistedRunIDs(t, db)
	if len(got) != 2 || got[0] != "r2" || got[1] != "r3" {
		t.Fatalf("restantes = %v, want [r2 r3]", got)
	}
}

// ── (d) Falha de persistência cai no fallback em RAM e retém na falha de rede ──
func TestSensorPendingPersistFailureDoesNotBlockDelivery(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	service := pendingTestService(t, db)
	service.enqueueSensorResults([]SensorResult{pendingTestSample("s1", "run-1")})

	service.sensorMu.Lock()
	n := len(service.sensorPending)
	idsN := len(service.sensorPendingIDs)
	service.sensorMu.Unlock()
	if n != 1 || idsN != 1 {
		t.Fatalf("fallback em memoria = %d/%d, want 1/1", n, idsN)
	}

	// Sem servidor, o lote é devolvido para RAM (não é perdido).
	service.flushSensorSamples(context.Background())
	service.sensorMu.Lock()
	nAfter := len(service.sensorPending)
	idsAfter := len(service.sensorPendingIDs)
	service.sensorMu.Unlock()
	if nAfter != 1 || idsAfter != 1 {
		t.Fatalf("apos falha de envio, fallback = %d/%d, want 1/1", nAfter, idsAfter)
	}
}

// ── (e) Lote HTTP 400 (poison pill) é descartado sem travar a fila ──
func TestSensorPendingDiscardsPoisonPill400(t *testing.T) {
	db, err := database.Open(testutil.TempDir(t))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid batch", http.StatusBadRequest)
	}))
	defer server.Close()

	service := NewService(func() RuntimeConfig {
		return RuntimeConfig{AgentID: pendingTestAgentID, BaseURL: server.URL, Token: "mdz_test"}
	}, func(string) {})
	service.SetDB(db)
	service.enqueueSensorResults([]SensorResult{pendingTestSample("s1", "bad-run")})

	service.flushSensorSamples(context.Background())

	if got := persistedRunIDs(t, db); len(got) != 0 {
		t.Fatalf("spool apos 400 = %v, want vazio (poison pill descartado)", got)
	}
}

// ── (f) Boot sem banco ou serviço nulo NÃO panica ──
func TestSensorPendingWithoutDatabaseDoesNotPanic(t *testing.T) {
	service := pendingTestService(t, nil)
	service.enqueueSensorResults([]SensorResult{pendingTestSample("s1", "run-1")})
	service.restorePendingSensorSamples()

	service.sensorMu.Lock()
	n, idsN := len(service.sensorPending), len(service.sensorPendingIDs)
	service.sensorMu.Unlock()
	if n != 1 || idsN != 1 {
		t.Fatalf("buffer=%d ids=%d, want 1/1", n, idsN)
	}

	service.flushSensorSamples(context.Background())
	service.prunePendingSensorSamples(pendingTestAgentID)
	service.deletePendingSensorSamples([]int64{1, 2})

	var nilService *Service
	nilService.enqueueSensorResults([]SensorResult{pendingTestSample("s1", "r")})
	nilService.restorePendingSensorSamples()
	nilService.flushSensorSamples(context.Background())
	nilService.prunePendingSensorSamples("agent")
}
