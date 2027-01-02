package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	"discovery/app/core/remotedebug"
	"discovery/app/core/remotesession"
)

// handleAgentRuntimeCommand é o router central de comandos recebidos do servidor
// (via NATS/agentconn). Cada domínio é delegado para seu handler específico:
//   - update/selfupdate        → agent_commands_update.go
//   - notification/notify      → agent_commands_notification.go
//   - restart/reboot/shutdown  → agent_commands_power.go
//   - remote session           → agent_commands_remotesession.go
//   - remote debug             → core/remotedebug
//   - nats.reconnect           → agent_commands_natsreconnect.go (transferência de site)
//   - decommissionagent        → agent_commands_decommission.go (desinstalação NSIS)
//   - recovery                 → agent_commands_recovery.go (limpeza + restart)
//   - servicecontrol           → service_commands.go (guard fail-closed em core/sysctrl)
//
// Retorna (handled, exitCode, output, errText) no contrato do agentconn.
func (a *App) handleAgentRuntimeCommand(parent context.Context, cmdType string, payload any) (bool, int, string, string) {
	cmdType = strings.ToLower(strings.TrimSpace(cmdType))
	if isScriptCommandType(cmdType) {
		a.Logs.Append("[cmd] recebido: cmdType=\"script\" (payload omitido por seguranca)")
	} else {
		a.Logs.Append(fmt.Sprintf("[cmd] recebido: cmdType=%q payload=%v", cmdType, remotedebug.TruncatePayloadForLog(payload)))
	}

	if cmdType == "nats.reconnect" {
		return a.handleNatsReconnectCommand(parent, payload)
	}

	if cmdType == "p2ppreload" {
		return a.handleP2pPreloadCommand(parent, payload)
	}

	// Sensores: coleta imediata ("executar agora" do console).
	if isRunSensorsCommandType(cmdType) {
		return a.handleRunSensorsCommand(parent, payload)
	}

	// Probe de rede (SNMP/ICMP/TCP): descoberta sob demanda no site ativo.
	if isNetworkProbeDiscoverCommandType(cmdType) {
		return a.handleNetworkProbeDiscoverCommand(parent, payload)
	}

	// Scripts de automação (RunNow / teste ao vivo / dry-run).
	if isScriptCommandType(cmdType) {
		return a.handleScriptCommand(parent, payload)
	}

	if cmdType == "update" || cmdType == "selfupdate" {
		if a.SelfUpdater != nil {
			updateCmd, parseErr := parseAgentUpdateCommand(payload)
			if parseErr != nil {
				a.Logs.Append(fmt.Sprintf("[selfupdate] erro ao parsear payload: %v — fallback para check forcado", parseErr))
			}

			// Se o servidor enviou action=install com URL direta, faz download e instala imediatamente.
			if updateCmd.Action == "install" && updateCmd.DownloadURL() != "" {
				a.Logs.Append(fmt.Sprintf("[selfupdate] install direto: version=%s url=%s", updateCmd.VersionValue(), updateCmd.DownloadURL()))
				if err := a.SelfUpdater.InstallFromURL(parent, updateCmd.VersionValue(), updateCmd.DownloadURL()); err != nil {
					return true, 1, "", fmt.Sprintf("self-update install direto falhou: %v", err)
				}
				return true, 0, "self-update install direto iniciado com sucesso", ""
			}

			// Fallback: check-update ou install sem URL → usa manifest da API.
			a.Logs.Append("[selfupdate] comando update recebido via NATS — iniciando check forcado")
			if err := a.SelfUpdater.CheckAndUpdate(parent, true); err != nil {
				return true, 1, "", fmt.Sprintf("self-update falhou: %v", err)
			}
			return true, 0, "self-update iniciado com sucesso", ""
		}
		// selfUpdater não inicializado: cai no bloco legacy abaixo
	}

	if isPsadtAlertCommandType(cmdType) {
		p, err := parsePsadtAlertPayload(payload)
		if err != nil {
			return true, 2, "", err.Error()
		}
		exitCode, output, errText := a.handlePsadtAlert(parent, p)
		return true, exitCode, output, errText
	}

	if isTicketChatInviteCommandType(cmdType) {
		handled, exitCode, output, errText := a.handleTicketChatInviteCommand(parent, payload)
		return handled, exitCode, output, errText
	}

	if isNotificationDispatchCommandType(cmdType) {
		req, err := parseNotificationDispatchPayload(payload)
		if err != nil {
			return true, 2, "", err.Error()
		}
		resp := a.DispatchNotification(req)
		body, _ := json.Marshal(resp)
		switch resp.Result {
		case "approved":
			return true, 0, string(body), ""
		case "denied":
			return true, 10, string(body), "usuario negou a notificacao"
		case "timeout_policy_applied":
			return true, 124, string(body), "timeout de confirmacao"
		default:
			if resp.Accepted {
				return true, 0, string(body), ""
			}
			return true, 1, string(body), strings.TrimSpace(resp.Message)
		}
	}

	if isAgentUpdateCommandType(cmdType) {
		updateCmd, parseErr := parseAgentUpdateCommand(payload)
		if parseErr != nil {
			action, _, _ := parseAgentUpdatePayload(payload)
			updateCmd = agentUpdateCommand{Action: action}
		}

		switch updateCmd.Action {
		case "install":
			if a.SelfUpdater == nil {
				return true, 2, "", "self-updater nao inicializado"
			}
			if updateCmd.DownloadURL() == "" {
				// Sem URL: tenta via manifest
				a.Logs.Append("[selfupdate] install sem URL — usando manifest da API")
				if err := a.SelfUpdater.CheckAndUpdate(parent, true); err != nil {
					return true, 1, "", fmt.Sprintf("self-update falhou: %v", err)
				}
				return true, 0, "self-update iniciado com sucesso (via manifest)", ""
			}
			a.Logs.Append(fmt.Sprintf("[selfupdate] install direto (alias): version=%s url=%s", updateCmd.VersionValue(), updateCmd.DownloadURL()))
			if err := a.SelfUpdater.InstallFromURL(parent, updateCmd.VersionValue(), updateCmd.DownloadURL()); err != nil {
				return true, 1, "", fmt.Sprintf("self-update install direto falhou: %v", err)
			}
			return true, 0, "self-update install direto iniciado com sucesso", ""
		case "", "check-update", "force-check":
			if err := a.requestAgentUpdateCheck(parent, "command:"+updateCmd.Action); err != nil {
				return true, 1, "", err.Error()
			}
			return true, 0, "self-update check solicitado", ""
		default:
			return true, 2, "", "acao de update nao suportada"
		}
	}

	// ── Power Actions: restart / shutdown ──
	// Fluxo atual:
	//
	//   notifyUser=true (aviso Fluent com contador):
	//     restart → RestartPrompt do PSADT: contador SEM adiamento
	//     shutdown → Welcome com contador; force=true remove o botao "Adiar"
	//     1. showPSADTFluentPowerCountdown → "handled"/"proceed"/"defer"/"fallback"
	//     2. OK / fim do contador → executeSystemPowerAction imediato
	//     3. Adiar (somente force=false) → scheduleDeferredRestart
	//     4. PSADT indisponivel → fallback para DispatchNotification; com
	//        force=true o usuario nao bloqueia (executa mesmo se negar)
	//
	//   notifyUser=false (sem aviso):
	//     1. timer interno do agente e executeSystemPowerAction com /t 0 —
	//        NENHUM dialogo nativo do Windows (o /t N>0 e que o exibia)
	//
	if isPowerActionCommandType(cmdType) {
		pp := parsePowerCommandPayload(payload)
		action := resolvePowerVerb(cmdType, pp)

		// Comando genérico "poweraction": cada verbo tem fluxo próprio, sem o
		// contador/adiamento do PSADT — ver handleDirectPowerAction. Verbos
		// desconhecidos viram falha tipada lá dentro (a API valida, mas o agent
		// é fail-safe e um verbo inesperado NUNCA pode cair no fluxo legado).
		if cmdType == "poweraction" {
			return a.handleDirectPowerAction(parent, action, pp)
		}
		if pp.DelaySeconds <= 0 {
			if pp.Force {
				pp.DelaySeconds = 60
			} else {
				pp.DelaySeconds = 300 // normal: 5 min para usuário reagir
			}
		}
		// Defaults de defer
		if pp.DeferMinutes <= 0 {
			pp.DeferMinutes = 60
		}
		if pp.MaxDefers <= 0 {
			pp.MaxDefers = 3
		}

		// ── Janela de manutenção: comando INTERATIVO nunca é adiado ──
		// A janela vale para automação/patch e autoupdate; um pedido de
		// power vindo do console executa AGORA mesmo fora da janela. Quando
		// ela está ativa e estamos fora, apenas registra WARN (a janela foi
		// ignorada) — antes o comando era adiado para deferred_to_window,
		// um beco sem saída que nunca executava e ainda devolvia
		// exitCode=0 (sucesso falso) ao servidor. force=true segue
		// executando sempre (agora redundante: interativo nunca adia).
		a.warnInteractivePowerOutsideMaintenanceWindow(action)

		// Cancela qualquer deferred restart ou power silencioso pendente se
		// receber um novo comando de power.
		a.cancelDeferredRestart()
		a.cancelSilentPowerAction()

		if pp.NotifyUser {
			// ── AVISO FLUENTE: mensagem + contador visivel ──
			a.Logs.Append(fmt.Sprintf("[agent] %s-action [NOTIFY] delay=%ds force=%t — aviso Fluent com contador", action, pp.DelaySeconds, pp.Force))
			// Hook de teste (powerCountdownHook) quando definido; produção usa
			// o countdown nativo real (PSADT).
			var result string
			if powerCountdownHook != nil {
				result = powerCountdownHook(a, action, pp.DelaySeconds, pp.Message, pp.Force)
			} else {
				result = a.showNativePowerCountdown(action, pp.DelaySeconds, pp.Message, pp.Force)
			}
			switch result {
			case "proceed":
				// OK ou contador terminou: executa imediatamente (o contador ja
				// deu o prazo). O output sai no contrato JSON (executed/failed).
				exitCode, output, errText := a.executePowerWithContract(parent, action, pp.Force, pp.Message)
				return true, exitCode, output, errText

			case "defer":
				a.scheduleDeferredRestart(action, pp)
				return true, 0, deferredByUserOutput(action, 1, pp.MaxDefers, pp.DeferMinutes), ""

			default:
				// "fallback" — PSADT indisponível: usa o pipeline nativo de notificação.
				a.Logs.Append(fmt.Sprintf("[agent] %s-action [FALLBACK] PSADT indisponível — usando DispatchNotification", action))
				notifTimeout := pp.DelaySeconds
				if notifTimeout < 60 {
					notifTimeout = 60
				}
				notifResp := a.DispatchNotification(NotificationDispatchRequest{
					NotificationID: fmt.Sprintf("restart-%d", time.Now().UnixNano()),
					Title:          "Reinicialização Necessária",
					Message:        pp.Message,
					Mode:           "require_confirmation",
					Severity:       "high",
					EventType:      "system_restart",
					Layout:         "modal",
					TimeoutSeconds: notifTimeout,
				})

				if pp.Force {
					// 'Forcar' ativo: o usuario nao pode bloquear a acao. Executa
					// mesmo se negou/expirou o aviso.
					a.Logs.Append(fmt.Sprintf("[agent] %s-action [FORCE] aviso respondeu %q — prosseguindo (force)", action, notifResp.Result))
					exitCode, output, errText := a.executePowerWithContract(parent, action, pp.Force, pp.Message)
					return true, exitCode, output, errText
				}
				if notifResp.Result == "approved" {
					exitCode, output, errText := a.executePowerWithContract(parent, action, pp.Force, pp.Message)
					return true, exitCode, output, errText
				}
				return true, 10, newPowerOutput("denied", action, "usuário negou a reinicialização").line(), "usuário negou a reinicialização"
			}
		}

		// ── SEM AVISO: timer interno, SEM notificação nativa do Windows ──
		// O /t N>0 do shutdown.exe é o que exibe o diálogo nativo; por isso o
		// atraso passa a ser contado pelo agente e o SO é acionado com /t 0.
		strategy := resolvePowerStrategy(pp)
		a.Logs.Append(fmt.Sprintf("[agent] %s-action [SILENT] delay=%ds force=%t mode=%d — sem notificação nativa", action, pp.DelaySeconds, pp.Force, strategy.Mode))
		// Reboot coordenado: se rebootGraceSeconds > 0, mostra o toast local
		// "Reboot agendado pela TI em Ns — salve seu trabalho" e garante que o
		// timer silencioso respeite o grace (0 = sem aviso: imediato como hoje).
		if grace := a.rebootGraceSeconds(); grace > 0 {
			a.notifyRebootGrace(action, grace)
			if pp.DelaySeconds < grace {
				pp.DelaySeconds = grace
			}
		}
		if pp.DelaySeconds > 0 {
			a.scheduleSilentPowerAction(action, pp)
			msg := fmt.Sprintf("%s agendado silenciosamente em %ds (sem aviso nativo)", action, pp.DelaySeconds)
			out := newPowerOutput("scheduled", action, msg)
			out.DelaySeconds = pp.DelaySeconds
			return true, 0, out.line(), ""
		}
		exitCode, output, errText := a.executePowerWithContract(parent, action, pp.Force, "")
		return true, exitCode, output, errText
	}

	// Descomissionamento remoto: o painel moveu o agente para a lixeira e pediu
	// a desinstalação desta máquina (uninstaller NSIS silencioso). Fica ANTES do
	// guard de RemoteDebug — a desinstalação não depende do debug remoto e não
	// pode cair no fallback de "tipo de comando desconhecido".
	if isAgentDecommissionCommandType(cmdType) {
		return a.handleAgentDecommissionCommand(parent, payload)
	}

	// Recuperação de fábrica: apaga a configuração local (preservando token e
	// endereço do servidor), limpa o cache P2P e reinicia o serviço. Fica
	// também ANTES do guard de RemoteDebug — depende de elevação, não de
	// debug remoto, e não pode cair no fallback de "tipo desconhecido".
	if isAgentRecoveryCommandType(cmdType) {
		return a.handleAgentRecoveryCommand(parent, payload)
	}

	if a == nil || a.RemoteDebug == nil {
		return false, 0, "", ""
	}

	// ── Remote Session Commands (acesso remoto nativo) ──
	if isRemoteSessionCommandType(cmdType) {
		if parent == nil {
			parent = context.Background()
		}
		parsedPayload := parseAnyMap(payload)
		if parsedPayload == nil {
			log.Printf("[remote-session] ERRO: parseAnyMap retornou nil para cmdType=%s\n", cmdType)
			return true, 1, "", "remotesession: payload invalido (nao eh JSON object)"
		}
		sid := payloadString(parsedPayload, "sessionId")
		act := strings.ToLower(payloadString(parsedPayload, "action"))
		kind := remotesession.ParseRemoteSessionKind(parsedPayload["kind"])

		// Modo serviço (SYSTEM, sessão 0):
		// - Sessões headless (files, processes, proxy, rdp) executam in-process
		//   via a.RemoteSessionMgr sem exigir desktop interativo nem worker.
		// - Sessões interativas (screen, all, terminal) exigem desktop/sessão
		//   interativa e são roteadas para o worker SYSTEM spawnado pelo serviço.
		if a.RuntimeFlags.ServiceMode {
			// Em plataformas não-Windows (Linux headless) não existe sessão 0 nem
			// worker interativo Win32: todo comando de sessão remota (terminal,
			// files, processes, services e rejeição explícita de screen/all) vai
			// diretamente para o RemoteSessionMgr in-process.
			if runtime.GOOS != "windows" {
				if a.RemoteSessionMgr == nil {
					log.Printf("[remote-session] ERRO: remoteSessionMgr nil em ServiceMode — sessao %s (%s)\n", sid, kind)
					return true, 1, "", "remote session manager nao inicializado"
				}
				handled, errMsg := a.RemoteSessionMgr.HandleCommand(parent, parsedPayload)
				if handled {
					return true, 0, "ok", errMsg
				}
				return true, 1, "", "remotesession: " + errMsg
			}
			switch {
			case act == "stop":
				if a.RemoteSessionMgr != nil && sid != "" && a.RemoteSessionMgr.HasSession(sid) {
					refreshServiceRemoteConsentRuntime(a)
					handled, errMsg := a.RemoteSessionMgr.HandleCommand(parent, parsedPayload)
					if handled {
						return true, 0, "ok", errMsg
					}
					return true, 1, "", "remotesession: " + errMsg
				}
				stopRemoteSessionWorker(sid)
				return true, 0, "ok", ""

			case act == "start":
				if isInteractiveRemoteSessionKind(kind) || requiresInteractiveConsentOrBanner(kind, parsedPayload) {
					// Injeta o token VIVO em memória no payload do worker (bug
					// 2026-09-20): o worker lia o token do debug_config.json, que fica
					// VELHO após a rotação P2P (persistida só no config.json).
					injectWorkerRuntimeHints(a, parsedPayload)
					if err := spawnRemoteSessionWorker(parent, parsedPayload); err != nil {
						log.Printf("[remote-session] ERRO: worker não spawnado — sessao %s (%s): %v\n", sid, act, err)
						return true, 1, "", "remote session sem sessão interativa: " + err.Error()
					}
					return true, 0, "ok", ""
				}
				if isHeadlessRemoteSessionKind(kind) {
					if a.RemoteSessionMgr == nil {
						log.Printf("[remote-session] ERRO: remoteSessionMgr nil em ServiceMode — sessao %s (%s)\n", sid, kind)
						return true, 1, "", "remote session manager nao inicializado"
					}
					refreshServiceRemoteConsentRuntime(a)
					handled, errMsg := a.RemoteSessionMgr.HandleCommand(parent, parsedPayload)
					if handled {
						return true, 0, "ok", errMsg
					}
					return true, 1, "", "remotesession: " + errMsg
				}
				if a.RemoteSessionMgr != nil {
					if _, errMsg := a.RemoteSessionMgr.HandleCommand(parent, parsedPayload); errMsg != "" {
						return true, 1, "", "remotesession: " + errMsg
					}
				}
				return true, 1, "", "remotesession: kind não suportado: " + kind

			default:
				if a.RemoteSessionMgr != nil && sid != "" && a.RemoteSessionMgr.HasSession(sid) {
					handled, errMsg := a.RemoteSessionMgr.HandleCommand(parent, parsedPayload)
					if handled {
						return true, 0, "ok", errMsg
					}
					return true, 1, "", "remotesession: " + errMsg
				}
				if hasActiveRemoteSessionWorker(sid) {
					injectWorkerRuntimeHints(a, parsedPayload)
					if err := spawnRemoteSessionWorker(parent, parsedPayload); err != nil {
						log.Printf("[remote-session] ERRO: worker não respondeu — sessao %s (%s): %v\n", sid, act, err)
						return true, 1, "", "remote session sem sessão interativa: " + err.Error()
					}
					return true, 0, "ok", ""
				}
				return true, 1, "", "remotesession: sessao nao encontrada"
			}
		}

		// ── UI companion (Medium integrity): repassa para o serviço (SYSTEM) ──
		// A sessão rodando NESTE processo injeta input com token Medium — o
		// UIPI descarta SendInput em janelas de integridade maior (o
		// Gerenciador de Tarefas tem autoElevate no manifesto e roda SEMPRE
		// High: cliques/teclas do controle remoto não chegam nele). Com o
		// serviço presente, quem spawna o worker como SYSTEM na sessão
		// interativa é o serviço (ipc_app_integration IPCMsgRemoteSession).
		if a.ipcClient != nil {
			if err := a.ipcClient.Send(NewIPCMessage(IPCMsgRemoteSession, parsedPayload)); err == nil {
				log.Printf("[remote-session] repassado ao serviço via IPC (worker SYSTEM): sessionId=%s action=%s\n", sid, act)
				return true, 0, "ok", ""
			}
			log.Printf("[remote-session] IPC do serviço indisponível — executando in-process (Medium: input em janelas elevadas NÃO funcionará)\n")
		}

		if a.RemoteSessionMgr == nil {
			log.Printf("[remote-session] ERRO: remoteSessionMgr nil — nao inicializado\n")
			return true, 1, "", "remote session manager nao inicializado"
		}
		log.Printf("[remote-session] dispatch: cmdType=%s sessionId=%s action=%s\n",
			cmdType, sid, act)
		handled, errMsg := a.RemoteSessionMgr.HandleCommand(parent, parsedPayload)
		if handled {
			if errMsg != "" {
				log.Printf("[remote-session] comando processado com mensagem: %s\n", errMsg)
			}
			return true, 0, "ok", errMsg
		}
		// Retorna handled=true mesmo em caso de erro (ex: payload string em vez de map,
		// action ausente ou desconhecida) para evitar que o payload JSON seja executado
		// como comando shell via cmd /C no fallback de executeCommand.
		return true, 1, "", "remotesession: " + errMsg
	}

	// ── Controle de inicialização e tarefas agendadas ──
	if IsStartupItemCommandType(cmdType) {
		return a.handleStartupItemCommand(parent, payload)
	}
	if IsScheduledTaskCommandType(cmdType) {
		return a.handleScheduledTaskCommand(parent, payload)
	}

	// Atualização de software instalado (inventário do dashboard).
	if IsSoftwareUpdateCommandType(cmdType) {
		return a.handleSoftwareUpdateCommand(parent, payload)
	}

	// Desinstalação de software instalado (inventário do dashboard).
	if IsSoftwareUninstallCommandType(cmdType) {
		return a.handleSoftwareUninstallCommand(parent, payload)
	}

	// Instalação de software do catálogo (comando remoto do dashboard).
	if IsSoftwareInstallCommandType(cmdType) {
		return a.handleSoftwareInstallCommand(parent, payload)
	}

	// Gerenciador de patches do Windows (WUA): scan/install/hide/policy.
	if IsWindowsUpdateCommandType(cmdType) {
		return a.handleWindowsUpdateCommand(parent, payload)
	}

	// Controle de serviços (F7): start/stop/restart COM guard fail-closed.
	// Ver service_commands.go — a execução passa obrigatoriamente por
	// sysctrl.EvaluateServiceAction, que recusa por padrão.
	if IsServiceControlCommandType(cmdType) {
		return a.handleServiceControlCommand(parent, payload)
	}

	// Delega comandos de inventário sob demanda (SystemInfo)
	if cmdType == "systeminfo" {
		return a.handleSystemInfoCommand(parent, payload)
	}

	return a.RemoteDebug.HandleCommand(parent, cmdType, payload)
}

