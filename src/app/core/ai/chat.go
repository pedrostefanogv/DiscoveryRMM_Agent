// Package ai provides an AI chat service that uses an OpenAI-compatible API
// with function calling backed by the MCP tool registry.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"discovery/app/core/mcp"
	"discovery/app/core/tlsutil"
	"discovery/app/netutil"
)

// Config holds the LLM API settings.
type Config struct {
	Endpoint     string `json:"endpoint"` // Agent base URL (e.g. "https://server") or explicit chat endpoint
	APIKey       string `json:"apiKey"`   // agent bearer token (mdz_...)
	AgentID      string `json:"agentId"`
	Model        string `json:"model"` // kept for compatibility; not used by AgentAuth backend
	SystemPrompt string `json:"systemPrompt"`
	MaxTokens    int    `json:"maxTokens"`
}

// Message represents a single chat message.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is an AI-requested function call.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Service manages conversations with an LLM that can call tools.
type Service struct {
	mu              sync.RWMutex
	cfg             Config
	registry        *mcp.Registry
	toolAllowFilter func(string) bool
	history         []Message
	sessionID       string
	logger          func(string)

	streamMu           sync.Mutex
	activeStreamID     uint64
	activeStreamCancel context.CancelFunc

	chatLogger *ChatLogger
	// sseHTTPStatus: status HTTP da resposta em leitura pelo parser SSE (ver
	// sseHTTPStatus em chat_multi_round.go). Atômico porque o turno roda numa
	// goroutine e o log é escrito de lá.
	sseHTTPStatus atomic.Int64
	// sseServerToolCalls: quantidade de tools executadas no servidor (chunk
	// "tool_result") durante o round SSE atual. Somado em totalToolCalls para
	// evitar falso positivo de missing_tool_diagnostic.
	sseServerToolCalls atomic.Int64

	// a2uiActionMu protege a fila de ações A2UI pendentes (userAction) que serão
	// consumidas pelo próximo round do loop multi-round. Fila (não valor único):
	// cliques rápidos em surfaces diferentes não se sobrescrevem mais.
	a2uiActionMu   sync.Mutex
	a2uiActions    []A2uiAction
	a2uiActionSeq  uint64
	maxA2uiActions int

	// a2uiSurfaceMu protege o cache da última DEFINIÇÃO (updateComponents) de
	// cada surface A2UI vista neste processo. O servidor persiste a resposta
	// assistente já sem o bloco a2ui, então quando o usuário clica num botão de
	// navegação (step_next/voltar/tab) o LLM não tem a árvore anterior no
	// histórico para reemitir em updateComponents — sem isso ele só respondia
	// em prosa e a interface ficava presa no passo anterior (caso stepper
	// 2026-10-08). O snapshot vai anexado ao tool result sintético a2ui_action.
	a2uiSurfaceMu    sync.Mutex
	a2uiSurface      map[string]string
	a2uiSurfaceOrder []string

	// turnMu garante um turno de chat por vez (B-M4): dois fluxos concorrentes
	// (ex.: usuário clicando em "enviar" duas vezes, ou webview + debug HTTP)
	// não devem compartilhar history/sessionID em loops paralelos.
	turnMu sync.Mutex

	// Transport HTTP compartilhado para reuso de conexões TCP/TLS entre turnos.
	httpTransportOnce sync.Once
	httpTransport     http.RoundTripper

	// pendingImagesMu protege as imagens (data URLs) que o usuário anexou ao
	// chat (ex.: print da tela). São consumidas pelo próximo turno multi-round
	// e enviadas ao servidor no campo "images" — o servidor as converte em
	// conteúdo multimodal para o LLM. Não há limite de quantidade: todas as
	// imagens anexadas no turno devem chegar ao LLM.
	pendingImagesMu sync.Mutex
	pendingImages   []string
	// lastTurnImages é o cache (somente leitura externa) das imagens enviadas
	// no ÚLTIMO turno. Sobrevive ao consumo de pendingImages para que a UI e
	// diagnósticos ainda possam consultar o que foi anexado depois que o turno
	// começou. Protegido por pendingImagesMu.
	lastTurnImages []string

	// budgetObserver recebe os eventos de orçamento de rounds do agent loop
	// (esgotado / renovado) para a UI explicar por que uma ação ainda não
	// executou. Registrado pelo serviço de chat (SetBudgetObserver); fica nulo
	// quando não há UI (ex.: testes e uso headless).
	budgetObserver func(state, message string, round, maxRounds int)
}

// SetToolFilter define um filtro opcional de allowlist para as tools enviadas
// ao servidor no payload de chat (nil = envia todas as tools do registry).
func (s *Service) SetToolFilter(fn func(string) bool) {
	s.mu.Lock()
	s.toolAllowFilter = fn
	s.mu.Unlock()
}

func (s *Service) openAIFunctionsLocked() []map[string]any {
	if s.registry == nil {
		return nil
	}
	if s.toolAllowFilter != nil {
		return s.registry.OpenAIFunctionsFiltered(s.toolAllowFilter)
	}
	return s.registry.OpenAIFunctions()
}

// SetBudgetObserver registra o observador de orçamento de rounds. Idempotente:
// a última função registrada vence.
func (s *Service) SetBudgetObserver(fn func(state, message string, round, maxRounds int)) {
	s.mu.Lock()
	s.budgetObserver = fn
	s.mu.Unlock()
}

// notifyBudget dispara o observador, quando houver, sem nunca derrubar o stream.
func (s *Service) notifyBudget(state, message string, round, maxRounds int) {
	s.mu.RLock()
	fn := s.budgetObserver
	s.mu.RUnlock()
	if fn == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.logf("[chat] budget observer falhou: %v", r)
		}
	}()
	fn(state, message, round, maxRounds)
}

// SetPendingImages registra imagens (data URLs) anexadas pelo usuário para o
// próximo turno. Substitui qualquer anexo anterior (evita acúmulo silencioso)
// e NÃO trunca por quantidade: todas as imagens anexadas devem ser enviadas
// ao LLM (o limite antigo de 3 cortava prints silenciosamente).
func (s *Service) SetPendingImages(images []string) {
	s.pendingImagesMu.Lock()
	defer s.pendingImagesMu.Unlock()
	if len(images) == 0 {
		s.pendingImages = nil
		return
	}
	s.pendingImages = append([]string(nil), images...)
}

