package agentconfig

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"discovery/app/core/selfupdate"
)

var internalBrandingAssetPathRe = regexp.MustCompile(`^/api/v1/public/branding/assets/(logo-light|logo-dark|favicon)(\?v=[a-zA-Z0-9_-]{1,64})?$`)

// ParseAgentConfiguration parses a configuration blob into a normalized AgentConfiguration.
// Supports both:
//   - Old flat format: {"chatAIEnabled": true, "appStoreEnabled": true, ...}
//   - New API v1 hierarchical format: {"server": {...}, "client": {...}, "site": {...}}
func ParseAgentConfiguration(data []byte) (AgentConfiguration, error) {
	var cfg AgentConfiguration
	var err error

	// Try new API v1 format first (has "server" key at top level)
	if newCfg, ok := tryParseAgentConfigV1(data); ok {
		cfg = newCfg
	} else {
		// Fallback to legacy flat format
		cfg, err = parseLegacyAgentConfiguration(data)
		if err != nil {
			return AgentConfiguration{}, err
		}
	}

	// Default: instalação de winget via P2P habilitada quando o campo não foi
	// fornecido pela API (valor ausente/nil). Pode ser desligado explicitamente.
	if cfg.AutomationP2PWingetInstallEnabled == nil {
		enabled := true
		cfg.AutomationP2PWingetInstallEnabled = &enabled
	}
	// Default: aba "Atualizações" habilitada quando o campo não veio no payload
	// (nil). A ausência no /me/configuration NÃO pode desligar a aba — o servidor
	// sempre envia o valor resolvido; isto cobre apenas payload antigo/incompleto.
	if cfg.UpdatesTabEnabled == nil {
		updatesTab := true
		cfg.UpdatesTabEnabled = &updatesTab
	}
	if cfg.FilesTabEnabled == nil {
		filesTab := true
		cfg.FilesTabEnabled = &filesTab
	}
	if cfg.MaintenanceBannerEnabled == nil {
		bannerEnabled := true
		cfg.MaintenanceBannerEnabled = &bannerEnabled
	}
	if strings.TrimSpace(cfg.MaintenanceBannerMessage) == "" {
		cfg.MaintenanceBannerMessage = "Este computador está em manutenção pela equipe de TI."
	}
	// agentHomeTab é sempre normalizado (ausente/vazio/inválido → "status").
	cfg.AgentHomeTab = NormalizeAgentHomeTab(cfg.AgentHomeTab)
	cfg.BrandingSettings = NormalizeAgentBrandingConfig(cfg.BrandingSettings)
	applyBrandingFallbackToNotificationBranding(&cfg)
	return cfg, nil
}

// tryParseAgentConfigV1 tenta parsear o formato hierárquico novo (API v1).
func tryParseAgentConfigV1(data []byte) (AgentConfiguration, bool) {
	var resp AgentConfigResponse
	if err := json.Unmarshal(data, &resp); err != nil || resp.Server == nil {
		return AgentConfiguration{}, false
	}
	var topRaw map[string]json.RawMessage
	if err := json.Unmarshal(data, &topRaw); err == nil {
		if bsRaw, ok := topRaw["brandingSettings"]; ok && len(bsRaw) > 0 && strings.TrimSpace(string(bsRaw)) != "null" {
			branding := DefaultAgentBrandingConfig()
			if err := json.Unmarshal(bsRaw, &branding); err == nil {
				resp.BrandingSettings = &branding
			}
		}
	}
	return mergeAgentConfigResponse(&resp), true
}

