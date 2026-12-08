package automation

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPostCollectedValues_ReportsBlockedFieldsWithoutLeakingValues(t *testing.T) {
	svc := &Service{}
	fieldName := "anydesk_id"
	secretVal := json.RawMessage(`"1602799292"`)

	cfCtx := buildExecutionCustomFieldCtx(nil) // cache vazio: nenhum campo autorizado

	report := svc.postCollectedValues(
		context.Background(),
		RuntimeConfig{},
		"exec-test-1",
		AutomationTask{ScriptID: "script-1"},
		[]CollectedValueRequest{
			{
				Name:  &fieldName,
				Value: secretVal,
			},
		},
		cfCtx,
		"",
	)

	if report.Accepted != 0 {
		t.Fatalf("esperado Accepted=0, obtido %d", report.Accepted)
	}
	if len(report.Issues) != 1 {
		t.Fatalf("esperado 1 issue, obtido %d", len(report.Issues))
	}
	if report.Issues[0].Field != "anydesk_id" {
		t.Fatalf("esperado Field=anydesk_id, obtido %q", report.Issues[0].Field)
	}
	if !strings.Contains(report.Issues[0].Reason, "campo nao encontrado") {
		t.Fatalf("esperado motivo contendo 'campo nao encontrado', obtido %q", report.Issues[0].Reason)
	}
	if strings.Contains(report.Issues[0].Reason, "1602799292") {
		t.Fatalf("motivo nao pode vazar o valor do campo: %q", report.Issues[0].Reason)
	}
}

func TestFormatCollectedIssuesSummary(t *testing.T) {
	if got := FormatCollectedIssuesSummary(nil); got != "" {
		t.Fatalf("esperado string vazia para slice vazio, obtido %q", got)
	}

	summary := FormatCollectedIssuesSummary([]CollectedSubmitIssue{
		{Field: "anydesk_id", Reason: "campo nao encontrado no runtime cache desta execucao"},
		{Field: "anydesk_installed", Reason: "campo nao encontrado no runtime cache desta execucao"},
	})

	if !strings.Contains(summary, "[MDZ_COLLECT] 2 campo(s) nao gravado(s):") {
		t.Fatalf("cabecalho inesperado: %q", summary)
	}
	if !strings.Contains(summary, "  - anydesk_id: campo nao encontrado") {
		t.Fatalf("item anydesk_id ausente: %q", summary)
	}
	if !strings.Contains(summary, "  - anydesk_installed: campo nao encontrado") {
		t.Fatalf("item anydesk_installed ausente: %q", summary)
	}
}

func TestValidateCollectedWrite_CaseInsensitiveName(t *testing.T) {
	cfCtx := buildExecutionCustomFieldCtx([]RuntimeCustomField{
		{DefinitionID: "def-anydesk-id", Name: "anydesk_id", ScopeType: FieldScopeAgent},
	})

	mixed := "AnyDesk_ID"
	err := validateCollectedWrite(cfCtx, CollectedValueRequest{
		Name:  &mixed,
		Value: json.RawMessage(`"1602799292"`),
	})
	if err != nil {
		t.Fatalf("esperado match case-insensitive para AnyDesk_ID, obtido erro: %v", err)
	}
}

func TestPostCollectedValues_TracksAcceptedDefinitionIDs(t *testing.T) {
	var postedBodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		postedBodies = append(postedBodies, string(body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"definitionId":"01a25388-2399-70c2-a92d-22f785e796eb","name":"anydesk_id"}`))
	}))
	defer srv.Close()

	cfg := RuntimeConfig{BaseURL: srv.URL, Token: "mdz_tok", AgentID: "8f6d6d72-4a8a-4c87-bffa-34ba29dc0bb7"}
	svc := &Service{
		client: NewClient(0),
	}

	cfCtx := buildExecutionCustomFieldCtx([]RuntimeCustomField{
		{DefinitionID: "01a25388-2399-70c2-a92d-22f785e796eb", Name: "anydesk_id", ScopeType: FieldScopeAgent},
	})

	fID := "anydesk_id"
	fVer := "anydesk_version"
	task := AutomationTask{
		TaskID:                     "01a2553b-865a-7634-a135-55a56db815d6",
		ScriptID:                   "01a25388-5b55-7186-94c2-77c0259afd61",
		CollectorFieldDefinitionID: "01a25388-2399-70c2-a92d-22f785e796eb",
	}

	report := svc.postCollectedValues(
		context.Background(),
		cfg,
		"exec-test-2",
		task,
		[]CollectedValueRequest{
			{Name: &fID, Value: json.RawMessage(`"1602799292"`)},
			{Name: &fVer, Value: json.RawMessage(`"ad 9.8.5"`)},
		},
		cfCtx,
		"corr-1",
	)

	if report.Accepted != 1 {
		t.Fatalf("esperado Accepted=1, obtido %d", report.Accepted)
	}
	if len(report.Issues) != 1 || report.Issues[0].Field != "anydesk_version" {
		t.Fatalf("esperado 1 issue para anydesk_version, obtido %+v", report.Issues)
	}
	if !report.HasAcceptedDefinitionID("01A25388-2399-70C2-A92D-22F785E796EB") {
		t.Fatalf("esperado HasAcceptedDefinitionID=true para 01a25388-2399-70c2-a92d-22f785e796eb")
	}
	if len(postedBodies) != 1 {
		t.Fatalf("esperado 1 POST ao servidor, obtido %d", len(postedBodies))
	}
}

func TestPostCollectorValue_UsesCleanOutputBeforeIssuesSummary(t *testing.T) {
	var received CollectedValueRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &received)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"definitionId":"def-other"}`))
	}))
	defer srv.Close()

	cfg := RuntimeConfig{BaseURL: srv.URL, Token: "mdz_tok", AgentID: "8f6d6d72-4a8a-4c87-bffa-34ba29dc0bb7"}
	svc := &Service{
		client: NewClient(0),
	}

	rawOutput := "MDZ_COLLECT: {\"name\":\"anydesk_id\",\"value\":\"1602799292\"}\nMDZ_COLLECT: {\"name\":\"anydesk_version\",\"value\":\"ad 9.8.5\"}\nApp       : AnyDesk\n1602799292"
	_, cleaned := parseCollectedValues(rawOutput)
	collectorResult := ExecutionResult{Success: true, Output: cleaned}

	// Simula a mutação de result.Output com o resumo de falhas (não deve afetar collectorResult)
	displayResult := collectorResult
	displayResult.Output += "\n\n" + FormatCollectedIssuesSummary([]CollectedSubmitIssue{
		{Field: "anydesk_version", Reason: "campo nao encontrado no runtime cache desta execucao"},
	})

	svc.postCollectorValue(context.Background(), cfg, AutomationTask{
		TaskID:                     "task-1",
		CollectorFieldDefinitionID: "def-other",
	}, collectorResult, "corr-2")

	var got string
	if err := json.Unmarshal(received.Value, &got); err != nil {
		t.Fatalf("valor invalido: %v", err)
	}
	if got != "1602799292" {
		t.Fatalf("esperado valor limpo '1602799292', obtido %q (display=%q)", got, displayResult.Output)
	}
}