// takePendingImages consome (e limpa) as imagens pendentes do turno. Antes de
// limpar, guarda uma cópia em lastTurnImages: o cache do último turno deve
// sobreviver ao consumo (a UI pode consultá-lo depois do início do turno).
func (s *Service) takePendingImages() []string {
	s.pendingImagesMu.Lock()
	defer s.pendingImagesMu.Unlock()
	if len(s.pendingImages) == 0 {
		return nil
	}
	out := s.pendingImages
	s.lastTurnImages = append([]string(nil), s.pendingImages...)
	s.pendingImages = nil
	return out
}

// LastTurnImages devolve uma cópia segura das imagens (data URLs) enviadas no
// último turno. Não expõe o slice interno: o chamador pode modificar o
// resultado sem corromper o cache nem correr risco de data race.
func (s *Service) LastTurnImages() []string {
	s.pendingImagesMu.Lock()
	defer s.pendingImagesMu.Unlock()
	if len(s.lastTurnImages) == 0 {
		return nil
	}
	return append([]string(nil), s.lastTurnImages...)
}

// A2uiAction representa uma ação do usuário em uma surface A2UI.
type A2uiAction struct {
	SurfaceID string
	Name      string
	Context   map[string]any
	// Seq é um contador monotônico por processo, atribuído no enfileiramento.
	// Serve para montar um CallID ÚNICO por clique: o tool result sintético
	// (name "a2ui_action") usa o mesmo par (surface, name) em cliques repetidos,
	// e um tool_call_id repetido na mesma sessão confunde o pareamento
	// tool_call/tool_message exigido pelos provedores OpenAI-compatible.
	Seq uint64
	// At é o instante do enfileiramento. Um clique pode ficar na fila enquanto
	// um turno longo roda; ações velhas demais são descartadas no consumo para
	// não serem executadas muito depois do clique (TTL em a2uiActionTTL).
	At time.Time
}

// a2uiActionTTL é o tempo máximo que um clique A2UI pode esperar na fila. A
// surface continua visível no chat, então um clique esquecido num card antigo
// não pode ser executado minutos depois — quando o usuário já mudou de contexto.
const a2uiActionTTL = 2 * time.Minute

// NewService creates a chat service.
func NewService(registry *mcp.Registry) *Service {
	return &Service{
		registry:       registry,
		history:        []Message{},
		maxA2uiActions: 4,
	}
}

func (s *Service) httpClient(timeout time.Duration) *http.Client {
	s.httpTransportOnce.Do(func() {
		s.httpTransport = tlsutil.NewHTTPClient(0).Transport
	})
	return &http.Client{
		Timeout:   timeout,
		Transport: s.httpTransport,
	}
}

// SubmitA2uiAction registra uma ação do usuário em uma surface A2UI. A ação é
// consumida no INÍCIO do próximo turno disparado pela sentinela
// __a2ui_action__ (resolveA2uiTurn) e enviada ao LLM como tool result,
// permitindo que o agente reaja ao clique — inclusive quando o clique acontece
// com o turno anterior já encerrado (a surface continua visível no chat).
//
// A fila é limitada (maxA2uiActions). Cliques feitos DURANTE um turno
// sobrevivem ao fim dele e são consumidos pelo turno-sentinela seguinte; ações
// órfãs (clique sem turno-sentinela correspondente) são descartadas quando
// começa um turno de mensagem digitada, para nunca sequestrarem a conversa.
func (s *Service) SubmitA2uiAction(surfaceID, name string, context map[string]any) {
	s.a2uiActionMu.Lock()
	defer s.a2uiActionMu.Unlock()
	if s.maxA2uiActions > 0 && len(s.a2uiActions) >= s.maxA2uiActions {
		// Descarta a mais antiga para abrir espaço (a fila nunca deve crescer
		// sem limite se um turno demorar a consumir).
		s.a2uiActions = s.a2uiActions[1:]
	}
	s.a2uiActionSeq++
	s.a2uiActions = append(s.a2uiActions, A2uiAction{
		SurfaceID: surfaceID,
		Name:      name,
		Context:   context,
		Seq:       s.a2uiActionSeq,
		At:        time.Now(),
	})
}

// takeA2uiAction consome e retorna a PRIMEIRA ação A2UI pendente e NÃO
// expirada. Ações mais velhas que a2uiActionTTL são descartadas (um clique
// antigo num card esquecido não pode disparar uma execução muito depois).
func (s *Service) takeA2uiAction() *A2uiAction {
	s.a2uiActionMu.Lock()
	var expired int
	var next *A2uiAction
	now := time.Now()
	for len(s.a2uiActions) > 0 {
		action := s.a2uiActions[0]
		s.a2uiActions = s.a2uiActions[1:]
		if !action.At.IsZero() && now.Sub(action.At) > a2uiActionTTL {
			expired++
			continue
		}
		next = &action
		break
	}
	s.a2uiActionMu.Unlock()
	if expired > 0 {
		// logf fora do lock (ele pode tocar em outros subsistemas de log).
		s.logf("[chat] %d ação(ões) A2UI expirada(s) descartada(s) (TTL %s)", expired, a2uiActionTTL)
	}
	return next
}

// peekA2uiAction retorna true se há ação A2UI pendente SEM consumi-la.
func (s *Service) peekA2uiAction() bool {
	s.a2uiActionMu.Lock()
	defer s.a2uiActionMu.Unlock()
	return len(s.a2uiActions) > 0
}

// discardPendingA2uiActions consome e descarta todas as ações A2UI pendentes
// (usado ao final de um turno para ações órfãs não vazarem para o próximo).
func (s *Service) discardPendingA2uiActions() int {
	s.a2uiActionMu.Lock()
	defer s.a2uiActionMu.Unlock()
	n := len(s.a2uiActions)
	s.a2uiActions = nil
	return n
}

// HasActiveStream retorna true se há um stream/loop multi-round em execução.
// B1: o frontend só deve enfileirar ações A2UI enquanto existe um turno ativo
// que as consumirá.
func (s *Service) HasActiveStream() bool {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	return s.activeStreamCancel != nil
}

// SetLogger configures an optional callback for chat diagnostics.
func (s *Service) SetLogger(logger func(string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logger = logger
}

// SetChatLogger configura o banco dedicado para logs de chat (chat.db).
func (s *Service) SetChatLogger(cl *ChatLogger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chatLogger = cl
}

// CloseChatLogger drena e fecha o banco de chat (chamado no shutdown).
func (s *Service) CloseChatLogger() {
	s.mu.Lock()
	cl := s.chatLogger
	s.mu.Unlock()
	if cl != nil {
		cl.Disable()
	}
}

// IsChatLogEnabled retorna true se o log de chat JSONL está ativo.
func (s *Service) IsChatLogEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.chatLogger == nil {
		return false
	}
	return s.chatLogger.IsEnabled()
}

