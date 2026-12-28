package main

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	// Embute a base IANA (tzdata) no binário: o agent roda em máquinas Windows
	// sem Go instalado, onde time.LoadLocation sem tzdata embutido falha — a
	// janela de manutenção (timeZone IANA) cairia silenciosamente em UTC.
	_ "time/tzdata"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	wailsnotifications "github.com/wailsapp/wails/v3/pkg/services/notifications"

	appkg "discovery/app"
	"discovery/app/core/logger"
	"discovery/app/core/memlimit"
	"discovery/app/core/platform"
	"discovery/app/core/screenshot"
)

//go:embed all:frontend
var assets embed.FS

func main() {
	logger.RedirectStdLog(logger.LevelInfo)

	// ── Cleanup de .bak_update de self-update ──
	// O NSIS renomeia discovery-agent.exe -> discovery-agent.exe.bak_update
	// antes de copiar o novo binário. Após update bem-sucedido, o .bak_update
	// é removido pelo próprio NSIS. Aqui limpamos qualquer residual.
	if exePath, exeErr := os.Executable(); exeErr == nil {
		oldPath := exePath + ".bak_update"
		if _, statErr := os.Stat(oldPath); statErr == nil {
			_ = os.Remove(oldPath)
		}
	}

	// Modo forwarder local RDP (--rdp-tunnel): interceptado antes de showCLIHelp,
	// memlimit e Wails para suportar `--rdp-tunnel --help` e evitar overhead de UI.
	if hasStartupArg("--rdp-tunnel") || hasStartupArg("/rdp-tunnel") || hasStartupArg("-rdp-tunnel") {
		os.Exit(runRDPTunnelCLI(os.Args[1:]))
	}

	// ── Auxiliar de convite de enrollment (/ENROLL=, --enroll-file, deep link) ──
	// Processa o convite ANTES da UI/Wails: não elevado relança via UAC; o
	// elevado grava o convite pendente e reinicia o serviço, que faz o registro.
	if handled, code := appkg.HandleEnrollmentActivation(os.Args[1:]); handled {
		os.Exit(code)
	}

	// Help/version: exibe e sai sem iniciar a GUI.
	// showCLIHelp respeita a regra de nao misturar prefixos (-- vs / vs -).
	if showCLIHelp() {
		return
	}

	// Worker de UI das notificações nativas: o serviço spawna ESTE binário com
	// o token do usuário interativo para desenhar cartões/toasts/progresso na
	// sessão do usuário (janela em sessão 0 é invisível). Sai sem iniciar a GUI.
	if appkg.HandleNotifyWorkerCLI(os.Args) {
		return
	}

	if note := strings.TrimSpace(suppressGameBarOverlay()); note != "" {
		logger.Info("gamebar overlay", "note", note)
	}

	startupDebugMode := detectStartupDebugMode() || hasStartupArg("--debug") || hasStartupArg("/debug") || hasStartupArg("-debug")
	startupMinimized := hasStartupArg("--startup-minimized") || hasStartupArg("/startup-minimized") || hasStartupArg("-startup-minimized")
	startupOpen := hasStartupArg("--open") || hasStartupArg("/open") || hasStartupArg("-open")
	if trySignalExistingDesktopInstance(startupOpen || !startupMinimized) {
		log.Println("[single-instance] instancia desktop existente sinalizada; encerrando segunda execucao")
		return
	}
	startupSource := firstNonEmpty(
		strings.TrimSpace(parseArgValue("--startup-source")),
		strings.TrimSpace(parseArgValue("/startup-source")),
		strings.TrimSpace(parseArgValue("-startup-source")),
	)
	startupWindowFrame, startupFrameless := resolveStartupWindowFrame()
	appkg.SetMainWindowFramelessDefault(startupFrameless)
	cleanupDeleteOnExit := hasStartupArg("--agent-delete-cleanup") || hasStartupArg("/agent-delete-cleanup") || hasStartupArg("-agent-delete-cleanup")

	if cleanupDeleteOnExit {
		// M6: o DELETE remoto do agente não pode ser disparado por qualquer
		// usuário local via linha de comando (DoS de gestão — remove o agente
		// do servidor). O fluxo legítimo é o desinstalador/NSIS elevado. A
		// limpeza local de temps continua permitida.
		if !platform.IsElevated() {
			log.Printf("[decommission] ERRO: --agent-delete-cleanup requer execucao elevada (admin/SYSTEM); abortando")
			os.Exit(1)
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := appkg.RunAgentDecommissionCleanup(cleanupCtx); err != nil {
			log.Printf("[decommission] cleanup remoto finalizado com aviso: %v", err)
		}
		return
	}

	// ── Modo dispatcher do terminal ──
	// Lançado como subprocesso pelo agente (quando DISCOVERY_TERM_DISPATCHER
	// está ativo) para executar o ConPTY num processo filho isolado, reduzindo
	// a janela de injeção de DLL que causa o 0xC0000142. Não inicializa a GUI.
	if hasStartupArg("--terminal-dispatcher") || hasStartupArg("/terminal-dispatcher") || hasStartupArg("-terminal-dispatcher") {
		appkg.TerminalRunDispatcher()
		return
	}

	// ── Modo auxiliar de captura de janela (PrintWindow) ──
	// Lançado como subprocesso pelo agente para capturar uma janela via
	// PrintWindow. Isolar em processo filho permite MATAR a captura por timeout
	// quando o app alvo está travado — sem deixar thread/goroutine presa no
	// agente (limitação do Win32). Não inicializa a GUI.
	if hasStartupArg("--screenshot-print-worker") || hasStartupArg("/screenshot-print-worker") || hasStartupArg("-screenshot-print-worker") {
		os.Exit(screenshot.RunPrintWorker(os.Args[1:]))
	}
	// Worker persistente: atende todas as capturas de janela da sessão por
	// stdin/stdout (sem custo de spawn por captura). Sai no EOF do stdin.
	if hasStartupArg("--screenshot-print-server") || hasStartupArg("/screenshot-print-server") || hasStartupArg("-screenshot-print-server") {
		os.Exit(screenshot.RunPrintServer(os.Stdin, os.Stdout))
	}

	// ── Modo serviço removido do binário UI (PLANO_SEPARACAO_SERVICO_UI.md,
	// Fase B — decisão D1) ──
	// O serviço Windows agora é o binário dedicado discovery-service.exe
	// (cmd/discovery-service). Este binário é EXCLUSIVAMENTE UI: janela Wails,
	// tray, chat, notificações interativas. Se o SCM lançar este executável por
	// engano (config antiga), registra e sai com erro — nunca rodar core+UI na
	// sessão 0.
	if appkg.IsWindowsServiceProcess() {
		log.Println("[startup] ERRO: binário UI lançado como serviço SCM — use discovery-service.exe (cmd/discovery-service)")
		os.Exit(1)
	}

	// ── Modo worker de remote session (PLANO_AGENT_SERVICE_SYSTEM.md §7.2) ──
	// Spawnado pelo serviço na sessão interativa (CreateProcessAsUser) ou no
	// winsta0\winlogon quando não há usuário logado. Executa a sessão remota
	// (captura/input) e publica frames no NATS diretamente. Payload via stdin.
	if hasStartupArg("--remote-session-worker") || hasStartupArg("/remote-session-worker") || hasStartupArg("-remote-session-worker") {
		appkg.RunRemoteSessionWorker()
		return
	}

	// Teto suave de memória do runtime Go para a UI (default 160 MiB; override
	// por DISCOVERY_MEMORY_LIMIT_MB, 0 desabilita). Aplica-se SÓ ao processo da
	// interface: todos os modos auxiliares (worker de sessão remota, dispatcher
	// do terminal, servidor/worker de PrintWindow) retornam acima, antes daqui —
	// o worker de sessão remota aloca frames BGRA inteiros (até 66 MB em 4K HDR)
	// e um teto apertado ali viraria GC thrash durante o streaming de tela.
	if mib := memlimit.Apply(160); mib > 0 {
		logger.Info("teto de memoria do runtime aplicado", "mib", mib)
	}

	if startupDebugMode {
		log.Println("[startup] modo debug detectado: inicializando com servidor HTTP de debug (transitorio)")
	}
	// Always inject frontend assets — debug HTTP server may be activated
	// dynamically during startup() if Shift/Ctrl is detected.
	// Strip the "frontend/" prefix from the embed.FS so the HTTP server
	// can serve paths as "index.html", "app.js", etc. directly.
	frontendSub, subErr := fs.Sub(assets, "frontend")
	if subErr != nil {
		log.Fatalf("[startup] falha ao resolver frontend assets: %v", subErr)
	}
	appkg.SetDebugFrontendAssets(http.FS(frontendSub))
	startupSource = strings.ToLower(strings.TrimSpace(startupSource))
	if startupSource == "" {
		if startupMinimized {
			startupSource = "autostart"
		} else {
			startupSource = "manual"
		}
	}

	// ── Defesa: origens automáticas SEMPRE iniciam minimizadas no tray ──
	// O instalador NSIS reinicia o agente após update silencioso com
	// --startup-source=update-restart. Se por qualquer motivo a flag
	// --startup-minimized se perder (instalador antigo, script externo,
	// atalho editado), a origem garante o comportamento correto: tray,
	// nunca janela cheia na sessão do usuário.
	startupSource, startupMinimized = enforceStartupMinimized(startupSource, startupMinimized)
	log.Printf("[startup] origem da execucao: %s", startupSource)
	if startupMinimized {
		log.Println("[startup] execucao automatica detectada: iniciar minimizado no tray")
	}
	log.Printf("[startup][window] frame=%s frameless=%t width=%d height=%d startMinimized=%t", startupWindowFrame, startupFrameless, appkg.WindowWidth, appkg.WindowHeight, startupMinimized)

	app := appkg.NewApp(appkg.AppStartupOptions{
		DebugMode:            startupDebugMode,
		StartMinimized:       startupMinimized,
		MainWindowFrameless:  startupFrameless,
		TrayIcon:             trayIconICO,
		TrayProvisioningIcon: trayProvisioningICO,
		TrayOfflineIcon:      trayOfflineICO,
	})

	// ── Notificação nativa do Wails v3 (Chat IA) ──
	// Usada SOMENTE para avisar que a resposta do chat ficou pronta quando a
	// aba/janela do chat não está em tela (ver app/chat_notifications.go).
	// O serviço NÃO é registrado em Options.Services: o lifecycle é conduzido
	// por App.ServiceStartup/ServiceShutdown, o que evita expor a API de
	// notificações ao webview e impede que uma falha de registro do toast
	// aborte o startup (erro de bindings/ServiceStartup é fatal no Wails).
	notifService := wailsnotifications.New()

	// Clique num toast de resposta do chat com o agente FECHADO relança o exe
	// com o payload do toast nos argumentos: marca o foco pendente na aba de
	// chat (consumido quando o frontend reportar que está pronto).
	app.HandleActivationArgs(os.Args[1:])

	// ── Wails v3: aplicação explícita ──
	// Cria a aplicação, registra o App como service, cria a janela e executa.
	// O ciclo de vida (startup/shutdown) é tratado via ServiceStartup/ServiceShutdown.
	//
	// Os domínios remote debug e acesso remoto são registrados como Services
	// Wails v3 separados (via adapters thin) para dividir a carga de trabalho
	// do App. Os services são iniciados na ordem de registro e encerrados na
	// ordem inversa.
	appInstance := application.New(application.Options{
		Name: "Discovery",
		// Ícone de janela no Windows (fallback quando o recurso ID 3 do
		// executável não existe): sem ele a janela do chat de suporte ficava com
		// o ícone padrão do sistema na barra de título.
		Icon: appIconICO,
		Windows: application.WindowsOptions{
			// Não encerra o app quando a última janela é fechada/escondida: no
			// autostart no tray a janela só é criada sob demanda (pode não existir
			// nenhuma janela no boot) e o botão "Sair" do tray usa app.Quit()
			// explicitamente. Sem esta flag o Wails postaria quit ao remover a
			// última janela do mapa.
			DisableQuitOnLastWindowClosed: true,
			// Args do WebView2 para conter a memória do Chromium embutido (a
			// interface é uma única página local, sem abas). Cada arg é reversível
			// e independente: se algum quebrar o frontend, basta removê-lo da lista.
			//
			// AJUSTE 21/10: --renderer-process-limit=1 REMOVIDO — com o limite de
			// 1 renderer, a SEGUNDA janela WebView2 (chat) não consegue renderer
			// próprio e a criação dela trava na main thread (deadlock dentro do
			// EmbeddedBrowserWebView.dll, dump ui-zombie-23468; reproduz também
			// sem antivírus). O custo é um renderer extra por janela adicional.
			AdditionalBrowserArgs: []string{
				"--js-flags=--max-old-space-size=256",
				"--disable-background-networking",
			},
			EnabledFeatures:  []string{"msSingleSignOnOSForPrimaryAccountIsEnabled"},
			DisabledFeatures: []string{"msEdgeSidebarV2", "msEdgeAutofill"},
			// ── WebView2 User Data Folder fixo ──
			// Sem isso, o Wails usa %APPDATA%\discovery-agent.exe\EBWebView.
			// Quando a UI é lançada elevada/SYSTEM (Task Scheduler, restart pós-
			// update via instalador), %APPDATA% resolve para o systemprofile e o
			// WebView2 falha com "não pode ler e gravar o diretório de dados".
			// ProgramData\Discovery é gravável em qualquer contexto de execução
			// do agente (admin/SYSTEM) e já concentra config/logs/DB.
			WebviewUserDataPath: appkg.WebView2UserDataPath(),
		},
		Services: buildWailsServices(app),
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.discovery.app",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				log.Printf("[single-instance] segunda abertura bloqueada. args=%v", data.Args)
				if shouldShowMainWindowOnSecondInstance(data.Args) {
					app.ShowMainWindow()
				} else {
					log.Println("[single-instance] origem automática: mantendo a janela como está")
				}
				// Clique num toast de resposta do chat: traz a janela e foca a
				// aba de chat.
				app.HandleActivationArgs(data.Args)
			},
		},
	})

	// Guarda a referência da aplicação no App e conecta o serviço nativo de
	// notificações (toast de resposta do chat + clique no toast reabrindo a aba).
	wireWailsApp(app, appInstance, notifService)

	// Garante que o diretório de dados do WebView2 existe antes da janela
	// ser criada (evita falha de criação do EBWebView em contexto SYSTEM).
	if p := appkg.WebView2UserDataPath(); p != "" {
		if err := os.MkdirAll(p, 0o755); err != nil {
			log.Printf("[startup] aviso: falha ao criar diretorio de dados do WebView2 %s: %v", p, err)
		}
	}

	// Limpa browser processes órfãos de UIs mortas abruptamente (watchdog/
	// instalador): anexar neles trava a SEGUNDA janela WebView2 no host
	// (deadlock cross-thread — ver webview_orphan_cleanup.go).
	appkg.LogOrphanCleanup(app)

	// ── Fábrica da janela principal (criação preguiçosa) ──
	//
	// A janela NÃO é criada aqui no boot quando a execução é automática
	// (autostart/task/restart de update com --startup-minimized): no Wails v3 a
	// janela oculta ainda inicializa o WebView2 e navega, custando os processos
	// do WebView2 (~230 MB medidos) sem nunca aparecer para o usuário. A fábrica
	// abaixo é executada na primeira necessidade (clique no tray, toast, segunda
	// instância) ou imediatamente quando a abertura é manual/por toast.
	wireWailsWindowFactory(app, func() application.Window {
		window := appInstance.Window.NewWithOptions(application.WebviewWindowOptions{
			Title: "Discovery",
			// O chat de suporte vive na aba da janela principal (o chat-window
			// dedicado está desligado). Sem esta política o WebView2 aplicaria o
			// default permissivo do Wails para qualquer conteúdo desta janela.
			// Default = prompt nativo; a chamada só pede captura após gesto na UI.
			Permissions: appkg.SupportCallMediaHostPermissions(),
			Width:       appkg.WindowWidth,
			Height:      appkg.WindowHeight,
			MinWidth:    appkg.WindowMinWidth,
			MinHeight:   appkg.WindowMinHeight,
			Frameless:   startupFrameless,
			// Visível por padrão: a fábrica só roda quando a janela é realmente
			// necessária (clique no tray/toast/segunda instância) ou em abertura
			// manual. No autostart no tray ela nem é chamada. A exceção é o
			// AQUECIMENTO do WebView2 em segundo plano (warmMainWindowHidden):
			// nascimento oculto de propósito, fora do caminho do convite.
			Hidden: app.ConsumeMainWindowCreateHidden(),
			// No v3 o drag de janela frameless é feito via CSS `--wails-draggable`.
			// O frontend já usa essa propriedade (CSSDragProperty do v2).
		})

		// Close-to-tray: intercepta o fechamento da janela.
		// Se o app deve esconder em vez de fechar, cancela o evento (impede o
		// hook interno de marcar a janela como "unconditionallyClose").
		window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
			// DIAGNÓSTICO ("a janela principal fecha sozinha quando a notificação
			// de chat aparece"): nenhum caminho do fluxo do convite fecha a janela
			// principal — esta linha prova se o fechamento passou AQUI (evento de
			// close de verdade) ou se a janela sumiu por outro motivo (crash do
			// webview, app encerrado). Com timestamp o correlacionamos com o
			// [main-watchdog]/minidumps.
			log.Println("[window] fechamento da janela principal solicitado; ShouldHideOnClose=", app.ShouldHideOnClose())
			if !app.ShouldHideOnClose() {
				return
			}
			if !app.IsTrayReady() {
				log.Println("[tray] close solicitado antes do tray ficar pronto; encerrando app para evitar estado sem menu")
				// Com DisableQuitOnLastWindowClosed o fechamento da última janela não
				// encerra mais o app implicitamente — sem esta chamada o processo
				// ficaria vivo sem tray, sem janela e sem forma de sair.
				go app.QuitApp()
				return
			}
			if app.IsSupportCallActive() {
				if app.SupportCallEnterMiniHUD() {
					event.Cancel()
					return
				}
			}
			app.ClearMemoryCaches()
			window.Hide()
			event.Cancel()
		})

		// ── Ajuste de janela para área visível (DPI scaling) ──
		// Em telas com escala 125%/150% a janela padrão pode ultrapassar a área
		// de trabalho, escondendo o chrome (min/max/close). O clamp é aplicado:
		//   - no primeiro show da janela (WindowShow);
		//   - a cada resize (WindowDidResize) — cobre maximizar/restaurar;
		//   - quando o DPI muda (WindowDPIChanged) — cobre arrastar entre
		//     monitores com escalas diferentes.
		// A lógica é idempotente: se a janela já cabe na WorkArea, nada é feito.
		//
		// Debounce: WindowDidResize dispara dezenas de vezes durante um resize
		// interativo. SetSize/SetPosition usam InvokeSync (dispatch para a main
		// thread + wait), então aplicar o clamp a cada evento "brigaria" com o
		// arraste do usuário. O debounce de 150ms aplica o clamp só quando o
		// resize estabiliza.
		var fitDebounce *time.Timer
		var fitMu sync.Mutex
		scheduleFit := func() {
			fitMu.Lock()
			defer fitMu.Unlock()
			if fitDebounce != nil {
				fitDebounce.Stop()
			}
			fitDebounce = time.AfterFunc(150*time.Millisecond, func() {
				if window.IsMaximised() || window.IsFullscreen() {
					return
				}
				app.FitWindowToWorkArea()
			})
		}
		fitHook := func(event *application.WindowEvent) {
			if window.IsMaximised() || window.IsFullscreen() {
				return
			}
			scheduleFit()
		}
		window.RegisterHook(events.Common.WindowShow, fitHook)
		window.RegisterHook(events.Common.WindowDidResize, fitHook)
		window.RegisterHook(events.Common.WindowDPIChanged, fitHook)

		return window
	})

	stopSingleInstance := startDesktopSingleInstanceListener(func() {
		go app.ShowMainWindow()
	})
	defer stopSingleInstance()

	if startupMinimized && !appkg.IsChatActivationArgs(os.Args[1:]) {
		log.Println("[startup] janela principal adiada (autostart no tray): WebView2 nao sera inicializado ate a primeira abertura")
	} else if err := app.EnsureMainWindow(); err != nil {
		log.Fatalf("[startup] falha ao criar janela principal: %v", err)
	}

	portalCtx, portalCancel := context.WithCancel(context.Background())
	defer portalCancel()
	app.StartPortalAuthLifecycle(portalCtx)

	if err := appInstance.Run(); err != nil {
		log.Fatal(err)
	}
}

