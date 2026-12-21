package app

// Métodos RPC atendidos pelo serviço via IPC request/response
// (PLANO_SEPARACAO_SERVICO_UI.md, Fase C). A UI companion consulta o core
// que roda no serviço — sem abrir o SQLite do serviço (decisão D3).

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"discovery/app/core/runtimediag"
)

// handleIPCRequest processa um request RPC da UI (lado do serviço).
// payload contém "method" + parâmetros. Retorna o payload de resposta
// (com "ok", e "data"/"error").
func (a *App) handleIPCRequest(ctx context.Context, payload map[string]any) map[string]any {
	if a == nil || payload == nil {
		return map[string]any{"ok": false, "error": "app indisponível"}
	}
	method, _ := payload["method"].(string)
	// Gate de autenticação no dispatch: método mutante só executa com o
	// context autenticado anexado por IPCServer.authorizeRPC (canal admin +
	// token validado). Chamadas diretas/internas sem esse contexto são
	// recusadas — nenhum caminho executa mutação sem autenticação.
	if ipcRequestRequiresAdmin(method, payload) {
		if _, ok := ipcAuthFromContext(ctx); !ok {
			return map[string]any{
				"ok":    false,
				"error": "unauthorized",
				"code":  "ipc_unauthorized",
			}
		}
	}
	delete(payload, "method")
	switch method {
	case "p2p:peers":
		return a.ipcRPCP2PPeers()
	case "p2p:debug_status":
		return a.ipcRPCP2PDebugStatus()
	case "p2p:ztc_stats":
		return a.ipcRPCP2PZtcStats()
	case "p2p:refresh_catalog":
		return a.ipcRPCP2PRefreshCatalog()
	case "p2p:sync_bootstrap":
		return a.ipcRPCP2PSyncBootstrap()
	case "status:pending_counts":
		return a.ipcRPCPendingCounts()
	case "config:get":
		return a.ipcRPCConfigGet()
	case "config:set":
		return a.ipcRPCConfigSet(payload)
	case "branding:get":
		return a.ipcRPCBrandingGet()
	case "debug:get":
		return a.ipcRPCDebugGet()
	case "debug:set":
		return a.ipcRPCDebugSet(payload)
	case "debug:test":
		return a.ipcRPCDebugTest(payload)
	case "debug:realtime_status":
		return a.ipcRPCDebugRealtimeStatus()
	case "chat:get_config":
		return a.ipcRPCChatGetConfig()
	case "chat:set_config":
		return a.ipcRPCChatSetConfig(payload)
	case "chat:test_config":
		return a.ipcRPCChatTestConfig(payload)
	case "chat:send":
		return a.ipcRPCChatSend(payload)
	case "chat:stream":
		return a.ipcRPCChatStream(payload)
	case "chat:stream_images":
		return a.ipcRPCChatStreamImages(payload)
	case "chat:stop":
		return a.ipcRPCChatStop()
	case "chat:active":
		return a.ipcRPCChatActive()
	case "chat:clear":
		return a.ipcRPCChatClear()
	case "chat:history":
		return a.ipcRPCChatHistory()
	case "chat:tools":
		return a.ipcRPCChatTools()
	case "chat:register_tools":
		return a.ipcRPCChatRegisterTools()
	case "chat:answer_question":
		return a.ipcRPCChatAnswerQuestion(payload)
	case "chat:answer_a2ui_action":
		return a.ipcRPCChatAnswerA2uiAction(payload)
	case "supportchat:refresh":
		return a.ipcRPCSupportChatRefreshWithPayload(payload, false)
	case "supportchat:refresh_keeping_invite":
		return a.ipcRPCSupportChatRefreshWithPayload(payload, true)
	case "supportchat:send":
		return a.ipcRPCSupportChatSend(payload)
	case "supportchat:typing":
		return a.ipcRPCSupportChatTyping(payload)
	case "supportchat:upload":
		return a.ipcRPCSupportChatUpload(payload)
	case "supportchat:download":
		return a.ipcRPCSupportChatDownload(payload)
	case "supportchat:end":
		return a.ipcRPCSupportChatEnd(payload)
	case "supportchat:respond_invite":
		return a.ipcRPCSupportChatRespondInvite(payload)
	case "supportchat:reset":
		return a.ipcRPCSupportChatReset()
	case "supportchat:active_session":
		return a.ipcRPCSupportChatActiveSessionWithPayload(payload)
	case "supportchat:policy":
		return a.ipcRPCSupportChatPolicyWithPayload(payload)
	case "supportcall:request":
		return a.ipcRPCSupportCallRequest(ctx, payload)
	case "store:catalog":
		return a.ipcRPCStoreCatalog(payload)
	case "inventory:snapshot":
		return a.ipcRPCInventorySnapshot()
	case "memory:list":
		return a.ipcRPCMemoryList()
	case "memory:add":
		content, _ := payload["content"].(string)
		return a.ipcRPCMemoryAdd(content)
	case "memory:delete":
		id, _ := payload["id"].(float64)
		return a.ipcRPCMemoryDelete(int64(id))
	case "logs:tail":
		count, _ := payload["count"].(float64)
		return a.ipcRPCTailLogs(int(count))
	case "automation:state":
		return a.ipcRPCAutomationState()
	// Painel de sensores do modo debug: a UI é companion e NÃO roda o loop de
	// sensores (M5), então o retrato do motor tem de vir daqui. Sufixo
	// "_snapshot" não casa nenhum sufixo mutante de isIPCMutatingMethod
	// (:414-419), logo é LEITURA e não exige admin — igual a automation:state.
	case "sensors:debug_snapshot":
		return a.ipcRPCSensorsDebugSnapshot()
	case "sensors:run_now":
		return a.ipcRPCSensorsRunNow(ctx, payload)
	case "sensors:refresh_policy":
		return a.ipcRPCSensorsRefreshPolicy(ctx)
	case "updates:scan":
		return a.ipcRPCUpdatesScan()
	// Loja de apps (companion → serviço): a instalação roda no SERVIÇO, que é
	// SYSTEM. Antes a UI (Medium IL, sem admin) executava o instalador e o
	// msiexec machine-scope caía no prompt UAC de credenciais — inutilizável
	// para usuário não-administrador. Ver packageActionViaService.
	case "store:install":
		return a.ipcRPCStorePackageAction(payload, "install")
	case "store:uninstall":
		return a.ipcRPCStorePackageAction(payload, "uninstall")
	case "store:upgrade":
		return a.ipcRPCStorePackageAction(payload, "upgrade")
	case "store:upgrade_all":
		return a.ipcRPCStorePackageAction(payload, "upgrade_all")
	// Suporte / base de conhecimento (D3: a UI companion não abre o SQLite —
	// estes RPCs usam o SupportSvc do serviço, que tem o cache offline).
	case "support:agent_info":
		return a.ipcRPCSupportAgentInfo()
	case "support:agent_info_json":
		return a.ipcRPCSupportAgentInfoJSON()
	case "support:tickets":
		return a.ipcRPCSupportTicketListWithPayload(payload)
	case "support:ticket":
		return a.ipcRPCSupportTicket(payload)
	case "support:ticket_fields":
		return a.ipcRPCSupportTicketFields(payload)
	case "support:ticket_answers":
		return a.ipcRPCSupportTicketAnswers(payload)
	case "support:comments":
		return a.ipcRPCSupportComments(payload)
	case "support:options":
		return a.ipcRPCSupportOptionsWithPayload(payload)
	case "support:department_fields":
		return a.ipcRPCSupportDepartmentFields(payload)
	case "support:department_form_schema":
		return a.ipcRPCSupportDepartmentFormSchema(payload)
	case "support:workflow_states":
		return a.ipcRPCSupportWorkflowStatesWithPayload(payload)
	case "support:templates":
		return a.ipcRPCSupportTemplates()
	case "support:create":
		return a.ipcRPCSupportCreate(payload)
	case "support:ticket_attachment_upload":
		return a.ipcRPCSupportTicketAttachmentUpload(payload)
	case "support:ticket_attachment_download":
		return a.ipcRPCSupportTicketAttachmentDownload(payload)
	case "support:ticket_attachment_settings":
		return a.ipcRPCSupportTicketAttachmentSettings(payload)
	case "support:comment_attachment_upload":
		return a.ipcRPCSupportCommentAttachmentUpload(payload)
	case "support:comment_attachment_download":
		return a.ipcRPCSupportCommentAttachmentDownload(payload)
	case "support:comment_attachment_settings":
		return a.ipcRPCSupportCommentAttachmentSettings(payload)
	case "support:ticket_attachments_all":
		return a.ipcRPCSupportTicketAttachmentsAll(payload)
	case "support:ticket_attachment_save":
		return a.ipcRPCSupportTicketAttachmentSave(payload)
	case "support:machine_diagnostic":
		md, err := a.GetMachineDiagnosticSnapshot()
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "data": map[string]any{"markdown": md}}
	case "support:comment_attachment_save":
		return a.ipcRPCSupportCommentAttachmentSave(payload)
	case "support:comment_add":
		return a.ipcRPCSupportAddComment(payload)
	case "support:comment_add_legacy":
		return a.ipcRPCSupportAddCommentLegacy(payload)
	case "support:close":
		return a.ipcRPCSupportClose(payload)
	case "support:reopen":
		return a.ipcRPCSupportReopen(payload)
	case "support:rate":
		return a.ipcRPCSupportRate(payload)
	case "support:agent_tickets":
		return a.ipcRPCSupportAgentTickets()
	case "support:agent_ticket":
		return a.ipcRPCSupportAgentTicket(payload)
	case "support:agent_ticket_create":
		return a.ipcRPCSupportAgentTicketCreate(payload)
	case "support:agent_ticket_close":
		return a.ipcRPCSupportAgentTicketClose(payload)
	case "support:agent_comment_add":
		return a.ipcRPCSupportAgentCommentAdd(payload)
	case "knowledge:list":
		return a.ipcRPCKnowledgeList()
	case "knowledge:articles":
		return a.ipcRPCKnowledgeArticles(payload)
	case "knowledge:article":
		return a.ipcRPCKnowledgeArticle(payload)
	case "knowledge:pages":
		return a.ipcRPCKnowledgePages(payload)
	case "knowledge:image":
		return a.ipcRPCKnowledgeImage(payload)
	case "knowledge:refresh":
		return a.ipcRPCKnowledgeRefresh()
	case "diag:runtime":
		return a.ipcRPCRuntimeDiag()
	case "files:list":
		return a.ipcRPCFilesList(ctx)
	case "files:download_url":
		return a.ipcRPCFilesDownloadURL(ctx, payload)
	case "portal:getPolicy":
		return a.ipcRPCPortalGetPolicy(ctx)
	case "portal:ssoStart":
		return a.ipcRPCPortalSSOStart(payload)
	case "portal:ssoExchange":
		return a.ipcRPCPortalSSOExchange(payload)
	case "portal:ssoRefresh":
		return a.ipcRPCPortalSSORefresh(payload)
	case "portal:ssoLogout":
		return a.ipcRPCPortalSSOLogout(payload)
	case "portal:adAssert":
		return a.ipcRPCPortalADAssert(ctx, payload)
	default:
		return map[string]any{"ok": false, "error": "método desconhecido: " + method}
	}
}