// parseLegacyAgentConfiguration parseia o formato flat antigo.
func parseLegacyAgentConfiguration(data []byte) (AgentConfiguration, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return AgentConfiguration{}, fmt.Errorf("falha ao decodificar configuração do agent: %w", err)
	}
	// Helpers
	getAny := func(keys ...string) any {
		for _, k := range keys {
			if v, ok := raw[k]; ok {
				return v
			}
		}
		return nil
	}
	getBoolPtr := func(keys ...string) *bool {
		v := getAny(keys...)
		if v == nil {
			return nil
		}
		b := ToBool(v)
		return &b
	}
	getIntPtr := func(keys ...string) *int {
		v := getAny(keys...)
		if v == nil {
			return nil
		}
		i := ToInt(v)
		return &i
	}
	getString := func(keys ...string) string {
		v := getAny(keys...)
		if v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
	cfg := AgentConfiguration{
		RecoveryEnabled:                   getBoolPtr("recoveryEnabled"),
		DiscoveryEnabled:                  getBoolPtr("discoveryEnabled"),
		P2PFilesEnabled:                   getBoolPtr("p2pFilesEnabled"),
		TpmRecoveryEnabled:                getBoolPtr("tpmRecoveryEnabled"),
		SupportEnabled:                    getBoolPtr("supportEnabled"),
		NatsServerHost:                    getString("natsServerHost"),
		NatsServerHostInternal:            getString("natsServerHostInternal"),
		NatsUseWssExternal:                getBoolPtr("natsUseWssExternal"),
		EnforceTlsHashValidation:          getBoolPtr("enforceTlsHashValidation"),
		HandshakeEnabled:                  getBoolPtr("handshakeEnabled"),
		ApiTlsCertHash:                    strings.ToUpper(getString("apiTlsCertHash")),
		NatsTlsCertHash:                   strings.ToUpper(getString("natsTlsCertHash")),
		ChatAIEnabled:                     getBoolPtr("chatAIEnabled"),
		KnowledgeBaseEnabled:              getBoolPtr("knowledgeBaseEnabled"),
		ZeroTouchEnabled:                  getBoolPtr("zeroTouchEnabled"),
		CloudBootstrapEnabled:             getBoolPtr("cloudBootstrapEnabled"),
		P2PMdnsEnabled:                    getBoolPtr("p2pMdnsEnabled"),
		P2PMtlsMode:                       getString("p2pMtlsMode"),
		AppStoreEnabled:                   getBoolPtr("appStoreEnabled"),
		UpdatesTabEnabled:                 getBoolPtr("updatesTabEnabled"),
		FilesTabEnabled:                   getBoolPtr("filesTabEnabled"),
		MaintenanceEnabled:                ToBool(getAny("maintenanceEnabled")),
		MaintenanceReason:                 getString("maintenanceReason"),
		MaintenanceBannerEnabled:          getBoolPtr("maintenanceBannerEnabled"),
		MaintenanceBannerMessage:          getString("maintenanceBannerMessage"),
		AutomationP2PWingetInstallEnabled: getBoolPtr("automationP2pWingetInstallEnabled"),
		AgentHomeTab:                      NormalizeAgentHomeTab(getString("agentHomeTab")),
		InventoryIntervalHours:            getIntPtr("inventoryIntervalHours"),
		AgentHeartbeatIntervalSeconds:     getIntPtr("agentHeartbeatIntervalSeconds"),
		WindowsUpdateEnabled:              getBoolPtr("windowsUpdateEnabled"),
		WindowsUpdateThirdPartyEnabled:    getBoolPtr("windowsUpdateThirdPartyEnabled"),
		WindowsUpdateScanIntervalMinutes:  getIntPtr("windowsUpdateScanIntervalMinutes"),
		WindowsUpdateStateIntervalMinutes: getIntPtr("windowsUpdateStateIntervalMinutes"),
		DeferDownloadsOnMeteredNetwork:    getBoolPtr("deferDownloadsOnMeteredNetwork"),
		SiteID:                            getString("siteId"),
		ClientID:                          getString("clientId"),
		ResolvedAt:                        getString("resolvedAt"),
		AgentUpdate:                       selfupdate.DefaultPolicy(),
		BrandingSettings:                  DefaultAgentBrandingConfig(),
	}
	if untilRaw := getString("maintenanceUntilUtc"); untilRaw != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, untilRaw); err == nil {
			utc := parsed.UTC()
			cfg.MaintenanceUntilUtc = &utc
		} else if parsed, err := time.Parse(time.RFC3339, untilRaw); err == nil {
			utc := parsed.UTC()
			cfg.MaintenanceUntilUtc = &utc
		}
	}
	if brandingRaw, ok := raw["brandingSettings"]; ok && brandingRaw != nil {
		switch typed := brandingRaw.(type) {
		case map[string]any:
			cfg.BrandingSettings = parseAgentBrandingMap(typed)
		case string:
			if parsed, ok := parseAgentBrandingJSON(typed); ok {
				cfg.BrandingSettings = parsed
			}
		}
	}
	if agentUpdateRaw, ok := raw["agentUpdate"]; ok {
		if agentUpdateMap, ok := agentUpdateRaw.(map[string]any); ok {
			cfg.AgentUpdate = parseAgentUpdatePolicy(agentUpdateMap)
		} else {
			cfg.AgentUpdate = selfupdate.NormalizePolicy(cfg.AgentUpdate)
		}
	}
	// Parse nested psadt object if present.
	if psadtRaw, ok := raw["psadt"]; ok {
		if psadtMap, ok := psadtRaw.(map[string]any); ok {
			cfg.PSADT.Enabled = getBoolPtrFromMap(psadtMap, "enabled")
			cfg.PSADT.RequiredVersion = getStringFromMap(psadtMap, "requiredVersion")
			cfg.PSADT.AutoInstallModule = getBoolPtrFromMap(psadtMap, "autoInstallModule")
			cfg.PSADT.InstallSource = getStringFromMap(psadtMap, "installSource")
			cfg.PSADT.ExecutionTimeoutSeconds = getIntPtrFromMap(psadtMap, "executionTimeoutSeconds")
			cfg.PSADT.FallbackPolicy = getStringFromMap(psadtMap, "fallbackPolicy")
			cfg.PSADT.InstallOnStartup = getBoolPtrFromMap(psadtMap, "installOnStartup")
			cfg.PSADT.InstallOnDemand = getBoolPtrFromMap(psadtMap, "installOnDemand")
			cfg.PSADT.SuccessExitCodes = getIntSliceFromMap(psadtMap, "successExitCodes")
			cfg.PSADT.RebootExitCodes = getIntSliceFromMap(psadtMap, "rebootExitCodes")
			cfg.PSADT.IgnoreExitCodes = getIntSliceFromMap(psadtMap, "ignoreExitCodes")
			cfg.PSADT.TimeoutAction = strings.ToLower(getStringFromMap(psadtMap, "timeoutAction"))
			cfg.PSADT.UnknownExitCodePolicy = strings.ToLower(getStringFromMap(psadtMap, "unknownExitCodePolicy"))
			NormalizePSADTConfigDefaults(&cfg.PSADT)
		}
	}
	// Parse nested notifications object if present (backend das notificações
	// visuais). Default "native" (ver NormalizeNotificationBackend).
	if notificationsRaw, ok := raw["notifications"]; ok {
		if notificationsMap, ok := notificationsRaw.(map[string]any); ok {
			cfg.Notifications.Backend = getStringFromMap(notificationsMap, "backend")
		}
	}
	cfg.Notifications.Backend = NormalizeNotificationBackend(cfg.Notifications.Backend)
	// Parse nested notificationBranding object if present.
	if brandingRaw, ok := raw["notificationBranding"]; ok {
		if brandingMap, ok := brandingRaw.(map[string]any); ok {
			cfg.NotificationBranding.CompanyName = getStringFromMap(brandingMap, "companyName")
			cfg.NotificationBranding.LogoURL = getStringFromMap(brandingMap, "logoUrl")
			cfg.NotificationBranding.BannerURL = getStringFromMap(brandingMap, "bannerUrl")
			if themeRaw, ok := brandingMap["theme"]; ok {
				if themeMap, ok := themeRaw.(map[string]any); ok {
					cfg.NotificationBranding.Theme.Surface = getStringFromMap(themeMap, "surface")
					cfg.NotificationBranding.Theme.Text = getStringFromMap(themeMap, "text")
					cfg.NotificationBranding.Theme.Accent = getStringFromMap(themeMap, "accent")
					cfg.NotificationBranding.Theme.Success = getStringFromMap(themeMap, "success")
					cfg.NotificationBranding.Theme.Warning = getStringFromMap(themeMap, "warning")
					cfg.NotificationBranding.Theme.Danger = getStringFromMap(themeMap, "danger")
				}
			}
		}
	}
	// Parse notificationPolicies list if present.
	if policiesRaw, ok := raw["notificationPolicies"]; ok {
		if policyItems, ok := policiesRaw.([]any); ok {
			policies := make([]AgentNotificationPolicy, 0, len(policyItems))
			for _, item := range policyItems {
				policyMap, ok := item.(map[string]any)
				if !ok {
					continue
				}
				policy := AgentNotificationPolicy{
					EventType:      getStringFromMap(policyMap, "eventType"),
					Mode:           getStringFromMap(policyMap, "mode"),
					Severity:       getStringFromMap(policyMap, "severity"),
					TimeoutSeconds: getIntPtrFromMap(policyMap, "timeoutSeconds"),
				}
				if styleRaw, ok := policyMap["styleOverride"]; ok {
					if styleMap, ok := styleRaw.(map[string]any); ok {
						policy.StyleOverride.Layout = getStringFromMap(styleMap, "layout")
						policy.StyleOverride.Background = getStringFromMap(styleMap, "background")
						policy.StyleOverride.Text = getStringFromMap(styleMap, "text")
					}
				}
				if actionsRaw, ok := policyMap["actions"]; ok {
					if actionItems, ok := actionsRaw.([]any); ok {
						actions := make([]AgentNotificationAction, 0, len(actionItems))
						for _, actionItem := range actionItems {
							actionMap, ok := actionItem.(map[string]any)
							if !ok {
								continue
							}
							actions = append(actions, AgentNotificationAction{
								ID:         getStringFromMap(actionMap, "id"),
								Label:      getStringFromMap(actionMap, "label"),
								ActionType: getStringFromMap(actionMap, "actionType"),
							})
						}
						policy.Actions = actions
					}
				}
				policies = append(policies, policy)
			}
			cfg.NotificationPolicies = policies
		}
	}
	// Parse consolidation policies when present.
	if consolidationRaw, ok := raw["consolidation"]; ok {
		if consolidationMap, ok := consolidationRaw.(map[string]any); ok {
			cfg.Consolidation.Enabled = getBoolPtrFromMap(consolidationMap, "enabled")
			if policiesRaw, ok := consolidationMap["policies"]; ok {
				if policyItems, ok := policiesRaw.([]any); ok {
					policies := make([]AgentConsolidationPolicy, 0, len(policyItems))
					for _, item := range policyItems {
						policyMap, ok := item.(map[string]any)
						if !ok {
							continue
						}
						policies = append(policies, AgentConsolidationPolicy{
							DataType:   getStringFromMap(policyMap, "dataType"),
							WindowMode: getStringFromMap(policyMap, "windowMode"),
						})
					}
					cfg.Consolidation.Policies = policies
				}
			}
		}
	}
	// Parse rollout gates/kill-switches when present.
	if rolloutRaw, ok := raw["rollout"]; ok {
		if rolloutMap, ok := rolloutRaw.(map[string]any); ok {
			cfg.Rollout.EnableNotifications = getBoolPtrFromMap(rolloutMap, "enableNotifications")
			cfg.Rollout.EnableRequireConfirmation = getBoolPtrFromMap(rolloutMap, "enableRequireConfirmation")
			cfg.Rollout.EnablePSADTBootstrap = getBoolPtrFromMap(rolloutMap, "enablePsadtBootstrap")
			cfg.Rollout.EnableConsolidationEngine = getBoolPtrFromMap(rolloutMap, "enableConsolidationEngine")
			cfg.Rollout.CommandResultOfflineMode = getStringFromMap(rolloutMap, "commandResultOfflineMode")
			cfg.Rollout.P2PTelemetryOfflineMode = getStringFromMap(rolloutMap, "p2pTelemetryOfflineMode")
			cfg.Rollout.AllowedNotificationEventTypes = getStringSliceFromMap(rolloutMap, "allowedNotificationEventTypes")
			cfg.Rollout.BlockedNotificationEventTypes = getStringSliceFromMap(rolloutMap, "blockedNotificationEventTypes")
		}
	}
	// Parse maintenance window (janela de manutenção) quando presente.
	cfg.MaintenanceWindow = parseMaintenanceWindowFromMap(raw, "maintenanceWindow")
	// Parse allowlist de tools MCP por tenant quando presente.
	cfg.MCPToolPolicy = parseMCPToolPolicyFromMap(raw, "mcpToolPolicy")
	// Parse startup throttle fields (flat format only; API v1 handled in mergeAgentConfigResponse).
	cfg.StartupThrottleEnabled = getBoolPtr("startupThrottleEnabled")
	cfg.StartupMaxCPUPercent = getIntPtr("startupMaxCPUPercent")
	NormalizePSADTConfigDefaults(&cfg.PSADT)
	normalizeConsolidationConfigDefaults(&cfg.Consolidation)
	NormalizeRolloutDefaults(&cfg.Rollout)
	// Normalize ResolvedAt to RFC3339 when possible (keeps original otherwise)
	if cfg.ResolvedAt != "" {
		if t, err := time.Parse(time.RFC3339, cfg.ResolvedAt); err == nil {
			cfg.ResolvedAt = t.UTC().Format(time.RFC3339)
		}
	}
	return cfg, nil
}

