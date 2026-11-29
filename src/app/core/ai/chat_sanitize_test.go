package ai

import (
	"strings"
	"testing"
)

func TestSanitizeAssistantText_DSMLBlock(t *testing.T) {
	in := "Perfeito! Vou fazer um diagnóstico geral. Só um instante...\n\n<｜DSML｜tool_invokes>\n<invoke name=\"get_inventory\">\n<parameter name=\"agentId\">019faa6f</parameter>\n</invoke>\n</｜DSML｜tool_invokes>"
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true para bloco DSML")
	}
	if strings.Contains(clean, "DSML") || strings.Contains(clean, "invoke") {
		t.Fatalf("vazamento DSML não removido: %q", clean)
	}
	if !strings.Contains(clean, "diagnóstico geral") {
		t.Fatalf("texto útil perdido: %q", clean)
	}
}

func TestSanitizeAssistantText_DSMLAsciiPipe(t *testing.T) {
	in := "Texto antes <|DSML|tool_invokes><invoke name=\"x\"/></|DSML|tool_invokes> texto depois"
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true")
	}
	if strings.Contains(clean, "DSML") || strings.Contains(clean, "invoke") {
		t.Fatalf("vazamento não removido: %q", clean)
	}
	if !strings.Contains(clean, "Texto antes") || !strings.Contains(clean, "texto depois") {
		t.Fatalf("texto útil perdido: %q", clean)
	}
}

func TestSanitizeAssistantText_JsonInvokeArray(t *testing.T) {
	in := "Vou buscar o contexto.\n\n```json\n[\n  {\"name\": \"memory.search\", \"arguments\": {\"query\": \"perfil\"}}\n]\n```\n\nVou olhar o inventário."
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true para bloco json com invokes")
	}
	if strings.Contains(clean, "memory.search") || strings.Contains(clean, "```json") {
		t.Fatalf("vazamento json não removido: %q", clean)
	}
	if !strings.Contains(clean, "Vou buscar o contexto") || !strings.Contains(clean, "Vou olhar o inventário") {
		t.Fatalf("texto útil perdido: %q", clean)
	}
}

func TestSanitizeAssistantText_JsonA2uiAction(t *testing.T) {
	in := "Vou verificar o que sei sobre você.\n\n```json{\"version\":\"a2ui\",\"action\":\"search\",\"query\":\"perfil\"}```\n\nOlá! Como posso ajudar?"
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true para ação A2UI em bloco json")
	}
	if strings.Contains(clean, "a2ui") {
		t.Fatalf("vazamento a2ui não removido: %q", clean)
	}
	if !strings.Contains(clean, "Como posso ajudar") {
		t.Fatalf("texto útil perdido: %q", clean)
	}
}

func TestSanitizeAssistantText_KeepsNormalJsonFence(t *testing.T) {
	in := "Aqui está um exemplo:\n\n```json\n{\"status\": \"ok\", \"count\": 3}\n```\n\nFim."
	clean, removed := sanitizeAssistantText(in)
	if removed {
		t.Fatalf("bloco json legítimo não deveria ser removido: %q", clean)
	}
	if !strings.Contains(clean, "\"status\"") {
		t.Fatalf("bloco json legítimo perdido: %q", clean)
	}
}

func TestSanitizeAssistantText_OnlyLeak(t *testing.T) {
	in := "<｜DSML｜tool_invokes><invoke name=\"get_inventory\"></invoke></｜DSML｜tool_invokes>"
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true")
	}
	if clean != "" {
		t.Fatalf("esperado texto vazio quando só havia vazamento, obteve: %q", clean)
	}
}

func TestSanitizeAssistantText_NoLeak(t *testing.T) {
	in := "Resposta normal com **markdown** e `código`.\n\n- item 1\n- item 2"
	clean, removed := sanitizeAssistantText(in)
	if removed {
		t.Fatal("texto limpo não deveria ser modificado")
	}
	if clean != in {
		t.Fatalf("texto limpo alterado: %q", clean)
	}
}

