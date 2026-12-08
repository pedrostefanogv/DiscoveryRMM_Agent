package automation

import (
	"context"
	"encoding/json"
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
