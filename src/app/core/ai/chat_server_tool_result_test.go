package ai

import (
	"strings"
	"testing"
)

func TestParseMultiRoundSSE_ServerToolResultIncrementsCounter(t *testing.T) {
	const sse = "data: {\"type\":\"token\",\"content\":\"Vou verificar.\"}\n" +
		"data: {\"type\":\"tool_result\",\"toolCallId\":\"call_1\",\"toolName\":\"list_tickets\",\"toolResult\":\"{\\\"total\\\":1}\"}\n" +
		"data: {\"type\":\"token\",\"content\":\"\\n\\nHá 1 chamado aberto.\"}\n" +
		"data: {\"type\":\"done\",\"sessionId\":\"s1\"}"

	svc := &Service{}
	var pending []pendingToolCall
	var tokens strings.Builder

	sessionID, done, err := svc.parseMultiRoundSSE(
		strings.NewReader(sse),
		func(tok string) { tokens.WriteString(tok) },
		&pending,
	)
	if err != nil {
		t.Fatalf("parseMultiRoundSSE erro: %v", err)
	}
	if !done || sessionID != "s1" {
		t.Fatalf("esperado done=true sessionID=s1, obteve done=%v sessionID=%q", done, sessionID)
	}
	if len(pending) != 0 {
		t.Errorf("tool_result de servidor não deve gerar pendingCalls locais, obteve %d", len(pending))
	}
	if got := svc.sseServerToolCalls.Swap(0); got != 1 {
		t.Errorf("esperado sseServerToolCalls=1, obteve %d", got)
	}
}