func TestSanitizeAssistantText_ModernDSMLVariants(t *testing.T) {
	s1 := "Vou fazer uma verificação.\n<｜DSML｜ function_calls>\n<｜DSML｜ invoke name=\"get_agent_sensors\">\n</｜DSML｜ invoke>\n</｜DSML｜ function_calls>"
	s2 := "<｜DSML｜function_calls>\n<｜DSML｜invoke name=\"event_log\">\n<｜DSML｜parameter name=\"action\" string=\"true\">query</｜DSML｜parameter>\n<｜DSML｜parameter name=\"limit\" string=\"false\">15</｜DSML｜parameter>\n</｜DSML｜invoke>\n</｜DSML｜function_calls>"
	s3 := "Vou fazer uma verificação.\n<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"get_agent_sensors\">\n</｜DSML｜ invoke>\n</｜DSML｜ calls>"
	s4 := "=\"get_agent_sensors\">\n\n</｜DSML｜ invoke>\n</｜DSML｜ calls>"

	c1, r1 := sanitizeAssistantText(s1)
	if !r1 || c1 != "Vou fazer uma verificação." {
		t.Fatalf("S1 inesperado: removed=%v clean=%q", r1, c1)
	}

	for i, sample := range []string{s1, s2, s3, s4} {
		clean, removed := sanitizeAssistantText(sample)
		if !removed {
			t.Fatalf("S%d: esperado removed=true", i+1)
		}
		if strings.Contains(clean, "DSML") {
			t.Fatalf("S%d: vazamento DSML não removido: %q", i+1, clean)
		}
	}
}

// ════════════════════════════════════════════════════════════════════════
// C1 — vazamento de chain-of-thought
//
// Evidência REAL (chat.db id #184): o bloco abaixo foi entregue ao usuário
// como RESPOSTA FINAL. A tag <analysis> não existia em nenhuma camada do
// sanitizador (só think|thinking|thought|reasoning).
// ════════════════════════════════════════════════════════════════════════

const leakedAnalysisBlock = "<analysis> Let me analyze this conversation chronologically. " +
	"The user asked for a summary of the session. The final message is the instruction " +
	"to produce this summary with TEXT ONLY, no tools. </analysis>"

func TestSanitizeAssistantText_AnalysisBlockLeak(t *testing.T) {
	clean, removed := sanitizeAssistantText(leakedAnalysisBlock)
	if !removed {
		t.Fatal("esperado removed=true para bloco <analysis> (evidência chat.db id #184)")
	}
	if strings.Contains(strings.ToLower(clean), "analysis") || strings.Contains(clean, "Let me analyze") {
		t.Fatalf("bloco <analysis> não removido: %q", clean)
	}
	// Texto puramente de raciocínio: nada útil sobrou -> string vazia, para o
	// chamador usar o fallback limpo (C2).
	if clean != "" {
		t.Fatalf("esperado texto vazio (só raciocínio), obteve: %q", clean)
	}
}

func TestSanitizeAssistantText_AnalysisBlockMixedWithAnswer(t *testing.T) {
	in := leakedAnalysisBlock + "\n\nSeu computador está com 16 GB de memória RAM e o disco está saudável."
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true")
	}
	if strings.Contains(strings.ToLower(clean), "analysis") || strings.Contains(clean, "chronologically") {
		t.Fatalf("raciocínio vazado permaneceu no texto: %q", clean)
	}
	if !strings.Contains(clean, "16 GB de memória RAM") {
		t.Fatalf("resposta legítima perdida: %q", clean)
	}
}

func TestSanitizeAssistantText_AllCoTTagVariants(t *testing.T) {
	// Cada variante da lista precisa ser removida — o conjunto era FECHADO em
	// think|thinking|thought|reasoning (causa raiz do id #184).
	tags := []string{
		"analysis", "think", "thinking", "thought", "reasoning",
		"scratchpad", "plan", "reflection", "cot", "chain_of_thought",
	}
	for _, tag := range tags {
		in := "Resposta final legítima e completa para o usuário.\n\n<" + tag +
			"> raciocínio interno que não deve aparecer </" + tag + ">"
		clean, removed := sanitizeAssistantText(in)
		if !removed {
			t.Fatalf("tag %q: esperado removed=true", tag)
		}
		if strings.Contains(strings.ToLower(clean), strings.ToLower(tag)) {
			t.Fatalf("tag %q: marcador permaneceu no texto: %q", tag, clean)
		}
		if !strings.Contains(clean, "Resposta final legítima") {
			t.Fatalf("tag %q: texto útil perdido: %q", tag, clean)
		}
	}
}

