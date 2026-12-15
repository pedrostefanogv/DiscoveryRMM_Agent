package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type AppApprovalScopeType string

const (
	ApprovalScopeGlobal AppApprovalScopeType = "Global"
	ApprovalScopeClient AppApprovalScopeType = "Client"
	ApprovalScopeSite   AppApprovalScopeType = "Site"
	ApprovalScopeAgent  AppApprovalScopeType = "Agent"
)

type AppInstallationType string

const (
	InstallationWinget             AppInstallationType = "Winget"
	InstallationChocolatey         AppInstallationType = "Chocolatey"
	InstallationPSAppDeployToolkit AppInstallationType = "PSAppDeployToolkit"
	InstallationCustom             AppInstallationType = "Custom"
)

type AutomationTaskActionType string

const (
	ActionInstallPackage         AutomationTaskActionType = "InstallPackage"
	ActionUpdatePackage          AutomationTaskActionType = "UpdatePackage"
	ActionRemovePackage          AutomationTaskActionType = "RemovePackage"
	ActionUpdateOrInstallPackage AutomationTaskActionType = "UpdateOrInstallPackage"
	ActionRunScript              AutomationTaskActionType = "RunScript"
	ActionCustomCommand          AutomationTaskActionType = "CustomCommand"
)

type AutomationScriptType string

const (
	ScriptPowerShell AutomationScriptType = "PowerShell"
	ScriptShell      AutomationScriptType = "Shell"
	ScriptPython     AutomationScriptType = "Python"
	ScriptBatch      AutomationScriptType = "Batch"
	ScriptCustom     AutomationScriptType = "Custom"
)

type AutomationExecutionSourceType string

const (
	ExecutionSourceRunNow      AutomationExecutionSourceType = "RunNow"
	ExecutionSourceScheduled   AutomationExecutionSourceType = "Scheduled"
	ExecutionSourceForceSync   AutomationExecutionSourceType = "ForceSync"
	ExecutionSourceAgentManual AutomationExecutionSourceType = "AgentManual"
)

type AutomationExecutionStatus string

const (
	ExecutionStatusDispatched   AutomationExecutionStatus = "Dispatched"
	ExecutionStatusAcknowledged AutomationExecutionStatus = "Acknowledged"
	ExecutionStatusCompleted    AutomationExecutionStatus = "Completed"
	ExecutionStatusFailed       AutomationExecutionStatus = "Failed"
	// ExecutionStatusDeferred: a execucao foi adiada pelo usuario (prompt
	// Welcome/toast) e uma nova tentativa ja foi agendada. Estado TERMINAL da
	// linha — sem ele o ramo de adiamento retornava deixando a execucao
	// eternamente "Dispatched", e a task nunca mais era disparada.
	ExecutionStatusDeferred AutomationExecutionStatus = "Deferred"
)

type AutomationScriptChangeType string

const (
	ScriptChangeCreated     AutomationScriptChangeType = "Created"
	ScriptChangeUpdated     AutomationScriptChangeType = "Updated"
	ScriptChangeDeleted     AutomationScriptChangeType = "Deleted"
	ScriptChangeConsumed    AutomationScriptChangeType = "Consumed"
	ScriptChangeActivated   AutomationScriptChangeType = "Activated"
	ScriptChangeDeactivated AutomationScriptChangeType = "Deactivated"
)

type AutomationTaskChangeType string

const (
	TaskChangeCreated     AutomationTaskChangeType = "Created"
	TaskChangeUpdated     AutomationTaskChangeType = "Updated"
	TaskChangeDeleted     AutomationTaskChangeType = "Deleted"
	TaskChangeActivated   AutomationTaskChangeType = "Activated"
	TaskChangeDeactivated AutomationTaskChangeType = "Deactivated"
	TaskChangeSynced      AutomationTaskChangeType = "Synced"
)

type PolicySyncRequest struct {
	KnownPolicyFingerprint *string `json:"KnownPolicyFingerprint,omitempty"`
	IncludeScriptContent   *bool   `json:"IncludeScriptContent,omitempty"`
}