// ipcRPCPendingCounts expõe os contadores de outbox (usados por GetStatusOverview).
func (a *App) ipcRPCPendingCounts() map[string]any {
	out := map[string]any{"ok": true, "data": map[string]any{}}
	if a.CoreAgent.DB == nil {
		return out
	}
	agentID := a.getDebugConfigInternal().AgentID
	if agentID == "" {
		return out
	}
	data := out["data"].(map[string]any)
	if n, err := a.CoreAgent.DB.CountPendingCommandResultOutbox(agentID); err == nil {
		data["pendingCommandResults"] = n
	}
	if n, err := a.CoreAgent.DB.CountPendingP2PTelemetryOutbox(agentID); err == nil {
		data["pendingP2PTelemetry"] = n
	}
	return out
}

// ipcRPCRuntimeDiag expõe a fotografia de memória do runtime Go do processo que
// atende o RPC (o SERVIÇO, no modo companion). É o canal de medição em campo das
// otimizações de RAM: sem ele não havia como ver heap/GC do processo real.
func (a *App) ipcRPCRuntimeDiag() map[string]any {
	return map[string]any{"ok": true, "data": runtimediag.Take()}
}

// ipcRPCConfigGet devolve a configuração do agente (parseada do cache raw).
func (a *App) ipcRPCConfigGet() map[string]any {
	cfg := a.GetAgentConfiguration()
	return map[string]any{"ok": true, "data": map[string]any{"configuration": cfg}}
}

