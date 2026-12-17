// Package agentconfig encapsula os tipos e a lógica pura de configuração
// do agente (parsing, merge hierárquico e normalização), separados do App.
package agentconfig

import (
	"strings"
	"time"

	"discovery/app/core/selfupdate"
)

// AgentPSADTConfig defines PSAppDeployToolkit integration settings from the API.
type AgentPSADTConfig struct {
	Enabled                 *bool  `json:"enabled"`
	RequiredVersion         string `json:"requiredVersion"`
	AutoInstallModule       *bool  `json:"autoInstallModule"`
	InstallSource           string `json:"installSource"`
	ExecutionTimeoutSeconds *int   `json:"executionTimeoutSeconds"`
	FallbackPolicy          string `json:"fallbackPolicy"`
	InstallOnStartup        *bool  `json:"installOnStartup"`
	InstallOnDemand         *bool  `json:"installOnDemand"`
	SuccessExitCodes        []int  `json:"successExitCodes"`
	RebootExitCodes         []int  `json:"rebootExitCodes"`
	IgnoreExitCodes         []int  `json:"ignoreExitCodes"`
	TimeoutAction           string `json:"timeoutAction"`
	UnknownExitCodePolicy   string `json:"unknownExitCodePolicy"`
}

// NotificationBackend valores aceitos para o backend de notificações.
const (
	// NotificationBackendNative usa as janelas nativas do agente (notifyui):
	// cartão Win32 + toast do Windows Runtime. Não exige o módulo PSADT.
	NotificationBackendNative = "native"
	// NotificationBackendPSADT usa os cmdlets do PSAppDeployToolkit (legado).
	NotificationBackendPSADT = "psadt"
)

// AgentNotificationsConfig define o backend das notificações visuais do agente.
type AgentNotificationsConfig struct {
	// Backend: "native" (default, não exige módulo) | "psadt" (legado).
	// Na transição, falha do backend nativo cai no PSADT (quando habilitado).
	Backend string `json:"backend"`
}

// NormalizeNotificationBackend resolve o backend configurado. Valor vazio ou
// desconhecido = "native" (default da substituição do PSADT).
func NormalizeNotificationBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "psadt", "psappdeploytoolkit", "psadt_backend":
		return NotificationBackendPSADT
	default:
		return NotificationBackendNative
	}
}

// AgentBrandingConfig defines global white-label branding settings from the API.
type AgentBrandingConfig struct {
	ApplicationName       string `json:"applicationName"`
	LogoURL               string `json:"logoUrl"`
	LogoLightURL          string `json:"logoLightUrl"`
	LogoDarkURL           string `json:"logoDarkUrl"`
	FaviconURL            string `json:"faviconUrl"`
	PrimaryColor          string `json:"primaryColor"`
	SecondaryColor        string `json:"secondaryColor"`
	SidebarColor          string `json:"sidebarColor"`
	HeaderColor           string `json:"headerColor"`
	CompanyName           string `json:"companyName"`
	CompanyWebsite        string `json:"companyWebsite"`
	SupportEmail          string `json:"supportEmail"`
	LoginSubtitle         string `json:"loginSubtitle"`
	LoginFooterText       string `json:"loginFooterText"`
	ShowLoginFeatureCards bool   `json:"showLoginFeatureCards"`
}

// DefaultAgentBrandingConfig returns canonical defaults for AgentBrandingConfig.
func DefaultAgentBrandingConfig() AgentBrandingConfig {
	return AgentBrandingConfig{
		ApplicationName:       "Discovery",
		PrimaryColor:          "#6366f1",
		SecondaryColor:        "#ec4899",
		ShowLoginFeatureCards: true,
	}
}

// NotificationThemeConfig defines base colors used by notification UI.
type NotificationThemeConfig struct {
	Surface string `json:"surface"`
	Text    string `json:"text"`
	Accent  string `json:"accent"`
	Success string `json:"success"`
	Warning string `json:"warning"`
	Danger  string `json:"danger"`
}

// AgentNotificationBrandingConfig defines tenant-level notification branding.
type AgentNotificationBrandingConfig struct {
	CompanyName string                  `json:"companyName"`
	LogoURL     string                  `json:"logoUrl"`
	BannerURL   string                  `json:"bannerUrl"`
	Theme       NotificationThemeConfig `json:"theme"`
}