type PolicySyncResponse struct {
	UpToDate          bool             `json:"UpToDate"`
	PolicyFingerprint string           `json:"PolicyFingerprint"`
	GeneratedAt       string           `json:"GeneratedAt"`
	TaskCount         int              `json:"TaskCount"`
	Tasks             []AutomationTask `json:"Tasks"`
	// PreloadPackages vem do policy-sync (server) e pede pré-carga P2P dos
	// instaladores das tasks ativas, sem instalar. Antes era ignorado pelo
	// agent (campo ausente no struct), então a pré-carga só acontecia via
	// comando p2ppreload.
	PreloadPackages []PreloadPackage `json:"PreloadPackages"`
}

// PreloadPackage é um item de PreloadPackages do policy-sync.
type PreloadPackage struct {
	PackageID        string                   `json:"PackageId"`
	ActionType       AutomationTaskActionType `json:"ActionType"`
	InstallationType AppInstallationType      `json:"InstallationType,omitempty"`
	Version          string                   `json:"Version,omitempty"`
}

type AutomationTask struct {
	CommandID        string                   `json:"CommandId,omitempty"`
	TaskID           string                   `json:"TaskId"`
	Name             string                   `json:"Name"`
	Description      string                   `json:"Description,omitempty"`
	ActionType       AutomationTaskActionType `json:"ActionType"`
	InstallationType AppInstallationType      `json:"InstallationType,omitempty"`
	PackageID        string                   `json:"PackageId,omitempty"`
	ScriptID         string                   `json:"ScriptId,omitempty"`
	CommandPayload   string                   `json:"CommandPayload,omitempty"`
	ScopeType        AppApprovalScopeType     `json:"ScopeType"`
	// RequiresApproval: notifica o usuario (prompt Welcome do PSADT) antes de
	// executar. NAO bloqueia a execucao — nao e aprovacao.
	RequiresApproval bool `json:"RequiresApproval"`
	// AllowDefer: usuario pode adiar (botao Adiar do Welcome). Nil (server
	// antigo sem o campo) equivale a true, preservando o comportamento anterior.
	AllowDefer *bool `json:"AllowDefer,omitempty"`
	// CloseProcesses: processos fechados antes de executar (CloseProcesses).
	CloseProcesses []string `json:"CloseProcesses,omitempty"`
	// PromptTimeoutSeconds: tempo para a acao padrao de continuar quando o
	// usuario nao responde. 0 = default (60s).
	PromptTimeoutSeconds int `json:"PromptTimeoutSeconds,omitempty"`
	// NotificationMode: "Silent" | "Prompt" | "Toast". Vazio (policy anterior a
	// esta feature) faz o agent cair no comportamento legado: RequiresApproval =
	// Prompt, caso contrario Toast.
	NotificationMode string `json:"NotificationMode,omitempty"`
	// CollectorFieldDefinitionId: quando preenchido, a tarefa e coletora e o
	// agent grava a ultima linha da saida neste campo customizado de agente.
	CollectorFieldDefinitionID string `json:"CollectorFieldDefinitionId,omitempty"`
	// WriteOutputToNote: grava a saida da execucao como uma nota no agent.
	WriteOutputToNote bool `json:"WriteOutputToNote,omitempty"`
	// TaskRespectMaintenanceWindow: opt-in por task — quando true, o executor
	// SÓ executa a acao de pacote DENTRO da janela de manutencao efetiva do
	// agent (cfg.MaintenanceWindow.Effective(), fuso IANA). Fora da janela a
	// execucao vira NoOp "deferred_to_window" (sucesso, nao conta como falha
	// e nao ativa o circuit breaker). Ausente/false = comportamento atual,
	// garantindo que tasks antigas (policy sem o campo) nao mudem.
	TaskRespectMaintenanceWindow bool `json:"TaskRespectMaintenanceWindow,omitempty"`
	// ExecutionOrder: ordem de execucao da task na policy (0–99). O agent roda
	// da menor para a maior; empate desempata pela LastUpdatedAt mais antiga.
	ExecutionOrder int `json:"ExecutionOrder,omitempty"`
	// ToastTiming: "Before" (antes de executar) | "After" (apos a conclusao).
	// Vazio equivale a "After". So se aplica a NotificationMode = Toast.
	ToastTiming           string            `json:"ToastTiming,omitempty"`
	TriggerImmediate      bool              `json:"TriggerImmediate"`
	TriggerRecurring      bool              `json:"TriggerRecurring"`
	TriggerOnUserLogin    bool              `json:"TriggerOnUserLogin"`
	TriggerOnAgentCheckIn bool              `json:"TriggerOnAgentCheckIn"`
	ScheduleCron          string            `json:"ScheduleCron,omitempty"`
	IncludeTags           []string          `json:"IncludeTags"`
	ExcludeTags           []string          `json:"ExcludeTags"`
	LastUpdatedAt         string            `json:"LastUpdatedAt"`
	Script                *AutomationScript `json:"Script,omitempty"`
}

