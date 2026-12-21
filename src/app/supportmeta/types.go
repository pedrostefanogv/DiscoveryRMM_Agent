package supportmeta

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// AgentInfo holds key identifiers resolved from the server for the connected agent.
type AgentInfo struct {
	AgentID  string `json:"agentId"`
	ClientID string `json:"clientId"`
	SiteID   string `json:"siteId"`
	Hostname string `json:"hostname"`
	Name     string `json:"displayName"`
}

// ChatConfig is the frontend-facing AI configuration.
type ChatConfig struct {
	Endpoint     string `json:"endpoint"`
	APIKey       string `json:"apiKey"`
	Model        string `json:"model"`
	SystemPrompt string `json:"systemPrompt"`
	MaxTokens    int    `json:"maxTokens"`
}

// ChatMessage is a single message for the frontend.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// APIWorkflowState is the workflow state embedded in a ticket response.
type APIWorkflowState struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Color        string `json:"color"`
	IsInitial    bool   `json:"isInitial"`
	IsFinal      bool   `json:"isFinal"`
	DisplayOrder int    `json:"displayOrder"`
}

func (w *APIWorkflowState) UnmarshalJSON(data []byte) error {
	type alias APIWorkflowState
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	var out alias
	out.ID = ExtractStr(raw, "id")
	out.Name = ExtractStr(raw, "name")
	out.Color = ExtractStr(raw, "color")
	out.IsInitial = toBool(raw["isInitial"], raw["initial"])
	out.IsFinal = toBool(raw["isFinal"], raw["final"], raw["isTerminal"])
	out.DisplayOrder = toInt(raw["displayOrder"], raw["order"], raw["sortOrder"], raw["position"])
	*w = APIWorkflowState(out)
	return nil
}

// TicketPriority normalizes priority values from API responses.
type TicketPriority int

func (p *TicketPriority) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		// Sem prioridade explícita o backend usa Medium; manter 0 faria a UI
		// exibir "N/A" (priorityLabels[0] inexistente).
		*p = TicketPriority(2)
		return nil
	}

	var n int
	if err := json.Unmarshal(data, &n); err == nil {
		*p = TicketPriority(normalizePriority(n))
		return nil
	}

	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*p = TicketPriority(priorityLabelToInt(s))
		return nil
	}

	return fmt.Errorf("prioridade inválida")
}

// APITicket is the ticket representation returned by the remote API.
type APITicket struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Priority    TicketPriority `json:"priority"`
	Category    *string        `json:"category,omitempty"`
	AgentID     *string        `json:"agentId,omitempty"`
	ClientID    string         `json:"clientId"`
	SiteID      *string        `json:"siteId,omitempty"`
	// DepartmentID é o departamento do chamado; a IA usa em get_department_fields.
	DepartmentID  *string           `json:"departmentId,omitempty"`
	CreatedAt     string            `json:"createdAt"`
	UpdatedAt     string            `json:"updatedAt,omitempty"`
	ClosedAt      *string           `json:"closedAt,omitempty"`
	WorkflowState *APIWorkflowState `json:"workflowState,omitempty"`
	// WorkflowStateID é o id do estado atual. A API do agent devolve a entidade
	// crua (sem o objeto workflowState), então a UI resolve nome/cor/isFinal pelo
	// endpoint me/tickets/workflow-states usando este id.
	WorkflowStateID string  `json:"workflowStateId,omitempty"`
	Rating          *int    `json:"rating,omitempty"`
	RatedAt         *string `json:"ratedAt,omitempty"`
	RatedBy         *string `json:"ratedBy,omitempty"`
	// RatingFeedback é o comentário textual da avaliação (CSAT).
	RatingFeedback *string `json:"ratingFeedback,omitempty"`
	// Template usado na abertura (nome preservado no histórico).
	TemplateID   *string `json:"templateId,omitempty"`
	TemplateName *string `json:"templateName,omitempty"`
	// Snapshot markdown (somente leitura) do formulário/template enviado na abertura.
	SubmissionSnapshotMarkdown *string `json:"submissionSnapshotMarkdown,omitempty"`
	// Origem do chamado e método de autenticação do solicitante (SSO/AD/machine).
	OriginKind          string `json:"originKind,omitempty"`
	RequesterAuthMethod string `json:"requesterAuthMethod,omitempty"`
}