func (a *App) onAgentCommandOutput(cmdType, output, errText string) {
	if a == nil || a.RemoteDebug == nil {
		return
	}
	a.RemoteDebug.OnCommandOutput(cmdType, output, errText)
}

func isHeadlessRemoteSessionKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case remotesession.KindFiles, remotesession.KindProcesses, remotesession.KindProxy, remotesession.KindRdp:
		return true
	default:
		return false
	}
}

func isInteractiveRemoteSessionKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case remotesession.KindScreen, remotesession.KindAll, remotesession.KindTerminal:
		return true
	default:
		return false
	}
}

func requiresInteractiveConsentOrBanner(kind string, payload map[string]any) bool {
	if kind != remotesession.KindProxy && kind != remotesession.KindRdp {
		return false
	}
	if consent := remotesession.ParseConsentConfig(payload); consent != nil && consent.Mode == "prompt" {
		return true
	}
	if banner := remotesession.ParseBannerConfig(payload); banner != nil && banner.Enabled {
		return true
	}
	return false
}

func payloadString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func hasActiveRemoteSessionWorker(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	remoteSessionWorkers.mu.Lock()
	w := remoteSessionWorkers.byID[sessionID]
	remoteSessionWorkers.mu.Unlock()
	if w == nil {
		return false
	}
	select {
	case <-w.done:
		return false
	default:
		return true
	}
}

func refreshServiceRemoteConsentRuntime(a *App) {
	if a == nil || a.DebugSvc == nil {
		return
	}
	cfg := a.getDebugConfigInternal()
	if cfg.IsProvisioned() {
		configureRemoteConsentRuntime(
			workerAPIBase(WorkerDebugConfig{ApiScheme: cfg.APIScheme(), ApiServer: cfg.ApiServer}),
			cfg.AuthToken,
			cfg.AgentID,
		)
	}
}