// mergeAgentConfigResponse mescla a hierarquia Server → Client → Site
// em um AgentConfiguration flat (compatível com o modelo existente).
func mergeAgentConfigResponse(resp *AgentConfigResponse) AgentConfiguration {
	if resp == nil || resp.Server == nil {
		return AgentConfiguration{}
	}

	srv := resp.Server
	cli := resp.Client
	site := resp.Site

	cfg := AgentConfiguration{}

	// Boolean flags — site sobrescreve client sobrescreve server
	cfg.RecoveryEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.RecoveryEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.RecoveryEnabled }),
		srv.RecoveryEnabled,
	))
	cfg.DiscoveryEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.DiscoveryEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.DiscoveryEnabled }),
		srv.DiscoveryEnabled,
	))
	cfg.P2PFilesEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.P2PFilesEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.P2PFilesEnabled }),
		srv.P2PFilesEnabled,
	))
	// Cofre TPM (recuperação pós-formatação): mesma herança do P2P
	// (site > client > server), MAS com um cuidado que o P2P não precisa ter:
	// aqui false é DESTRUTIVO (apaga o registro do TPM). Ausência do campo em
	// TODOS os níveis do payload hierárquico (API antiga / payload incompleto)
	// deixa nil = no-op; nunca inferimos "desligado" a partir de ausência.
	if siteVal := boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.TpmRecoveryEnabled }); siteVal != nil {
		v := *siteVal
		cfg.TpmRecoveryEnabled = &v
	} else if cliVal := boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.TpmRecoveryEnabled }); cliVal != nil {
		v := *cliVal
		cfg.TpmRecoveryEnabled = &v
	} else if srv.TpmRecoveryEnabled != nil {
		v := *srv.TpmRecoveryEnabled
		cfg.TpmRecoveryEnabled = &v
	}
	cfg.SupportEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.SupportEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.SupportEnabled }),
		srv.SupportEnabled,
	))
	cfg.ChatAIEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.ChatAIEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.ChatAIEnabled }),
		srv.ChatAIEnabled,
	))
	cfg.KnowledgeBaseEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.KnowledgeBaseEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.KnowledgeBaseEnabled }),
		srv.KnowledgeBaseEnabled,
	))
	cfg.ZeroTouchEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.ZeroTouchEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.ZeroTouchEnabled }),
		srv.ZeroTouchEnabled,
	))
	// Cloud bootstrap não tem override por site no backend (Server > Client).
	cfg.CloudBootstrapEnabled = boolPtr(resolveBool(
		nil,
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.CloudBootstrapEnabled }),
		srv.CloudBootstrapEnabled,
	))
	// mDNS P2P na LAN: herdável Server -> Client -> Site (default true).
	serverP2PMdns := true
	if srv.P2PMdnsEnabled != nil {
		serverP2PMdns = *srv.P2PMdnsEnabled
	}
	cfg.P2PMdnsEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.P2PMdnsEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.P2PMdnsEnabled }),
		serverP2PMdns,
	))
	cfg.P2PMtlsMode = strings.TrimSpace(srv.P2PMtlsMode)
	// Windows Update (patches): habilitado por padrão; site/cliente podem
	// desligar. Ausência do campo no payload NÃO desliga o módulo.
	serverWindowsUpdate := true
	if srv.WindowsUpdateEnabled != nil {
		serverWindowsUpdate = *srv.WindowsUpdateEnabled
	}
	cfg.WindowsUpdateEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.WindowsUpdateEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.WindowsUpdateEnabled }),
		serverWindowsUpdate,
	))
	serverDeferMetered := true
	if srv.DeferDownloadsOnMeteredNetwork != nil {
		serverDeferMetered = *srv.DeferDownloadsOnMeteredNetwork
	}
	cfg.DeferDownloadsOnMeteredNetwork = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.DeferDownloadsOnMeteredNetwork }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.DeferDownloadsOnMeteredNetwork }),
		serverDeferMetered,
	))

	scanInterval := 360
	if srv.WindowsUpdateScanIntervalMinutes != nil {
		scanInterval = *srv.WindowsUpdateScanIntervalMinutes
	}
	if cli != nil && cli.WindowsUpdateScanIntervalMinutes != nil {
		scanInterval = *cli.WindowsUpdateScanIntervalMinutes
	}
	if site != nil && site.WindowsUpdateScanIntervalMinutes != nil {
		scanInterval = *site.WindowsUpdateScanIntervalMinutes
	}
	if scanInterval < 60 {
		scanInterval = 60
	}
	cfg.WindowsUpdateScanIntervalMinutes = &scanInterval

	cfg.AppStoreEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool {
			if s.AppStorePolicy != nil && strings.ToLower(*s.AppStorePolicy) != "disabled" {
				b := true
				return &b
			}
			return nil
		}),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool {
			if c.AppStorePolicy != nil && strings.ToLower(*c.AppStorePolicy) != "disabled" {
				b := true
				return &b
			}
			return nil
		}),
		strings.ToLower(srv.AppStorePolicy) != "disabled",
	))
	// Instalação de winget via P2P-first. Precedência: site > client > server.
	// Se o servidor não enviar o campo (nil), o padrão é habilitado (true) para
	// que a ausência no /me/configuration não desligue o comportamento.
	serverP2PWinget := true
	if srv.AutomationP2PWingetInstallEnabled != nil {
		serverP2PWinget = *srv.AutomationP2PWingetInstallEnabled
	}
	cfg.AutomationP2PWingetInstallEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.AutomationP2PWingetInstallEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.AutomationP2PWingetInstallEnabled }),
		serverP2PWinget,
	))
	// Kill switch da aba "Atualizações". Precedência: site > client > server.
	// O valor do servidor é *bool: nil (campo ausente no payload hierárquico)
	// significa habilitado (true), para que a ausência não desligue a aba.
	serverUpdatesTab := true
	if srv.UpdatesTabEnabled != nil {
		serverUpdatesTab = *srv.UpdatesTabEnabled
	}
	cfg.UpdatesTabEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.UpdatesTabEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.UpdatesTabEnabled }),
		serverUpdatesTab,
	))

	serverFilesTab := true
	if srv.FilesTabEnabled != nil {
		serverFilesTab = *srv.FilesTabEnabled
	}
	cfg.FilesTabEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.FilesTabEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.FilesTabEnabled }),
		serverFilesTab,
	))

	serverMaintBanner := true
	if srv.MaintenanceBannerEnabled != nil {
		serverMaintBanner = *srv.MaintenanceBannerEnabled
	}
	cfg.MaintenanceBannerEnabled = boolPtr(resolveBool(
		boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.MaintenanceBannerEnabled }),
		boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.MaintenanceBannerEnabled }),
		serverMaintBanner,
	))
	if srv.MaintenanceBannerMessage != nil && strings.TrimSpace(*srv.MaintenanceBannerMessage) != "" {
		cfg.MaintenanceBannerMessage = strings.TrimSpace(*srv.MaintenanceBannerMessage)
	}
	if cli != nil && cli.MaintenanceBannerMessage != nil && strings.TrimSpace(*cli.MaintenanceBannerMessage) != "" {
		cfg.MaintenanceBannerMessage = strings.TrimSpace(*cli.MaintenanceBannerMessage)
	}
	if site != nil && site.MaintenanceBannerMessage != nil && strings.TrimSpace(*site.MaintenanceBannerMessage) != "" {
		cfg.MaintenanceBannerMessage = strings.TrimSpace(*site.MaintenanceBannerMessage)
	}

	// Int fields
	cfg.InventoryIntervalHours = resolveIntPtr(
		intFromPtr(site, func(s *SiteConfiguration) *int { return s.InventoryIntervalHours }),
		resolveInt(
			intFromPtr(cli, func(c *ClientConfiguration) *int { return c.InventoryIntervalHours }),
			srv.InventoryIntervalHours,
		),
	)
	cfg.AgentHeartbeatIntervalSeconds = resolveIntPtr(
		intFromPtr(site, func(s *SiteConfiguration) *int { return nil }), // site não tem heartbeat
		resolveInt(
			intFromPtr(cli, func(c *ClientConfiguration) *int { return c.AgentHeartbeatIntervalSeconds }),
			srv.AgentHeartbeatIntervalSeconds,
		),
	)

	// String fields
	// NatsServerHost (externo) é o host público usado para WSS; o host interno
	// (LAN) é preservado separadamente para permitir NATS nativo quando o agente
	// está na mesma rede do servidor.
	cfg.NatsServerHost = srv.NatsServerHostExternal
	cfg.NatsServerHostInternal = srv.NatsServerHostInternal
	if cfg.NatsServerHost == "" {
		cfg.NatsServerHost = srv.NatsServerHostInternal
	}
	cfg.NatsUseWssExternal = boolPtr(srv.NatsUseWssExternal)

	// Parse embedded JSON strings (agentUpdate, branding, etc.)
	// Server fornece os defaults; Client/Site podem sobrescrever
	agentUpdateJSON := srv.AgentUpdatePolicyJSON
	if cli != nil && cli.AgentUpdatePolicyJSON != nil && *cli.AgentUpdatePolicyJSON != "" {
		agentUpdateJSON = *cli.AgentUpdatePolicyJSON
	}
	if site != nil && site.AgentUpdatePolicyJSON != nil && *site.AgentUpdatePolicyJSON != "" {
		agentUpdateJSON = *site.AgentUpdatePolicyJSON
	}
	if agentUpdateJSON != "" {
		var auPolicy map[string]any
		if err := json.Unmarshal([]byte(agentUpdateJSON), &auPolicy); err == nil {
			cfg.AgentUpdate = parseAgentUpdatePolicy(auPolicy)
		}
	}

	cfg.BrandingSettings = DefaultAgentBrandingConfig()
	brandingJSON := strings.TrimSpace(srv.BrandingSettingsJSON)
	if brandingJSON != "" {
		var notifBranding AgentNotificationBrandingConfig
		if err := json.Unmarshal([]byte(brandingJSON), &notifBranding); err == nil {
			cfg.NotificationBranding = notifBranding
		}
		if parsed, ok := parseAgentBrandingJSON(brandingJSON); ok {
			cfg.BrandingSettings = parsed
		}
	}
	if resp.BrandingSettings != nil {
		cfg.BrandingSettings = NormalizeAgentBrandingConfig(*resp.BrandingSettings)
	}

	// Startup throttle fields: server provides defaults; site/client can override.
	cfg.StartupThrottleEnabled = resolveBoolPtr(
		resolveBoolPtr(
			boolFromPtr(site, func(s *SiteConfiguration) *bool { return s.StartupThrottleEnabled }),
			boolFromPtr(cli, func(c *ClientConfiguration) *bool { return c.StartupThrottleEnabled }),
		),
		srv.StartupThrottleEnabled,
	)
	cfg.StartupMaxCPUPercent = resolveIntPtr(
		intFromPtr(site, func(s *SiteConfiguration) *int { return s.StartupMaxCPUPercent }),
		resolveInt(
			intFromPtr(cli, func(c *ClientConfiguration) *int { return c.StartupMaxCPUPercent }),
			srv.StartupMaxCPUPercent,
		),
	)

	// Aba inicial do agent: site > client > server (apenas strings não vazias).
	cfg.AgentHomeTab = resolveAgentHomeTab(site, cli, srv)

	// Janela de manutenção: herança campo a campo, site > client > server.
	// (site/cli podem estar ausentes no payload: acessar a seção é nil-safe.)
	cfg.MaintenanceWindow = mergeMaintenanceWindow(
		mergeField(site, func(s *SiteConfiguration) *MaintenanceWindowConfig { return s.MaintenanceWindow }),
		mergeField(cli, func(c *ClientConfiguration) *MaintenanceWindowConfig { return c.MaintenanceWindow }),
		srv.MaintenanceWindow,
	)
	// Allowlist de tools MCP: mesma herança.
	cfg.MCPToolPolicy = mergeMCPToolPolicy(
		mergeField(site, func(s *SiteConfiguration) *MCPToolPolicyConfig { return s.MCPToolPolicy }),
		mergeField(cli, func(c *ClientConfiguration) *MCPToolPolicyConfig { return c.MCPToolPolicy }),
		srv.MCPToolPolicy,
	)

	return cfg
}

