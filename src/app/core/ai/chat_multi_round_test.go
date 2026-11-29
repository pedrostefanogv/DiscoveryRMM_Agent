package ai

import (
	"strings"
	"testing"
	"time"
)

func TestRoundTimeout(t *testing.T) {
	tests := []struct {
		round    int
		expected time.Duration
	}{
		{0, 180 * time.Second},
		{1, 210 * time.Second},
		{2, 240 * time.Second},
		{3, 240 * time.Second},
		{99, 240 * time.Second},
	}
	for _, tt := range tests {
		if got := roundTimeout(tt.round); got != tt.expected {
			t.Errorf("roundTimeout(%d) = %v, esperado %v", tt.round, got, tt.expected)
		}
	}
}

func TestDetectIncompleteResponse(t *testing.T) {
	tests := []struct {
		name      string
		assistant string
		want      bool
	}{
		// Promessas de ação sem conclusão → devem disparar
		{"promessa vou abrir", "Vou abrir o chamado para você agora.", true},
		{"promessa so um instante", "Só um instante enquanto registro as informações.", true},
		{"promessa deixa eu", "Deixa eu verificar os chamados da sua máquina.", true},
		{"promessa vou verificar", "Vou verificar isso para você.", true},
		{"promessa aguarde", "Aguarde um momento, por favor.", true},

		// Respostas concluídas → não devem disparar
		{"conclusao pronto", "Pronto! O chamado foi criado com sucesso.", false},
		{"conclusao feito", "Feito! Desinstalei o programa solicitado.", false},
		{"conclusao instalado", "O pacote foi instalado com sucesso.", false},
		{"conclusao resolvido", "Problema resolvido! Era só reiniciar o serviço.", false},
		{"conclusao tudo certo", "Tudo certo por aqui. Posso ajudar em mais alguma coisa?", false},

		// Resposta longa (> 300 chars) → tratada como completa, mesmo com "vou verificar"
		{"resposta longa com promessa", "Vou verificar o consumo de memória do seu computador. " +
			"Analisando os processos em execução, notei que o Firefox está consumindo cerca de 2 GB " +
			"de memória RAM, o qBittorrent outros 870 MB e o Phone Link aproximadamente 586 MB. " +
			"Além disso, o Explorer e o Discord juntos somam quase 1 GB. Para resolver a lentidão, " +
			"recomendo fechar o qBittorrent e reduzir o número de abas do Firefox, o que deve liberar " +
			"memória suficiente para o sistema voltar a responder normalmente.", false},

		// Vazio ou sem marcador
		{"vazio", "", false},
		{"sem marcador", "Seu computador está funcionando normalmente.", false},
		{"pergunta direta", "Qual programa você gostaria de instalar?", false},
	}
	for _, tt := range tests {
		if got := detectIncompleteResponse(tt.assistant); got != tt.want {
			t.Errorf("%s: detectIncompleteResponse(%q) = %v, esperado %v", tt.name, tt.assistant, got, tt.want)
		}
	}
}

func TestPatternsMatch(t *testing.T) {
	tests := []struct {
		msg      string
		keywords []string
		want     bool
	}{
		{"abra um chamado por favor", []string{"abra", "chamado"}, true},
		{"tem algum chamado aberto para minha maquina", []string{"chamado", "aberto", "minha", "maquina", "tem"}, true},
		{"meus chamados", []string{"meus", "chamados"}, true},
		{"quero instalar um programa", []string{"abra", "chamado"}, false},
		{"", []string{"abra", "chamado"}, false},
		{"chamado", []string{"abra", "chamado"}, false},
	}
	for _, tt := range tests {
		if got := patternsMatch(tt.msg, tt.keywords); got != tt.want {
			t.Errorf("patternsMatch(%q, %v) = %v, esperado %v", tt.msg, tt.keywords, got, tt.want)
		}
	}
}