// AgentNotificationStyleOverride defines per-event visual customizations.
type AgentNotificationStyleOverride struct {
	Layout     string `json:"layout"`
	Background string `json:"background"`
	Text       string `json:"text"`
}

// AgentNotificationAction defines actions available in an interactive notification.
type AgentNotificationAction struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	ActionType string `json:"actionType"`
}

// AgentNotificationPolicy defines behavior and style for a notification event type.
type AgentNotificationPolicy struct {
	EventType      string                         `json:"eventType"`
	Mode           string                         `json:"mode"`
	Severity       string                         `json:"severity"`
	TimeoutSeconds *int                           `json:"timeoutSeconds"`
	StyleOverride  AgentNotificationStyleOverride `json:"styleOverride"`
	Actions        []AgentNotificationAction      `json:"actions"`
}

// AgentRolloutConfig defines kill switches and phased rollout gates.
type AgentRolloutConfig struct {
	EnableNotifications           *bool    `json:"enableNotifications"`
	EnableRequireConfirmation     *bool    `json:"enableRequireConfirmation"`
	EnablePSADTBootstrap          *bool    `json:"enablePsadtBootstrap"`
	EnableConsolidationEngine     *bool    `json:"enableConsolidationEngine"`
	CommandResultOfflineMode      string   `json:"commandResultOfflineMode"`
	P2PTelemetryOfflineMode       string   `json:"p2pTelemetryOfflineMode"`
	AllowedNotificationEventTypes []string `json:"allowedNotificationEventTypes"`
	BlockedNotificationEventTypes []string `json:"blockedNotificationEventTypes"`
}

// AgentConsolidationPolicy defines the window mode for a specific data type.
type AgentConsolidationPolicy struct {
	DataType   string `json:"dataType"`
	WindowMode string `json:"windowMode"`
}

// MaintenanceWindowConfig define a janela de manutenção (herdável
// server→client→site). Campos em pointer seguem o padrão existente: nil =
// herda/usa default.
type MaintenanceWindowConfig struct {
	// Enabled é o kill switch: nil/false = janela desligada (comportamento atual).
	Enabled *bool `json:"enabled"`
	// DaysOfWeek: 1=domingo..7=sábado; vazio = todos os dias.
	DaysOfWeek []int `json:"daysOfWeek"`
	// StartUTC é o início da janela em UTC ("HH:mm"). Mantido como espelho
	// calculado pela UI e como caminho LEGADO (usado quando TimeZone/StartTime
	// ausentes ou inválidos).
	StartUTC string `json:"startUtc"`
	// StartTime é o início da janela em hora LOCAL da TimeZone ("HH:mm").
	StartTime string `json:"startTime"`
	// TimeZone é o ID IANA da zona em que a janela é avaliada
	// (ex.: "America/Sao_Paulo"). nil/vazio = UTC (comportamento legado).
	TimeZone *string `json:"timeZone"`
	// DurationMinutes: duração em minutos; nil = 60.
	DurationMinutes *int `json:"durationMinutes"`
	// RebootGraceSeconds: aviso ao usuário antes do reboot coordenado;
	// nil = 60; 0 = sem aviso (reboot imediato como hoje).
	RebootGraceSeconds *int `json:"rebootGraceSeconds"`
}

// MCPToolPolicyConfig define a allowlist de tools MCP por tenant.
type MCPToolPolicyConfig struct {
	// Mode: "all" (default, compat) | "allowlist".
	Mode *string `json:"mode"`
	// Allow: nomes de tools permitidas quando mode=allowlist.
	Allow []string `json:"allow"`
}

// AgentConsolidationConfig groups feature flags and policies for send windows.
type AgentConsolidationConfig struct {
	Enabled  *bool                      `json:"enabled"`
	Policies []AgentConsolidationPolicy `json:"policies"`
}