// parseMaintenanceWindowFromMap parseia a seção "maintenanceWindow" do formato
// flat (objeto aninhado). Ausente → nil (janela desligada).
func parseMaintenanceWindowFromMap(raw map[string]any, key string) *MaintenanceWindowConfig {
	m, ok := raw[key].(map[string]any)
	if !ok {
		return nil
	}
	return &MaintenanceWindowConfig{
		Enabled:            getBoolPtrFromMap(m, "enabled"),
		DaysOfWeek:         getIntSliceFromMap(m, "daysOfWeek"),
		StartUTC:           getStringFromMap(m, "startUtc"),
		StartTime:          getStringFromMap(m, "startTime"),
		TimeZone:           getStringPtrFromMap(m, "timeZone"),
		DurationMinutes:    getIntPtrFromMap(m, "durationMinutes"),
		RebootGraceSeconds: getIntPtrFromMap(m, "rebootGraceSeconds"),
	}
}

// parseMCPToolPolicyFromMap parseia a seção "mcpToolPolicy" do formato flat.
// Ausente → nil (mode "all").
func parseMCPToolPolicyFromMap(raw map[string]any, key string) *MCPToolPolicyConfig {
	m, ok := raw[key].(map[string]any)
	if !ok {
		return nil
	}
	return &MCPToolPolicyConfig{
		Mode:  getStringPtrFromMap(m, "mode"),
		Allow: getStringSliceFromMap(m, "allow"),
	}
}