func TestSanitizeAssistantText_CoTCaseInsensitiveAndAttributes(t *testing.T) {
	in := "Tudo verificado.\n<ANALYSIS type=\"deep\"> pensando alto </ANALYSIS>"
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true (case-insensitive + atributos)")
	}
	if strings.Contains(strings.ToLower(clean), "analysis") {
		t.Fatalf("bloco não removido: %q", clean)
	}
	if !strings.Contains(clean, "Tudo verificado") {
		t.Fatalf("texto útil perdido: %q", clean)
	}
}

func TestSanitizeAssistantText_CoTOrphanAndUnclosedTags(t *testing.T) {
	// Stream truncado: abertura sem fechamento. Todo o resto é raciocínio.
	unclosed := "Diagnóstico concluído: nenhum problema encontrado na máquina.\n<analysis> Let me think about what to say next"
	clean, removed := sanitizeAssistantText(unclosed)
	if !removed {
		t.Fatal("esperado removed=true para abertura sem fechamento")
	}
	if strings.Contains(strings.ToLower(clean), "analysis") || strings.Contains(clean, "Let me think") {
		t.Fatalf("cauda de raciocínio não cortada: %q", clean)
	}
	if !strings.Contains(clean, "Diagnóstico concluído") {
		t.Fatalf("texto útil perdido: %q", clean)
	}

	// Tag órfã de fechamento (o par foi cortado antes do início do stream).
	orphan := "Memória: 16 GB.\n</analysis>"
	clean2, removed2 := sanitizeAssistantText(orphan)
	if !removed2 {
		t.Fatal("esperado removed=true para tag órfã")
	}
	if strings.Contains(strings.ToLower(clean2), "analysis") {
		t.Fatalf("tag órfã permaneceu: %q", clean2)
	}
	if !strings.Contains(clean2, "Memória: 16 GB") {
		t.Fatalf("texto útil perdido: %q", clean2)
	}
}

// ════════════════════════════════════════════════════════════════════════
// C2 — resíduo degenerado
//
// Evidência REAL (chat.db id #34): a resposta final foi literalmente
// ="get_agent_sensors"> (21 chars), cauda de envelope DSML cortado.
// ════════════════════════════════════════════════════════════════════════

func TestSanitizeAssistantText_OrphanTagTailResidue(t *testing.T) {
	// id #34: resíduo puro, sem nenhum conteúdo útil -> vazio (fallback limpo).
	clean, removed := sanitizeAssistantText("=\"get_agent_sensors\">")
	if !removed {
		t.Fatal("esperado removed=true para cauda de tag órfã (id #34)")
	}
	if clean != "" {
		t.Fatalf("resíduo puro deveria virar string vazia, obteve: %q", clean)
	}

	// Resíduo COLADO em uma resposta real: só a cauda sai.
	in := "Verifiquei os sensores da máquina.=\"get_agent_sensors\">"
	clean2, removed2 := sanitizeAssistantText(in)
	if !removed2 {
		t.Fatal("esperado removed=true")
	}
	if strings.Contains(clean2, "get_agent_sensors") {
		t.Fatalf("cauda de tag permaneceu: %q", clean2)
	}
	if !strings.Contains(clean2, "Verifiquei os sensores") {
		t.Fatalf("texto útil perdido: %q", clean2)
	}
}

func TestSanitizeAssistantText_KeepsShortLegitimateAnswers(t *testing.T) {
	// O piso de "conteúdo útil" NÃO pode engolir respostas curtas legítimas.
	// Nenhuma delas contém vazamento, então removed=false e o texto volta igual.
	for _, in := range []string{"Sim.", "Feito!", "OK", "Pronto.", "Não.", "Tudo certo.", "Pode ser."} {
		clean, removed := sanitizeAssistantText(in)
		if removed {
			t.Fatalf("resposta curta legítima %q não deveria ser sanitizada", in)
		}
		if clean != in {
			t.Fatalf("resposta curta legítima alterada: %q -> %q", in, clean)
		}
	}
}