type AutomationScript struct {
	ScriptID          string               `json:"ScriptId"`
	Name              string               `json:"Name"`
	Version           string               `json:"Version"`
	Summary           string               `json:"Summary"`
	ScriptType        AutomationScriptType `json:"ScriptType"`
	LastUpdatedAt     string               `json:"LastUpdatedAt"`
	ContentHashSHA256 string               `json:"ContentHashSha256"`
	Content           string               `json:"Content,omitempty"`
	Parameters        map[string]any       `json:"Parameters,omitempty"`
	LogOutputToAgent  bool                 `json:"LogOutputToAgent,omitempty"`
}

type RuntimeConfig struct {
	BaseURL string
	Token   string
	AgentID string
}

type PersistedPolicy struct {
	Policy               PolicySyncResponse `json:"policy"`
	SavedAt              string             `json:"savedAt"`
	IncludeScriptContent bool               `json:"includeScriptContent"`
}

type State struct {
	Available            bool
	Connected            bool
	LoadedFromCache      bool
	UpToDate             bool
	IncludeScriptContent bool
	PolicyFingerprint    string
	GeneratedAt          string
	LastSyncAt           string
	LastAttemptAt        string
	LastError            string
	CorrelationID        string
	TaskCount            int
	Tasks                []AutomationTask
	PendingCallbacks     int
	RecentExecutions     []ExecutionRecord
}

type CallbackType string

const (
	CallbackTypeAck    CallbackType = "ack"
	CallbackTypeResult CallbackType = "result"
	// CallbackTypeSensorSamples: lote de amostras de SENSORES. Reusa a outbox
	// durável da automação (automation_callback_queue): mesmo retry/backoff,
	// sem tabela nova. O command_id da fila carrega o id do lote (runId).
	CallbackTypeSensorSamples CallbackType = "sensor-samples"
)

type TriggerType string

const (
	TriggerTypeImmediate    TriggerType = "Immediate"
	TriggerTypeRecurring    TriggerType = "Recurring"
	TriggerTypeUserLogin    TriggerType = "UserLogin"
	TriggerTypeAgentCheckIn TriggerType = "AgentCheckIn"
	TriggerTypeManual       TriggerType = "Manual"
)

type ExecutionRecord struct {
	ExecutionID      string                        `json:"executionId"`
	CommandID        string                        `json:"commandId,omitempty"`
	TaskID           string                        `json:"taskId,omitempty"`
	TaskName         string                        `json:"taskName,omitempty"`
	ActionType       AutomationTaskActionType      `json:"actionType,omitempty"`
	InstallationType AppInstallationType           `json:"installationType,omitempty"`
	SourceType       AutomationExecutionSourceType `json:"sourceType,omitempty"`
	TriggerType      TriggerType                   `json:"triggerType,omitempty"`
	Status           AutomationExecutionStatus     `json:"status"`
	Success          bool                          `json:"success"`
	ExitCode         int                           `json:"exitCode"`
	ExitCodeSet      bool                          `json:"exitCodeSet"`
	ErrorMessage     string                        `json:"errorMessage,omitempty"`
	Output           string                        `json:"output,omitempty"`
	PackageID        string                        `json:"packageId,omitempty"`
	ScriptID         string                        `json:"scriptId,omitempty"`
	CorrelationID    string                        `json:"correlationId,omitempty"`
	StartedAt        string                        `json:"startedAt,omitempty"`
	FinishedAt       string                        `json:"finishedAt,omitempty"`
	MetadataJSON     string                        `json:"metadataJson,omitempty"`
}

type AckRequest struct {
	TaskID       string                        `json:"TaskId,omitempty"`
	ScriptID     string                        `json:"ScriptId,omitempty"`
	SourceType   AutomationExecutionSourceType `json:"SourceType,omitempty"`
	MetadataJSON string                        `json:"MetadataJson,omitempty"`
}