// mergeMaintenanceWindow resolve a herança campo a campo (site > client >
// server). Sem nenhuma seção presente → nil.
func mergeMaintenanceWindow(site, cli, srv *MaintenanceWindowConfig) *MaintenanceWindowConfig {
	if site == nil && cli == nil && srv == nil {
		return nil
	}
	out := &MaintenanceWindowConfig{}
	// Cada nível pode estar ausente (nil): guard por nível antes de acessar campos.
	out.Enabled = firstBoolPtr(mwEnabled(site), mwEnabled(cli), mwEnabled(srv))
	out.DaysOfWeek = firstIntSlice(mwDays(site), mwDays(cli), mwDays(srv))
	out.StartUTC = firstString(mwStart(site), mwStart(cli), mwStart(srv))
	out.StartTime = firstString(mwStartTime(site), mwStartTime(cli), mwStartTime(srv))
	out.TimeZone = firstStringPtr(mwTimeZone(site), mwTimeZone(cli), mwTimeZone(srv))
	out.DurationMinutes = firstIntPtr(mwDuration(site), mwDuration(cli), mwDuration(srv))
	out.RebootGraceSeconds = firstIntPtr(mwGrace(site), mwGrace(cli), mwGrace(srv))
	return out
}

func mwEnabled(c *MaintenanceWindowConfig) *bool {
	if c == nil {
		return nil
	}
	return c.Enabled
}
func mwDays(c *MaintenanceWindowConfig) []int {
	if c == nil {
		return nil
	}
	return c.DaysOfWeek
}
func mwStart(c *MaintenanceWindowConfig) string {
	if c == nil {
		return ""
	}
	return c.StartUTC
}