// AgentConfiguration defines the configuration schema returned by /api/v1/agent-auth/me/configuration.
// It is used to control what features should be enabled on the agent.
type AgentConfiguration struct {
	RecoveryEnabled                   *bool  `json:"recoveryEnabled"`
	DiscoveryEnabled                  *bool  `json:"discoveryEnabled"`
	P2PFilesEnabled                   *bool  `json:"p2pFilesEnabled"`
	TpmRecoveryEnabled                *bool  `json:"tpmRecoveryEnabled"`
	SupportEnabled                    *bool  `json:"supportEnabled"`
	NatsServerHost                    string `json:"natsServerHost"`
	NatsServerHostInternal            string `json:"natsServerHostInternal"`
	NatsUseWssExternal                *bool  `json:"natsUseWssExternal"`
	EnforceTlsHashValidation          *bool  `json:"enforceTlsHashValidation"`
	HandshakeEnabled                  *bool  `json:"handshakeEnabled"`
	ApiTlsCertHash                    string `json:"apiTlsCertHash"`
	NatsTlsCertHash                   string `json:"natsTlsCertHash"`
	ChatAIEnabled                     *bool  `json:"chatAIEnabled"`
	KnowledgeBaseEnabled              *bool  `json:"knowledgeBaseEnabled"`
	ZeroTouchEnabled                  *bool  `json:"zeroTouchEnabled"`
	CloudBootstrapEnabled             *bool  `json:"cloudBootstrapEnabled"`
	P2PMdnsEnabled                    *bool  `json:"p2pMdnsEnabled"`
	P2PMtlsMode                       string `json:"p2pMtlsMode"`
	AppStoreEnabled                   *bool  `json:"appStoreEnabled"`
	AutomationP2PWingetInstallEnabled *bool  `json:"automationP2pWingetInstallEnabled"`
	// UpdatesTabEnabled é o kill switch da aba "Atualizações" do painel do
	// agente (apps pendentes via winget/choco). Herdável server→client→site;
	// ausente em todos os níveis = true (habilitada). O servidor SEMPRE envia o
	// valor resolvido — o default existe só para payload antigo/incompleto.
	UpdatesTabEnabled             *bool                           `json:"updatesTabEnabled"`
	FilesTabEnabled               *bool                           `json:"filesTabEnabled"`
	MaintenanceEnabled            bool                            `json:"maintenanceEnabled"`
	MaintenanceReason             string                          `json:"maintenanceReason"`
	MaintenanceUntilUtc           *time.Time                      `json:"maintenanceUntilUtc"`
	MaintenanceBannerEnabled      *bool                           `json:"maintenanceBannerEnabled"`
	MaintenanceBannerMessage      string                          `json:"maintenanceBannerMessage"`
	AgentHomeTab                  string                          `json:"agentHomeTab"`
	InventoryIntervalHours        *int                            `json:"inventoryIntervalHours"`
	AgentHeartbeatIntervalSeconds *int                            `json:"agentHeartbeatIntervalSeconds"`
	SiteID                        string                          `json:"siteId"`
	ClientID                      string                          `json:"clientId"`
	ResolvedAt                    string                          `json:"resolvedAt"`
	AgentUpdate                   selfupdate.Policy               `json:"agentUpdate"`
	PSADT                         AgentPSADTConfig                `json:"psadt"`
	Notifications                 AgentNotificationsConfig        `json:"notifications"`
	BrandingSettings              AgentBrandingConfig             `json:"brandingSettings"`
	NotificationBranding          AgentNotificationBrandingConfig `json:"notificationBranding"`
	NotificationPolicies          []AgentNotificationPolicy       `json:"notificationPolicies"`
	Consolidation                 AgentConsolidationConfig        `json:"consolidation"`
	Rollout                       AgentRolloutConfig              `json:"rollout"`
	// StartupThrottleEnabled enables CPU-aware throttling during agent startup.
	// When nil (default), auto-detection is used (throttled on <=4 cores).
	// When explicitly false, the agent runs at full speed during startup.
	StartupThrottleEnabled *bool `json:"startupThrottleEnabled"`
	// StartupMaxCPUPercent defines the CPU usage threshold (0-100) above which
	// the agent will throttle osquery queries during startup. Default 50.
	StartupMaxCPUPercent *int `json:"startupMaxCPUPercent"`
	// WindowsUpdateEnabled é o kill switch do gerenciador de patches (WUA).
	// nil = habilitado (o servidor envia o valor resolvido).
	WindowsUpdateEnabled *bool `json:"windowsUpdateEnabled"`
	// WindowsUpdateThirdPartyEnabled espelha a origem "third_party" da política
	// de patches (Site > Client > Global no servidor): false = o agente NÃO
	// coleta nem reporta apps de terceiros (choco/winget) no inventário —
	// pendências ficam fora do upload. O servidor SEMPRE envia o valor
	// resolvido; nil = servidor antigo (mantém a coleta, compat).
	WindowsUpdateThirdPartyEnabled *bool `json:"windowsUpdateThirdPartyEnabled"`
	// WindowsUpdateScanIntervalMinutes controla a cadência do scan WUA.
	// nil = default (360 min, mínimo 60).
	WindowsUpdateScanIntervalMinutes *int `json:"windowsUpdateScanIntervalMinutes"`
	// WindowsUpdateStateIntervalMinutes controla a sonda BARATA de estado
	// (registro/log/serviço, sem WUA) que dispara o scan quando a assinatura
	// muda. nil = default (5 min, mínimo 30s — abaixo de 1 min é arredondado).
	WindowsUpdateStateIntervalMinutes *int `json:"windowsUpdateStateIntervalMinutes"`
	// DeferDownloadsOnMeteredNetwork adia downloads automáticos/em segundo plano
	// quando o Windows estiver em uma rede limitada (metered). nil = true (ativo por padrão).
	DeferDownloadsOnMeteredNetwork *bool `json:"deferDownloadsOnMeteredNetwork"`
	// MaintenanceWindow: janela de manutenção (nil = desligada).
	MaintenanceWindow *MaintenanceWindowConfig `json:"maintenanceWindow"`
	// MCPToolPolicy: allowlist de tools MCP por tenant (nil = mode "all").
	MCPToolPolicy *MCPToolPolicyConfig `json:"mcpToolPolicy"`
}