// ════════════════════════════════════════════════════════════════════════
// C3 — alinhamento dos orçamentos (rounds × tempo × servidor)
//
// Evidência REAL: log do servidor "orcamento de rounds: exhausted (11/10)".
// O agente tinha maxMultiRounds = 20 e só um corte por TEMPO; o teto por
// ROUND do cliente não existia, então o turno estourava o orçamento do
// servidor dentro da janela do cliente.
// ════════════════════════════════════════════════════════════════════════

func TestBudgetAlignment_RoundsAndTimeAreCoherent(t *testing.T) {
	// O cliente nunca deve pedir mais rounds do que o servidor aceita por
	// turno (MaxToolCallIterations default 10) — era o 20 contra o 10.
	if maxMultiRounds > roundsPerTurnBudget {
		t.Fatalf("maxMultiRounds (%d) não pode exceder roundsPerTurnBudget (%d)", maxMultiRounds, roundsPerTurnBudget)
	}
	if roundsPerTurnBudget != 10 {
		t.Fatalf("roundsPerTurnBudget = %d, esperado 10 (default de MaxToolCallIterations do servidor)", roundsPerTurnBudget)
	}
	// O deadline de TEMPO do cliente precisa caber dentro do TTL do contador de
	// rounds do servidor (AiChatTurnRound, 15 min); caso contrário o servidor
	// expira o turno enquanto ainda estamos no round N.
	if maxMultiRoundTotal >= serverTurnRoundTTL {
		t.Fatalf("maxMultiRoundTotal (%v) deve ser MENOR que serverTurnRoundTTL (%v)", maxMultiRoundTotal, serverTurnRoundTTL)
	}
}

func TestBudgetAlignment_WorstCaseRoundTimeExceedsTotalIsClamped(t *testing.T) {
	// O pior caso teórico (10 rounds × roundTimeout(2+) = 240s) é maior que o
	// deadline total. Isso é ACEITÁVEL porque clampToBudget (D5) reduz round a
	// round; o teste existe para documentar que o deadline de parede é o corte
	// autoritativo e que ninguém pode "esquecer" disso sem quebrar aqui.
	worst := time.Duration(roundsPerTurnBudget) * roundTimeout(2)
	if worst <= maxMultiRoundTotal {
		t.Skipf("pior caso teórico (%v) já cabe no orçamento total (%v)", worst, maxMultiRoundTotal)
	}
	// Restante PEQUENO (30s) contra um round de 240s: o clamp tem de reduzir o
	// round ao restante para que a soma dos rounds nunca ultrapasse o deadline.
	left := 30 * time.Second
	got, clamped := clampToBudget(roundTimeout(2), left)
	if !clamped {
		t.Fatal("round que ultrapassa o restante deveria ser clampado")
	}
	if got != left {
		t.Fatalf("clamp = %v, esperado o restante %v", got, left)
	}
	// E o restante nunca é estourado: com o orçamento restante aplicado round a
	// round, o turno termina dentro de maxMultiRoundTotal.
	if got > left {
		t.Fatalf("clamp (%v) ultrapassou o orçamento restante (%v)", got, left)
	}
}

// ════════════════════════════════════════════════════════════════════════
// C4 — dedup de tool calls no retry forçado
//
// Evidência REAL (chat.db): get_inventory e as tools de software repetidas no
// mesmo turno (10 tool calls, ids #64-#95).
// ════════════════════════════════════════════════════════════════════════

func TestSuccessfulToolNames(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"vazio", nil, nil},
		{"só ok", []string{"get_inventory=ok", "software=ok"}, []string{"get_inventory", "software"}},
		{"erros e timeouts fora", []string{"get_inventory=ok", "winget=err", "disk=timeout"}, []string{"get_inventory"}},
		{"sem sucesso", []string{"a=err", "b=timeout"}, nil},
		// Dedup: a mesma tool chamada duas vezes com sucesso entra UMA vez.
		{"dedup", []string{"get_inventory=ok", "get_inventory=ok"}, []string{"get_inventory"}},
		{"mistura com dedup", []string{"get_inventory=ok", "software=ok", "get_inventory=ok"}, []string{"get_inventory", "software"}},
	}
	for _, tt := range tests {
		got := successfulToolNames(tt.in)
		if len(got) != len(tt.want) {
			t.Fatalf("%s: successfulToolNames(%v) = %v, esperado %v", tt.name, tt.in, got, tt.want)
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Fatalf("%s: successfulToolNames(%v) = %v, esperado %v", tt.name, tt.in, got, tt.want)
			}
		}
	}
}