// mwStartTime devolve o startTime (hora local) do nível, "" quando ausente.
func mwStartTime(c *MaintenanceWindowConfig) string {
	if c == nil {
		return ""
	}
	return c.StartTime
}

// mwTimeZone devolve o timeZone (IANA) do nível, nil quando ausente.
func mwTimeZone(c *MaintenanceWindowConfig) *string {
	if c == nil {
		return nil
	}
	return c.TimeZone
}

func mwDuration(c *MaintenanceWindowConfig) *int {
	if c == nil {
		return nil
	}
	return c.DurationMinutes
}
func mwGrace(c *MaintenanceWindowConfig) *int {
	if c == nil {
		return nil
	}
	return c.RebootGraceSeconds
}

// mergeMCPToolPolicy resolve a herança campo a campo (site > client > server).
func mergeMCPToolPolicy(site, cli, srv *MCPToolPolicyConfig) *MCPToolPolicyConfig {
	if site == nil && cli == nil && srv == nil {
		return nil
	}
	out := &MCPToolPolicyConfig{}
	out.Mode = firstStringPtr(polMode(site), polMode(cli), polMode(srv))
	out.Allow = firstStringSlice(polAllow(site), polAllow(cli), polAllow(srv))
	return out
}

func polMode(c *MCPToolPolicyConfig) *string {
	if c == nil {
		return nil
	}
	return c.Mode
}
func polAllow(c *MCPToolPolicyConfig) []string {
	if c == nil {
		return nil
	}
	return c.Allow
}

// firstBoolPtr devolve o primeiro pointer não-nil (ordem: mais específico primeiro).
func firstBoolPtr(vals ...*bool) *bool {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// firstIntPtr devolve o primeiro pointer não-nil.
func firstIntPtr(vals ...*int) *int {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// firstStringPtr devolve o primeiro pointer não-nil.
func firstStringPtr(vals ...*string) *string {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// firstString devolve a primeira string não vazia.
func firstString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// firstIntSlice devolve a primeira lista não vazia.
func firstIntSlice(vals ...[]int) []int {
	for _, v := range vals {
		if len(v) > 0 {
			return v
		}
	}
	return nil
}

// firstStringSlice devolve a primeira lista não vazia.
func firstStringSlice(vals ...[]string) []string {
	for _, v := range vals {
		if len(v) > 0 {
			return v
		}
	}
	return nil
}

// getStringPtrFromMap devolve um *string tolerante a tipos comuns.
func getStringPtrFromMap(m map[string]any, keys ...string) *string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			return &s
		}
	}
	return nil
}

// Helpers
func boolPtr(b bool) *bool       { return &b }
func stringPtr(s string) *string { return &s }

func boolFromPtr[T any](obj *T, getter func(*T) *bool) *bool {
	if obj == nil {
		return nil
	}
	return getter(obj)
}

func intFromPtr[T any](obj *T, getter func(*T) *int) *int {
	if obj == nil {
		return nil
	}
	return getter(obj)
}

// mergeField devolve um campo de um nível possivelmente ausente (nil-safe),
// mantendo o padrão dos helpers acima.
func mergeField[T any, V any](obj *T, getter func(*T) *V) *V {
	if obj == nil {
		return nil
	}
	return getter(obj)
}

func stringFromPtr[T any](obj *T, getter func(*T) *string) *string {
	if obj == nil {
		return nil
	}
	return getter(obj)
}

func resolveBool(val *bool, parentVal *bool, defaultVal bool) bool {
	if val != nil {
		return *val
	}
	if parentVal != nil {
		return *parentVal
	}
	return defaultVal
}

func resolveBoolPtr(val *bool, parentVal *bool) *bool {
	if val != nil {
		return val
	}
	return parentVal
}

func resolveString(val *string, parentVal string) string {
	if val != nil {
		return *val
	}
	return parentVal
}

func resolveInt(val *int, parentVal int) int {
	if val != nil {
		return *val
	}
	return parentVal
}

func resolveIntPtr(val *int, parentVal int) *int {
	if val != nil {
		return val
	}
	if parentVal == 0 {
		return nil
	}
	return &parentVal
}