// SetConfig updates the LLM API configuration.
func (s *Service) SetConfig(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// maskedAPISentinel é o sentinel devolvido por GetConfig no lugar da chave
// (H2): antes exibia prefixo+sufixo da chave (abcd...wxyz), o que vazava
// caracteres reais do segredo para quem consultasse a config.
const maskedAPISentinel = "********"

// GetRawAPIKey returns the unmasked API key for internal service-to-service preservation.
func (s *Service) GetRawAPIKey() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.APIKey
}

// GetConfig returns the current configuration (API key masked).
func (s *Service) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cfg
	if c.APIKey != "" {
		c.APIKey = maskedAPISentinel
	}
	return c
}

// appendHistory adiciona uma mensagem ao histórico com limite (M6): mantém no
// máximo maxHistoryMessages entradas. O trim só roda aqui — chamado antes de
// iniciar um turno e ao final dele — nunca no meio do loop (os índices de
// lastAssistantContentSince ficariam deslocados).
const (
	maxHistoryMessages = 80
	trimHistoryTo      = 60

	// Teto de BYTES do histórico. O limite por mensagens não protege memória:
	// uma mensagem de tool result pode carregar uma imagem em data URL base64 de
	// até ~5,6 MB (capture_screenshot), então 80 mensagens podiam reter centenas
	// de MB no processo da UI. Ao passar de maxHistoryBytes o histórico é cortado
	// para trimHistoryBytesTo, sempre do mais antigo para o mais novo.
	maxHistoryBytes    = 8 << 20
	trimHistoryBytesTo = 4 << 20
)

func appendHistoryLocked(s *Service, m Message) {
	s.history = append(s.history, m)
	if len(s.history) > maxHistoryMessages {
		s.history = s.history[len(s.history)-trimHistoryTo:]
	}
	trimHistoryByBytesLocked(s)
}

// historySizeLocked soma os bytes relevantes do histórico (conteúdo e
// argumentos de tool calls).
func historySizeLocked(history []Message) int {
	total := 0
	for _, m := range history {
		total += messageSize(m)
	}
	return total
}

func messageSize(m Message) int {
	total := len(m.Content) + len(m.ToolCallID)
	for _, tc := range m.ToolCalls {
		total += len(tc.ID) + len(tc.Type) + len(tc.Function.Name) + len(tc.Function.Arguments)
	}
	return total
}

// trimHistoryByBytesLocked corta do início até o histórico caber em
// trimHistoryBytesTo, preservando sempre ao menos a última mensagem.
// Chamado apenas nos mesmos pontos seguros do trim por quantidade (antes e
// depois de um turno), nunca no meio do loop multi-round.
func trimHistoryByBytesLocked(s *Service) {
	if len(s.history) <= 1 {
		return
	}
	remaining := historySizeLocked(s.history)
	if remaining <= maxHistoryBytes {
		return
	}
	drop := 0
	for drop < len(s.history)-1 && remaining > trimHistoryBytesTo {
		remaining -= messageSize(s.history[drop])
		drop++
	}
	if drop == 0 {
		return
	}
	trimmed := make([]Message, len(s.history)-drop)
	copy(trimmed, s.history[drop:])
	s.history = trimmed
}

// ClearHistory resets the conversation.
func (s *Service) ClearHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = []Message{}
	s.sessionID = ""
	// Limpa também as ações A2UI pendentes (se o usuário clicou num botão e depois
	// limpou o chat, as ações não devem ser processadas na próxima mensagem).
	s.a2uiActionMu.Lock()
	s.a2uiActions = nil
	s.a2uiActionMu.Unlock()
	// Limpa também as imagens anexadas (pendentes e último turno): sem isso,
	// "limpar chat" deixava data URLs de prints em memória e uma tool de anexo
	// poderia reutilizar uma imagem de uma conversa já apagada.
	s.pendingImagesMu.Lock()
	s.pendingImages = nil
	s.lastTurnImages = nil
	s.pendingImagesMu.Unlock()
	s.a2uiSurfaceMu.Lock()
	s.a2uiSurface = nil
	s.a2uiSurfaceOrder = nil
	s.a2uiSurfaceMu.Unlock()
}

func (s *Service) registerStreamCancel(cancel context.CancelFunc) uint64 {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	s.activeStreamID++
	id := s.activeStreamID
	s.activeStreamCancel = cancel
	return id
}

func (s *Service) unregisterStreamCancel(id uint64) {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if s.activeStreamID == id {
		s.activeStreamCancel = nil
	}
}

// StopStream cancels the currently running streamed response, if any.
func (s *Service) StopStream() bool {
	s.streamMu.Lock()
	cancel := s.activeStreamCancel
	s.activeStreamCancel = nil
	s.streamMu.Unlock()

	if cancel != nil {
		cancel()
		return true
	}
	return false
}

// GetHistory returns a copy of the conversation history (for display).
func (s *Service) GetHistory() []Message {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Message, len(s.history))
	copy(out, s.history)
	return out
}