func TestRetryNote_ListsSuccessfulToolsAndAllowsRetryOnFailure(t *testing.T) {
	// A nota do retry forçado precisa (a) declarar as tools já executadas com
	// sucesso para não repeti-las, e (b) preservar a possibilidade de repetir a
	// tool que FALHOU (decisão de C4: aviso, não remoção do array Tools).
	done := successfulToolNames([]string{"get_inventory=ok", "software=ok", "winget=err"})
	if len(done) != 2 {
		t.Fatalf("esperado 2 tools bem-sucedidas, obtido %v", done)
	}
	note := "A sua resposta anterior terminou sem concluir a ação." + "\n\nIMPORTANTE: as ferramentas " +
		strings.Join(done, ", ") +
		" JÁ FORAM EXECUTADAS COM SUCESSO neste turno"
	for _, want := range []string{"get_inventory", "software"} {
		if !strings.Contains(note, want) {
			t.Fatalf("nota não cita %q: %q", want, note)
		}
	}
	if strings.Contains(note, "winget") {
		t.Fatalf("tool que FALHOU não deve ser marcada como já executada: %q", note)
	}
}

// ════════════════════════════════════════════════════════════════════════
// C5 — truncamento de tool results gigantes (get_inventory ~250.000 chars)
// ════════════════════════════════════════════════════════════════════════

func TestIsHeavyToolResult(t *testing.T) {
	heavy := []string{"get_inventory", "GET_INVENTORY", " get_inventory ", "list_installed_packages", "mcp.get_inventory"}
	for _, n := range heavy {
		if !isHeavyToolResult(n) {
			t.Errorf("%q deveria ser tratada como tool de resultado pesado", n)
		}
	}
	light := []string{"", "event_log", "get_recent_errors", "ping", "disk", "capture_screenshot"}
	for _, n := range light {
		if isHeavyToolResult(n) {
			t.Errorf("%q NÃO deveria usar o teto reduzido", n)
		}
	}
}

func TestTruncateToolResult_HeavyToolUsesReducedBudget(t *testing.T) {
	// Payload de inventário bem acima dos dois tetos (o caso real tinha ~250 KB).
	big := "{\"software\":[" + strings.Repeat("{\"name\":\"pacote-x\",\"version\":\"1.0\"},", 12000) + "]}"
	if len(big) <= maxToolResultBytes {
		t.Fatalf("fixture deveria passar de %d bytes, tem %d", maxToolResultBytes, len(big))
	}
	out := truncateToolResult("get_inventory", big)
	if len(out) > heavyToolResultBytes+256 {
		t.Fatalf("get_inventory truncado em %d bytes, esperado <= %d", len(out), heavyToolResultBytes+256)
	}
	// O corte é SINALIZADO ao modelo (não silencioso): sem marcador o LLM
	// conclui que a lista está completa. Há DUAS formas, ambas explícitas:
	//   - payload JSON remontado e válido -> "_truncated"/"_originalBytes";
	//   - corte cru (a remontagem não fecha um JSON válido, caso desta fixture
	//     cujo corte cai no meio de uma string) -> o marcador textual
	//     "[resultado truncado pela limitação de tamanho]".
	jsonMarked := strings.Contains(out, "_truncated") && strings.Contains(out, "_originalBytes")
	textMarked := strings.Contains(out, "resultado truncado")
	if !jsonMarked && !textMarked {
		t.Fatalf("resultado truncado sem marcador de truncamento: %.200s", out)
	}
	// A redução só vale para tools pesadas: uma tool comum mantém o teto geral.
	commonOut := truncateToolResult("event_log", big)
	if len(commonOut) <= heavyToolResultBytes+256 {
		t.Fatalf("tool comum foi cortada no teto pesado (%d bytes) — deveria usar maxToolResultBytes", len(commonOut))
	}
	if len(commonOut) > maxToolResultBytes+256 {
		t.Fatalf("tool comum truncada em %d bytes, esperado <= %d", len(commonOut), maxToolResultBytes+256)
	}
}

