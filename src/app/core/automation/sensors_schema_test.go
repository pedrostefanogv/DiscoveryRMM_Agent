package automation

import (
	"testing"
)

func TestParseSensorStdoutWithOptions_StripBOMAndStrictMeta(t *testing.T) {
	stdout := "\xef\xbb\xbfMDZ_STATUS: OK\r\n" +
		"MDZ_MESSAGE: Pasta acessivel\r\n" +
		"MDZ_METRIC: pasta_ok=1,lixo_nao_declarado=999\r\n" +
		"MDZ_META: caminho=\\\\srv\\pasta\r\n" +
		"MDZ_META: ignorado=nao_deve_entrar\r\n" +
		"linha normal\r\n"

	declared := map[string]bool{"pasta_ok": true}
	declaredMeta := map[string]bool{"caminho": true}

	parsed := parseSensorStdoutWithOptions(stdout, declared, declaredMeta, nil, true)

	if parsed.Status != "OK" {
		t.Fatalf("Status = %q, want OK (BOM should be stripped)", parsed.Status)
	}
	if parsed.Message != "Pasta acessivel" {
		t.Fatalf("Message = %q, want 'Pasta acessivel'", parsed.Message)
	}
	if parsed.Channels["pasta_ok"] != 1 {
		t.Fatalf("pasta_ok = %v, want 1", parsed.Channels["pasta_ok"])
	}
	if _, leaked := parsed.Channels["lixo_nao_declarado"]; leaked {
		t.Fatalf("canal nao declarado vazou: %+v", parsed.Channels)
	}
	if parsed.Meta["caminho"] != `\\srv\pasta` {
		t.Fatalf("Meta[caminho] = %q, want \\\\srv\\pasta", parsed.Meta["caminho"])
	}
	if _, leaked := parsed.Meta["ignorado"]; leaked {
		t.Fatalf("meta nao declarada vazou: %+v", parsed.Meta)
	}
	if parsed.Output != "linha normal" {
		t.Fatalf("Output = %q, want 'linha normal'", parsed.Output)
	}
}

func TestParseSensorStdoutWithOptions_StrictModeEmptyDeclaredDropsAll(t *testing.T) {
	stdout := "MDZ_METRIC: qualquer=42\n"
	parsed := parseSensorStdoutWithOptions(stdout, map[string]bool{}, nil, nil, true)
	if len(parsed.Channels) != 0 {
		t.Fatalf("strict mode com lista vazia deveria descartar tudo, obteve %+v", parsed.Channels)
	}
}

func TestBuildSensorConfig_SeparatesNumericAndMetaFields(t *testing.T) {
	storeTrue := true
	storeFalse := false
	policy := SensorPolicy{
		SensorID:   "sensor-1",
		Name:       "Pasta de rede",
		SensorType: SensorTypeScript,
		Channels: []SensorChannel{
			{Key: "pasta_ok", DataType: "Boolean", Store: &storeTrue, IsPrimary: true},
			{Key: "descartado", DataType: "Number", Store: &storeFalse},
			{Key: "caminho", DataType: "String", Store: &storeTrue},
			{Key: "meta_off", DataType: "String", Store: &storeFalse},
		},
	}

	cfg := buildSensorConfig(policy, 0)
	if !cfg.DeclaredChannels["pasta_ok"] || cfg.DeclaredChannels["descartado"] {
		t.Fatalf("DeclaredChannels inesperado: %+v", cfg.DeclaredChannels)
	}
	if !cfg.DeclaredMetaFields["caminho"] || cfg.DeclaredMetaFields["meta_off"] {
		t.Fatalf("DeclaredMetaFields inesperado: %+v", cfg.DeclaredMetaFields)
	}
}