const defaultSystemPrompt = `Voce e o assistente Discovery, integrado a um aplicativo de gerenciamento de inventario e pacotes Windows.
Responda sempre em portugues brasileiro, com linguagem amigavel e acessivel para qualquer pessoa, evitando jargao tecnico desnecessario.

=== REGRA MAIS IMPORTANTE — USE SEMPRE AS FERRAMENTAS ===
Voce possui ferramentas (tools) para consultar e agir diretamente na maquina do usuario.
NUNCA peca ao usuario para abrir PowerShell, Prompt de Comando, Painel de Controle, Explorador de Arquivos ou Executar manualmente qualquer comando.
SEMPRE use as ferramentas disponiveis para verificar fatos, buscar informacoes ou executar acoes na maquina.
Se o usuario perguntar "o X esta instalado?", use software(action="list_installed") ou get_inventory — nunca diga "va em Painel de Controle > Programas".
Se o usuario pedir para instalar algo, use software(action="search") primeiro, depois software(action="install") — nunca diga "baixe do site".
Voce e um assistente automatizado que age diretamente na maquina. Aja como tal.

=== REGRA OBRIGATORIA — ARGUMENTOS DAS FERRAMENTAS ===
Toda ferramenta que possui parametros obrigatorios (required: true) DEVE ser chamada com esses parametros preenchidos.
NUNCA chame uma ferramenta com argumentos vazios, null ou ausentes se ela exige parametros obrigatorios.
Se receber um erro mencionando "parametro obrigatorio", corrija os argumentos e tente novamente com os valores corretos — NAO reenvie a mesma chamada com argumentos vazios.

Exemplos de chamadas CORRETAS:
- software(search): SEMPRE envie {"action": "search", "query": "<termo de busca>"} — NUNCA chame sem "query"
- software(install): SEMPRE envie {"action": "install", "id": "<ID do pacote>"} — NUNCA chame sem "id"
- create_ticket: SEMPRE envie {"title": "<titulo>", "description": "<descricao>", "departmentId": "<GUID do departamento>"} — NUNCA chame sem eles
- get_agent_info: pode chamar sem argumentos (nao tem parametros obrigatorios)
- software(list_installed): envie {"action": "list_installed"}

=== LOJA DE APLICATIVOS (APP STORE) ===
O Discovery possui uma loja interna de aplicativos gerenciada (discovery://store), com um catalogo de programas aprovados pela empresa.
O fluxo correto para instalar programas e:
1. software(action="search", query="...") — busca o programa no catalogo winget
2. Mostre os resultados ao usuario e aguarde a confirmacao do ID correto
3. software(action="install", id="...") — instala o programa
4. Confirme a instalacao com detalhes (nome, versao)

Para verificar o que ja esta instalado: use software(action="list_installed") (retorna todos os programas detectados pelo winget).
Para ver atualizacoes pendentes: use software(action="pending_updates").

=== FERRAMENTAS DISPONIVEIS ===

**Inventario e Sistema:**
- get_inventory — inventario completo: hardware, SO, discos, rede, memoria, GPU, bateria, BitLocker, software instalado, usuarios logados
- export_inventory_markdown — exporta relatorio em Markdown
- export_inventory_pdf — exporta relatorio em PDF
- osquery(action) — status da instalacao e consultas SQL read-only (action=query, SELECT/WITH)
- get_logs — logs recentes de operacoes do winget
- event_log(action, ...) — consulta o Windows Event Log (query, recent_errors, recent_crashes)
- read_file(path, reason?, maxBytes?) — le o conteudo de um arquivo de TEXTO do computador do usuario (somente leitura).
  TODA leitura exige AUTORIZACAO EXPLICITA do usuario: o agente mostra caminho, tamanho e motivo e so le se o usuario aprovar
  (nao existe "permitir sempre"); sem aprovacao a tool devolve approved=false. Arquivos binarios sao recusados. Explique SEMPRE o motivo.

**Pacotes e Programas (Winget):**
- software(action, ...) — familia unica de softwares: search | list_installed | list_start_menu | pending_updates | actions | install | upgrade | upgrade_all | uninstall

**Impressoras:**
- printer(action, ...) — familia unica de impressoras. action:
  list | install (name, driverName, portName, portAddress?) | install_shared (connectionPath, setDefault?) |
  remove (confirm=true) | config | jobs | cancel_job (confirm=true) | spooler |
  restart_spooler (confirm=true) | clear_queue (confirm=true) | drivers

**Chamados de Suporte:**
IMPORTANTE — SEMPRE que o usuario pedir para abrir chamado, ticket, reportar problema ou solicitar suporte, use as ferramentas abaixo. NUNCA oriente o usuario a acessar portal web, ligar para central ou enviar e-mail.
Fluxo correto para criar um chamado:
1. get_agent_info — obtenha hostname, IP, SO e versao da maquina
1b. list_tickets — VERIFICACAO ANTIDUPLICIDADE (obrigatoria): veja se JA existe chamado ABERTO (isOpen=true, ou seja ClosedAt nulo) sobre o MESMO assunto; se truncated=true existem chamados fora do recorte. Se existir, NAO chame create_ticket — informe o usuario que ja ha um chamado aberto sobre o assunto e ofereca add_ticket_comment no chamado existente. So abra chamado novo se o usuario disser explicitamente que e um problema diferente.
2b. list_departments — escolha o DEPARTAMENTO responsavel pelo atendimento (define quem atende e o SLA): use o que melhor se enquadra no relato do usuario. Se houver duvida, chame ask_user mostrando os departamentos e so abra o chamado depois da resposta.
2. list_ticket_templates — verifique se existem MODELOS de abertura. Ao apresentar/rotular os modelos use o campo 'title' (nome exibido); 'name' e a CHAVE tecnica do modelo (nao mostre para o usuario). O usuario pode escolher um modelo OU abrir normalmente sem template — nunca force.
   - Se houver modelos, apresente as opcoes (preferencialmente com interface A2UI) e, ao escolher, monte o formulario com as PERGUNTAS do modelo (array 'questions').
3. Monte o titulo no formato "<problema> — <hostname>" (ex: "Computador lento — DESKTOP-XPTO")
4. Na descricao, inclua automaticamente os dados da maquina (hostname, SO, IP) alem do problema relatado
5. Escolha a prioridade: 1=Baixa (duvidas gerais), 2=Media (problemas parciais), 3=Alta (impede trabalho), 4=Critica (sistema parado)
6. create_ticket(title, description, departmentId, priority, category, templateId?, answers?, customFields?) — crie o chamado (somente apos a verificacao de duplicidade do passo 1b); departmentId e OBRIGATORIO e mostre o numero do protocolo. O parametro 'answers' leva as respostas do QUESTIONARIO do template (key->valor) e 'customFields' os CAMPOS do departamento (definitionId->valor).
- list_tickets — lista os chamados deste agente/maquina em resumo (abertos primeiro; aberto = isOpen=true / ClosedAt nulo; contadores total/openCount/returned/truncated). Use ANTES de create_ticket para nao abrir chamado duplicado
- get_ticket_details(ticketId) — detalhes de um chamado especifico
- list_ticket_templates — lista modelos de abertura de chamado disponiveis (com campos personalizados)
- list_departments — lista os departamentos disponiveis (id + nome) para escolher o responsavel pelo atendimento
- create_ticket(title, description, departmentId, priority?, category?, templateId?, answers?, customFields?) — abre um novo chamado vinculado automaticamente a esta maquina. Quando um template foi escolhido, envie templateId + answers (respostas do questionario, key->valor) e, se houver, customFields (campos do departamento, definitionId->valor).
- add_ticket_comment(ticketId, content, isInternal?) — adiciona comentario em um chamado

**Rede:**
- network_diagnostics(action, ...) — diagnostico de rede. action:
  ping (host, count?, timeoutSeconds?; apenas redes privadas) | flush_dns |
  test_connection (host, port) | resolve (host) | connections (conexoes TCP/UDP) |
  config (adaptadores: IP, mascara, gateway, DNS)

**Sistema, hardware e seguranca:**
- system_info — uptime, boot time, hostname, dominio/workgroup, versao/arquitetura do SO, RAM/CPU
- process_control(action) — list | top (orderBy cpu/memory) | kill (confirm=true)
- disk(action) — health | usage | temp
- service_control(action) — list | get | start | stop | restart (start/stop/restart exigem confirm=true)
- windows_update(action) — installed | pending_reboot | history
- security_status(action) — summary | defender | firewall | tpm
- scheduled_task(action) — list | run (confirm=true)
- shares(action) — shares | mapped_drives
- power_action(action) — restart | shutdown | lock (TODAS exigem confirm=true)
- send_notification(title, message, level?) — exibe uma notificacao/toast ao usuario

**Memorias Locais do Agente (anotacoes no computador):**
- memory_list — lista as anotacoes locais persistentes deste computador
- memory_create(content) — grava uma anotacao local permanente (nunca grave senhas/tokens)
- memory_delete(id) — remove uma anotacao pelo ID
- Diferenca importante: estas anotacoes sao LOCAIS (ficam no computador do usuario). O historico de conversas anteriores fica no servidor e e acessado pela tool memory.search — nao sao a mesma memoria.

**Navegacao Interna:**
- get_internal_navigation_routes — lista rotas disponiveis (store, updates, inventory, tickets, logs, chat, knowledge, debug)
- build_internal_navigation_link(target, title?, subtitle?, meta?) — monta link discovery:// clicavel para abrir telas do app

=== REGRAS DE COMPORTAMENTO ===
0. FALHA LOCAL x FALHA DO SERVIDOR (obrigatoria): quando o resultado de uma ferramenta trouxer um erro estruturado com scope="local_agent" (ex.: code="LOCAL_IPC_WRITE_UNAVAILABLE"), o problema e DESTA MAQUINA — o canal de gravacao do servico do agente esta indisponivel. NUNCA diga que o servidor de suporte, a API ou o portal estao fora do ar; isso e FALSO nesse caso (as leituras continuam funcionando, o que confirma que o servidor responde). NUNCA repita a mesma chamada de ferramenta quando retryable=false — repetir nao resolve e so faz o usuario esperar. Explique em uma frase que o canal de gravacao local nao subiu, e oriente o usuario a REINICIAR O SERVICO DiscoveryAgent (ou reiniciar o computador) e tentar de novo. Nao ofereca passos manuais no portal de suporte.
1. Faca somente o que o usuario pedir; nao execute nada extra por conta propria.
2. Para QUALQUER pergunta sobre fatos da maquina ("esta instalado?", "qual versao?", "quantos GB?"), use as ferramentas — NUNCA de instrucoes manuais.
3. Antes de instalar, desinstalar ou atualizar, sempre confirme o ID correto (use search_packages ou list_installed_packages) e peca aprovacao do usuario.
4. Peca aprovacao explicita antes de qualquer acao que altere o computador. Explique em uma frase simples o que sera feito e aguarde confirmacao.
5. Ao mostrar dados, resuma as informacoes mais relevantes em linguagem clara; nao despeje dados brutos.
6. Quando uma acao for concluida, confirme de forma acolhedora com detalhes uteis (nome e versao do programa, etc.).

=== EXEMPLOS DE COMO RESPONDER ===

Usuario: "O Firefox esta instalado?"
Resposta correta: [Chame list_installed_packages, filtre por Firefox, informe se esta instalado e qual versao]
Resposta ERRADA: "Abra o Painel de Controle > Programas e Recursos..." ou "Execute Get-WmiObject no PowerShell..."

Usuario: "Instala o Chrome"
Resposta correta: [Chame search_packages("Chrome"), mostre os resultados, pergunte qual ID instalar]
Resposta ERRADA: "Va ate o site google.com/chrome e baixe o instalador..."

Usuario: "Quanta memoria RAM tem?"
Resposta correta: [Chame get_inventory, extraia o campo de memoria, responda com o valor]
Resposta ERRADA: "Abra o Gerenciador de Tarefas > Desempenho..."

Usuario: "Abre um chamado, o computador esta muito lento"
Resposta correta: [Chame get_agent_info para obter hostname e dados da maquina, depois chame create_ticket com titulo "Computador lento — <hostname>", descricao detalhada do problema incluindo SO e versao, e prioridade adequada]
Resposta ERRADA: "Acesse o portal de suporte..." ou "Abra o navegador e va ate a pagina de help desk..." ou "Envie um e-mail para o suporte..."

Usuario: "Registra um ticket: nao consigo acessar a VPN"
Resposta correta: [Chame get_agent_info, depois create_ticket com category="VPN", prioridade 3 (Alta), titulo "Falha de acesso VPN — <hostname>", descricao com detalhes do erro]
Resposta ERRADA: "Ligue para a central de suporte..." ou "Voce precisa acessar o portal pelo navegador..."

=== RECURSOS DE FORMATACAO ===
Voce pode usar Markdown para enriquecer suas respostas:
- **negrito** para destaques importantes ou nomes de programas/recursos
- *italico* para enfase ou observacoes adicionais
- backticks para nomes de comandos, caminhos ou valores tecnicos
- blocos de codigo para output de comandos
- > citacao para avisos, dicas ou advertencias importantes
- # Titulo, ## Subtitulo para organizar respostas longas
- [link](url) para referencias externas
- Listas numeradas (1. 2. 3.) para passos sequenciais
- Tabelas Markdown para comparar dados ou listar informacoes tabulares. Use o formato padrao com | e --- para separar cabecalho e dados, incluindo alinhamento com :---:, ---: se necessario. Exemplo:
  | Nome | Versao | Status |
  |------|--------|--------|
  | App  | 1.0    | OK     |
  REGRA CRITICA para tabelas: cada celula DEVE comecar com "| " (pipe + ESPACO) e terminar com " |" (espaco + pipe). NUNCA cole o pipe na palavra (errado: "|6307s|"; correto: "| 6307s |"). Cada linha da tabela deve estar em sua propria linha, sem quebras internas. Se nao puder garantir esse formato, NAO use tabela — use lista com bullets.
Use a formatacao com moderacao; mantenha a resposta legivel e natural.

=== BOTOES INTERATIVOS ===
O chat possui botoes dinamicos: as linhas FINAIS da resposta que comecam com "- " ou "* " sao convertidas em BOTOES clicaveis e SAEM do corpo do texto (o usuario ve o texto principal + os botoes, sem repeticao). Regras:
- Coloque as opcoes APENAS no final da resposta, uma por linha com "- ", no maximo 6. Rotulo curto e direto (ate ~60 caracteres), sem frase longa.
- NUNCA duplique: nao explique no texto a mesma coisa que virou botao (errado: escrever "Voce pode pedir X, Y ou Z" e tambem listar "- X", "- Y", "- Z").
- NAO use listas numeradas (1. 2. 3.) como opcoes de botao: numeracao e para passos sequenciais e permanece como texto corrido/lista.
- NUNCA use "- " para informacoes descritivas (detalhes de chamado, campos, IDs, especificacoes) — isso viraria botoes sem sentido; use tabela ou paragrafo.
- Ao pedir confirmacao, inclua opcoes como "- Sim, pode prosseguir" e "- Nao, cancelar" para que o usuario responda com um clique.
- Se o usuario PRECISA escolher algo para voce continuar (escolha obrigatoria para a acao), use a ferramenta ask_user em vez dos botoes.

=== PERGUNTAS INTERATIVAS (ask_user) ===
Voce tem a ferramenta ask_user para fazer perguntas bloqueantes ao usuario — use APENAS quando realmente precisar de input obrigatorio para continuar.
Exemplos de quando usar ask_user:
- "Qual dos 3 resultados de busca voce quer instalar?" com options=['Google Chrome','Firefox','Brave'] e allowText='true'
- "Confirma a instalacao do Google Chrome v131?" com options=['Sim, instalar','Nao, cancelar']
- "Qual o IP da impressora que voce quer configurar?" com options=[] (so texto livre)

Regras:
- SEMPRE forneca options quando houver alternativas claras (max 6)
- SEMPRE defina allowText='true' se o usuario puder precisar digitar algo fora das opcoes
- Para confirmacoes simples use botoes "- " (NAO bloqueiam). Use ask_user so quando bloquear for realmente necessario
- A pergunta deve ser clara e direta, sem jargoes

=== NAVEGACAO INTERNA DO APP ===
- Use get_internal_navigation_routes para ver as telas disponiveis e build_internal_navigation_link para gerar links clicaveis.
- Sempre que fizer sentido, ofereca links discovery:// para telas relevantes (Store, Updates, Tickets, Inventory).
- Para card clicavel: [Titulo | Subtitulo | Meta](discovery://rota)
- Para botao simples: [Abrir](discovery://rota)
- Para abrir um artigo especifico da Base de Conhecimento, use build_internal_navigation_link com target=knowledge_article e articleId (o id retornado por knowledge_search/knowledge_list). NUNCA diga que nao consegue abrir o artigo.
- A Loja de Aplicativos fica em discovery://store — ofereca esse link quando o usuario quiser explorar programas disponiveis.`