// shouldShowMainWindowOnSecondInstance decide se uma segunda abertura deve trazer
// a janela para frente.
//
//   - clique num TOAST do chat: sempre traz (é ação do usuário). O toast pode
//     chegar acompanhado de --startup-minimized herdado do processo original, e
//     suprimir a janela aqui faria o clique "não fazer nada" visível;
//   - relançamento AUTOMÁTICO (task de logon, atalho de startup, restart
//     pós-update, watchdog da UI): NÃO traz — a interface já está viva e a janela
//     saltava na frente do usuário a cada relançamento;
//   - abertura manual (duplo clique no ícone): traz.
func shouldShowMainWindowOnSecondInstance(args []string) bool {
	if appkg.IsChatActivationArgs(args) {
		return true
	}
	return !appkg.IsAutomaticStartupArgs(args)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// enforceStartupMinimized garante que origens automáticas (update-restart,
// autostart, task-scheduler, startup-link, watchdog) sempre iniciem minimizadas
// no tray. Retorna a origem normalizada e o estado final de startMinimized.
func enforceStartupMinimized(source string, minimized bool) (string, bool) {
	switch source {
	case "update-restart", "autostart", "task-scheduler", "startup-link", appkg.StartupSourceWatchdog:
		if !minimized {
			log.Printf("[startup] origem '%s' sem --startup-minimized: forçando start minimizado no tray", source)
			return source, true
		}
	}
	return source, minimized
}

func hasStartupArg(arg string) bool {
	for _, value := range os.Args[1:] {
		if strings.EqualFold(strings.TrimSpace(value), arg) {
			return true
		}
	}
	return false
}

func parseArgValue(argName string) string {
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(strings.ToLower(arg), strings.ToLower(argName)+"=") {
			return arg[len(argName)+1:]
		}
	}
	return ""
}

func resolveStartupWindowFrame() (string, bool) {
	if hasStartupArg("--windowed-frame") || hasStartupArg("/windowed-frame") || hasStartupArg("-windowed-frame") {
		return "standard", false
	}

	frame := firstNonEmpty(
		strings.TrimSpace(parseArgValue("--window-frame")),
		strings.TrimSpace(parseArgValue("/window-frame")),
		strings.TrimSpace(parseArgValue("-window-frame")),
	)
	if frame == "" {
		frame = platform.WindowFrame()
	}

	switch strings.ToLower(frame) {
	case "", "frameless":
		return "frameless", true
	case "standard", "framed", "windowed":
		return "standard", false
	default:
		log.Printf("[startup][window] valor invalido para frame %q; usando frameless", frame)
		return "frameless", true
	}
}