// ipcRPCBrandingGet devolve o payload de branding (com logos data-URI já em cache no serviço).
func (a *App) ipcRPCBrandingGet() map[string]any {
	return map[string]any{"ok": true, "data": map[string]any{"branding": a.GetAgentBranding()}}
}

// ipcRPCInventorySnapshot devolve o último inventário em cache.
func (a *App) ipcRPCInventorySnapshot() map[string]any {
	if inv, ok := a.InvCache.Get(); ok {
		return map[string]any{"ok": true, "data": map[string]any{"inventory": inv}}
	}
	return map[string]any{"ok": true, "data": map[string]any{}}
}

// ipcRPCMemoryList lista Memory Notes (DB único — decisão D3).
func (a *App) ipcRPCMemoryList() map[string]any {
	if a.MemorySvc == nil {
		return map[string]any{"ok": false, "error": "memory service indisponível"}
	}
	notes, err := a.MemorySvc.GetLocalMemories()
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "data": map[string]any{"notes": notes}}
}

// ipcRPCMemoryAdd cria uma Memory Note.
func (a *App) ipcRPCMemoryAdd(content string) map[string]any {
	if a.MemorySvc == nil {
		return map[string]any{"ok": false, "error": "memory service indisponível"}
	}
	note, err := a.MemorySvc.AddLocalMemory(content)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "data": map[string]any{"note": note}}
}