// CallAuth transporta, EXCLUSIVAMENTE em memória para uma chamada de suporte,
// o accessToken efêmero e o clientUserId do usuário final autenticado.
type CallAuth struct {
	ClientUserAccessToken string `json:"-"`
	ClientUserID          string `json:"-"`
}

// TicketComment is a comment on a ticket.
type TicketComment struct {
	ID         string `json:"id"`
	Author     string `json:"author"`
	Content    string `json:"content"`
	IsInternal bool   `json:"isInternal"`
	CreatedAt  string `json:"createdAt"`
	// Soft delete: comentário excluído no console continua legível e marcado.
	DeletedAt *string `json:"deletedAt,omitempty"`
	DeletedBy string  `json:"deletedBy,omitempty"`
	// Anexos do nível CONVERSA (pequenos, com miniatura). O repositório do
	// chamado é outra família (TicketAttachment).
	Attachments []TicketCommentAttachment `json:"attachments,omitempty"`
}

// TicketAttachment é um anexo do chamado na lista CONSOLIDADA (repositório do
// chamado + conversa). Origin: "repository" | "comment".
type TicketAttachment struct {
	ID             string `json:"id"`
	FileName       string `json:"fileName"`
	ContentType    string `json:"contentType"`
	SizeBytes      int64  `json:"sizeBytes"`
	UploadedBy     string `json:"uploadedBy,omitempty"`
	CreatedAt      string `json:"createdAt"`
	Origin         string `json:"origin"`
	CommentID      string `json:"commentId,omitempty"`
	CommentAuthor  string `json:"commentAuthor,omitempty"`
	CommentDeleted bool   `json:"commentDeleted,omitempty"`
}