type ResultRequest struct {
	TaskID       string                        `json:"TaskId,omitempty"`
	ScriptID     string                        `json:"ScriptId,omitempty"`
	SourceType   AutomationExecutionSourceType `json:"SourceType,omitempty"`
	Success      bool                          `json:"Success"`
	ExitCode     *int                          `json:"ExitCode,omitempty"`
	ErrorMessage string                        `json:"ErrorMessage,omitempty"`
	MetadataJSON string                        `json:"MetadataJson,omitempty"`
}

type ExecutionResult struct {
	Success      bool
	ExitCode     int
	ExitCodeSet  bool
	Output       string
	ErrorMessage string
	MetadataJSON string
	// NoOp marca execução que NÃO alterou nada no host: o decisor de pacote
	// pulou a operação (já instalado / já atualizado / ausente) ou o script
	// declarou "nada a fazer" via MDZ_SKIP. Nesse caso o resultado não deve
	// gerar toast de conclusão — só ruído a cada ciclo.
	NoOp bool
	// NoOpReason explica o skip (ex.: "pacote X ja instalado"; motivo do
	// MDZ_SKIP). Vai para log e relatório do servidor.
	NoOpReason string
}

// PSADTPolicy representa a policy efetiva usada em runtime no executor PSADT.
// Os campos podem vir vazios; o executor aplica defaults seguros.
type PSADTPolicy struct {
	RequiredVersion         string
	ExecutionTimeoutSeconds int
	SuccessExitCodes        []int
	RebootExitCodes         []int
	IgnoreExitCodes         []int
	FallbackPolicy          string
	TimeoutAction           string
	UnknownExitCodePolicy   string
}

// Modos de notificacao ao usuario da automation task.
const (
	NotificationModeSilent = "Silent"
	NotificationModePrompt = "Prompt"
	// NotificationModeToast: toast informativo desenhado pela interface do agent.
	NotificationModeToast = "Toast"
	// NotificationModeNativeToast: toast nativo do sistema (Action Center),
	// enviado pelo proprio app pelo mesmo caminho do Chat IA.
	NotificationModeNativeToast = "NativeToast"
)

// Superficie do toast informativo, carregada no metadata da notificacao.
// "native" faz o App enviar a notificacao nativa do sistema; ausente/"agent"
// mantem o toast desenhado pela interface do agent.
const (
	NotificationSurfaceMetadataKey = "notificationSurface"
	NotificationSurfaceAgent       = "agent"
	NotificationSurfaceNative      = "native"
)

// Momentos do toast informativo (NotificationMode = Toast | NativeToast).
const (
	ToastTimingBefore = "Before"
	ToastTimingAfter  = "After"
)

type AutomationNotificationRequest struct {
	NotificationID string
	IdempotencyKey string
	Title          string
	Message        string
	Mode           string
	Severity       string
	EventType      string
	Layout         string
	TimeoutSeconds int
	Metadata       map[string]any
}

type AutomationNotificationResponse struct {
	Accepted    bool
	Result      string
	AgentAction string
	Message     string
}

type PackageManager interface {
	Install(ctx context.Context, id string) (string, error)
	Uninstall(ctx context.Context, id string) (string, error)
	Upgrade(ctx context.Context, id string) (string, error)
	UpgradeAll(ctx context.Context) (string, error)
	ListInstalled(ctx context.Context) (string, error)
	ListUpgradable(ctx context.Context) (string, error)
}

// PackagePreparer é opcional: o PackageManager pode pré-carregar (prefetch) o
// instalador do pacote antes do prompt de confirmação, sem executá-lo.
type PackagePreparer interface {
	Prepare(ctx context.Context, packageID string) error
}

// --- Custom Fields ---

// FieldScopeType classifica o escopo de um custom field (Server, Client, Site, Agent).
type FieldScopeType int

const (
	FieldScopeServer FieldScopeType = 0
	FieldScopeClient FieldScopeType = 1
	FieldScopeSite   FieldScopeType = 2
	FieldScopeAgent  FieldScopeType = 3
)