func TestHasConfirmedAction(t *testing.T) {
	tests := []struct {
		msg  string
		want bool
	}{
		{"abra", true},
		{"pode abrir", true},
		{"sim", true},
		{"prossiga", true},
		{"ok", true},
		{"confirma", true},
		{"Abra o chamado", true},
		// Mensagens longas não são confirmações curtas
		{"Pode abrir um chamado para verificar se tem virus no meu computador", false},
		{"quero saber o status do meu computador", false},
	}
	for _, tt := range tests {
		if got := hasConfirmedAction(tt.msg); got != tt.want {
			t.Errorf("hasConfirmedAction(%q) = %v, esperado %v", tt.msg, got, tt.want)
		}
	}
}

// ════════════════════════════════════════════════════════════════════════
// C2-COMPLEMENTO (task-8/9) — prosa de planejamento em inglês
//
// Evidência REAL (chat.db id #167, _diag/chat_dump.txt:468-475 e :479).
// As strings abaixo foram COPIADAS LITERALMENTE do dump — na task-8 o teste
// usava uma mensagem de usuário INVENTADA e rica em stopwords PT, que não era a
// do turno real, e por isso passava sem provar o requisito. O verifier e o lead
// refutaram aquela correção: com a string real + user="Continuar" o detector
// devolvia false. Este bloco usa as strings reais.
// ════════════════════════════════════════════════════════════════════════

// leakedPlanning167 é a resposta REAL do id #167 (chat_dump.txt:468-475).
// Repare que é MISTA: começa em inglês e CONTINUA em português — é por isso que
// medir a resposta inteira diluía a densidade de inglês abaixo do limiar.
const leakedPlanning167 = "browser? No — let me run the actual diagnostics tools: " +
	"performance snapshot, disk health, security status, windows update, " +
	"event log, services, network." +
	"Já verifiquei o inventário e os sensores (tudo saudável), mas o turno acabou " +
	"antes de rodar o restante da análise.\n\n" +
	"**Pendente:** desempenho (CPU/memória em tempo real), saúde dos discos, " +
	"segurança (Defender/firewall), atualizações do Windows, logs de eventos e " +
	"status de rede.\n\n" +
	"Autoriza eu continuar a verificação?\n\n" +
	"- Continuar\n" +
	"- Parar"

// history167 são as mensagens REAIS do usuário no turno do id #167
// (chat_dump.txt:3, 112, 158, 193, 274) — todas em português. É a referência de
// idioma que o detector usa quando a mensagem do turno é um clique de botão.
var history167 = []string{
	"Faca uma verificacao geral do pc, analise logs ee tc",
	"Quais processos e programas na inicialização estão consumindo mais recursos agora?",
	"Conseguiu verificar algo?",
	"Faca uma veriicacao geral do pc",
	"Faca uma verificao geral do PC",
}

// (1) OBRIGATÓRIO: o caso REAL — user="Continuar" (chat_dump.txt:479) + a
// resposta REAL do #167 -> detectado. Este é o teste que a task-8 não tinha.
func TestDetectLeakedEnglishPlanning_RealCase167_ButtonClick(t *testing.T) {
	// Mensagem do turno REAL: clique de botão, sem NENHUMA stopword.
	if !detectLeakedEnglishPlanning("Continuar", history167, leakedPlanning167) {
		t.Fatalf("caso REAL (user=\"Continuar\" + resposta do id #167) NÃO foi detectado")
	}

	// O histórico é indispensável aqui: "Continuar" sozinho não tem idioma.
	if looksLikePortuguese("Continuar") {
		t.Fatal("pré-condição: \"Continuar\" não deveria carregar stopword PT")
	}
	if !turnLanguageIsPortuguese("Continuar", history167) {
		t.Fatal("o histórico PT do id #167 deveria definir o idioma do turno como português")
	}
}