// ServerConfiguration representa a configuração global do servidor (API v1).
type ServerConfiguration struct {
	ID               string `json:"id"`
	RecoveryEnabled  bool   `json:"recoveryEnabled"`
	DiscoveryEnabled bool   `json:"discoveryEnabled"`
	P2PFilesEnabled  bool   `json:"p2PFilesEnabled"`
	// Ponteiro para o DTO hierarquico: ausencia do campo (payload antigo) precisa
	// ser distinguivel de false, porque false APAGA o cofre no TPM.
	TpmRecoveryEnabled                *bool  `json:"tpmRecoveryEnabled"`
	CloudBootstrapEnabled             bool   `json:"cloudBootstrapEnabled"`
	P2PMdnsEnabled                    *bool  `json:"p2pMdnsEnabled"`
	P2PMtlsMode                       string `json:"p2pMtlsMode"`
	SupportEnabled                    bool   `json:"supportEnabled"`
	ChatAIEnabled                     bool   `json:"chatAIEnabled"`
	KnowledgeBaseEnabled              bool   `json:"knowledgeBaseEnabled"`
	ZeroTouchEnabled                  bool   `json:"zeroTouchEnabled"`
	AppStorePolicy                    string `json:"appStorePolicy"`
	AutomationP2PWingetInstallEnabled *bool  `json:"automationP2pWingetInstallEnabled"`
	// Kill switch da aba "Atualizações". nil = habilitada (default true).
	UpdatesTabEnabled             *bool   `json:"updatesTabEnabled"`
	FilesTabEnabled               *bool   `json:"filesTabEnabled"`
	MaintenanceBannerEnabled      *bool   `json:"maintenanceBannerEnabled"`
	MaintenanceBannerMessage      *string `json:"maintenanceBannerMessage"`
	AgentHomeTab                  string  `json:"agentHomeTab"`
	InventoryIntervalHours        int     `json:"inventoryIntervalHours"`
	AgentUpdatePolicyJSON         string  `json:"agentUpdatePolicyJson"`
	AgentHeartbeatIntervalSeconds int     `json:"agentHeartbeatIntervalSeconds"`
	AgentOnlineGraceSeconds       int     `json:"agentOnlineGraceSeconds"`
	BrandingSettingsJSON          string  `json:"brandingSettingsJson"`
	AIIntegrationSettingsJSON     string  `json:"aiIntegrationSettingsJson"`
	NatsEnabled                   bool    `json:"natsEnabled"`
	NatsAuthEnabled               bool    `json:"natsAuthEnabled"`
	NatsAgentJwtTtlMinutes        int     `json:"natsAgentJwtTtlMinutes"`
	NatsUserJwtTtlMinutes         int     `json:"natsUserJwtTtlMinutes"`
	NatsServerHostInternal        string  `json:"natsServerHostInternal"`
	NatsServerHostExternal        string  `json:"natsServerHostExternal"`
	NatsUseWssExternal            bool    `json:"natsUseWssExternal"`
	ReportingSettingsJSON         string  `json:"reportingSettingsJson"`
	RetentionSettingsJSON         string  `json:"retentionSettingsJson"`
	TicketAttachmentSettingsJSON  string  `json:"ticketAttachmentSettingsJson"`
	CreatedAt                     string  `json:"createdAt"`
	UpdatedAt                     string  `json:"updatedAt"`
	// StartupThrottleEnabled enables CPU-aware throttling during agent startup.
	StartupThrottleEnabled *bool `json:"startupThrottleEnabled"`
	// StartupMaxCPUPercent defines the CPU usage threshold (0-100) for throttling.
	StartupMaxCPUPercent int `json:"startupMaxCPUPercent"`
	// Kill switch do gerenciador de patches (Windows Update). nil = habilitado.
	WindowsUpdateEnabled *bool `json:"windowsUpdateEnabled"`
	// Cadencia do scan WUA em minutos (nil = default 360, minimo 60).
	WindowsUpdateScanIntervalMinutes *int `json:"windowsUpdateScanIntervalMinutes"`
	// DeferDownloadsOnMeteredNetwork adia downloads automáticos quando em rede limitada. nil = true.
	DeferDownloadsOnMeteredNetwork *bool `json:"deferDownloadsOnMeteredNetwork"`
	// Janela de manutenção e allowlist de tools MCP (server level).
	MaintenanceWindow *MaintenanceWindowConfig `json:"maintenanceWindow"`
	MCPToolPolicy     *MCPToolPolicyConfig     `json:"mcpToolPolicy"`
}