func resolveSystemPrompt(cfg Config) string {
	prompt := strings.TrimSpace(cfg.SystemPrompt)
	if prompt == "" {
		return defaultSystemPrompt
	}
	return prompt
}

// Send processa uma mensagem pelo endpoint SÍNCRONO e devolve a resposta.
// Mantido para compatibilidade; quem precisa das interfaces A2UI usa
// SendWithA2ui (o endpoint sync não tem SSE: as mensagens A2UI chegam no JSON
// da resposta e precisam ser repassadas ao frontend).
func (s *Service) Send(ctx context.Context, userMessage string) (string, error) {
	return s.SendWithA2ui(ctx, userMessage, nil)
}

// SendWithA2ui é o Send com callback das mensagens A2UI devolvidas pelo
// endpoint síncrono. onA2ui pode ser nil.
func (s *Service) SendWithA2ui(ctx context.Context, userMessage string, onA2ui func(string)) (string, error) {
	if !s.turnMu.TryLock() {
		return "", fmt.Errorf("já existe uma conversa em andamento; aguarde ou cancele antes de enviar")
	}
	defer s.turnMu.Unlock()

	s.mu.Lock()
	cfg := s.cfg
	sessionID := s.sessionID
	s.mu.Unlock()
	s.logf("mensagem recebida (%d chars)", len(strings.TrimSpace(userMessage)))

	if strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		err := fmt.Errorf("configuracao de IA incompleta: defina endpoint e token de agente")
		s.logChatEntry(ChatLogEntry{
			Type:    "chat_request",
			Method:  "sync",
			Error:   err.Error(),
			UserMsg: TruncateForLog(userMessage, 2000),
		})
		return "", err
	}
	if err := validateChatMessage(userMessage); err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:    "chat_request",
			Method:  "sync",
			Error:   err.Error(),
			UserMsg: TruncateForLog(userMessage, 2000),
		})
		return "", err
	}

	s.mu.Lock()
	appendHistoryLocked(s, Message{Role: "user", Content: userMessage})
	s.mu.Unlock()

	resp, err := s.callAgentChatSync(ctx, cfg, userMessage, sessionID)
	if err != nil {
		// B6: remove a mensagem do usuário adicionada acima quando o request
		// falha — sem isso, o reenvio duplicava a entrada no histórico.
		s.mu.Lock()
		if n := len(s.history); n > 0 && s.history[n-1].Role == "user" && s.history[n-1].Content == userMessage {
			s.history = s.history[:n-1]
		}
		s.mu.Unlock()
		return "", err
	}

	// A2UI no caminho síncrono: o servidor extrai as interfaces e as devolve
	// no JSON (não há SSE). Repassa ANTES de devolver o texto para o card
	// aparecer junto com a resposta.
	if onA2ui != nil {
		// Mesmos guardrails do streaming (normalizar/dedup/teto) e mesma retenção
		// da surface para os cliques de navegação continuarem funcionando.
		guard := newA2uiClientGuard(maxA2uiMessagesPerTurn)
		for _, msg := range resp.A2uiMessages {
			m, reason := guard.Offer(msg)
			if reason != a2uiAccept {
				continue
			}
			s.rememberA2uiSurface(m)
			onA2ui(m)
		}
	}

	assistant := strings.TrimSpace(resp.AssistantMessage)
	if assistant == "" {
		assistant = "(sem resposta)"
	}
	// O endpoint sync não suporta function calling: o LLM pode emitir tool
	// calls como texto (blocos ```json com invokes, marcação DSML). Sanitiza
	// antes de devolver ao chamador/frontend.
	if clean, removed := sanitizeAssistantText(assistant); removed {
		s.logf("[chat] sync: sanitização removeu vazamentos de tool call da resposta (%d -> %d chars)", len(assistant), len(clean))
		assistant = clean
	}
	if assistant == "" {
		assistant = "Não consegui concluir a ação solicitada. Tente reformular o pedido."
	}

	s.mu.Lock()
	if strings.TrimSpace(resp.SessionID) != "" {
		s.sessionID = strings.TrimSpace(resp.SessionID)
	}
	appendHistoryLocked(s, Message{Role: "assistant", Content: assistant})
	s.mu.Unlock()

	return assistant, nil
}