// ipcRPCMemoryDelete remove uma Memory Note.
func (a *App) ipcRPCMemoryDelete(id int64) map[string]any {
	if a.MemorySvc == nil {
		return map[string]any{"ok": false, "error": "memory service indisponível"}
	}
	if err := a.MemorySvc.DeleteLocalMemory(id); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true}
}

// ipcRPCTailLogs devolve as últimas linhas de log do serviço
// (PLANO_SEPARACAO_SERVICO_UI.md §0.4 — RPCs pendentes). A UI companion
// visualiza os logs do core que roda no serviço sem acesso direto ao DB.
func (a *App) ipcRPCTailLogs(count int) map[string]any {
	if count <= 0 {
		count = 100
	}
	if count > 2000 {
		count = 2000
	}
	lines := a.Logs.GetAll()
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return map[string]any{"ok": true, "data": map[string]any{"lines": lines}}
}

// ipcRPCAutomationState devolve o estado do motor de automação do serviço.
// Serializado como JSON bruto para não acoplar o contrato IPC ao tipo
// AutomationStateView da UI (frontend reidrata via JSON).
func (a *App) ipcRPCAutomationState() map[string]any {
	if a.AutomationSvc == nil {
		return map[string]any{"ok": false, "error": "automation service indisponível"}
	}
	view := a.GetAutomationState()
	raw, err := json.Marshal(view)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "data": map[string]any{"state": json.RawMessage(raw)}}
}

// ipcRPCSensorsDebugSnapshot devolve o retrato do motor de sensores DO SERVIÇO.
//
// Existe porque, desde a refatoração M5, a UI companion não inicia o
// runSensorsLoop (app.go: RunCore retorna antes do runStagedStartup no ramo
// companion): o AutomationSvc da UI existe mas nunca coleta, e ler só ele
// deixava o painel permanentemente vazio enquanto o serviço coletava normal.
//
// Serializado como JSON bruto pelo mesmo motivo de ipcRPCAutomationState: não
// acoplar o contrato IPC ao tipo da UI.
//
// LEITURA PURA: nunca devolve erro de transporte por ausência de motor — um
// snapshot vazio e válido é mais útil ao painel que um erro, e o motivo vai em
// Engine.LastError. Só falha se o marshal do JSON falhar (não deve ocorrer).
func (a *App) ipcRPCSensorsDebugSnapshot() map[string]any {
	if a == nil {
		return map[string]any{"ok": false, "error": "app indisponível"}
	}
	snapshot := a.SensorDebugSnapshotCore()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "data": map[string]any{"snapshot": json.RawMessage(raw)}}
}

// ipcRPCUpdatesScan roda a checagem de atualizações (winget/choco) NO serviço
// (decisão D2 — winget/updates rodam no serviço; a UI só exibe). Operação
// potencialmente lenta: se o scan passar do timeout padrão do bridge (10s), o
// Request da UI expira — por isso o resultado também é emitido como evento
// "updates:list" para as UIs conectadas, garantindo entrega tardia.
func (a *App) ipcRPCUpdatesScan() map[string]any {
	if err := a.requireUpdatesSvc(); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	// Marca o INÍCIO do scan (não a entrega). A UI usa esta marca para
	// descartar eventos de scans antigos que terminem depois de uma
	// atualização ou de uma verificação mais nova, sem perder a entrega
	// tardia quando o Request expira antes do scan acabar.
	scanStartedAt := time.Now().UnixMilli()
	items, err := a.GetPendingUpdates()
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	// Entrega tardia (revisão 4 — bug B8): o evento cobre o caso do Request
	// da UI ter expirado enquanto o scan continuava no serviço.
	a.EmitEvent("updates:list", updatesListEventArgs(raw, scanStartedAt)...)
	return map[string]any{"ok": true, "data": map[string]any{"updates": json.RawMessage(raw)}}
}