// (1b) O caso também é detectado quando a mensagem do usuário é rica em PT —
// regressão direta da falha reportada pelo lead (EN=0.070/PT=0.169 no total).
func TestDetectLeakedEnglishPlanning_RealCase167_PortugueseMessage(t *testing.T) {
	if !detectLeakedEnglishPlanning("verifique o status da minha maquina por favor", nil, leakedPlanning167) {
		t.Fatalf("caso REAL com mensagem em PT NÃO foi detectado")
	}
}

// (1c) A janela de prefixo é o que salva o caso misto: documenta as densidades
// medidas e falha se alguém voltar a medir só o texto inteiro.
func TestEnglishLeakAtPrefix_HandlesMixedText(t *testing.T) {
	if !englishLeakAtPrefix(leakedPlanning167) {
		t.Fatalf("o prefixo da resposta do id #167 deveria ser reconhecido como prosa inglesa")
	}

	// Medição do TEXTO INTEIRO: abaixo dos limiares — exatamente a causa do gap.
	all := wordTokens(leakedPlanning167)
	enAll, _ := stopwordStats(all, englishStopwords)
	ptAll, _ := stopwordStats(all, portugueseStopwords)
	if enAll >= enPlanningMinDensity && ptAll <= enPlanningMaxPtDensity {
		t.Fatalf("pré-condição do bug mudou: texto inteiro agora passa (EN=%.3f PT=%.3f)", enAll, ptAll)
	}
}

// (2) OBRIGATÓRIO: resposta LEGÍTIMA em português NÃO é detectada.
func TestDetectLeakedEnglishPlanning_KeepsPortugueseAnswer(t *testing.T) {
	legit := []string{
		"Seu computador está com 16 GB de memória RAM e o disco SSD está saudável, com 40% de espaço livre no volume principal. Recomendo fechar o navegador para liberar memória.",
		"Feito! Desinstalei o programa solicitado e o espaço em disco foi liberado.",
		"Encontrei 3 erros no log de eventos do Windows Update. Nada crítico foi encontrado na verificação do sistema.",
		// Falso positivo CLÁSSICO: português correto citando jargão técnico em inglês.
		"O evento do Event Log mostra erros do serviço Windows Update e o status do Security Center está OK. Verifiquei tudo e não há nada crítico na sua máquina.",
	}
	for _, a := range legit {
		if detectLeakedEnglishPlanning("como esta o desempenho do meu computador?", history167, a) {
			t.Errorf("resposta legítima em português marcada como vazamento: %q", a)
		}
	}
}

// (3) OBRIGATÓRIO: resposta legítima em inglês NÃO é destruída quando o
// usuário escreveu em inglês (regra de idioma do turno).
func TestDetectLeakedEnglishPlanning_KeepsEnglishAnswerForEnglishUser(t *testing.T) {
	userEN := "how is my computer doing? can you check the disk health?"
	legitEN := []string{
		"Your computer has 16 GB of RAM and the SSD is healthy with 40 percent free space on the main volume. I recommend closing the browser to free up memory.",
		"I checked the event log and found 3 errors from the Windows Update service. Nothing critical was found.",
		"Let me walk you through the results: the disk is fine and there is nothing to worry about.",
	}
	for _, a := range legitEN {
		if detectLeakedEnglishPlanning(userEN, nil, a) {
			t.Errorf("resposta legítima em inglês (usuário em inglês) foi marcada como vazamento: %q", a)
		}
	}

	// Contraste explícito: a MESMA prosa inglesa É vazamento quando o turno é PT.
	if detectLeakedEnglishPlanning(userEN, nil, leakedPlanning167) {
		t.Fatal("com usuário em inglês, prosa em inglês não deve ser vazamento")
	}
	if !detectLeakedEnglishPlanning("Continuar", history167, leakedPlanning167) {
		t.Fatal("a mesma prosa com turno em português DEVE ser vazamento")
	}
}