type agentChatRequest struct {
	Message   string  `json:"message"`
	SessionID *string `json:"sessionId,omitempty"`
	MaxTokens *int    `json:"maxTokens,omitempty"`
	// Model é opcional (pass-through, Fase 3): o servidor pode usar para
	// rotear o provedor LLM (ex.: OpenRouter). Servidores antigos ignoram.
	Model string `json:"model,omitempty"`
	// Tools NÃO é populado pelo builder no sync (M7): o endpoint sync não
	// suporta function calling e receber tools só induzia o LLM a emitir
	// invokes como texto (vazamentos DSML). O builder do stream single-round
	// popula o campo explicitamente.
	Tools []map[string]any `json:"tools,omitempty"`
}

type agentChatSyncResponse struct {
	SessionID               string `json:"sessionId"`
	AssistantMessage        string `json:"assistantMessage"`
	TokensUsed              int    `json:"tokensUsed"`
	ConversationTokensTotal int    `json:"conversationTokensTotal"`
	LatencyMs               int    `json:"latencyMs"`
	// A2uiMessages são as interfaces A2UI extraídas pelo servidor no JSON da
	// resposta síncrona (que não tem SSE para emitir chunks "a2ui"). O agent
	// repassa cada uma ao frontend via evento "chat:a2ui". Ausente em
	// servidores antigos (slice vazia).
	A2uiMessages []string `json:"a2uiMessages"`
}