// ClientConfiguration representa a configuração no nível do cliente (API v1).
type ClientConfiguration struct {
	ID                                string  `json:"id"`
	ClientID                          string  `json:"clientId"`
	RecoveryEnabled                   *bool   `json:"recoveryEnabled"`
	DiscoveryEnabled                  *bool   `json:"discoveryEnabled"`
	P2PFilesEnabled                   *bool   `json:"p2PFilesEnabled"`
	TpmRecoveryEnabled                *bool   `json:"tpmRecoveryEnabled"`
	CloudBootstrapEnabled             *bool   `json:"cloudBootstrapEnabled"`
	P2PMdnsEnabled                    *bool   `json:"p2pMdnsEnabled"`
	SupportEnabled                    *bool   `json:"supportEnabled"`
	ChatAIEnabled                     *bool   `json:"chatAIEnabled"`
	KnowledgeBaseEnabled              *bool   `json:"knowledgeBaseEnabled"`
	ZeroTouchEnabled                  *bool   `json:"zeroTouchEnabled"`
	AppStorePolicy                    *string `json:"appStorePolicy"`
	AutomationP2PWingetInstallEnabled *bool   `json:"automationP2pWingetInstallEnabled"`
	// Kill switch da aba "Atualizações". nil = herda o nível superior.
	UpdatesTabEnabled                *bool                    `json:"updatesTabEnabled"`
	FilesTabEnabled                  *bool                    `json:"filesTabEnabled"`
	MaintenanceBannerEnabled         *bool                    `json:"maintenanceBannerEnabled"`
	MaintenanceBannerMessage         *string                  `json:"maintenanceBannerMessage"`
	AgentHomeTab                     *string                  `json:"agentHomeTab"`
	AIIntegrationSettingsJSON        *string                  `json:"aiIntegrationSettingsJson"`
	InventoryIntervalHours           *int                     `json:"inventoryIntervalHours"`
	AgentUpdatePolicyJSON            *string                  `json:"agentUpdatePolicyJson"`
	AgentHeartbeatIntervalSeconds    *int                     `json:"agentHeartbeatIntervalSeconds"`
	AgentOnlineGraceSeconds          *int                     `json:"agentOnlineGraceSeconds"`
	LockedFieldsJSON                 string                   `json:"lockedFieldsJson"`
	CreatedAt                        string                   `json:"createdAt"`
	UpdatedAt                        string                   `json:"updatedAt"`
	CreatedBy                        *string                  `json:"createdBy"`
	UpdatedBy                        *string                  `json:"updatedBy"`
	Version                          int                      `json:"version"`
	StartupThrottleEnabled           *bool                    `json:"startupThrottleEnabled"`
	StartupMaxCPUPercent             *int                     `json:"startupMaxCPUPercent"`
	WindowsUpdateEnabled             *bool                    `json:"windowsUpdateEnabled"`
	WindowsUpdateScanIntervalMinutes *int                     `json:"windowsUpdateScanIntervalMinutes"`
	DeferDownloadsOnMeteredNetwork   *bool                    `json:"deferDownloadsOnMeteredNetwork"`
	MaintenanceWindow                *MaintenanceWindowConfig `json:"maintenanceWindow"`
	MCPToolPolicy                    *MCPToolPolicyConfig     `json:"mcpToolPolicy"`
}