// UnmarshalJSON aceita o escopo tanto como número (contrato canônico consumido
// pelo agent) quanto como string ("Agent"), formato que a API já devolveu por
// causa do JsonStringEnumConverter global. Sem isto, a resposta inteira era
// descartada como "lista vazia".
func (s *FieldScopeType) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = FieldScopeServer
		return nil
	}

	if trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(data, &name); err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "server":
			*s = FieldScopeServer
		case "client":
			*s = FieldScopeClient
		case "site":
			*s = FieldScopeSite
		case "agent":
			*s = FieldScopeAgent
		default:
			return fmt.Errorf("scopeType desconhecido: %q", name)
		}
		return nil
	}

	var numeric int
	if err := json.Unmarshal(data, &numeric); err != nil {
		return err
	}
	*s = FieldScopeType(numeric)
	return nil
}

// normalizeRuntimeValueJSON aceita valueJson como JSON bruto (canônico) ou como
// string JSON duplamente codificada (formato antigo da API) e devolve o JSON bruto.
func normalizeRuntimeValueJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}

	var asString string
	if err := json.Unmarshal(raw, &asString); err != nil {
		return raw // já é JSON não-string (número, booleano, objeto...)
	}

	trimmed := strings.TrimSpace(asString)
	// Só desembrulha quando o conteúdo é claramente JSON estrutural (string/objeto/
	// array). "42" ou "true" como valor legítimo de texto NÃO pode virar número/bool.
	if trimmed != "" && (trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	return raw
}

// RuntimeCustomField representa um custom field retornado pelo endpoint de runtime.
// ValueJson é armazenado como json.RawMessage para suportar qualquer tipo JSON.
type RuntimeCustomField struct {
	DefinitionID string          `json:"definitionId"`
	Name         string          `json:"name"`
	Label        string          `json:"label"`
	ScopeType    FieldScopeType  `json:"scopeType"`
	ValueJson    json.RawMessage `json:"valueJson"`
	IsSecret     bool            `json:"isSecret"`
}

// CollectedValueRequest é o payload para POST /api/v1/agent-auth/me/custom-fields/collected.
type CollectedValueRequest struct {
	DefinitionID *string         `json:"definitionId,omitempty"`
	Name         *string         `json:"name,omitempty"`
	Value        json.RawMessage `json:"value"`
	TaskID       *string         `json:"taskId,omitempty"`
	ScriptID     *string         `json:"scriptId,omitempty"`
}

// CollectedValueResponse é a resposta do endpoint collected.
type CollectedValueResponse struct {
	DefinitionID string          `json:"definitionId"`
	Name         string          `json:"name"`
	Label        string          `json:"label"`
	ScopeType    FieldScopeType  `json:"scopeType"`
	EntityID     string          `json:"entityId"`
	ValueJson    json.RawMessage `json:"valueJson"`
	UpdatedAt    string          `json:"updatedAt"`
	IsSecret     bool            `json:"isSecret"`
}

// CustomFieldWriteErrorCode classifica erros de negócio do endpoint collected (HTTP 400).
type CustomFieldWriteErrorCode int

const (
	WriteErrorUnknown          CustomFieldWriteErrorCode = 0
	WriteErrorNotAllowed       CustomFieldWriteErrorCode = 1 // AllowAgentWrite=false
	WriteErrorContextDenied    CustomFieldWriteErrorCode = 2 // contexto de execução não autorizado
	WriteErrorNotFound         CustomFieldWriteErrorCode = 3 // definição não encontrada
	WriteErrorInactive         CustomFieldWriteErrorCode = 4 // definição inativa
	WriteErrorScopeRestriction CustomFieldWriteErrorCode = 5 // escopo != Agent
)

// ErrCustomFieldWrite é um erro de negócio não-retentável retornado pelo servidor (HTTP 400).
type ErrCustomFieldWrite struct {
	Code    CustomFieldWriteErrorCode
	Message string
}

func (e *ErrCustomFieldWrite) Error() string { return e.Message }

// ExecutionCustomFieldCtx contém o contexto de custom fields de uma execução.
// Criado ao início de cada execução e destruído ao fim. Nunca persiste cross-run.
type ExecutionCustomFieldCtx struct {
	// Fields é o mapa name → valor decodificado, sem campos isSecret=true ou valores null.
	Fields    map[string]any
	rawByName map[string]RuntimeCustomField
	rawByID   map[string]RuntimeCustomField
}