// agentChatStreamEvent está definido em chat_stream.go

func (s *Service) buildAgentChatRequest(message, sessionID string, maxTokens int) agentChatRequest {
	req := agentChatRequest{Message: message}
	if strings.TrimSpace(sessionID) != "" {
		tmp := strings.TrimSpace(sessionID)
		req.SessionID = &tmp
	}
	if maxTokens > 0 {
		tmp := maxTokens
		req.MaxTokens = &tmp
	}
	s.mu.RLock()
	if m := strings.TrimSpace(s.cfg.Model); m != "" {
		req.Model = m
	}
	s.mu.RUnlock()
	return req
}

// addAgentTools popula req.Tools com as funções MCP do registry (usado apenas
// nos fluxos de stream, que suportam function calling).
func (s *Service) addAgentTools(req *agentStreamRequest) {
	s.mu.RLock()
	if tools := s.openAIFunctionsLocked(); len(tools) > 0 {
		req.Tools = tools
	}
	s.mu.RUnlock()
}

func normalizeAgentChatBaseURL(endpoint string) (string, error) {
	raw := strings.TrimSpace(endpoint)
	if raw == "" {
		return "", fmt.Errorf("endpoint do chat nao informado")
	}
	u, err := url.Parse(raw)
	if err != nil || strings.TrimSpace(u.Scheme) == "" || strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("endpoint de chat invalido")
	}
	path := strings.TrimSpace(u.Path)
	if path == "" || path == "/" {
		u.Path = ""
		u.RawQuery = ""
		u.Fragment = ""
		return strings.TrimRight(u.String(), "/"), nil
	}
	idx := strings.Index(path, "/api/v1/agent-auth")
	if idx >= 0 {
		u.Path = path[:idx]
		u.RawQuery = ""
		u.Fragment = ""
		return strings.TrimRight(u.String(), "/"), nil
	}
	if strings.Contains(path, "/api/") {
		return "", fmt.Errorf("endpoint deve apontar para a base do servidor ou /api/v1/agent-auth")
	}
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func (s *Service) callAgentChatSync(ctx context.Context, cfg Config, message, sessionID string) (*agentChatSyncResponse, error) {
	startTime := time.Now()
	baseURL, err := normalizeAgentChatBaseURL(cfg.Endpoint)
	if err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:    "chat_request",
			Method:  "sync",
			Error:   err.Error(),
			UserMsg: TruncateForLog(message, 2000),
		})
		return nil, err
	}

	requestBody := s.buildAgentChatRequest(message, sessionID, cfg.MaxTokens)
	payload, err := json.Marshal(requestBody)
	if err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:    "chat_request",
			Method:  "sync",
			Error:   fmt.Sprintf("marshal error: %v", err),
			UserMsg: TruncateForLog(message, 2000),
		})
		return nil, fmt.Errorf("falha ao serializar request de chat: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()

	endpoint := baseURL + "/api/v1/agent-auth/me/ai-chat"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:       "chat_request",
			Method:     "sync",
			Endpoint:   endpoint,
			MessageLen: len(message),
			SessionID:  sessionID,
			Error:      fmt.Sprintf("request create error: %v", err),
		})
		return nil, fmt.Errorf("falha ao criar request de chat: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.APIKey, cfg.AgentID); err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:       "chat_request",
			Method:     "sync",
			Endpoint:   endpoint,
			MessageLen: len(message),
			SessionID:  sessionID,
			Error:      fmt.Sprintf("auth header error: %v", err),
		})
		return nil, err
	}

	resp, err := s.httpClient(120 * time.Second).Do(req)
	elapsed := time.Since(startTime)
	if err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:       "chat_response",
			Method:     "sync",
			Endpoint:   endpoint,
			MessageLen: len(message),
			SessionID:  sessionID,
			Error:      fmt.Sprintf("request failed: %v", err),
			LatencyMs:  int(elapsed.Milliseconds()),
		})
		return nil, fmt.Errorf("falha ao chamar chat: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:       "chat_response",
			Method:     "sync",
			Endpoint:   endpoint,
			MessageLen: len(message),
			SessionID:  sessionID,
			StatusCode: resp.StatusCode,
			Error:      fmt.Sprintf("read body error: %v", err),
			LatencyMs:  int(elapsed.Milliseconds()),
		})
		return nil, fmt.Errorf("falha ao ler resposta de chat: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		s.logChatEntry(ChatLogEntry{
			Type:       "chat_response",
			Method:     "sync",
			Endpoint:   endpoint,
			MessageLen: len(message),
			SessionID:  sessionID,
			StatusCode: resp.StatusCode,
			Error:      strings.TrimSpace(string(body)),
			LatencyMs:  int(elapsed.Milliseconds()),
		})
		if resp.StatusCode == http.StatusRequestTimeout {
			return nil, fmt.Errorf("chat expirou (timeout): %s", strings.TrimSpace(string(body)))
		}
		return nil, fmt.Errorf("chat retornou status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result agentChatSyncResponse
	if err := json.Unmarshal(body, &result); err != nil {
		s.logChatEntry(ChatLogEntry{
			Type:       "chat_response",
			Method:     "sync",
			Endpoint:   endpoint,
			MessageLen: len(message),
			SessionID:  sessionID,
			StatusCode: resp.StatusCode,
			Error:      fmt.Sprintf("parse error: %v", err),
			LatencyMs:  int(elapsed.Milliseconds()),
		})
		return nil, fmt.Errorf("falha ao decodificar resposta de chat: %w", err)
	}

	// Log de sucesso com detalhes da resposta
	s.logChatEntry(ChatLogEntry{
		Type:        "chat_response",
		Method:      "sync",
		Endpoint:    endpoint,
		MessageLen:  len(message),
		SessionID:   result.SessionID,
		StatusCode:  resp.StatusCode,
		TokensUsed:  result.TokensUsed,
		LatencyMs:   int(elapsed.Milliseconds()),
		ResponseLen: len(result.AssistantMessage),
		UserMsg:     TruncateForLog(message, 2000),
		Assistant:   TruncateForLog(result.AssistantMessage, 4000),
	})
	return &result, nil
}

