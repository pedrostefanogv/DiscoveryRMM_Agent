package app

import (
	"encoding/json"
	"testing"
)

// A UI ordena os eventos de updates:list pela marca de início do scan. Sem
// esse campo, um scan antigo que termine depois de uma atualização pode
// sobrescrever a lista e reintroduzir um pacote já concluído.
func TestUpdatesListEventArgsIncludeScanStart(t *testing.T) {
	const startedAt int64 = 1_797_660_000_123
	args := updatesListEventArgs([]byte(`[{"id":"Git"}]`), startedAt)

	normalized := normalizeEventArgs(args)
	if len(normalized) != 1 {
		t.Fatalf("evento normalizado deveria ter um mapa, veio %#v", normalized)
	}
	payload, ok := normalized[0].(map[string]any)
	if !ok {
		t.Fatalf("payload do evento deveria ser mapa, veio %T", normalized[0])
	}
	if got, ok := payload["scanStartedAt"].(int64); !ok || got != startedAt {
		t.Fatalf("scanStartedAt = %#v; esperado %d", payload["scanStartedAt"], startedAt)
	}
	raw, ok := payload["updates"].(json.RawMessage)
	if !ok || string(raw) != `[{"id":"Git"}]` {
		t.Fatalf("updates = %#v; esperado JSON original", payload["updates"])
	}
}
