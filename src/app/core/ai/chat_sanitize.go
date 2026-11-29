package ai

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sanitização de vazamentos de tool calls / marcações internas do LLM no
// texto exibido ao usuário.
//
// Contexto (2026-08-30): o modelo de linguagem às vezes emite tool calls como
// TEXTO em vez de function call nativa, em três formatos observados:
//
//  1. Blocos ```json com array de invokes: [{"name":"get_inventory",...}]
//  2. Marcação DSML nativa do modelo: <｜DSML｜tool_invokes><invoke ...>...</｜DSML｜tool_invokes>
//  3. Blocos ```json com ação A2UI: {"version":"a2ui","action":"search",...}
//
// Esses vazamentos aparecem principalmente no fallback sync (que não suporta
// function calling) e quando o LLM responde sem usar tools. A sanitização é
// aplicada em camadas: backend (multi-round + fallback) e frontend (streaming).

var (
	// dsmlOuterBlockRe captura blocos externos DSML completos:
	// <｜DSML｜ function_calls>...</｜DSML｜ function_calls> (e variantes
	// tool_calls, calls, tool_invokes, com espaços e atributos opcionais).
	dsmlOuterBlockRe = regexp.MustCompile(`(?is)<\s*[｜|]\s*DSML\s*[｜|]\s*(?:function_calls|tool_calls|calls|tool_invokes)\b[^>]*>[\s\S]*?<\s*/\s*[｜|]\s*DSML\s*[｜|]\s*(?:function_calls|tool_calls|calls|tool_invokes)\s*>`)

	// dsmlInvokeBlockRe captura blocos <｜DSML｜ invoke ...>...</｜DSML｜ invoke>.
	dsmlInvokeBlockRe = regexp.MustCompile(`(?is)<\s*[｜|]\s*DSML\s*[｜|]\s*invoke\b[^>]*>[\s\S]*?<\s*/\s*[｜|]\s*DSML\s*[｜|]\s*invoke\s*>`)

	// dsmlParameterBlockRe captura blocos <｜DSML｜ parameter ...>...</｜DSML｜ parameter>.
	dsmlParameterBlockRe = regexp.MustCompile(`(?is)<\s*[｜|]\s*DSML\s*[｜|]\s*parameter\b[^>]*>[\s\S]*?<\s*/\s*[｜|]\s*DSML\s*[｜|]\s*parameter\s*>`)

	// dsmlUnclosedTailRe corta aberturas DSML sem fechamento (ex.: stream truncado).
	dsmlUnclosedTailRe = regexp.MustCompile(`(?is)<\s*[｜|]\s*DSML\s*[｜|][\s\S]*$`)

	// dsmlAnyTagRe captura qualquer tag DSML restante (incluindo fechamentos órfãos).
	dsmlAnyTagRe = regexp.MustCompile(`(?is)<\s*/?\s*[｜|]\s*DSML\s*[｜|][^>]*>`)

	// dsmlFragmentRe captura fragmentos DSML sem '<' inicial.
	dsmlFragmentRe = regexp.MustCompile(`(?i)/?\s*[｜|]\s*DSML\s*[｜|][^>\n]*>`)

	// jsonFenceRe captura blocos de código ```json ... ``` (ou ``` ... ```).
	jsonFenceRe = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)```")

	// invokeArrayRe detecta um array de invokes estilo [{"name": "...", "arguments": {...}}].
	invokeArrayRe = regexp.MustCompile(`(?s)^\s*\[\s*\{\s*"name"\s*:`)

	// a2uiActionRe detecta uma ação A2UI embutida em JSON.
	a2uiActionRe = regexp.MustCompile(`(?s)^\s*\{\s*"version"\s*:\s*"a2ui"`)

	// invokeTagRe captura <invoke name="...">...</invoke> soltos (fora de DSML).
	invokeTagRe = regexp.MustCompile(`(?s)<invoke\s+name="[^"]*">.*?</invoke>`)

	// parameterTagRe captura <parameter name="...">...</parameter> soltos.
	parameterTagRe = regexp.MustCompile(`(?s)<parameter\s+name="[^"]*">.*?</parameter>`)

	// toolInvokesTagRe captura <tool_invokes>...</tool_invokes> soltos.
	toolInvokesTagRe = regexp.MustCompile(`(?s)</?[｜|]?tool_invokes[｜|]?>`)
)

// ── C1: vazamento de chain-of-thought ─────────────────────────────────
//
// Evidência REAL (chat.db id #184): o bloco CRU abaixo foi entregue ao usuário
// como RESPOSTA FINAL:
//
//	"<analysis> Let me analyze this conversation chronologically... The final
//	 message is the instruction to produce this summary with TEXT ONLY, no
//	 tools. </analysis>"
//
// Causa: o conjunto de tags de raciocínio era FECHADO em
// think|thinking|thought|reasoning — a tag <analysis> não estava em NENHUMA
// camada (0 ocorrências verificadas no repositório na época). A lista abaixo
// cobre as variantes observadas/plausíveis de chain-of-thought explícito e é
// COMPARTILHADA pelas três formas do sanitizador (par, tag órfã e cauda
// aberta), para que nenhuma variante escape por uma das formas.
const cotTagNames = `analysis|think|thinking|thought|reasoning|scratchpad|plan|reflection|cot|chain_of_thought`

var (
	// cotBlockRe remove blocos de raciocínio PAREADOS e completos:
	// <analysis>...</analysis>, <scratchpad>...</scratchpad>, etc.
	// (?is) = case-insensitive + dotall; aceita atributos opcionais na abertura
	// (<analysis type="...">) e espaços.
	cotBlockRe = regexp.MustCompile(`(?is)<\s*(?:` + cotTagNames + `)\b[^>]*>[\s\S]*?<\s*/\s*(?:` + cotTagNames + `)\s*>`)

	// cotOrphanTagRe remove tags de raciocínio ÓRFÃS (abertura ou fechamento sem
	// o par), inclusive as cortadas no meio do stream ("</analysis" sem '>').
	// Sem isto, a remoção do bloco pareado deixaria o marcador cru no texto.
	cotOrphanTagRe = regexp.MustCompile(`(?is)<\s*/?\s*(?:` + cotTagNames + `)\b[^>]*>?`)

	// cotUnclosedTailRe corta uma abertura de raciocínio NUNCA fechada até o fim
	// do texto (stream truncado): todo o resto é raciocínio interno. Equivalente
	// ao dsmlUnclosedTailRe, mas para as tags de CoT.
	cotUnclosedTailRe = regexp.MustCompile(`(?is)<\s*(?:` + cotTagNames + `)\b[^>]*>[\s\S]*$`)

	// ── C2: resíduo degenerado ────────────────────────────────────────
	//
	// Evidência REAL (chat.db id #34): o texto entregue ao usuário foi
	// literalmente "=\"get_agent_sensors\">" (21 chars) — cauda de um envelope
	// DSML cortado no meio. Evidência (chat.db id #167): prosa de planejamento
	// em inglês entregue como resposta. A sanitização removia MARCADORES, nunca
	// RESÍDUOS.
	//
	// orphanTagTailRe localiza CANDIDATOS a cauda de atributo órfã: o padrão
	// ="valor"> (ou ='valor'>). A decisão final NÃO é só da regex — ver
	// stripOrphanTagTails(), que só remove o candidato quando ele está de fato
	// ÓRFÃO (não precedido por nome de atributo dentro de uma tag legítima).
	// Motivo: a regex sozinha destruía HTML/código legítimo como
	// <div class="card"> e <img src="foto.png">, que são conteúdo plausível de
	// uma resposta do assistente (bloco de código, exemplo de HTML).
	orphanTagTailRe = regexp.MustCompile(`(?i)=\s*["'][^"'\n<>]{0,80}["']\s*>`)

	// attrNameBeforeRe reconhece o contexto LEGÍTIMO que precede um ="valor":
	// o candidato está DENTRO de uma tag ainda aberta (< ... sem '>' no meio) e
	// colado a um nome de atributo (ex.: <div class|="card">).
	// O '<' inicial é obrigatório: sem ele, prosa terminando em palavra
	// ("... da máquina.=\"x\">") seria confundida com HTML legítimo.
	attrNameBeforeRe = regexp.MustCompile(`<[^>]*[A-Za-z_][A-Za-z0-9_.:-]*$`)
)

func sanitizeAssistantText(text string) (string, bool) {
	if text == "" {
		return text, false
	}
	clean := text
	removed := false

	// 1. Remove blocos DSML (externo, invoke, parameter), cauda aberta e tags/fragmentos restantes.
	for _, re := range []*regexp.Regexp{
		dsmlOuterBlockRe,
		dsmlInvokeBlockRe,
		dsmlParameterBlockRe,
		dsmlUnclosedTailRe,
		dsmlAnyTagRe,
		dsmlFragmentRe,
	} {
		if re.MatchString(clean) {
			clean = re.ReplaceAllString(clean, "")
			removed = true
		}
	}
	// 2. Remove <invoke>/<parameter>/<tool_invokes> soltos.
	for _, re := range []*regexp.Regexp{invokeTagRe, parameterTagRe, toolInvokesTagRe} {
		if re.MatchString(clean) {
			clean = re.ReplaceAllString(clean, "")
			removed = true
		}
	}

	// 3. C1: remove blocos de RACIOCÍNIO (chain-of-thought) pareados e as tags
	// órfãs/caudas abertas correspondentes. A ordem importa: primeiro o bloco
	// pareado (que carrega o conteúdo), depois a cauda nunca fechada (stream
	// truncado) e só então as tags órfãs restantes. A lista de tags inclui
	// `analysis` — a variante que vazou como resposta final no chat.db id #184.
	for _, re := range []*regexp.Regexp{cotBlockRe, cotUnclosedTailRe, cotOrphanTagRe} {
		if re.MatchString(clean) {
			clean = re.ReplaceAllString(clean, "")
			removed = true
		}
	}

	// 4. Remove blocos ```json cujo conteúdo seja um array de invokes ou uma
	// ação A2UI (o LLM "prometeu" executar tools como texto).
	clean = jsonFenceRe.ReplaceAllStringFunc(clean, func(m string) string {
		sub := jsonFenceRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		body := strings.TrimSpace(sub[1])
		if invokeArrayRe.MatchString(body) || a2uiActionRe.MatchString(body) {
			removed = true
			return ""
		}
		return m
	})

	// 5. C2: remove CAUDAS DE TAG ÓRFÃS deixadas por um envelope cortado no meio
	// (chat.db id #34: a resposta final foi literalmente "=\"get_agent_sensors\">",
	// 21 chars). A remoção de marcadores acima não cobre esse resíduo porque não
	// há tag completa — só o rabo do atributo. A remoção é feita por uma função
	// que preserva HTML/XML legítimo (ver stripOrphanTagTails).
	if stripped, didRemove := stripOrphanTagTails(clean); didRemove {
		clean = stripped
		removed = true
	}

	// Limpeza final: colapsa linhas vazias em excesso deixadas pelas remoções.
	clean = strings.TrimSpace(clean)
	clean = collapseBlankLines(clean)

	// 6. C2: se, depois de toda a limpeza, não sobrou CONTEÚDO ÚTIL, devolve
	// string vazia — o chamador (multi_round/fallback sync) já tem o fallback
	// limpo ("Não consegui processar sua solicitação..."). Sem isto, o resíduo
	// degenerado (id #34: "=\"get_agent_sensors\">") era entregue ao usuário
	// como se fosse a resposta.
	//
	// A heurística é CONSERVADORA de propósito: respostas curtas legítimas
	// ("Sim.", "Feito!", "OK", "Pronto.") sobrevivem — só descartamos o que não
	// tem NENHUMA palavra real (só símbolos/pontuação) ou o que ficou abaixo do
	// piso de ruído. O piso só vale quando houve remoção: um texto curto que
	// nunca teve vazamento algum é devolvido intacto (removed=false).
	if !removed {
		return text, false
	}
	if !hasUsefulAssistantText(clean) {
		return "", true
	}
	return clean, true
}

// minUsefulAssistantChars é o piso de "conteúdo significativo" aplicado ao
// texto JÁ sanitizado. A partir dele o texto é considerado prosa suficiente e
// passa direto; abaixo dele aplicamos a checagem estrita de palavra de prosa.
//
// 40 chars é folgado o bastante para não engolir respostas curtas legítimas:
// textos como "Sim." / "Feito!" / "OK" ficam muito abaixo do piso, mas passam
// pela checagem estrita porque contêm uma palavra alfabética >= 2 runes sem
// separador técnico. Já o resíduo de envelope do id #34 ("=\"get_agent_sensors\">")
// produz só o token "get_agent_sensors", rejeitado pelo separador "_".
const minUsefulAssistantChars = 40

// hasUsefulAssistantText reporta se o texto sanitizado ainda é uma RESPOSTA
// exibível (ou seja, se vale entregá-lo em vez de cair no fallback limpo).
//
// Regra, em ordem:
//  1. vazio/só espaços -> false;
//  2. texto com >= minUsefulAssistantChars runes -> true. Nesse tamanho, o que
//     sobrou depois da remoção é prosa de verdade: um resíduo de envelope não
//     chega a 40 chars (o caso real do id #34 tinha 21);
//  3. texto curto -> exige ao menos UMA palavra de prosa, isto é, >= 2 runes
//     alfabéticos sem separador técnico (_, :, =) e sem dígito. É o que separa
//     "Sim."/"Feito!"/"OK" (mantidos) de "get_agent_sensors" (resíduo do id
//     #34, rejeitado pelo underscore).
func hasUsefulAssistantText(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if utf8.RuneCountInString(t) >= minUsefulAssistantChars {
		return true
	}
	return hasProseWord(t)
}

// hasProseWord reporta se o texto contém ao menos uma palavra que pareça prosa
// (e não um identificador técnico).
//
// Um TOKEN é o maior trecho consecutivo de letras, dígitos ou separadores
// técnicos (_, :, =). Um token só qualifica como prosa quando tem >= 2 runes E
// não contém nenhum separador técnico. Assim:
//
//	"get_agent_sensors" -> token único com "_" -> NÃO qualifica (resíduo id #34);
//	"x=1", "v2", "a:b"  -> token técnico         -> NÃO qualificam;
//	"Sim.", "Feito!", "OK", "Pronto." -> "Sim"/"Feito"/"OK"/"Pronto" qualificam.
//
// O ponto é NÃO quebrar o identificador em pedaços: fatiar "get_agent_sensors"
// na barra inferior produziria "get"/"agent"/"sensors", todos com >= 2 letras,
// e o resíduo passaria como se fosse prosa — era exatamente o falso positivo a
// evitar.
func hasProseWord(s string) bool {
	var cur strings.Builder
	found := false
	flush := func() {
		if found || cur.Len() == 0 {
			cur.Reset()
			return
		}
		w := cur.String()
		cur.Reset()
		if utf8.RuneCountInString(w) < 2 {
			return
		}
		if strings.ContainsAny(w, "_:=") {
			return
		}
		found = true
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == ':' || r == '=':
			// Tudo isso faz parte do MESMO token (um identificador técnico é um
			// token só, não várias palavras).
			cur.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return found
}

// stripOrphanTagTails remove CAUDAS DE ATRIBUTO ÓRFÃS do texto (C2),
// preservando HTML/XML bem formado.
//
// EVIDÊNCIA REAL (chat.db id #34): a resposta final entregue ao usuário foi
// literalmente "=\"get_agent_sensors\">" — o rabo de um envelope DSML que o
// stream cortou no meio. Não há tag completa para remover, então as regexes de
// marcador não pegam nada e o resíduo ia para a tela.
//
// O candidato é o padrão ="valor"> / ='valor'>. Ele NÃO é removido quando
// está precedido por um nome de atributo (class= em <div class="card">,
// src= em <img src="foto.png">): nesse caso é marcação legítima, e uma versão
// anterior deste código destruía o HTML, deixando "<div classolá</div>".
//
// Devolve o texto limpo e se algo foi removido.
func stripOrphanTagTails(s string) (string, bool) {
	if !orphanTagTailRe.MatchString(s) {
		return s, false
	}
	removed := false
	var b strings.Builder
	last := 0
	for _, loc := range orphanTagTailRe.FindAllStringIndex(s, -1) {
		prefix := s[last:loc[0]]
		// Contexto legítimo: um nome de atributo termina exatamente onde o
		// candidato começa (ex.: <div class|="card">). Mantém intacto.
		if attrNameBeforeRe.MatchString(prefix) {
			continue
		}
		b.WriteString(prefix)
		last = loc[1]
		removed = true
	}
	if !removed {
		return s, false
	}
	b.WriteString(s[last:])
	return b.String(), true
}

// collapseBlankLines reduz 3+ quebras de linha consecutivas para 2.
func collapseBlankLines(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}