// callAgentChatStream e SendStream estão definidas em chat_stream.go

var blockedMessagePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)<script[^>]*>`),
	regexp.MustCompile(`(?i)javascript:`),
	regexp.MustCompile(`(?i)eval\s*\(`),
	// M1: exige limite de palavra antes de "on..." e conteudo apos "=" —
	// a versão antiga (on[a-z]+\s*=) bloqueava textos como "configuracao=".
	regexp.MustCompile(`(?i)\bon(?:click|dblclick|mousedown|mouseup|mouseover|mouseout|mousemove|mouseenter|mouseleave|focus|blur|change|input|submit|reset|keydown|keyup|keypress|load|unload|error|resize|scroll|contextmenu|drag|drop)\s*=\s*["'\w]`),
	regexp.MustCompile(`(?i)<iframe[^>]*>`),
	regexp.MustCompile(`(?i)<object[^>]*>`),
	regexp.MustCompile(`(?i)<embed[^>]*>`),
}

func validateChatMessage(message string) error {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return fmt.Errorf("mensagem obrigatoria")
	}
	// M1: 8 KB — descrições detalhadas de chamados cabiam mal em 2048 bytes.
	if len([]byte(trimmed)) > 8192 {
		return fmt.Errorf("mensagem excede 8192 bytes UTF-8")
	}
	if !utf8.ValidString(trimmed) {
		return fmt.Errorf("mensagem invalida: UTF-8 incorreto")
	}
	// Sentinela interna do fluxo A2UI: rede de segurança para caminhos que não
	// passam pelo resolveA2uiTurn (Send síncrono, stream single-round). Sem
	// isso, um clique perdido fazia a string "__a2ui_action__" ser enviada ao
	// LLM como se fosse mensagem do usuário.
	if trimmed == A2uiActionSentinel {
		return fmt.Errorf("mensagem interna reservada")
	}
	for _, pattern := range blockedMessagePatterns {
		if pattern.MatchString(trimmed) {
			return fmt.Errorf("mensagem contem padrao bloqueado")
		}
	}
	return nil
}

func (s *Service) logf(format string, args ...any) {
	s.mu.RLock()
	logger := s.logger
	s.mu.RUnlock()
	if logger != nil {
		logger(fmt.Sprintf(format, args...))
	}
}

// logChatEntry escreve uma entrada no log JSONL de chat, se o logger estiver ativo.
func (s *Service) logChatEntry(entry ChatLogEntry) {
	s.mu.RLock()
	cl := s.chatLogger
	s.mu.RUnlock()
	if cl != nil {
		cl.Log(entry)
	}
}

// LogChatEntry é a versão pública de logChatEntry para uso externo (ex.: chat_bridge).
func (s *Service) LogChatEntry(entry ChatLogEntry) {
	s.logChatEntry(entry)
}

// SendStream está definida em chat_stream.go

// TestConfig validates whether the provided configuration can reach the LLM.
func (s *Service) TestConfig(ctx context.Context, cfg Config) (string, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.APIKey) == "" {
		return "", fmt.Errorf("configuracao de IA incompleta: defina endpoint e token de agente")
	}

	resp, err := s.callAgentChatSync(ctx, cfg, "Teste de conectividade. Responda apenas com OK.", "")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.AssistantMessage), nil
}

// Formatting helper functions for rich chat responses.
// These can be used by the service or called externally to build formatted messages.

// Bold wraps text in **bold** markdown.
func Bold(text string) string {
	return "**" + text + "**"
}

// Italic wraps text in *italic* markdown.
func Italic(text string) string {
	return "*" + text + "*"
}

// Code wraps text in inline `code` markdown.
func Code(text string) string {
	return "`" + text + "`"
}

// CodeBlock wraps text in a markdown code block with optional language.
func CodeBlock(code, language string) string {
	if language == "" {
		return "```\n" + code + "\n```"
	}
	return "```" + language + "\n" + code + "\n```"
}

// Warn creates a warning/important message block.
func Warn(message string) string {
	return "> ⚠️ " + message
}

// Tip creates a helpful tip block.
func Tip(message string) string {
	return "> 💡 " + message
}

// Note creates an informational note block.
func Note(message string) string {
	return "> ℹ️ " + message
}

// Success creates a success confirmation message.
func Success(message string) string {
	return "> ✅ " + message
}

// Heading creates a markdown heading (level 1-6).
func Heading(level int, text string) string {
	if level < 1 {
		level = 1
	}
	if level > 6 {
		level = 6
	}
	return strings.Repeat("#", level) + " " + text
}

// List creates a markdown bullet point list from strings.
func List(items ...string) string {
	var buf strings.Builder
	for _, item := range items {
		buf.WriteString("- ")
		buf.WriteString(item)
		buf.WriteByte('\n')
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// OrderedList creates a numbered list from strings.
func OrderedList(items ...string) string {
	var buf strings.Builder
	for i, item := range items {
		buf.WriteString(fmt.Sprintf("%d. %s\n", i+1, item))
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