func parseAgentUpdatePolicy(raw map[string]any) selfupdate.Policy {
	policy := selfupdate.Policy{
		Enabled:                    getBoolFromMap(raw, "enabled", "isEnabled"),
		CheckOnStartup:             getBoolFromMap(raw, "checkOnStartup"),
		CheckPeriodically:          getBoolFromMap(raw, "checkPeriodically"),
		CheckOnSyncManifest:        getBoolFromMap(raw, "checkOnSyncManifest"),
		CheckEveryHours:            getIntFromMap(raw, "checkEveryHours", "checkEvery"),
		PreferredArtifactType:      getStringFromMap(raw, "preferredArtifactType", "artifactType"),
		RequireSignatureValidation: getBoolFromMap(raw, "requireSignatureValidation"),
	}
	return selfupdate.NormalizePolicy(policy)
}

// NormalizePSADTConfigDefaults aplica defaults à configuração PSADT.
func NormalizePSADTConfigDefaults(cfg *AgentPSADTConfig) {
	if cfg == nil {
		return
	}
	if cfg.Enabled == nil {
		cfg.Enabled = ptrBoolConfig(true)
	}
	if strings.TrimSpace(cfg.RequiredVersion) == "" {
		cfg.RequiredVersion = "4.1.8"
	}
	if cfg.AutoInstallModule == nil {
		cfg.AutoInstallModule = ptrBoolConfig(true)
	}
	if strings.TrimSpace(cfg.InstallSource) == "" {
		cfg.InstallSource = "powershell_gallery"
	}
	if cfg.ExecutionTimeoutSeconds == nil || *cfg.ExecutionTimeoutSeconds <= 0 {
		cfg.ExecutionTimeoutSeconds = ptrIntConfig(1800)
	}
	if strings.TrimSpace(cfg.FallbackPolicy) == "" {
		cfg.FallbackPolicy = "winget_then_choco"
	}
	if cfg.InstallOnStartup == nil {
		cfg.InstallOnStartup = ptrBoolConfig(true)
	}
	if cfg.InstallOnDemand == nil {
		cfg.InstallOnDemand = ptrBoolConfig(true)
	}
	if len(cfg.SuccessExitCodes) == 0 {
		cfg.SuccessExitCodes = []int{0, 3010}
	}
	if len(cfg.RebootExitCodes) == 0 {
		cfg.RebootExitCodes = []int{1641, 3010}
	}
	if strings.TrimSpace(cfg.TimeoutAction) == "" {
		cfg.TimeoutAction = "fail"
	}
	if strings.TrimSpace(cfg.UnknownExitCodePolicy) == "" {
		cfg.UnknownExitCodePolicy = "recoverable_failure"
	}
}

// NormalizeRolloutDefaults aplica defaults à configuração de rollout.
func NormalizeRolloutDefaults(cfg *AgentRolloutConfig) {
	if cfg == nil {
		return
	}
	if cfg.EnableNotifications == nil {
		cfg.EnableNotifications = ptrBoolConfig(true)
	}
	if cfg.EnableRequireConfirmation == nil {
		cfg.EnableRequireConfirmation = ptrBoolConfig(true)
	}
	if cfg.EnablePSADTBootstrap == nil {
		cfg.EnablePSADTBootstrap = ptrBoolConfig(true)
	}
	if cfg.EnableConsolidationEngine == nil {
		cfg.EnableConsolidationEngine = ptrBoolConfig(true)
	}
	cfg.CommandResultOfflineMode = NormalizeOfflineQueueMode(cfg.CommandResultOfflineMode)
	cfg.P2PTelemetryOfflineMode = NormalizeOfflineQueueMode(cfg.P2PTelemetryOfflineMode)
}

// NormalizeAgentHomeTab normaliza o id da aba inicial do agent: trim + lowercase
// e default "status" quando vazio. NÃO há allow-list duplicada aqui de propósito:
// a lista de valores aceitos é do servidor (AgentHomeTabCatalog, publicada na
// metadata de configuração) e o painel só ativa abas que conhece
// (AGENT_HOME_TAB_BUTTONS em app-init.js), caindo para "status" em id desconhecido.
func NormalizeAgentHomeTab(tab string) string {
	normalized := strings.ToLower(strings.TrimSpace(tab))
	if normalized == "" {
		return "status"
	}
	return normalized
}

// resolveAgentHomeTab resolve a aba inicial no formato hierárquico
// considerando apenas strings não vazias. Precedência: site > client > server.
func resolveAgentHomeTab(site *SiteConfiguration, cli *ClientConfiguration, srv *ServerConfiguration) string {
	if site != nil && site.AgentHomeTab != nil && strings.TrimSpace(*site.AgentHomeTab) != "" {
		return NormalizeAgentHomeTab(*site.AgentHomeTab)
	}
	if cli != nil && cli.AgentHomeTab != nil && strings.TrimSpace(*cli.AgentHomeTab) != "" {
		return NormalizeAgentHomeTab(*cli.AgentHomeTab)
	}
	if srv != nil {
		return NormalizeAgentHomeTab(srv.AgentHomeTab)
	}
	return "status"
}

func normalizeConsolidationConfigDefaults(cfg *AgentConsolidationConfig) {
	if cfg == nil {
		return
	}
	if len(cfg.Policies) == 0 {
		return
	}
	normalized := make([]AgentConsolidationPolicy, 0, len(cfg.Policies))
	for _, policy := range cfg.Policies {
		dataType := strings.TrimSpace(strings.ToLower(policy.DataType))
		if dataType == "" {
			continue
		}
		normalized = append(normalized, AgentConsolidationPolicy{
			DataType:   dataType,
			WindowMode: NormalizeConsolidationWindowMode(policy.WindowMode),
		})
	}
	cfg.Policies = normalized
}

func ptrBoolConfig(v bool) *bool {
	return &v
}
func ptrIntConfig(v int) *int {
	return &v
}

func getBoolFromMap(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return ToBool(v)
		}
	}
	return false
}
func getIntFromMap(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return ToInt(v)
		}
	}
	return 0
}
func getStringSliceFromMap(m map[string]any, key string) []string {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			if s := strings.TrimSpace(fmt.Sprint(e)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil
		}
		return []string{s}
	default:
		return nil
	}
}
func getBoolPtrFromMap(m map[string]any, keys ...string) *bool {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			b := ToBool(v)
			return &b
		}
	}
	return nil
}
func getIntPtrFromMap(m map[string]any, keys ...string) *int {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			i := ToInt(v)
			return &i
		}
	}
	return nil
}
func getStringFromMap(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return ""
}
func getIntSliceFromMap(m map[string]any, keys ...string) []int {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case []any:
			out := make([]int, 0, len(v))
			for _, item := range v {
				out = append(out, ToInt(item))
			}
			return out
		case []int:
			return append([]int(nil), v...)
		case string:
			text := strings.TrimSpace(v)
			if text == "" {
				return nil
			}
			parts := strings.Split(text, ",")
			out := make([]int, 0, len(parts))
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				out = append(out, ToInt(part))
			}
			return out
		default:
			return nil
		}
	}
	return nil
}