func TestSanitizeAssistantText_KeepsTextThatSurvivesCleanup(t *testing.T) {
	// Remoção aconteceu, mas sobrou prosa real: o texto é preservado.
	in := "Feito! A verificação terminou sem erros.\n\n<｜DSML｜ function_calls>\n<｜DSML｜ invoke name=\"x\">\n</invoke>\n</｜DSML｜ function_calls>"
	clean, removed := sanitizeAssistantText(in)
	if !removed {
		t.Fatal("esperado removed=true")
	}
	if clean == "" {
		t.Fatal("prosa real restante não deveria ser descartada")
	}
	if !strings.Contains(clean, "Feito!") {
		t.Fatalf("prosa perdida: %q", clean)
	}
}

func TestHasUsefulAssistantText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"vazio", "", false},
		{"só pontuação", "...---???", false},
		{"só símbolos", "=>|[]{}", false},
		{"cauda de tag id #34", "=\"get_agent_sensors\">", false},
		{"resposta curta sim", "Sim.", true},
		{"resposta curta feito", "Feito!", true},
		{"resposta curta ok", "OK", true},
		{"prosa longa", "Seu computador está com 16 GB de memória RAM e o disco está saudável.", true},
		{"identificador técnico solto", "get_agent_sensors", false},
	}
	for _, tt := range tests {
		if got := hasUsefulAssistantText(tt.in); got != tt.want {
			t.Errorf("%s: hasUsefulAssistantText(%q) = %v, esperado %v", tt.name, tt.in, got, tt.want)
		}
	}
}

func TestSanitizeAssistantText_NoLeakStillReturnsOriginal(t *testing.T) {
	// Garantia de não-regressão: sem vazamento, nada muda — inclusive textos
	// curtos ("OK") que ficariam abaixo do piso de conteúdo útil.
	in := "OK"
	clean, removed := sanitizeAssistantText(in)
	if removed || clean != in {
		t.Fatalf("texto limpo alterado: removed=%v clean=%q", removed, clean)
	}
}

// TestSanitizeAssistantText_NoFalsePositiveOnLegitimateContent protege contra o
// falso positivo REAL encontrado durante a implementação de C2: a primeira versão
// de orphanTagTailRe removia "=\"valor\">" em QUALQUER contexto e destruía
// HTML/código legítimo da resposta (<div class="card"> virava <div classolá</div>).
// A remoção agora exige que o candidato esteja ÓRFÃO (fora de uma tag aberta).
func TestSanitizeAssistantText_NoFalsePositiveOnLegitimateContent(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"html em code fence", "Veja o exemplo:\n\n```html\n<div class=\"card\">olá</div>\n```\n\nFim."},
		{"comparacao com igual", "O resultado foi x =\"ok\" e o status ficou registrado no relatório completo da máquina."},
		{"markdown com atributo", "Use a tag <img src=\"foto.png\"> no seu relatório final para anexar a imagem do equipamento."},
		{"prosa com analysis", "A análise de disco terminou: o SSD está saudável e com 40% livre no volume principal."},
		{"lista normal", "1. Verifique o disco\n2. Confira a memória\n3. Reinicie o serviço e valide novamente o funcionamento."},
	}
	for _, c := range cases {
		clean, removed := sanitizeAssistantText(c.in)
		if removed {
			t.Errorf("%s: conteúdo legítimo foi sanitizado: %q -> %q", c.name, c.in, clean)
			continue
		}
		if clean != c.in {
			t.Errorf("%s: conteúdo legítimo alterado: %q -> %q", c.name, c.in, clean)
		}
	}
}

// Variantes do resíduo do id #34: aspas simples, outro nome de tool, sozinho.
func TestSanitizeAssistantText_OrphanTailVariants(t *testing.T) {
	variants := []string{
		"=\"get_agent_sensors\">",
		"='get_agent_sensors'>",
		"=\"event_log\">",
	}
	for _, v := range variants {
		clean, removed := sanitizeAssistantText(v)
		if !removed {
			t.Errorf("%q: esperado removed=true", v)
			continue
		}
		if strings.TrimSpace(clean) != "" {
			t.Errorf("%q: resíduo puro deveria virar vazio, obteve %q", v, clean)
		}
	}
}