// SiteConfiguration representa a configuração no nível do site (API v1).
type SiteConfiguration struct {
	ID                                string  `json:"id"`
	SiteID                            string  `json:"siteId"`
	ClientID                          string  `json:"clientId"`
	RecoveryEnabled                   *bool   `json:"recoveryEnabled"`
	DiscoveryEnabled                  *bool   `json:"discoveryEnabled"`
	P2PFilesEnabled                   *bool   `json:"p2PFilesEnabled"`
	TpmRecoveryEnabled                *bool   `json:"tpmRecoveryEnabled"`
	P2PMdnsEnabled                    *bool   `json:"p2pMdnsEnabled"`
	SupportEnabled                    *bool   `json:"supportEnabled"`
	ChatAIEnabled                     *bool   `json:"chatAIEnabled"`
	KnowledgeBaseEnabled              *bool   `json:"knowledgeBaseEnabled"`
	ZeroTouchEnabled                  *bool   `json:"zeroTouchEnabled"`
	AppStorePolicy                    *string `json:"appStorePolicy"`
	AutomationP2PWingetInstallEnabled *bool   `json:"automationP2pWingetInstallEnabled"`
	// Kill switch da aba "Atualizações". nil = herda o nível superior.
	UpdatesTabEnabled                *bool                    `json:"updatesTabEnabled"`
	FilesTabEnabled                  *bool                    `json:"filesTabEnabled"`
	MaintenanceBannerEnabled         *bool                    `json:"maintenanceBannerEnabled"`
	MaintenanceBannerMessage         *string                  `json:"maintenanceBannerMessage"`
	AgentHomeTab                     *string                  `json:"agentHomeTab"`
	AIIntegrationSettingsJSON        *string                  `json:"aiIntegrationSettingsJson"`
	InventoryIntervalHours           *int                     `json:"inventoryIntervalHours"`
	AgentUpdatePolicyJSON            *string                  `json:"agentUpdatePolicyJson"`
	AgentOnlineGraceSeconds          *int                     `json:"agentOnlineGraceSeconds"`
	Timezone                         *string                  `json:"timezone"`
	Location                         *string                  `json:"location"`
	ContactPerson                    *string                  `json:"contactPerson"`
	ContactEmail                     *string                  `json:"contactEmail"`
	LockedFieldsJSON                 string                   `json:"lockedFieldsJson"`
	CreatedAt                        string                   `json:"createdAt"`
	UpdatedAt                        string                   `json:"updatedAt"`
	CreatedBy                        *string                  `json:"createdBy"`
	UpdatedBy                        *string                  `json:"updatedBy"`
	Version                          int                      `json:"version"`
	StartupThrottleEnabled           *bool                    `json:"startupThrottleEnabled"`
	StartupMaxCPUPercent             *int                     `json:"startupMaxCPUPercent"`
	WindowsUpdateEnabled             *bool                    `json:"windowsUpdateEnabled"`
	WindowsUpdateScanIntervalMinutes *int                     `json:"windowsUpdateScanIntervalMinutes"`
	DeferDownloadsOnMeteredNetwork   *bool                    `json:"deferDownloadsOnMeteredNetwork"`
	MaintenanceWindow                *MaintenanceWindowConfig `json:"maintenanceWindow"`
	MCPToolPolicy                    *MCPToolPolicyConfig     `json:"mcpToolPolicy"`
}

// AgentConfigResponse é o wrapper completo retornado por GET /me/configuration (API v1).
type AgentConfigResponse struct {
	Server           *ServerConfiguration `json:"server"`
	Client           *ClientConfiguration `json:"client"`
	Site             *SiteConfiguration   `json:"site"`
	BrandingSettings *AgentBrandingConfig `json:"brandingSettings"`
}