// updatesListEventArgs mantém o formato chave/valor consumido pelo frontend e
// acrescenta o início do scan para ordenar entregas assíncronas.
func updatesListEventArgs(raw []byte, scanStartedAt int64) []any {
	return []any{"updates", json.RawMessage(raw), "scanStartedAt", scanStartedAt}
}

// ipcRPCStorePackageAction executa uma ação da loja NO SERVIÇO (lado SYSTEM).
//
// Por que no serviço: a UI companion roda na sessão do usuário com a mesma
// identidade dele (Medium IL, sem admin). Um MSI machine-scope (ex.: VLC,
// wix) exige elevação; executado da UI o Windows abre o prompt UAC de
// credenciais — que um usuário padrão não consegue responder. O serviço já
// roda como SYSTEM e já executa instalações (automação/updates), então a UI
// apenas PEDE a operação; o policy da loja (resolveAllowed) continua sendo
// aplicado aqui, no serviço, antes de qualquer execução para install/uninstall/
// upgrade. upgrade_all ("atualizar tudo") não tem allowlist — é o mesmo
// comportamento do botão que já existia na UI, agora executado pelo serviço.
//
// Escopo do RPC: só o id do pacote (sem comando livre) — não é um "exec as
// SYSTEM" genérico. A autenticação é do canal admin (só a UI instalada).
func (a *App) ipcRPCStorePackageAction(payload map[string]any, action string) map[string]any {
	if err := a.requireInventorySvc(); err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	id, _ := payload["id"].(string)
	id = strings.TrimSpace(id)
	if id == "" && action != "upgrade_all" {
		return map[string]any{"ok": false, "error": "id do pacote é obrigatório"}
	}
	var out string
	var err error
	switch action {
	case "install":
		out, err = a.InventorySvc.Install(id)
	case "uninstall":
		out, err = a.InventorySvc.Uninstall(id)
	case "upgrade":
		out, err = a.InventorySvc.Upgrade(id)
	case "upgrade_all":
		out, err = a.InventorySvc.UpgradeAll()
	default:
		return map[string]any{"ok": false, "error": "ação de loja desconhecida: " + action}
	}
	data := map[string]any{"output": out}
	if err != nil {
		// Erro de DOMÍNIO (política, download, instalador) — devolvido à UI
		// como desfecho definitivo; a UI NÃO repete localmente (repetir
		// duplicaria a instalação e cairia de novo no UAC).
		return map[string]any{"ok": false, "error": err.Error(), "data": data}
	}
	return map[string]any{"ok": true, "data": data}
}

// ── P2P / Zero Touch (companion → serviço) ──
// A UI companion não tem coordenador P2P local (ele roda no serviço); estes
// RPCs alimentam a página de Status: "Agentes P2P conectados", "P2P ativo",
// "Bytes P2P (up / down)" e "Zero Touch" (provisionados).

// ipcRPCP2PPeers devolve os peers descobertos pelo core do serviço.
func (a *App) ipcRPCP2PPeers() map[string]any {
	if a.P2PCoord == nil {
		return map[string]any{"ok": true, "data": []P2PPeerView{}}
	}
	return map[string]any{"ok": true, "data": a.P2PCoord.GetPeers()}
}

// ipcRPCP2PDebugStatus devolve o estado do coordinator P2P do serviço
// (active + metrics.bytesServed/bytesDownloaded).
func (a *App) ipcRPCP2PDebugStatus() map[string]any {
	if a.P2PCoord == nil {
		return map[string]any{"ok": true, "data": P2PDebugStatus{}}
	}
	return map[string]any{"ok": true, "data": a.P2PCoord.GetStatus()}
}

// ipcRPCP2PZtcStats devolve as estatísticas de auto-provisioning (Zero Touch
// provisionados) acumuladas pelo coordinator do serviço.
func (a *App) ipcRPCP2PZtcStats() map[string]any {
	if a.P2PCoord == nil {
		return map[string]any{"ok": true, "data": P2PAutoProvisioningStats{RecentEvents: []P2POnboardingAuditEvent{}}}
	}
	return map[string]any{"ok": true, "data": a.GetAutoProvisioningStats()}
}

func (a *App) ipcRPCP2PRefreshCatalog() map[string]any {
	a.RefreshP2PPeerCatalog()
	return map[string]any{"ok": true}
}

func (a *App) ipcRPCP2PSyncBootstrap() map[string]any {
	summary, err := a.SyncP2PBootstrapNow()
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	return map[string]any{"ok": true, "data": summary}
}