// NormalizeAgentBrandingConfig normalizes branding fields and enforces safe defaults.
func NormalizeAgentBrandingConfig(in AgentBrandingConfig) AgentBrandingConfig {
	out := DefaultAgentBrandingConfig()
	if appName := sanitizeBrandingText(in.ApplicationName); appName != "" {
		out.ApplicationName = appName
	}
	out.LogoURL = sanitizeBrandingURL(in.LogoURL, true)
	out.LogoLightURL = sanitizeBrandingURL(in.LogoLightURL, true)
	out.LogoDarkURL = sanitizeBrandingURL(in.LogoDarkURL, true)
	out.FaviconURL = sanitizeBrandingURL(in.FaviconURL, true)
	if c := normalizeBrandingHex(in.PrimaryColor); c != "" {
		out.PrimaryColor = c
	}
	if c := normalizeBrandingHex(in.SecondaryColor); c != "" {
		out.SecondaryColor = c
	}
	out.SidebarColor = normalizeBrandingHex(in.SidebarColor)
	out.HeaderColor = normalizeBrandingHex(in.HeaderColor)
	out.CompanyName = sanitizeBrandingText(in.CompanyName)
	out.CompanyWebsite = sanitizeBrandingURL(in.CompanyWebsite, false)
	out.SupportEmail = sanitizeBrandingText(in.SupportEmail)
	out.LoginSubtitle = sanitizeBrandingText(in.LoginSubtitle)
	out.LoginFooterText = sanitizeBrandingText(in.LoginFooterText)
	out.ShowLoginFeatureCards = in.ShowLoginFeatureCards
	return out
}

func parseAgentBrandingJSON(raw string) (AgentBrandingConfig, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return AgentBrandingConfig{}, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return AgentBrandingConfig{}, false
	}
	return parseAgentBrandingMap(m), true
}

func parseAgentBrandingMap(m map[string]any) AgentBrandingConfig {
	cfg := DefaultAgentBrandingConfig()
	if m == nil {
		return cfg
	}
	if v := getStringFromMapIfPresent(m, "applicationName"); v != "" {
		cfg.ApplicationName = v
	}
	cfg.LogoURL = getStringFromMapIfPresent(m, "logoUrl")
	cfg.LogoLightURL = getStringFromMapIfPresent(m, "logoLightUrl")
	cfg.LogoDarkURL = getStringFromMapIfPresent(m, "logoDarkUrl")
	cfg.FaviconURL = getStringFromMapIfPresent(m, "faviconUrl")
	if v := getStringFromMapIfPresent(m, "primaryColor"); v != "" {
		cfg.PrimaryColor = v
	}
	if v := getStringFromMapIfPresent(m, "secondaryColor"); v != "" {
		cfg.SecondaryColor = v
	}
	cfg.SidebarColor = getStringFromMapIfPresent(m, "sidebarColor")
	cfg.HeaderColor = getStringFromMapIfPresent(m, "headerColor")
	cfg.CompanyName = getStringFromMapIfPresent(m, "companyName")
	cfg.CompanyWebsite = getStringFromMapIfPresent(m, "companyWebsite")
	cfg.SupportEmail = getStringFromMapIfPresent(m, "supportEmail")
	cfg.LoginSubtitle = getStringFromMapIfPresent(m, "loginSubtitle")
	cfg.LoginFooterText = getStringFromMapIfPresent(m, "loginFooterText")
	if rawShow, ok := m["showLoginFeatureCards"]; ok && rawShow != nil {
		cfg.ShowLoginFeatureCards = ToBool(rawShow)
	}
	return NormalizeAgentBrandingConfig(cfg)
}

func getStringFromMapIfPresent(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func sanitizeBrandingText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func normalizeBrandingHex(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || s[0] != '#' {
		return ""
	}
	hexPart := s[1:]
	if len(hexPart) == 3 {
		for i := 0; i < 3; i++ {
			if !isHexDigit(hexPart[i]) {
				return ""
			}
		}
		return strings.ToLower(fmt.Sprintf("#%c%c%c%c%c%c", hexPart[0], hexPart[0], hexPart[1], hexPart[1], hexPart[2], hexPart[2]))
	}
	if len(hexPart) == 6 {
		for i := 0; i < 6; i++ {
			if !isHexDigit(hexPart[i]) {
				return ""
			}
		}
		return strings.ToLower(s)
	}
	return ""
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func sanitizeBrandingURL(raw string, allowInternalAssetPath bool) string {
	s := sanitizeBrandingText(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "\\") || strings.Contains(s, "..") || strings.HasPrefix(s, "//") {
		return ""
	}
	if allowInternalAssetPath && internalBrandingAssetPathRe.MatchString(s) {
		return s
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return s
	}
	return ""
}

func applyBrandingFallbackToNotificationBranding(cfg *AgentConfiguration) {
	if cfg == nil {
		return
	}
	if strings.TrimSpace(cfg.NotificationBranding.CompanyName) == "" {
		cfg.NotificationBranding.CompanyName = firstString(
			cfg.BrandingSettings.CompanyName,
			cfg.BrandingSettings.ApplicationName,
		)
	}
	if strings.TrimSpace(cfg.NotificationBranding.LogoURL) == "" {
		cfg.NotificationBranding.LogoURL = firstString(
			cfg.BrandingSettings.LogoURL,
			cfg.BrandingSettings.LogoLightURL,
			cfg.BrandingSettings.LogoDarkURL,
		)
	}
}

// ToInt converte um valor para int com tolerância a tipos comuns.
func ToInt(values ...any) int {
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

// ToBool converte um valor para bool com tolerância a tipos comuns.
func ToBool(values ...any) bool {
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