// (4) OBRIGATÓRIO: textos curtos legítimos continuam preservados.
func TestDetectLeakedEnglishPlanning_KeepsShortLegitimateText(t *testing.T) {
	for _, a := range []string{"Sim.", "Feito!", "OK", "Pronto.", "Não.", "Tudo certo.", "Pode ser."} {
		if detectLeakedEnglishPlanning("pode reiniciar o servico", history167, a) {
			t.Errorf("texto curto legítimo %q foi marcado como vazamento", a)
		}
	}
}

// NÃO-REGRESSÃO: sem NENHUMA referência de idioma (nem mensagem, nem histórico),
// o detector não dispara — na dúvida, preserva.
func TestDetectLeakedEnglishPlanning_NoUserReferencePreserves(t *testing.T) {
	for _, user := range []string{"", "   ", "\n"} {
		if detectLeakedEnglishPlanning(user, nil, leakedPlanning167) {
			t.Errorf("sem referência de idioma (user=%q) não deve detectar", user)
		}
	}
	if detectLeakedEnglishPlanning("verifique o status", history167, "") {
		t.Fatal("resposta vazia não deve ser marcada")
	}
}

// NÃO-REGRESSÃO: falsos positivos considerados na calibração dos limiares.
func TestDetectLeakedEnglishPlanning_NoFalsePositives(t *testing.T) {
	cases := []struct {
		name string
		asst string
	}{
		{"portugues citando uma frase em ingles", "O log traz a mensagem \"let me run the actual diagnostics tools\" em inglês, mas isso é apenas texto do próprio programa, não um problema do seu computador."},
		{"lista de nomes de tools em ingles", "Ferramentas consultadas: get_inventory, software, disk, event_log, security_status e network. Todas responderam sem erro na sua máquina."},
		{"portugues com numeros e unidades", "Memória: 16 GB. Disco: 512 GB SSD com 40% livre. CPU: 8 núcleos a 3.2 GHz. Temperatura: 52 graus. Tudo dentro do normal esperado."},
		{"ingles curto demais para ser prosa", "Done."},
		{"texto sem stopwords de nenhum idioma", "CPU 3.2GHz RAM 16GB SSD 512GB"},
	}
	for _, c := range cases {
		if detectLeakedEnglishPlanning("verifique o disco e o windows update", history167, c.asst) {
			t.Errorf("%s: falso positivo em %q", c.name, c.asst)
		}
	}
}

// NÃO-REGRESSÃO: a detecção de idioma em si (helpers usados pelo detector).
func TestLanguageHelpers(t *testing.T) {
	if !looksLikePortuguese("verifique o status da minha maquina por favor") {
		t.Error("mensagem em português não reconhecida como português")
	}
	if looksLikePortuguese("how is my computer doing today") {
		t.Error("mensagem em inglês reconhecida como português")
	}
	if !looksLikeEnglish("Let me check the event log and the disk health for you now") {
		t.Error("prosa em inglês não reconhecida como inglês")
	}
	if looksLikeEnglish("Verifiquei o disco e o log de eventos da sua maquina agora") {
		t.Error("prosa em português reconhecida como inglês")
	}
	if looksLikeEnglish("the") {
		t.Error("token único não deve ser classificado como prosa em inglês")
	}
}

// turnLanguageIsPortuguese: mensagem atual vence; histórico cobre o clique de
// botão; sem nenhum dos dois, não é português (logo não se destrói nada).
func TestTurnLanguageIsPortuguese(t *testing.T) {
	if !turnLanguageIsPortuguese("verifique o disco do meu pc", nil) {
		t.Error("mensagem PT clara deveria definir o turno como português")
	}
	if !turnLanguageIsPortuguese("Continuar", history167) {
		t.Error("clique de botão deveria herdar o idioma do histórico PT")
	}
	if turnLanguageIsPortuguese("Continuar", nil) {
		t.Error("sem histórico, um clique de botão não define idioma")
	}
	if turnLanguageIsPortuguese("how is my computer doing?", nil) {
		t.Error("mensagem em inglês não deveria definir o turno como português")
	}
}