// TicketCommentAttachment é um anexo ligado ao COMENTÁRIO (conversa).
type TicketCommentAttachment struct {
	ID          string `json:"id"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
	SizeBytes   int64  `json:"sizeBytes"`
	UploadedBy  string `json:"uploadedBy,omitempty"`
	CreatedAt   string `json:"createdAt"`
}

// TicketOptionDepartment is a department option for the agent ticket form.
type TicketOptionDepartment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TicketOptionProfile is a workflow profile option for the agent ticket form.
type TicketOptionProfile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	DepartmentID string `json:"departmentId"`
}

// TicketOptions carries the department/profile pickers for the agent ticket form.
type TicketOptions struct {
	Departments      []TicketOptionDepartment `json:"departments"`
	WorkflowProfiles []TicketOptionProfile    `json:"workflowProfiles"`
}

// TicketFormFieldOption é uma opção de um campo de seleção do formulário de
// abertura de chamado. O servidor é a fonte da verdade: o agent renderiza
// exatamente as opções recebidas.
type TicketFormFieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// TicketFormField descreve um campo do formulário de abertura de chamado do
// agent. O agent NÃO tem lista fixa de campos/opções: ele só mostra o que o
// servidor devolver (chave, rótulo, tipo, obrigatoriedade, visibilidade, valor
// padrão e opções).
type TicketFormField struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	// Visible é ponteiro de propósito: campo novo do servidor que não mandar
	// "visible" (nil) continua visível. Com bool puro o zero value (false)
	// esconderia o campo silenciosamente.
	Visible      *bool                   `json:"visible"`
	DefaultValue string                  `json:"defaultValue,omitempty"`
	Options      []TicketFormFieldOption `json:"options"`
}

// IsVisible informa se o campo deve ser renderizado. Ausência de "visible" é
// tratada como visível (mesma regra do NormalizeTicketFormSchema).
func (f TicketFormField) IsVisible() bool {
	return f.Visible == nil || *f.Visible
}

// TicketFormSchema é o schema do formulário de abertura de chamado de um
// departamento. As opções variam por departamento (modelos ativos e histórico
// do próprio departamento), por isso o agent só busca o schema depois que o
// departamento é escolhido.
type TicketFormSchema struct {
	DepartmentID string            `json:"departmentId"`
	Fields       []TicketFormField `json:"fields"`
}

// NormalizeTicketFormSchema garante slices não nulas e resolve a visibilidade
// padrão: o binding expõe [] ao frontend em vez de null e um campo sem
// "visible" explícito sai como visível (nunca escondido por zero value).
func NormalizeTicketFormSchema(schema TicketFormSchema) TicketFormSchema {
	if schema.Fields == nil {
		schema.Fields = []TicketFormField{}
	}
	for i := range schema.Fields {
		if schema.Fields[i].Options == nil {
			schema.Fields[i].Options = []TicketFormFieldOption{}
		}
		if schema.Fields[i].Visible == nil {
			visible := true
			schema.Fields[i].Visible = &visible
		}
	}
	return schema
}

// CreateTicketInput is the frontend-facing request to create a ticket.
type CreateTicketInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Priority    int    `json:"priority"`
	Category    string `json:"category"`
	// Opcionais: quando preenchidos, o chamado nasce departamento/perfil e o
	// servidor calcula o SLA. Sem eles, o perfil padrão do departamento não se aplica.
	DepartmentID      string `json:"departmentId,omitempty"`
	WorkflowProfileID string `json:"workflowProfileId,omitempty"`
	// Template opcional + valores dos campos personalizados (definitionId→valor)
	// + respostas do mini questionário do template (key→valor).
	TemplateID      string         `json:"templateId,omitempty"`
	CustomFields    map[string]any `json:"customFieldValues,omitempty"`
	TemplateAnswers map[string]any `json:"templateAnswers,omitempty"`
}

// TicketTemplateField descreve um campo personalizado de um template de chamado.
type TicketTemplateField struct {
	DefinitionID    string   `json:"definitionId"`
	Name            string   `json:"name"`
	Label           string   `json:"label"`
	DataType        string   `json:"dataType"`
	IsRequired      bool     `json:"isRequired"`
	Options         []string `json:"options"`
	ValidationRegex string   `json:"validationRegex"`
	InputMask       string   `json:"inputMask"`
}

// TicketTemplateQuestion é uma pergunta do mini questionário de um template.
type TicketTemplateQuestion struct {
	Key             string   `json:"key"`
	Label           string   `json:"label"`
	DataType        string   `json:"dataType"`
	IsRequired      bool     `json:"isRequired"`
	Options         []string `json:"options"`
	ValidationRegex string   `json:"validationRegex"`
	InputMask       string   `json:"inputMask"`
	HelpText        string   `json:"helpText"`
	// Limites usados na validação do cliente (o servidor também valida).
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	MinValue  *float64 `json:"minValue,omitempty"`
	MaxValue  *float64 `json:"maxValue,omitempty"`
}

// TicketTemplateOption é um template de abertura de chamado disponível ao agente.
type TicketTemplateOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Priority     string `json:"priority"`
	Category     string `json:"category"`
	DepartmentID string `json:"departmentId"`
	// CustomFieldDefaultsJSON é o JSON (texto) de defaults dos campos do
	// departamento (definitionId -> valor) para pré-preencher o formulário.
	CustomFieldDefaultsJSON string                   `json:"customFieldDefaultsJson,omitempty"`
	Questions               []TicketTemplateQuestion `json:"questions"`
	Fields                  []TicketTemplateField    `json:"fields"`
}

// TicketDepartmentField descreve um campo personalizado público de um
// departamento (formulário de abertura). Vale para todo chamado do
// departamento, com ou sem template.
type TicketDepartmentField struct {
	DefinitionID    string   `json:"definitionId"`
	Name            string   `json:"name"`
	Label           string   `json:"label"`
	Description     string   `json:"description,omitempty"`
	DataType        string   `json:"dataType"`
	IsRequired      bool     `json:"isRequired"`
	Options         []string `json:"options"`
	ValidationRegex string   `json:"validationRegex,omitempty"`
	InputMask       string   `json:"inputMask,omitempty"`
	MinLength       *int     `json:"minLength,omitempty"`
	MaxLength       *int     `json:"maxLength,omitempty"`
	MinValue        *float64 `json:"minValue,omitempty"`
	MaxValue        *float64 `json:"maxValue,omitempty"`
}

// TicketFieldValue é um campo personalizado do departamento com o valor gravado
// no chamado (detalhe do agent, somente leitura).
type TicketFieldValue struct {
	DefinitionID string  `json:"definitionId"`
	Label        string  `json:"label"`
	DataType     string  `json:"dataType"`
	IsRequired   bool    `json:"isRequired"`
	ValueJSON    *string `json:"valueJson,omitempty"`
}

// TicketAnswer é uma resposta do mini questionário do template de um chamado
// (detalhe do agent, somente leitura).
type TicketAnswer struct {
	ID            string `json:"id"`
	QuestionKey   string `json:"questionKey"`
	QuestionLabel string `json:"questionLabel"`
	ValueText     string `json:"valueText,omitempty"`
	CreatedAt     string `json:"createdAt"`
}

// CloseTicketInput is the frontend-facing request to close a ticket.
type CloseTicketInput struct {
	Rating          *int   `json:"rating,omitempty"`
	Comment         string `json:"comment,omitempty"`
	WorkflowStateID string `json:"workflowStateId,omitempty"`
}

// KnowledgeArticle represents a knowledge base article for support guidance.
type KnowledgeArticle struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Category    string   `json:"category"`
	Summary     string   `json:"summary"`
	Content     string   `json:"content"`
	Tags        []string `json:"tags"`
	Author      string   `json:"author"`
	Scope       string   `json:"scope"`
	PublishedAt string   `json:"publishedAt"`
	Difficulty  string   `json:"difficulty"`
	ReadTimeMin int      `json:"readTimeMin"`
	UpdatedAt   string   `json:"updatedAt"`
	// Estado de publicação e versão (AgentKnowledgeArticleDto).
	// Hoje o endpoint do agent só entrega Published, mas o campo permite à UI
	// distinguir conteúdo atualizado (v{n}) quando outros status forem expostos.
	Status        string `json:"status"`
	VersionNumber int    `json:"currentVersionNumber"`
	// Hierarquia de páginas (estilo Notion)
	ParentID  string `json:"parentId"`
	SortOrder int    `json:"sortOrder"`
	IsPage    bool   `json:"isPage"`
}

// KnowledgePage represents a sub-page inside a knowledge article (Notion-style).
// Pages can be nested up to 3 levels via ParentPageID. Children holds the nested tree.
type KnowledgePage struct {
	ID           string          `json:"id"`
	ArticleID    string          `json:"articleId"`
	ParentPageID string          `json:"parentPageId"`
	Title        string          `json:"title"`
	Content      string          `json:"content"`
	SortOrder    int             `json:"sortOrder"`
	ChildCount   int             `json:"childCount"`
	Children     []KnowledgePage `json:"children"`
}

type AgentInfoCache struct {
	mu     sync.RWMutex
	info   AgentInfo
	loaded bool
}

func (c *AgentInfoCache) Get() (AgentInfo, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.info, c.loaded
}

func (c *AgentInfoCache) Set(info AgentInfo) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.info = info
	c.loaded = true
}

func (c *AgentInfoCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loaded = false
}

func toInt(values ...any) int {
	for _, v := range values {
		switch n := v.(type) {
		case float64:
			return int(n)
		case float32:
			return int(n)
		case int:
			return n
		case int64:
			return int(n)
		case json.Number:
			if i, err := n.Int64(); err == nil {
				return int(i)
			}
		case string:
			s := strings.TrimSpace(n)
			if s == "" {
				continue
			}
			var parsed int
			if _, err := fmt.Sscanf(s, "%d", &parsed); err == nil {
				return parsed
			}
		}
	}
	return 0
}

func toBool(values ...any) bool {
	for _, v := range values {
		switch b := v.(type) {
		case bool:
			return b
		case string:
			s := strings.ToLower(strings.TrimSpace(b))
			if s == "true" || s == "1" || s == "yes" || s == "sim" {
				return true
			}
			if s == "false" || s == "0" || s == "no" || s == "nao" || s == "não" {
				return false
			}
		case float64:
			return b != 0
		case int:
			return b != 0
		}
	}
	return false
}

// ExtractStr lê uma chave string de um mapa JSON, retornando "" para
// ausência/nulo (evita o "<nil>" de fmt.Sprint).
func ExtractStr(raw map[string]any, key string) string {
	v, ok := raw[key]
	if !ok || v == nil {
		return ""
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "<nil>" {
		return ""
	}
	return s
}

func normalizePriority(v int) int {
	if v < 1 || v > 4 {
		return 2
	}
	return v
}

func priorityLabelToInt(label string) int {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "1", "low", "baixa":
		return 1
	case "3", "high", "alta":
		return 3
	case "4", "critical", "critica", "crítica":
		return 4
	case "2", "medium", "media", "média":
		fallthrough
	default:
		return 2
	}
}
