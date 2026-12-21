package automation

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/robfig/cron/v3"

	"discovery/app/core/database"
	"discovery/app/core/errutil"
	"discovery/app/core/platform"
)

const (
	policySyncInterval   = 5 * time.Minute
	policyRetryInterval  = 30 * time.Second
	callbackPollInterval = 15 * time.Second
	callbackRetryBase    = 15 * time.Second
	callbackRetryMax     = 5 * time.Minute
	recentExecutionLimit = 15
	defaultDeferTimes    = 3
	defaultDeferInterval = 30 * time.Minute
	// executionHardTimeoutMin e o piso do teto de execucao quando a policy nao
	// define executionTimeoutSeconds. O teto e derivado da POLICY + margem, SEM
	// limite superior fixo: truncar aqui cancelaria o ctx externo ANTES do
	// timeout interno do executor PSADT (que aplica timeoutAction/politica),
	// suprimindo o tratamento de timeout declarado pelo servidor.
	executionHardTimeoutMin = 10 * time.Minute
	// prefetchTimeout é o teto do prefetch (download antes do prompt). Espelha o
	// teto do preload coordenado (runP2pPreload), pois a mesma operação (baixar
	// o instalador) é a que domina o tempo.
	prefetchTimeout = 30 * time.Minute
	// executionHardTimeoutMargin e a folga sobre o timeout da policy para o
	// timeout INTERNO disparar primeiro — o ctx externo e apenas a rede de
	// seguranca do watchdog.
	executionHardTimeoutMargin = 10 * time.Minute
	// executionStaleTimeout e usado pelo watchdog para encerrar linhas nao
	// terminais que sobreviveram ao processo que as criou (execucoes em voo
	// deste processo sao protegidas por activeExecutions, nao por este prazo).
	executionStaleTimeout = 90 * time.Minute
)

type deferState struct {
	ExecutionID  string
	Count        int
	FirstDeferAt time.Time
	LastDeferAt  time.Time
	NextAttempt  time.Time
	DeadlineAt   time.Time
	Exhausted    bool
}

type psadtWelcomeOptions struct {
	AllowDefer                     bool
	AllowDeferCloseProcesses       bool
	DeferTimes                     int
	DeferDays                      float64
	DeferDeadline                  time.Time
	DeferRunInterval               time.Duration
	ForceCountdownSeconds          int
	CloseProcessesCountdownSeconds int
	ForceCloseProcessesCountdown   int
	CloseProcesses                 []string
	BlockExecution                 bool
	CheckDiskSpace                 bool
	RequiredDiskSpaceMB            int
}

type Service struct {
	mu               sync.RWMutex
	db               *database.DB
	client           *Client
	getConfig        func() RuntimeConfig
	logger           func(string)
	packageManager   PackageManager
	packageAuthorize PackageAuthorizationFunc
	psadtResolver    func() PSADTPolicy
	notifyDispatcher func(AutomationNotificationRequest) AutomationNotificationResponse
	deferByTask      map[string]deferState
	// notifDedup rastreia a última notificação enviada por tarefa (key =
	// TaskID) para suprimir o spam de ciclos de check-in repetindo
	// install_start/install_failed da mesma tarefa (ex.: instalação em loop
	// de falha a cada ~3 min). Estado em memória: após restart do agente o
	// primeiro ciclo volta a notificar — intencional, o usuário deve ver o
	// estado atual ao menos uma vez por sessão.
	notifDedup   map[string]automationNotifDedupState
	state        State
	currentAgent string
	cron         *cron.Cron
	cronEntries  map[string]cron.EntryID
	activeTasks  map[string]bool
	// activeExecutions rastreia as execuções EM VOO neste processo (por
	// executionID). O sweep periódico do watchdog precisa ignorá-las: o pior
	// caso legítimo (prompt de até 60 min + execução de até 60 min) ultrapassa
	// o cutoff de execuções "presas" — sem este guarda o watchdog encerraria
	// uma execução legítima como falha e LIBERARIA o gatilho, disparando uma
	// execução duplicada concorrente.
	activeExecutions map[string]bool
	// deferTimers guarda o timer de retry de adiamento por task. O timer não é
	// persistido: sem este registro ele se multiplicaria (cada chamada com
	// NextAttempt futuro cria um AfterFunc novo) e não haveria como rearmá-lo
	// de forma idempotente após um restart.
	deferTimers      map[string]*time.Timer
	userLoginHandled bool
	// startupReadinessWaiter, quando configurado, é chamado uma única vez antes
	// do PRIMEIRO refreshPolicy do processo. Permite que o App atrase o primeiro
	// policy-sync (e os triggers immediate/checkin de startup) até uma
	// dependência local estar pronta — ex.: discovery inicial do P2P, para que
	// tasks de instalação de pacotes encontrem artifacts em peers da LAN em
	// vez de cair no fallback winget/internet.
	startupReadinessWaiter func(ctx context.Context)
	// processStartAt identifica a sessão atual do processo. Usado como parte da chave
	// do marcador userLogin para que TriggerOnUserLogin dispare uma vez por sessão
	// (não uma vez para sempre). Sobrevive a crashes curtos, mas expira em reboot
	// do processo do agente.
	processStartAt time.Time
	cfMu           sync.RWMutex
	cfCache        map[string]*ExecutionCustomFieldCtx // key = executionID
	// onPackageChange, quando configurado, é chamado após uma tarefa de pacote
	// (install/update/remove) concluir com SUCESSO. O App usa para agendar o
	// refresh de inventário — sem isso, mudanças feitas pela Loja/automação só
	// apareciam no dashboard no próximo sync periódico (~6h).
	onPackageChange func(action, packageID string)
	// preloadHandler, quando configurado, recebe os PreloadPackages do policy-sync
	// (pré-carga P2P coordenada). Deve retornar imediatamente — o App resolve o
	// download em background.
	preloadHandler func(packages []PreloadPackage)
	// lastPreloadSignature/lastPreloadAt evitam reacionar a mesma pré-carga a
	// cada policy-sync (a cada ~5 min), mantendo um retry a cada 30 min.
	lastPreloadSignature string
	lastPreloadAt        time.Time
	// execQueue serializa as execuções disparadas pela policy na ordem de
	// execução (menor primeiro; empate pela data de update mais antiga).
	// RunNow/manual não entra na fila. Ver execution_order.go.
	execQueue executionOrderQueue
	// maintenanceWindowSource, quando configurado, devolve a janela de
	// manutenção efetiva do agent (cfg.MaintenanceWindow.Effective()). Nil =
	// sem gate: tasks antigas (TaskRespectMaintenanceWindow=false) e agentes
	// sem config não mudam de comportamento.
	maintenanceWindowSource MaintenanceWindowSource
	// maintenanceModeSource, quando configurado, informa se o agente está em
	// modo de manutenção (pausa todas as tarefas/políticas automáticas).
	maintenanceModeSource func() bool
	// meteredNetworkSource, quando configurado, informa se a rede atual é limitada.
	meteredNetworkSource func() (bool, string)
	meteredMu            sync.Mutex
	meteredDeferred      map[string]meteredDeferredEntry
	// deferRetryHook, quando configurado (observabilidade/testes), intercepta
	// o agendamento do defer de janela feito por deferPackageActionToWindow —
	// registra o instante agendado sem mudar a API pública. Nil na produção:
	// o agendamento real (scheduleDeferRetry) roda.
	deferRetryHook func(agentID string, task AutomationTask, sourceType AutomationExecutionSourceType, triggerType TriggerType, at time.Time)

	// ── Sensores (monitoramento periódico) ──
	// Mutex próprio (sensorMu) para NÃO disputar com o mutex da automação: o
	// sync/coleta de sensores roda em paralelo ao policy-sync e um lock
	// compartilhado criaria contenção (e risco de ordem de locks).
	sensorMu sync.Mutex
	// sensors é a policy efetiva de sensores vinda do sync próprio.
	sensors []SensorConfig
	// sensorFingerprint evita baixar a policy inteira a cada ciclo de 5 min.
	sensorFingerprint string
	// sensorLastRun guarda o último disparo por sensor|alvo. Chave com alvo
	// vazio = agenda do sensor; alvo preenchido = último resultado do alvo.
	sensorLastRun map[string]time.Time
	// sensorSem limita coletas concorrentes rápidas (in-process).
	sensorSem chan struct{}
	// sensorSlowSem limita coletas concorrentes lentas (subprocesso/rede).
	sensorSlowSem chan struct{}
	// sensorWake acorda o loop no run-now, sem esperar o ticker.
	sensorWake chan struct{}
	// sensorFlushWake acorda a drenagem de amostras ao reconectar.
	sensorFlushWake chan struct{}
	// sensorCPUSampler mantém a baseline de CPU entre ciclos para média real.
	sensorCPUSampler *platform.CPUSampler
	// sensorPending é o buffer de fallback em RAM (usado somente quando db == nil
	// ou quando a gravação no SQLite falha momentaneamente).
	sensorPending []SensorResult
	// sensorPendingIDs acompanha sensorPending (0 quando sem linha persistida).
	sensorPendingIDs []int64
	// sensorFlushMu serializa a entrega de lotes (loop + run-now + shutdown).
	sensorFlushMu sync.Mutex
	// sensorDisabled desliga o motor quando o servidor não tem o endpoint de
	// sensores (404): sem isso cada ciclo faria um POST inútil.
	sensorDisabled          bool
	sensorNotFoundLogged    bool
	sensorSyncBackoffUntil  time.Time
	sensorLastSyncAt        time.Time
	sensorPolicyLoaded      bool
	sensorSupportsGzip      bool
	sensorFlushBackoffUntil time.Time
	sensorFlushFailures     int
	sensorLastFlushAt       time.Time
	sensorLastError         string
	sensorLastPruneAt       time.Time
	sensorInsertsSincePrune int
	sensorPrunedTotal       int64
	// sensorHistoryMu protege o ring de histórico de amostras exibido no painel
	// de diagnóstico. Mutex próprio: o histórico é lido pela UI enquanto a
	// coleta (sensorMu) segue rodando — um lock compartilhado criaria contenção
	// desnecessária entre leitura de diagnóstico e agenda de sensores.
	sensorHistoryMu sync.Mutex
	// sensorHistory é o ring FIFO (teto sensorDebugHistoryMax) das últimas
	// amostras coletadas por QUALQUER sensor, em ordem cronológica de chegada.
	sensorHistory []sensorHistoryEntry
}

// policyPreloadRetriggerInterval é o intervalo mínimo para reacionar a MESMA
// lista de pré-carga do policy-sync (permite retry de falhas sem repetir o
// trabalho a cada sync).
const policyPreloadRetriggerInterval = 30 * time.Minute

func NewService(getConfig func() RuntimeConfig, logger func(string)) *Service {
	return &Service{
		client:           NewClient(30 * time.Second),
		getConfig:        getConfig,
		logger:           logger,
		state:            State{},
		cronEntries:      make(map[string]cron.EntryID),
		activeTasks:      make(map[string]bool),
		activeExecutions: make(map[string]bool),
		deferTimers:      make(map[string]*time.Timer),
		deferByTask:      make(map[string]deferState),
		notifDedup:       make(map[string]automationNotifDedupState),
		processStartAt:   time.Now().UTC(),
		cfCache:          make(map[string]*ExecutionCustomFieldCtx),
		sensorLastRun:    make(map[string]time.Time),
		sensorSem:        make(chan struct{}, sensorFastMaxConcurrency),
		sensorSlowSem:    make(chan struct{}, sensorSlowMaxConcurrency),
		sensorWake:       make(chan struct{}, 1),
		sensorFlushWake:  make(chan struct{}, 1),
		sensorCPUSampler: platform.NewCPUSampler(),
	}
}

func (s *Service) SetDB(db *database.DB) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db = db
}

func (s *Service) SetPackageManager(manager PackageManager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Envolve com o cache de listagens do decisor: pré-carga P2P, pré-check de
	// gatilho e executor compartilham um único "winget list/upgrade" por
	// janela, em vez de um spawn por tarefa a cada ciclo.
	s.packageManager = newDecisionListCache(manager)
}

func (s *Service) SetPackageAuthorization(authorize PackageAuthorizationFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.packageAuthorize = authorize
}

// operationMatchesActionType informa se uma operação de pacote do executor
// (install/upgrade/uninstall) corresponde ao ActionType declarado pela task
// da policy. UpdateOrInstallPackage cobre install e upgrade.
func operationMatchesActionType(operation string, actionType AutomationTaskActionType) bool {
	switch strings.ToLower(strings.TrimSpace(operation)) {
	case "install":
		return actionType == ActionInstallPackage || actionType == ActionUpdateOrInstallPackage
	case "upgrade":
		return actionType == ActionUpdatePackage || actionType == ActionUpdateOrInstallPackage
	case "uninstall":
		return actionType == ActionRemovePackage
	}
	return false
}

// PackageAuthorizedByPolicy informa se o (operation, installationType,
// packageID) corresponde a uma task ATIVA da policy de automação efetiva do
// agent (estado em memória mantido pelo policy-sync). É a base do override
// "policy de automação sobrepõe a App Store" aplicado por
// app.authorizeAutomationPackage: se a task existe na policy, o gate da Loja
// não bloqueia a automação.
func (s *Service) PackageAuthorizedByPolicy(installationType AppInstallationType, packageID, operation string) bool {
	if s == nil || strings.TrimSpace(packageID) == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, task := range s.state.Tasks {
		// Tasks de script/comando não declaram pacote: InstallationType vazio
		// nunca autoriza pacote.
		if strings.TrimSpace(string(task.InstallationType)) == "" {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(string(task.InstallationType)), strings.TrimSpace(string(installationType))) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(task.PackageID), strings.TrimSpace(packageID)) {
			continue
		}
		if operationMatchesActionType(operation, task.ActionType) {
			return true
		}
	}
	return false
}

// SetStateForTesting substitui o estado em memória do service (uso exclusivo
// de testes de pacotes externos, ex.: app).
func (s *Service) SetStateForTesting(state State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = state
}

// SetMaintenanceWindowSource injeta a fonte da janela de manutenção efetiva
// (nil-safe: nil = sem gate — tasks antigas não mudam de comportamento).
func (s *Service) SetMaintenanceWindowSource(source MaintenanceWindowSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maintenanceWindowSource = source
}

// SetMaintenanceModeSource injeta a fonte do modo de manutenção do agente.
func (s *Service) SetMaintenanceModeSource(source func() bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maintenanceModeSource = source
}

type meteredDeferredEntry struct {
	AgentID     string
	Task        AutomationTask
	SourceType  AutomationExecutionSourceType
	TriggerType TriggerType
}

// SetMeteredNetworkSource injeta o detector de rede limitada para adiamento de
// downloads de pacotes automáticos.
func (s *Service) SetMeteredNetworkSource(source func() (bool, string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meteredNetworkSource = source
}

// MeteredDeferredCount retorna quantas tasks de pacote estão adiadas por rede limitada.
func (s *Service) MeteredDeferredCount() int {
	if s == nil {
		return 0
	}
	s.meteredMu.Lock()
	defer s.meteredMu.Unlock()
	return len(s.meteredDeferred)
}

// ResumeMeteredDeferredTasks drena e reexecuta as tasks adiadas por rede limitada
// assim que a máquina retorna para uma rede ilimitada.
func (s *Service) ResumeMeteredDeferredTasks() {
	if s == nil {
		return
	}
	s.meteredMu.Lock()
	if len(s.meteredDeferred) == 0 {
		s.meteredMu.Unlock()
		return
	}
	entries := make([]meteredDeferredEntry, 0, len(s.meteredDeferred))
	for _, entry := range s.meteredDeferred {
		entries = append(entries, entry)
	}
	s.meteredDeferred = make(map[string]meteredDeferredEntry)
	s.meteredMu.Unlock()

	s.logf("automacao: retomando %d tarefa(s) adiada(s) apos retorno a rede ilimitada", len(entries))
	ctx := context.Background()
	for _, entry := range entries {
		e := entry
		go func() {
			if s.isMaintenanceMode() {
				return
			}
			if s.deferPackageActionToWindow(e.AgentID, e.Task, e.SourceType, e.TriggerType) {
				return
			}
			if s.deferPackageActionOnMetered(e.AgentID, e.Task, e.SourceType, e.TriggerType) {
				return
			}
			s.executeTaskAsync(ctx, e.AgentID, e.Task, e.SourceType, e.TriggerType, nil, nil)
		}()
	}
}

func isPackageDownloadAction(actionType AutomationTaskActionType) bool {
	switch actionType {
	case ActionInstallPackage, ActionUpdatePackage, ActionUpdateOrInstallPackage:
		return true
	default:
		return false
	}
}

func (s *Service) deferPackageActionOnMetered(agentID string, task AutomationTask, sourceType AutomationExecutionSourceType, triggerType TriggerType) bool {
	if !isPackageDownloadAction(task.ActionType) {
		return false
	}
	s.mu.RLock()
	fn := s.meteredNetworkSource
	s.mu.RUnlock()
	if fn == nil {
		return false
	}
	metered, reason := fn()
	if !metered {
		return false
	}
	taskID := strings.TrimSpace(task.TaskID)
	if taskID != "" {
		s.meteredMu.Lock()
		if s.meteredDeferred == nil {
			s.meteredDeferred = make(map[string]meteredDeferredEntry)
		}
		s.meteredDeferred[taskID] = meteredDeferredEntry{
			AgentID:     agentID,
			Task:        task,
			SourceType:  sourceType,
			TriggerType: triggerType,
		}
		s.meteredMu.Unlock()
	}
	if strings.TrimSpace(reason) == "" {
		reason = "rede limitada"
	}
	s.logf("automacao: task=%s adiada por rede limitada (%s, trigger=%s)", taskID, reason, string(triggerType))
	return true
}

func (s *Service) isMaintenanceMode() bool {
	s.mu.RLock()
	fn := s.maintenanceModeSource
	s.mu.RUnlock()
	return fn != nil && fn()
}

// maintenanceWindow devolve a janela efetiva configurada (Window{Enabled:false}
// quando sem fonte — Contains sempre false, gate inerte).
func (s *Service) maintenanceWindow() MaintenanceWindowSource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.maintenanceWindowSource
}

// deferPackageActionToWindow adia (defer) uma AÇÃO DE PACOTE que respeita a
// janela de manutenção quando AGORA está FORA dela: agenda a tentativa para o
// NextStart da janela (scheduleDeferRetry) e devolve true — o chamador NÃO
// deve executar nem armar marcador de dedup (task one-shot adiada não é
// "feita"; o NoOp "deferred_to_window" do executor só era detectado DEPOIS
// de a execução existir, e o marcador armado no onStart fazia a task sumir).
//
// Devolve false (sem defer — o chamador segue o fluxo normal) quando:
//   - a task não é de pacote ou não respeita a janela
//     (TaskRespectMaintenanceWindow=false — o executor não aplicaria o gate);
//   - a fonte de janela é nil (agente sem config — comportamento legado);
//   - a janela está desligada (Enabled=false — sem gate);
//   - agora está DENTRO da janela (executa agora);
//   - NextStart é zero (horário de início inválido — não há quando reagendar).
//
// Idempotente: policy-syncs repetidos fora da janela re-armam o MESMO timer
// (scheduleDeferRetry para o anterior) — sem multiplicação de retries.
func (s *Service) deferPackageActionToWindow(agentID string, task AutomationTask, sourceType AutomationExecutionSourceType, triggerType TriggerType) bool {
	if !task.TaskRespectMaintenanceWindow || !isPackageAction(task.ActionType) {
		return false
	}
	source := s.maintenanceWindow()
	if source == nil {
		return false
	}
	win := source()
	now := time.Now()
	if !win.Enabled || win.Contains(now) {
		return false
	}
	nextStart := win.NextStart(now)
	if nextStart.IsZero() {
		s.logf("automacao: task=%s fora da janela mas sem proximo inicio valido (start invalido) - executando sem defer", strings.TrimSpace(task.TaskID))
		return false
	}
	s.logf("automacao: task=%s adiada para a janela de manutencao (nextStart=%s, trigger=%s)", strings.TrimSpace(task.TaskID), nextStart.UTC().Format(time.RFC3339), string(triggerType))
	if s.deferRetryHook != nil {
		s.deferRetryHook(agentID, task, sourceType, triggerType, nextStart)
		return true
	}
	s.scheduleDeferRetry(agentID, task, sourceType, triggerType, nextStart)
	return true
}

func (s *Service) SetPSADTPolicyResolver(resolver func() PSADTPolicy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.psadtResolver = resolver
}

func (s *Service) SetNotificationDispatcher(dispatcher func(AutomationNotificationRequest) AutomationNotificationResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notifyDispatcher = dispatcher
}

// SetPackageChangeHandler registra o callback chamado após uma tarefa de pacote
// (install/update/remove) concluir com sucesso. Usado pelo App para agendar o
// refresh de inventário do caminho de automação/Loja.
// SetPreloadHandler registra o callback de pré-carga P2P pedida pelo policy-sync.
func (s *Service) SetPreloadHandler(handler func(packages []PreloadPackage)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.preloadHandler = handler
}

func (s *Service) SetPackageChangeHandler(handler func(action, packageID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onPackageChange = handler
}

// packageChangeActionForTask mapeia a ação de uma tarefa de pacote para o rótulo
// do refresh de inventário. Retorna false para tarefas que não alteram software
// instalado (scripts/comandos).
func packageChangeActionForTask(task AutomationTask) (string, bool) {
	switch task.ActionType {
	case ActionInstallPackage:
		return "install", true
	case ActionUpdatePackage, ActionUpdateOrInstallPackage:
		return "upgrade", true
	case ActionRemovePackage:
		return "uninstall", true
	default:
		return "", false
	}
}

// SetStartupReadinessWaiter configura um callback chamado uma única vez, antes
// do primeiro refreshPolicy do processo. O callback deve respeitar o ctx e
// retornar dentro de um teto de tempo (não bloquear indefinidamente). Caso o
// waiter não seja configurado, o comportamento é idêntico ao anterior.
func (s *Service) SetStartupReadinessWaiter(waiter func(ctx context.Context)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startupReadinessWaiter = waiter
}

func (s *Service) Run(ctx context.Context, onBeat func()) {
	// Watcher de logon real (Windows/WTS). Se indisponivel, mantem fallback
	// 'uma vez por processo' no reconcilePolicy.
	loginEvents, stopLoginWatcher := startUserLoginWatcher(ctx)
	defer stopLoginWatcher()
	go s.consumeUserLoginEvents(ctx, loginEvents)

	s.startCron()
	defer s.stopCron()

	go s.runCallbackLoop(ctx, onBeat)
	// Motor de sensores: loop próprio, independente do ciclo da automação (o
	// sync de sensores tem fingerprint e backoff próprios).
	go s.runSensorsLoop(ctx, onBeat)

	s.loadPersistedForCurrentAgent()

	startupAgentID := strings.TrimSpace(s.getConfig().AgentID)
	s.loadDeferStateForAgent(startupAgentID)
	// Retoma adiamentos que sobreviveram ao processo anterior: o timer do defer
	// vive só em memória. Sem isto, a task adiada cujo processo morreu na janela
	// ficaria sem próxima tentativa (o marcador de trigger segue armado e o
	// policy-sync não a redispara).
	s.resumePendingDefers(startupAgentID)

	// Watchdog de execucoes presas (startup): qualquer linha nao terminal que
	// ja existe pertence a um processo anterior — a execucao foi interrompida
	// (restart/crash/self-update) e nunca sera finalizada por ninguem.
	// Reconciliar ANTES do primeiro policy-sync e o que devolve a convergencia
	// das tasks Immediate, que nao possuem outro gatilho. Sem isso o marcador
	// de dedup permanece gravado e a task nunca mais roda (caso Brave).
	s.reconcileStaleExecutions(startupAgentID)

	// Warmup (uma vez por processo): atrai o primeiro policy-sync para depois
	// de uma dependência local estar pronta (ex.: discovery P2P). Os triggers
	// immediate/checkin do startup passam a rodar com a rede P2P conhecida,
	// evitando downloads da internet quando peers da LAN têm o artifact.
	s.mu.RLock()
	waiter := s.startupReadinessWaiter
	s.mu.RUnlock()
	if waiter != nil {
		waiter(ctx)
	}

	state, _ := s.refreshPolicy(ctx, false)
	timer := time.NewTimer(nextRunInterval(state))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if onBeat != nil {
				onBeat()
			}
			state, _ = s.refreshPolicy(ctx, false)
			timer.Reset(nextRunInterval(state))
		}
	}
}

// consumeUserLoginEvents consome eventos de logon do watcher WTS (Windows) e dispara
// tasks TriggerOnUserLogin por evento real, com dedup por sessão+janela de 60s.
// Canal nil (não-Windows ou falha no registro) → fallback "uma vez por processo" no reconcile.
func (s *Service) consumeUserLoginEvents(ctx context.Context, events <-chan userLoginEvent) {
	if events == nil {
		return
	}
	lastBySession := make(map[uint32]time.Time)
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if last, ok := lastBySession[ev.SessionID]; ok && time.Since(last) < 60*time.Second {
				continue
			}
			lastBySession[ev.SessionID] = time.Now()
			s.logf("automacao: logon detectado (sessionId=%d) - disparando tasks TriggerOnUserLogin", ev.SessionID)
			s.triggerUserLoginTasks(ctx, ev.SessionID)
		}
	}
}

// triggerUserLoginTasks executa todas as tasks TriggerOnUserLogin ativas para um evento de logon.
func (s *Service) triggerUserLoginTasks(ctx context.Context, sessionID uint32) {
	cfg := s.getConfig()
	agentID := strings.TrimSpace(cfg.AgentID)
	if agentID == "" {
		return
	}
	s.mu.RLock()
	state := cloneState(s.state)
	s.mu.RUnlock()
	for _, task := range orderedExecutionTasks(state.Tasks) {
		if !task.TriggerOnUserLogin {
			continue
		}
		// Gate de janela: task de pacote adiada não executa agora (o timer do
		// defer cobre o retry na janela).
		if s.deferPackageActionToWindow(agentID, task, sourceForTrigger(TriggerTypeUserLogin), TriggerTypeUserLogin) {
			continue
		}
		if s.deferPackageActionOnMetered(agentID, task, sourceForTrigger(TriggerTypeUserLogin), TriggerTypeUserLogin) {
			continue
		}
		s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeUserLogin), TriggerTypeUserLogin, nil, nil)
	}
}
func (s *Service) RefreshPolicy(ctx context.Context, includeScriptContent bool) (State, error) {
	return s.refreshPolicy(ctx, includeScriptContent)
}

func (s *Service) GetState() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneState(s.state)
}

func (s *Service) refreshPolicy(ctx context.Context, includeScriptContent bool) (State, error) {
	cfg := s.getConfig()
	agentID := strings.TrimSpace(cfg.AgentID)
	available := strings.TrimSpace(cfg.BaseURL) != "" && strings.TrimSpace(cfg.Token) != "" && agentID != ""
	if !available {
		s.mu.Lock()
		s.state.Available = false
		s.state.Connected = false
		s.state.IncludeScriptContent = includeScriptContent
		s.mu.Unlock()
		return s.GetState(), nil
	}

	s.loadPersistedForAgent(agentID)
	s.loadDeferStateForAgent(agentID)
	// Sweep periodico do watchdog (as execucoes legitimas nunca chegam perto
	// de executionStaleTimeout, entao nada em andamento e afetado).
	s.reconcileStaleExecutions(agentID)

	now := time.Now().UTC().Format(time.RFC3339)
	correlationID := uuid.NewString()
	current := s.GetState()
	knownFingerprint := strings.TrimSpace(current.PolicyFingerprint)
	req := PolicySyncRequest{}
	// Quando o conteúdo do script é pedido explicitamente, o fingerprint conhecido
	// NÃO é enviado: o servidor usa o fingerprint para responder "up-to-date" com
	// Tasks=[] (sem conteúdo), o que tornaria o pedido inútil para um agent que já
	// sincronizou antes — era exatamente o caso da task que falhava com
	// "conteudo do script nao disponivel; refaca o sync com IncludeScriptContent".
	if knownFingerprint != "" && !includeScriptContent {
		req.KnownPolicyFingerprint = &knownFingerprint
	}
	req.IncludeScriptContent = &includeScriptContent

	s.mu.Lock()
	s.state.Available = true
	s.state.LastAttemptAt = now
	s.state.CorrelationID = correlationID
	s.state.IncludeScriptContent = includeScriptContent
	s.mu.Unlock()

	resp, err := s.client.SyncPolicy(ctx, cfg, req, correlationID)
	if err != nil {
		s.mu.Lock()
		s.state.Available = true
		s.state.Connected = false
		s.state.LastError = err.Error()
		s.state.LastAttemptAt = now
		s.state.CorrelationID = correlationID
		failed := cloneState(s.state)
		s.mu.Unlock()
		return failed, err
	}

	effectiveTasks := cloneTasks(resp.Tasks)
	if resp.UpToDate && len(effectiveTasks) == 0 {
		effectiveTasks = cloneTasks(current.Tasks)
	} else {
		// Sync automático (IncludeScriptContent=false) traz só a referência do
		// script: preserva o conteúdo já baixado quando o hash declarado confere.
		// Sem isso, o próximo sync automático apagava o conteúdo sincronizado.
		preserveScriptContent(current.Tasks, effectiveTasks)
	}

	// Auto-recuperação: se alguma task RunScript ficou sem o corpo do script,
	// refaz o sync pedindo o conteúdo. Sem isso ela falharia sempre até o
	// operador marcar "Incluir conteúdo" no sync manual (que ficava inútil pelo
	// atalho up-to-date do servidor). A segunda chamada usa
	// includeScriptContent=true, então não recursa.
	if !includeScriptContent && tasksMissingScriptContent(effectiveTasks) {
		s.logf("automacao: policy-sync entregou task RunScript sem conteudo; refazendo sync com IncludeScriptContent")
		return s.refreshPolicy(ctx, true)
	}

	next := current
	next.Available = true
	next.Connected = true
	next.LoadedFromCache = false
	next.UpToDate = resp.UpToDate
	next.IncludeScriptContent = includeScriptContent
	next.LastError = ""
	next.LastAttemptAt = now
	next.LastSyncAt = now
	next.CorrelationID = correlationID
	if fp := strings.TrimSpace(resp.PolicyFingerprint); fp != "" {
		next.PolicyFingerprint = fp
	}
	if generatedAt := strings.TrimSpace(resp.GeneratedAt); generatedAt != "" {
		next.GeneratedAt = generatedAt
	}
	next.Tasks = effectiveTasks
	next.TaskCount = len(effectiveTasks)

	persisted := PersistedPolicy{
		Policy: PolicySyncResponse{
			UpToDate:          false,
			PolicyFingerprint: next.PolicyFingerprint,
			GeneratedAt:       next.GeneratedAt,
			TaskCount:         len(effectiveTasks),
			Tasks:             effectiveTasks,
			PreloadPackages:   resp.PreloadPackages,
		},
		SavedAt:              now,
		IncludeScriptContent: includeScriptContent,
	}
	if s.db != nil {
		payload, marshalErr := json.Marshal(persisted)
		if marshalErr == nil {
			if saveErr := s.db.SaveAutomationPolicy(agentID, next.PolicyFingerprint, payload); saveErr != nil {
				s.logf("automacao: falha ao persistir policy local: %v", saveErr)
			}
		}
	}

	s.populateStateFromDB(agentID, &next)

	s.mu.Lock()
	s.state = next
	s.currentAgent = agentID
	s.mu.Unlock()

	// Task editada na policy (mesmo TaskId, LastUpdatedAt novo) destrava o
	// circuit breaker/backoff dela: a versão corrigida volta a ser executável.
	s.resetBreakersForChangedTasks(agentID, current.Tasks, next.Tasks)

	if err := s.reconcilePolicy(ctx, current, next, agentID); err != nil {
		s.logf("automacao: falha ao reconciliar policy: %v", err)
	}

	s.refreshDerivedState(agentID)
	// Pré-carga P2P pedida pelo servidor no próprio policy-sync: antes o campo era
	// ignorado (struct Go sem PreloadPackages) e só o comando p2ppreload baixava.
	s.dispatchPreloadPackages(resp.PreloadPackages)
	// Sensores: sync próprio (endpoint e fingerprint separados do policy). Roda
	// DEPOIS de a policy estar aplicada e em goroutine própria: sensores são
	// best-effort e uma falha/lentidão deles NUNCA pode atrasar nem derrubar a
	// automação (inclusive o RefreshPolicy chamado pela UI).
	go s.refreshSensors(ctx, false)
	s.logf("automacao: policy sync concluido (tasks=%d upToDate=%t)", len(effectiveTasks), resp.UpToDate)
	return s.GetState(), nil
}

// dispatchPreloadPackages aciona a pré-carga P2P dos pacotes pedidos pelo
// policy-sync. Deduplica por assinatura com TTL: a mesma lista não reaciona o
// fluxo a cada sync, mas volta a tentar a cada
// policyPreloadRetriggerInterval (retry de falhas/artifacts ainda ausentes).
func (s *Service) dispatchPreloadPackages(packages []PreloadPackage) {
	if len(packages) == 0 {
		return
	}
	s.mu.RLock()
	handler := s.preloadHandler
	s.mu.RUnlock()
	if handler == nil {
		return
	}

	signature := preloadPackagesSignature(packages)
	s.mu.Lock()
	if signature == s.lastPreloadSignature && time.Since(s.lastPreloadAt) < policyPreloadRetriggerInterval {
		s.mu.Unlock()
		return
	}
	s.lastPreloadSignature = signature
	s.lastPreloadAt = time.Now()
	s.mu.Unlock()

	s.logf("automacao: pre-carga P2P solicitada pelo policy-sync (itens=%d)", len(packages))
	handler(packages)
}

// preloadPackagesSignature gera uma chave estável (ordem-insensível) da lista.
func preloadPackagesSignature(packages []PreloadPackage) string {
	parts := make([]string, 0, len(packages))
	for _, pkg := range packages {
		id := strings.TrimSpace(pkg.PackageID)
		if id == "" {
			continue
		}
		parts = append(parts, id+"|"+string(pkg.ActionType))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (s *Service) reconcilePolicy(ctx context.Context, previous State, current State, agentID string) error {
	s.rebuildRecurringSchedules(ctx, previous.Tasks, current.Tasks)

	for _, task := range orderedExecutionTasks(current.Tasks) {
		task := task
		if task.TriggerImmediate {
			s.triggerImmediate(ctx, agentID, current.PolicyFingerprint, task)
		}
		if task.TriggerOnAgentCheckIn {
			s.triggerOnAgentCheckIn(ctx, agentID, current.PolicyFingerprint, task)
		}
	}

	// Persiste userLoginHandled no SQLite para sobreviver a crashes curtos do agente.
	// A chave inclui o timestamp de início do processo, então expira a cada restart
	// do processo (não a cada reboot do Windows). Isso preserva a semântica original
	// de "uma vez por ciclo de vida do processo" e evita que TriggerOnUserLogin
	// nunca mais dispare após o primeiro login.
	userLoginMarkerKey := "_sys:userlogin:handled:" + s.processStartAt.Format(time.RFC3339)
	if !s.userLoginHandled {
		if s.db != nil && agentID != "" {
			// Se o marcador existe no banco, user login já foi tratado nesta sessão.
			if _, found, _ := s.db.GetAutomationMarker(agentID, userLoginMarkerKey); found {
				s.userLoginHandled = true
			}
		}
	}

	if !s.userLoginHandled {
		triggered := false
		for _, task := range orderedExecutionTasks(current.Tasks) {
			if !task.TriggerOnUserLogin {
				continue
			}
			// Gate de janela: task adiada NÃO conta como disparada — sem o
			// userLoginHandled o próximo policy-sync reavalia (e re-arma o
			// defer), em vez de perder a task até o próximo logon.
			if s.deferPackageActionToWindow(agentID, task, sourceForTrigger(TriggerTypeUserLogin), TriggerTypeUserLogin) {
				continue
			}
			triggered = true
			s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeUserLogin), TriggerTypeUserLogin, nil, nil)
		}
		if triggered {
			s.userLoginHandled = true
			if s.db != nil && agentID != "" {
				errutil.LogIfErr(s.db.SetAutomationMarker(agentID, userLoginMarkerKey, time.Now().UTC().Format(time.RFC3339)), "automation: persistir marcador userLogin")
			}
		}
	}

	_ = previous

	// Remove marcadores órfãos do SQLite (immediate/checkin de fingerprints antigos,
	// recurring:last de tasks deletadas, userlogin de sessões passadas).
	s.cleanupOrphanedMarkers(agentID, current)

	return nil
}

// shouldSkipTriggeredPackageTask aplica o pré-check de estado no GATILHO de
// policy-sync: se a ação de pacote não tem trabalho a fazer, a execução não é
// criada — nem registro, nem notificação, nem spawn do winget no executor.
//
// Vale apenas para gatilhos automáticos (Immediate/AgentCheckIn). Execução
// manual/RunNow continua disparando: quem pediu espera que rode.
func (s *Service) shouldSkipTriggeredPackageTask(ctx context.Context, task AutomationTask) (wingetActionDecision, bool) {
	if !isPackageAction(task.ActionType) {
		return wingetActionDecision{}, false
	}
	s.mu.RLock()
	packages := s.packageManager
	s.mu.RUnlock()
	dec := ShouldSkipPackageActionBeforeExecution(ctx, packages, task)
	return dec, dec.Skip
}

func (s *Service) triggerImmediate(ctx context.Context, agentID, fingerprint string, task AutomationTask) {
	// Gate de janela de manutenção ANTES do dedup de marcador: task one-shot
	// adiada não é marcada como feita (o retorno aqui pula AMBOS os ramos
	// abaixo — com e sem db — e o retry é agendado para o NextStart).
	if s.deferPackageActionToWindow(agentID, task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate) {
		return
	}
	if s.deferPackageActionOnMetered(agentID, task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate) {
		return
	}
	if s.db == nil || agentID == "" || fingerprint == "" {
		if dec, skip := s.shouldSkipTriggeredPackageTask(ctx, task); skip {
			s.logf("automacao: task=%s dispensada no gatilho immediate (%s) - execucao nao criada", strings.TrimSpace(task.TaskID), dec.Reason)
			go s.reportTriggerSkip(agentID, task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate, dec.Reason)
			return
		}
		s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate, nil, nil)
		return
	}
	// C2: a chave inclui LastUpdatedAt — se a task for atualizada no servidor,
	// o marcador antigo (com updatedAt anterior) não existe e o trigger dispara
	// novamente. Antes a chave era só immediate:<fp>:<taskId> e persistia para
	// sempre, bloqueando silenciosamente tasks recriadas/enviadas offline.
	markerKey := "immediate:" + fingerprint + ":" + strings.TrimSpace(task.TaskID) + ":" + task.LastUpdatedAt
	if _, found, err := s.db.GetAutomationMarker(agentID, markerKey); err == nil && found {
		return
	}
	// Agora que uma execução que falha LIBERA o marcador acima, sem este
	// portão uma task permanentemente quebrada seria redisparada a cada
	// policy-sync. O circuit breaker (mesmo marker do anti-loop) pausa a task.
	if s.circuitBreakerPaused(agentID, task.TaskID) {
		return
	}
	// Pré-check de estado NO GATILHO: pacote já instalado/atualizado não vira
	// execução. O marcador é armado para não reavaliar a cada policy-sync (a
	// próxima mudança de fingerprint/LastUpdatedAt reabre a avaliação).
	if dec, skip := s.shouldSkipTriggeredPackageTask(ctx, task); skip {
		s.logf("automacao: task=%s dispensada no gatilho immediate (%s) - execucao nao criada", strings.TrimSpace(task.TaskID), dec.Reason)
		errutil.LogIfErr(s.db.SetAutomationMarker(agentID, markerKey, time.Now().UTC().Format(time.RFC3339)), "automacao: definir marker imediato (sem trabalho)")
		go s.reportTriggerSkip(agentID, task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate, dec.Reason)
		return
	}
	// O marcador é armado no onStart, DEPOIS que a vez na fila chega e a linha da
	// execução existe. Se o guard de concorrência bloquear (execução anterior
	// ainda finalizando), o onStart não roda e o marcador não é armado — armar
	// sem execução deixaria a task muda: o próximo policy-sync cairia no dedup
	// sem executar.
	if !s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate, func() {
		errutil.LogIfErr(s.db.SetAutomationMarker(agentID, markerKey, time.Now().UTC().Format(time.RFC3339)), "automation: definir marker imediato")
	}, nil) {
		s.logf("automacao: execucao da task=%s nao iniciou (ja em andamento) - marcador de trigger nao armado", strings.TrimSpace(task.TaskID))
		return
	}
}

// triggerOnAgentCheckIn dispara tarefas TriggerOnAgentCheckIn com deduplicação por marcador.
// O marcador é atrelado ao fingerprint da política, assim como no triggerImmediate.
// Diferente do immediate, o marcador é resetado quando a política muda (novo fingerprint),
// permitindo que a tarefa seja reexecutada após alteração no servidor.
// TriggerAgentCheckInTasks dispara tasks TriggerOnAgentCheckIn a cada ciclo de inventário
// completo do agent (periodicInventorySync, ~6h). Dedup por janela mínima de 1h via
// marcador SQLite — protege contra chamadas repetidas em pouco tempo (ex.: restarts).
// Chamado pelo App quando o inventário completo é coletado e sincronizado.
func (s *Service) TriggerAgentCheckInTasks(ctx context.Context) {
	if s.isMaintenanceMode() {
		return
	}
	cfg := s.getConfig()
	agentID := strings.TrimSpace(cfg.AgentID)
	if agentID == "" {
		return
	}
	s.mu.RLock()
	state := cloneState(s.state)
	s.mu.RUnlock()
	if len(state.Tasks) == 0 {
		return
	}

	const checkInWindow = time.Hour
	now := time.Now().UTC()
	for _, task := range orderedExecutionTasks(state.Tasks) {
		if !task.TriggerOnAgentCheckIn {
			continue
		}
		taskID := strings.TrimSpace(task.TaskID)
		// Gate de janela ANTES do marcador de ciclo: task adiada não arma o
		// marker "checkin:cycle" (senão ficaria marcada como feita por 1h).
		if s.deferPackageActionToWindow(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn) {
			continue
		}
		if s.deferPackageActionOnMetered(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn) {
			continue
		}
		if s.db != nil {
			markerKey := "checkin:cycle:" + taskID
			if raw, found, err := s.db.GetAutomationMarker(agentID, markerKey); err == nil && found {
				if last, perr := time.Parse(time.RFC3339, raw); perr == nil && now.Sub(last) < checkInWindow {
					continue
				}
			}
			errutil.LogIfErr(s.db.SetAutomationMarker(agentID, markerKey, now.Format(time.RFC3339)), "automation: definir marker checkin-cycle")
		}
		if dec, skip := s.shouldSkipTriggeredPackageTask(ctx, task); skip {
			s.logf("automacao: task=%s dispensada no check-in cycle (%s) - execucao nao criada", taskID, dec.Reason)
			go s.reportTriggerSkip(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn, dec.Reason)
			continue
		}
		s.logf("automacao: check-in cycle — disparando tarefa %s", taskID)
		s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn, nil, nil)
	}
}
func (s *Service) triggerOnAgentCheckIn(ctx context.Context, agentID, fingerprint string, task AutomationTask) {
	// Gate de janela de manutenção ANTES do dedup de marcador (mesmo padrão
	// do triggerImmediate, cobrindo AMBOS os ramos).
	if s.deferPackageActionToWindow(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn) {
		return
	}
	if s.deferPackageActionOnMetered(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn) {
		return
	}
	if s.db == nil || agentID == "" || fingerprint == "" {
		if dec, skip := s.shouldSkipTriggeredPackageTask(ctx, task); skip {
			s.logf("automacao: task=%s dispensada no gatilho checkin (%s) - execucao nao criada", strings.TrimSpace(task.TaskID), dec.Reason)
			go s.reportTriggerSkip(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn, dec.Reason)
			return
		}
		s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn, nil, nil)
		return
	}
	// C2: mesma correção do triggerImmediate — LastUpdatedAt na chave.
	markerKey := "checkin:" + fingerprint + ":" + strings.TrimSpace(task.TaskID) + ":" + task.LastUpdatedAt
	if _, found, err := s.db.GetAutomationMarker(agentID, markerKey); err == nil && found {
		return
	}
	if s.circuitBreakerPaused(agentID, task.TaskID) {
		return
	}
	// Mesmo pré-check de estado do immediate (ver triggerImmediate).
	if dec, skip := s.shouldSkipTriggeredPackageTask(ctx, task); skip {
		s.logf("automacao: task=%s dispensada no gatilho checkin (%s) - execucao nao criada", strings.TrimSpace(task.TaskID), dec.Reason)
		errutil.LogIfErr(s.db.SetAutomationMarker(agentID, markerKey, time.Now().UTC().Format(time.RFC3339)), "automacao: definir marker checkin (sem trabalho)")
		go s.reportTriggerSkip(agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn, dec.Reason)
		return
	}
	// Mesmo motivo do immediate: o marcador só é armado quando a execução
	// realmente começa (onStart), não no enfileiramento.
	if !s.executeTaskAsync(ctx, agentID, task, sourceForTrigger(TriggerTypeAgentCheckIn), TriggerTypeAgentCheckIn, func() {
		errutil.LogIfErr(s.db.SetAutomationMarker(agentID, markerKey, time.Now().UTC().Format(time.RFC3339)), "automation: definir marker checkin")
	}, nil) {
		s.logf("automacao: execucao da task=%s nao iniciou (ja em andamento) - marcador de checkin nao armado", strings.TrimSpace(task.TaskID))
		return
	}
}

// needsArtifactPrefetch informa se a ação precisa baixar o instalador antes de executar.
func needsArtifactPrefetch(actionType AutomationTaskActionType) bool {
	switch actionType {
	case ActionInstallPackage, ActionUpdatePackage, ActionUpdateOrInstallPackage:
		return true
	default:
		return false
	}
}

// prefetchPackageArtifact pré-carrega o instalador de uma task de pacote winget
// (via P2P ou URL) antes do prompt. Best-effort: falhas só são registradas e a
// execução segue pelo fluxo normal. Não roda para pacotes custom/choco/PSADT,
// que não passam pelo roteador winget.
func (s *Service) prefetchPackageArtifact(ctx context.Context, packages PackageManager, task AutomationTask, psadtPolicy PSADTPolicy) {
	preparer, ok := packages.(PackagePreparer)
	// Só ações que instalam/atualizam baixam artefato; remoção não precisa de download.
	if !ok || !needsArtifactPrefetch(task.ActionType) || strings.TrimSpace(task.PackageID) == "" {
		return
	}
	if task.InstallationType != "" && task.InstallationType != InstallationWinget {
		return
	}
	// No modo prompt o chamador já confirmou que há trabalho a fazer; nos demais
	// modos ainda evitamos baixar um pacote que já está em estado final.
	if ResolveNotificationMode(task) != NotificationModePrompt && ShouldSkipPackageActionBeforePrompt(ctx, packages, task) {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, prefetchTimeout)
	defer cancel()
	startedAt := time.Now()
	if err := preparer.Prepare(pctx, task.PackageID); err != nil {
		s.logf("automacao: prefetch do pacote falhou task=%s packageId=%s motivo=%v (execucao seguira pelo fluxo normal)", strings.TrimSpace(task.TaskID), strings.TrimSpace(task.PackageID), err)
		return
	}
	s.logf("automacao: prefetch concluido task=%s packageId=%s em %s", strings.TrimSpace(task.TaskID), strings.TrimSpace(task.PackageID), time.Since(startedAt).Round(time.Millisecond))
}

// executeTaskAsync dispara a execução em background e informa se ela foi
// ACEITA (não se já começou a rodar: com a fila ordenada ela pode esperar a vez
// por minutos). Retorna false quando o agente é inválido ou já existe uma
// execução da mesma task+trigger em andamento.
//
// onStart (opcional) roda dentro da goroutine, quando a vez chega e a linha da
// execução já existe. É o lugar para armar o marcador de dedup do gatilho:
// armar no enfileiramento deixaria a task MUDA se o processo reiniciasse antes
// de a execução criar a linha (não haveria nada para o watchdog reconciliar).
func (s *Service) executeTaskAsync(ctx context.Context, agentID string, task AutomationTask, sourceType AutomationExecutionSourceType, triggerType TriggerType, onStart func(), onComplete func(success bool)) bool {
	if agentID == "" || s.isMaintenanceMode() {
		return false
	}
	activeKey := strings.TrimSpace(task.TaskID) + "|" + string(triggerType)

	s.mu.Lock()
	if s.activeTasks[activeKey] {
		s.mu.Unlock()
		return false
	}
	s.activeTasks[activeKey] = true
	packages := s.packageManager
	authorize := s.packageAuthorize
	psadtPolicy := s.resolvePSADTPolicyLocked()
	notifyDispatcher := s.notifyDispatcher
	packageChange := s.onPackageChange
	deferStateSnapshot := s.deferByTask[strings.TrimSpace(task.TaskID)]
	s.mu.Unlock()

	// Fila ordenada da policy: o ticket entra ANTES de a goroutine existir, para
	// a ordem de execução ser a ordem de enfileiramento (e não o agendamento do
	// runtime). RunNow/manual continua fora da fila.
	ticket := ""
	if isPolicyOrderedTrigger(triggerType) {
		ticket = activeKey + "|" + uuid.NewString()
		s.execQueue.enqueue(ticket)
	}

	go func() {
		if ticket != "" {
			s.execQueue.waitTurn(ticket)
		}
		defer func() {
			s.mu.Lock()
			delete(s.activeTasks, activeKey)
			s.mu.Unlock()
			if ticket != "" {
				s.execQueue.release(ticket)
			}
		}()

		welcome := resolvePSADTWelcomeOptions(task)
		nowUTC := time.Now().UTC()
		if !deferStateSnapshot.NextAttempt.IsZero() && nowUTC.Before(deferStateSnapshot.NextAttempt) {
			s.logf("automacao: task=%s aguardando proxima tentativa de deferimento em %s", strings.TrimSpace(task.TaskID), deferStateSnapshot.NextAttempt.UTC().Format(time.RFC3339))
			// O timer do adiamento vive só em memória e se perde num restart; o
			// registro por task reagenda sem multiplicar timers.
			s.scheduleDeferRetry(agentID, task, sourceType, triggerType, deferStateSnapshot.NextAttempt)
			return
		}

		startedAt := time.Now().UTC()
		executionID := uuid.NewString()
		correlationID := uuid.NewString()

		// Registra a execução como EM VOO antes de gravar a linha: o finalizador
		// de segurança é registrado depois, então (ordem LIFO dos defers) ele roda
		// ANTES desta limpeza — a execução só sai do mapa quando já tem estado
		// terminal persistido.
		s.mu.Lock()
		s.activeExecutions[executionID] = true
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.activeExecutions, executionID)
			s.mu.Unlock()
		}()
		// Execução disparada por POLICY (sem comando despachado pelo servidor):
		// geramos um commandId local para que ack/result cheguem ao servidor pelo
		// caminho já previsto na API (UpsertPolicyExecutionAsync documenta
		// exatamente "commandId gerado pelo próprio agent"). Sem isso, execuções
		// de policy-sync não apareciam no dashboard e o motivo do skip (NoOp) se
		// perdia.
		commandID := strings.TrimSpace(task.CommandID)
		if commandID == "" {
			commandID = uuid.NewString()
		}
		entry := database.AutomationExecutionEntry{
			ExecutionID:      executionID,
			AgentID:          agentID,
			CommandID:        commandID,
			TaskID:           strings.TrimSpace(task.TaskID),
			TaskName:         strings.TrimSpace(task.Name),
			ActionType:       string(task.ActionType),
			InstallationType: string(task.InstallationType),
			SourceType:       string(sourceType),
			TriggerType:      string(triggerType),
			Status:           string(ExecutionStatusDispatched),
			CorrelationID:    correlationID,
			StartedAt:        startedAt,
			PackageID:        strings.TrimSpace(task.PackageID),
			ScriptID:         strings.TrimSpace(task.ScriptID),
			MetadataJSON:     buildExecutionMetadata(task, triggerType, "start", nil, &psadtPolicy),
		}
		if s.db != nil {
			errutil.LogIfErr(s.db.UpsertAutomationExecution(entry), "automation: persistir execucao iniciada")
		}
		s.refreshDerivedState(agentID)

		// Nenhuma saída deste goroutine pode deixar a linha em "Dispatched".
		// Um return antecipado (ramo de adiamento), um panic, um ctx cancelado ou
		// uma falha do upsert final deixavam a execução eternamente em
		// andamento — e, como o marcador de trigger já havia sido gravado, a task
		// NUNCA mais era disparada (bug do Brave: 167 MB baixados, zero
		// instalações e o preload repetindo indefinidamente).
		finalized := false
		retryScheduled := false
		defer func() {
			if r := recover(); r != nil {
				s.logf("automacao: panic na execucao da task=%s: %v", strings.TrimSpace(task.TaskID), r)
			}
			if finalized || s.db == nil {
				return
			}
			if entry.Status == string(ExecutionStatusDispatched) || entry.Status == string(ExecutionStatusAcknowledged) {
				entry.Status = string(ExecutionStatusFailed)
			}
			entry.FinishedAt = time.Now().UTC()
			entry.Success = false
			entry.SuccessSet = true
			if strings.TrimSpace(entry.ErrorMessage) == "" {
				entry.ErrorMessage = "execucao nao concluida (interrompida, cancelada ou sem resultado)"
			}
			errutil.LogIfErr(s.db.UpsertAutomationExecution(entry), "automation: persistir encerramento de execucao sem resultado")
			s.logf("automacao: execucao encerrada sem resultado task=%s execution=%s status=%s", strings.TrimSpace(task.TaskID), entry.ExecutionID, entry.Status)
			if !retryScheduled {
				// Sem resultado e sem retry já agendado: registra a falha no
				// anti-loop e LIBERA a deduplicação do gatilho para a task voltar a
				// ser disparada. O circuit breaker limita a repetição.
				s.updateAntiLoopState(agentID, task, ExecutionResult{Success: false, ErrorMessage: entry.ErrorMessage})
				s.releaseTriggerMarkers(agentID, entry.TaskID)
			}
			s.refreshDerivedState(agentID)
		}()

		// A vez na fila chegou, a linha da execução já foi persistida e o
		// finalizador (que libera o marcador em falha) já está armado.
		if onStart != nil {
			onStart()
		}

		// Pré-checagem do prompt: se a ação de pacote já está em estado final
		// (instalado/atualizado), NÃO interrompe o usuário com o Welcome/toast — o
		// executor faria o skip logo depois da confirmação. O prompt só ocorre
		// quando realmente há algo a executar.
		var startResp AutomationNotificationResponse
		if ResolveNotificationMode(task) == NotificationModePrompt && ShouldSkipPackageActionBeforePrompt(ctx, packages, task) {
			s.logf("automacao: task=%s ja em estado final - prompt de confirmacao ignorado", strings.TrimSpace(task.TaskID))
		} else {
			// Prefetch ANTES do prompt: o instalador é baixado/publicado no cache
			// enquanto o app do usuário ainda está aberto; o prompt só aparece com o
			// arquivo pronto e a execução fica restrita à instalação.
			s.prefetchPackageArtifact(ctx, packages, task, psadtPolicy)
			startResp = s.dispatchExecutionNotification(notifyDispatcher, task, entry, nil, deferStateSnapshot, welcome)
		}
		if s.shouldDeferExecution(task, startResp) {
			next := s.recordAndGetNextDefer(agentID, executionID, task, deferStateSnapshot, welcome)
			if next.IsZero() {
				s.logf("automacao: defer ignorado para task=%s por limite esgotado", strings.TrimSpace(task.TaskID))
			} else {
				s.logf("automacao: task=%s adiada; proxima tentativa em %s", strings.TrimSpace(task.TaskID), next.UTC().Format(time.RFC3339))
				taskCopy := task
				delay := time.Until(next)
				if delay < 0 {
					delay = 0
				}
				time.AfterFunc(delay, func() {
					s.executeTaskAsync(context.Background(), agentID, taskCopy, sourceType, triggerType, nil, nil)
				})
				// Estado terminal da linha: o retry JÁ está agendado acima, logo o
				// finalizador não deve liberar o marcador de trigger (evita disparo
				// duplicado pelo próximo policy-sync).
				entry.Status = string(ExecutionStatusDeferred)
				entry.ErrorMessage = "adiada pelo usuario; nova tentativa agendada para " + next.UTC().Format(time.RFC3339)
				retryScheduled = true
				return
			}
		}

		if entry.CommandID != "" {
			ack := AckRequest{
				TaskID:       entry.TaskID,
				ScriptID:     entry.ScriptID,
				SourceType:   sourceType,
				MetadataJSON: buildExecutionMetadata(task, triggerType, "ack", nil, &psadtPolicy),
			}
			if err := s.sendOrQueueCallback(ctx, agentID, executionID, entry.CommandID, CallbackTypeAck, ack, correlationID); err == nil {
				entry.Status = string(ExecutionStatusAcknowledged)
				if s.db != nil {
					errutil.LogIfErr(s.db.UpsertAutomationExecution(entry), "automation: persistir ack")
				}
			}
		}

		// Carrega custom fields para esta execução (falha silenciosa - não bloqueia a execução).
		cfg := s.getConfig()
		cfCtx := s.loadCustomFieldsForExecution(ctx, cfg, executionID, entry.TaskID, entry.ScriptID, correlationID)
		defer s.clearCustomFieldCtx(executionID)

		// Teto duro: nenhuma execução pode ficar viva indefinidamente.
		execCtx, cancelExec := context.WithTimeout(ctx, resolveExecutionHardTimeout(psadtPolicy))
		result := executeTask(execCtx, packages, authorize, task, psadtPolicy, cfCtx.Fields, s.maintenanceWindow())
		cancelExec()

		// Parseia valores coletados pelo script via protocolo MDZ_COLLECT.
		collectedItems, cleanedOutput := parseCollectedValues(result.Output)
		result.Output = cleanedOutput
		// Sinal de "nada a fazer" emitido pelo próprio script (MDZ_SKIP): vira
		// NoOp para não notificar conclusão e para o anti-loop contar o skip.
		if skipReason, cleanedBySkip := parseSkipSignal(result.Output); skipReason != "" {
			result.Output = cleanedBySkip
			if result.Success {
				result.NoOp = true
				if strings.TrimSpace(result.NoOpReason) == "" {
					result.NoOpReason = skipReason
				}
				s.logf("automacao: task=%s declarou nada a fazer (MDZ_SKIP): %s", strings.TrimSpace(task.TaskID), skipReason)
			}
		}
		collectorResult := result
		submitReport := s.postCollectedValues(ctx, cfg, executionID, task, collectedItems, cfCtx, correlationID)
		if summary := FormatCollectedIssuesSummary(submitReport.Issues); summary != "" {
			if strings.TrimSpace(result.Output) != "" {
				result.Output += "\n\n" + summary
			} else {
				result.Output = summary
			}
		}

		// Tarefa coletora: grava a última linha da saída limpa no campo configurado,
		// exceto se MDZ_COLLECT já gravou com sucesso nesse mesmo campo.
		if submitReport.HasAcceptedDefinitionID(task.CollectorFieldDefinitionID) {
			s.logf("automacao: campo do coletor %s ja gravado via MDZ_COLLECT; postCollectorValue ignorado (task=%s)", strings.TrimSpace(task.CollectorFieldDefinitionID), task.TaskID)
		} else {
			s.postCollectorValue(ctx, cfg, task, collectorResult, correlationID)
		}

		// Opção "gravar saída como nota": registra o resultado no histórico do agente.
		s.postExecutionNote(ctx, cfg, task, result, correlationID)

		entry.FinishedAt = time.Now().UTC()
		entry.Success = result.Success
		entry.SuccessSet = true
		entry.ExitCode = result.ExitCode
		entry.ExitCodeSet = result.ExitCodeSet
		entry.Output = result.Output
		entry.ErrorMessage = result.ErrorMessage
		entry.MetadataJSON = buildExecutionMetadata(task, triggerType, "result", &result, &psadtPolicy)
		// Relatório: quais campos a execução leu/coletou (somente nomes).
		entry.MetadataJSON = mergeJSONMetadata(
			entry.MetadataJSON,
			"customFields",
			buildCustomFieldReportMetadata(cfCtx, collectedItems, task.CollectorFieldDefinitionID))
		if result.Success {
			entry.Status = string(ExecutionStatusCompleted)
		} else {
			entry.Status = string(ExecutionStatusFailed)
		}
		// Só marca como finalizado se o resultado terminal FOI persistido: se o
		// upsert falhar (SQLITE_BUSY/lock), o finalizador de segurança precisa
		// tentar de novo — senão a linha fica "Dispatched" no banco até o
		// próximo restart, exatamente o que o finalizador existe para evitar.
		terminalPersisted := s.db == nil
		if s.db != nil {
			if err := s.db.UpsertAutomationExecution(entry); err != nil {
				s.logf("automacao: falha ao persistir resultado da execucao task=%s: %v (finalizador tentara novamente)", strings.TrimSpace(task.TaskID), err)
			} else {
				terminalPersisted = true
			}
		}
		finalized = terminalPersisted

		if entry.CommandID != "" {
			payload := ResultRequest{
				TaskID:       entry.TaskID,
				ScriptID:     entry.ScriptID,
				SourceType:   sourceType,
				Success:      result.Success,
				ErrorMessage: result.ErrorMessage,
				MetadataJSON: entry.MetadataJSON,
			}
			if result.ExitCodeSet {
				exitCode := result.ExitCode
				payload.ExitCode = &exitCode
			}
			_ = s.sendOrQueueCallback(ctx, agentID, executionID, entry.CommandID, CallbackTypeResult, payload, correlationID)
		}
		// Notifica o chamador do resultado (ex: marcador recurring:last).
		if onComplete != nil {
			onComplete(result.Success)
		}

		// Instalação/atualização/remoção pela Loja/automação concluída com
		// sucesso: agenda o refresh de inventário (debounce) para o dashboard
		// refletir a mudança sem esperar o sync periódico (~6h). Em falha o
		// pacote não mudou — nada a reconciliar.
		if result.Success && packageChange != nil {
			if action, ok := packageChangeActionForTask(task); ok {
				packageChange(action, strings.TrimSpace(task.PackageID))
			}
		}

		// Anti-loop (Fase 1): atualiza backoff de skips e circuit breaker
		// para tasks winget recorrentes. Skips benignos consecutivos ativam
		// backoff; falhas consecutivas idênticas abrem o circuit breaker.
		s.updateAntiLoopState(agentID, task, result)

		// Falha real (não skip benigno): LIBERA a deduplicação do gatilho para a
		// task poder ser redisparada no próximo policy-sync (5 min). O circuit
		// breaker acima pausa a task por 24 h após 3 falhas consecutivas, então
		// isso não gera loop infinito — mas impede o caso "falhou uma vez e
		// nunca mais tentou" (que era o comportamento anterior para tasks
		// Immediate, que não têm outro gatilho).
		if !result.Success {
			s.releaseTriggerMarkers(agentID, entry.TaskID)
		}

		// A15: leitura do deferByTask SEMPRE sob lock — loadDeferStateForAgent
		// substitui o mapa inteiro a cada policy-sync e recordAndGetNextDefer/
		// clearDeferState escrevem sob s.mu. Leitura concorrente de map com
		// escrita é fatal error do runtime (derruba o processo inteiro).
		var finalDeferState deferState
		s.mu.Lock()
		finalDeferState = s.deferByTask[strings.TrimSpace(task.TaskID)]
		s.mu.Unlock()
		s.dispatchExecutionNotification(notifyDispatcher, task, entry, &result, finalDeferState, welcome)
		s.clearDeferState(agentID, task.TaskID, entry.Status)

		s.refreshDerivedState(agentID)
	}()
	return true
}

// reportTriggerSkip registra no servidor que a tarefa foi dispensada NO
// GATILHO por já estar em estado final (pré-check de estado). Usa o mesmo
// caminho ack/result das execuções disparadas por policy — a API cria o report
// a partir do commandId gerado pelo agente — e marca no metadata que NÃO houve
// execução (stage=trigger-skip, noOp=true, motivo), para o dashboard
// distinguir "já estava instalado" de "instalou agora".
//
// Roda em goroutine: o policy-sync percorre todas as tarefas e não pode ficar
// preso em round-trip HTTP.
func (s *Service) reportTriggerSkip(agentID string, task AutomationTask, sourceType AutomationExecutionSourceType, triggerType TriggerType, reason string) {
	if s == nil || s.client == nil || s.db == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	taskID := strings.TrimSpace(task.TaskID)
	meta := map[string]any{
		"stage":       "trigger-skip",
		"triggerType": string(triggerType),
		"taskName":    task.Name,
		"actionType":  string(task.ActionType),
		"packageId":   task.PackageID,
		"scriptId":    task.ScriptID,
		"noOp":        true,
	}
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		meta["noOpReason"] = trimmed
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return
	}

	ctx := context.Background()
	commandID := uuid.NewString()
	executionID := uuid.NewString()
	correlationID := uuid.NewString()

	ack := AckRequest{TaskID: taskID, ScriptID: task.ScriptID, SourceType: sourceType, MetadataJSON: string(raw)}
	if err := s.sendOrQueueCallback(ctx, agentID, executionID, commandID, CallbackTypeAck, ack, correlationID); err != nil {
		s.logf("automacao: falha ao reportar skip no gatilho (task=%s): %v", taskID, err)
		return
	}
	result := ResultRequest{TaskID: taskID, ScriptID: task.ScriptID, SourceType: sourceType, Success: true, MetadataJSON: string(raw)}
	if err := s.sendOrQueueCallback(ctx, agentID, executionID, commandID, CallbackTypeResult, result, correlationID); err != nil {
		s.logf("automacao: falha ao reportar resultado do skip no gatilho (task=%s): %v", taskID, err)
	}
}

func (s *Service) sendOrQueueCallback(ctx context.Context, agentID, executionID, commandID string, callbackType CallbackType, payload any, correlationID string) error {
	if strings.TrimSpace(commandID) == "" {
		return nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	cfg := s.getConfig()

	var callbackErr error
	switch callbackType {
	case CallbackTypeAck:
		var req AckRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return err
		}
		callbackErr = s.client.AckExecution(ctx, cfg, commandID, req, correlationID)
	case CallbackTypeResult:
		var req ResultRequest
		if err := json.Unmarshal(body, &req); err != nil {
			return err
		}
		callbackErr = s.client.ReportExecutionResult(ctx, cfg, commandID, req, correlationID)
	case CallbackTypeSensorSamples:
		// Lote de sensores: command_id da fila carrega o runId/lote (não existe
		// execução de automação associada).
		var req SensorResultBatch
		if err := json.Unmarshal(body, &req); err != nil {
			return err
		}
		_, callbackErr = s.client.ReportSensorSamples(ctx, cfg, req, correlationID)
	default:
		callbackErr = fmt.Errorf("callbackType invalido")
	}
	if callbackErr == nil {
		return nil
	}
	// Lote REJEITADO pelo conteúdo (400) não é retentável: enfileirar viraria
	// poison pill (reenvio idêntico a cada backoff, para sempre). O lote é
	// descartado e o erro volta para o chamador logar.
	if isSensorBatchRejected(callbackErr) {
		return callbackErr
	}
	if s.db == nil {
		return callbackErr
	}
	queueEntry := database.AutomationCallbackEntry{
		AgentID:       agentID,
		ExecutionID:   executionID,
		CommandID:     commandID,
		CallbackType:  string(callbackType),
		CorrelationID: correlationID,
		PayloadJSON:   string(body),
		Attempts:      1,
		NextAttemptAt: time.Now().Add(callbackBackoff(1)),
		LastError:     callbackErr.Error(),
	}
	if err := s.db.EnqueueAutomationCallback(queueEntry); err != nil {
		return err
	}
	return callbackErr
}

// postExecutionNote grava a saída da execução como nota no agent (histórico),
// quando a tarefa tem a opção habilitada.
func (s *Service) postExecutionNote(ctx context.Context, cfg RuntimeConfig, task AutomationTask, result ExecutionResult, correlationID string) {
	if !task.WriteOutputToNote {
		return
	}

	content := buildExecutionNoteContent(task, result)
	if strings.TrimSpace(content) == "" {
		return
	}

	if err := s.client.CreateAgentNote(ctx, cfg, content, correlationID); err != nil {
		s.logf("automacao: falha ao gravar a saida como nota (task=%s): %v", task.TaskID, err)
	}
}

// postCollectorValue grava a saída de uma tarefa coletora no campo customizado
// escolhido na definição da tarefa. O servidor continua sendo a autoridade:
// valida vínculo/allowAgentWrite, aplica o rate-limit e audita a escrita.
func (s *Service) postCollectorValue(ctx context.Context, cfg RuntimeConfig, task AutomationTask, result ExecutionResult, correlationID string) {
	fieldID := strings.TrimSpace(task.CollectorFieldDefinitionID)
	if fieldID == "" {
		return
	}

	// Tarefa que falhou não grava: a "última linha" de um script com erro costuma
	// ser a mensagem de falha, que não é o dado coletado.
	if !result.Success {
		s.logf("automacao: coletor ignorado porque a execucao falhou (task=%s)", task.TaskID)
		return
	}

	value := collectorValueFromOutput(result.Output)
	if value == "" {
		s.logf("automacao: tarefa coletora sem saida para gravar (task=%s)", task.TaskID)
		return
	}

	payload := CollectedValueRequest{
		DefinitionID: &fieldID,
		Value:        json.RawMessage(strconv.Quote(value)),
	}
	if taskID := strings.TrimSpace(task.TaskID); taskID != "" {
		payload.TaskID = &taskID
	}
	if scriptID := strings.TrimSpace(task.ScriptID); scriptID != "" {
		payload.ScriptID = &scriptID
	}

	if _, err := s.client.CollectCustomFieldValue(ctx, cfg, payload, correlationID); err != nil {
		s.logf("automacao: falha ao gravar campo do coletor (task=%s): %v", task.TaskID, err)
	}
}

// loadCustomFieldsForExecution consulta o endpoint de runtime e armazena o contexto em memória
// escopado ao executionID. Em caso de erro, retorna um contexto vazio (não bloqueia a execução).
func (s *Service) loadCustomFieldsForExecution(ctx context.Context, cfg RuntimeConfig, executionID, taskID, scriptID, correlationID string) *ExecutionCustomFieldCtx {
	fields, err := s.client.GetRuntimeCustomFields(ctx, cfg, taskID, scriptID, correlationID)
	if err != nil {
		s.logf("automacao: falha ao carregar custom fields para execucao %s: %v", executionID, err)
		empty := &ExecutionCustomFieldCtx{
			Fields:    make(map[string]any),
			rawByName: make(map[string]RuntimeCustomField),
			rawByID:   make(map[string]RuntimeCustomField),
		}
		return empty
	}
	cfCtx := buildExecutionCustomFieldCtx(fields)
	s.cfMu.Lock()
	s.cfCache[executionID] = cfCtx
	s.cfMu.Unlock()
	s.logf("automacao: custom fields carregados para execucao %s: total=%d publicos=%d", executionID, len(fields), len(cfCtx.Fields))
	return cfCtx
}

// LoadRuntimeCustomFieldsForScript carrega os custom fields para uma execução direta de script.
func (s *Service) LoadRuntimeCustomFieldsForScript(ctx context.Context, executionID, scriptID string) *ExecutionCustomFieldCtx {
	if s == nil {
		return &ExecutionCustomFieldCtx{
			Fields:    make(map[string]any),
			rawByName: make(map[string]RuntimeCustomField),
			rawByID:   make(map[string]RuntimeCustomField),
		}
	}
	cfg := s.getConfig()
	return s.loadCustomFieldsForExecution(ctx, cfg, executionID, "", scriptID, "")
}

// ClearCustomFieldCtx remove o contexto de custom fields da execução da memória.
func (s *Service) ClearCustomFieldCtx(executionID string) {
	if s == nil {
		return
	}
	s.clearCustomFieldCtx(executionID)
}

// CollectedSubmitIssue descreve um campo MDZ_COLLECT que não pôde ser persistido
// (bloqueado localmente pelo runtime cache ou rejeitado pelo servidor).
type CollectedSubmitIssue struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// CollectedSubmitReport resume o envio dos valores MDZ_COLLECT de uma execução.
type CollectedSubmitReport struct {
	Accepted              int                    `json:"accepted"`
	Issues                []CollectedSubmitIssue `json:"issues,omitempty"`
	AcceptedDefinitionIDs map[string]struct{}    `json:"-"`
}

// HasAcceptedDefinitionID informa se o definitionID já foi gravado via MDZ_COLLECT nesta execução.
func (r CollectedSubmitReport) HasAcceptedDefinitionID(id string) bool {
	norm := strings.ToLower(strings.TrimSpace(id))
	if norm == "" || len(r.AcceptedDefinitionIDs) == 0 {
		return false
	}
	_, ok := r.AcceptedDefinitionIDs[norm]
	return ok
}

// FormatCollectedIssuesSummary formata um aviso compacto (sem valores) para anexar
// à saída da execução quando campos MDZ_COLLECT são bloqueados ou rejeitados.
func FormatCollectedIssuesSummary(issues []CollectedSubmitIssue) string {
	if len(issues) == 0 {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[MDZ_COLLECT] %d campo(s) nao gravado(s):", len(issues))
	for _, iss := range issues {
		field := strings.TrimSpace(iss.Field)
		if field == "" {
			field = "(sem nome)"
		}
		fmt.Fprintf(&sb, "\n  - %s: %s", field, strings.TrimSpace(iss.Reason))
	}
	return sb.String()
}

func collectedFieldLabel(item CollectedValueRequest) string {
	if item.Name != nil && strings.TrimSpace(*item.Name) != "" {
		return strings.TrimSpace(*item.Name)
	}
	if item.DefinitionID != nil && strings.TrimSpace(*item.DefinitionID) != "" {
		return strings.TrimSpace(*item.DefinitionID)
	}
	return "(sem nome)"
}

// SubmitCollectedValues valida e envia valores MDZ_COLLECT para execução direta de script.
// Retorna quantos valores foram aceitos pelo servidor.
func (s *Service) SubmitCollectedValues(ctx context.Context, executionID, scriptID string, items []CollectedValueRequest, cfCtx *ExecutionCustomFieldCtx, correlationID string) int {
	return s.SubmitCollectedValuesWithReport(ctx, executionID, scriptID, items, cfCtx, correlationID).Accepted
}

// SubmitCollectedValuesWithReport valida e envia valores MDZ_COLLECT retornando o resumo de aceitos e falhas.
func (s *Service) SubmitCollectedValuesWithReport(ctx context.Context, executionID, scriptID string, items []CollectedValueRequest, cfCtx *ExecutionCustomFieldCtx, correlationID string) CollectedSubmitReport {
	if s == nil || len(items) == 0 {
		return CollectedSubmitReport{}
	}
	cfg := s.getConfig()
	return s.postCollectedValues(ctx, cfg, executionID, AutomationTask{ScriptID: scriptID}, items, cfCtx, correlationID)
}

// SubmitScriptNote grava a saída da execução direta de script como nota no agente.
func (s *Service) SubmitScriptNote(ctx context.Context, scriptName string, result ExecutionResult, correlationID string) {
	if s == nil {
		return
	}
	cfg := s.getConfig()
	task := AutomationTask{
		Name:              scriptName,
		WriteOutputToNote: true,
	}
	s.postExecutionNote(ctx, cfg, task, result, correlationID)
}

// clearCustomFieldCtx remove o contexto de custom fields da execução da memória.
func (s *Service) clearCustomFieldCtx(executionID string) {
	s.cfMu.Lock()
	delete(s.cfCache, executionID)
	s.cfMu.Unlock()
}

// postCollectedValues valida localmente e posta cada valor coletado pelo script.
func (s *Service) postCollectedValues(ctx context.Context, cfg RuntimeConfig, executionID string, task AutomationTask, items []CollectedValueRequest, cfCtx *ExecutionCustomFieldCtx, correlationID string) CollectedSubmitReport {
	if len(items) == 0 {
		return CollectedSubmitReport{}
	}
	var report CollectedSubmitReport
	taskID := strings.TrimSpace(task.TaskID)
	scriptID := strings.TrimSpace(task.ScriptID)
	for i := range items {
		// Propaga contexto de taskId/scriptId se não informado pelo script.
		if items[i].TaskID == nil && taskID != "" {
			id := taskID
			items[i].TaskID = &id
		}
		if items[i].ScriptID == nil && scriptID != "" {
			id := scriptID
			items[i].ScriptID = &id
		}
		fieldLabel := collectedFieldLabel(items[i])
		// Validação local fail-fast.
		if err := validateCollectedWrite(cfCtx, items[i]); err != nil {
			reason := sanitizeCustomFieldErrForLog(err)
			s.logf("automacao: campo coletado bloqueado (execucao=%s): %s", executionID, reason)
			report.Issues = append(report.Issues, CollectedSubmitIssue{Field: fieldLabel, Reason: reason})
			continue
		}
		resp, err := s.client.CollectCustomFieldValue(ctx, cfg, items[i], correlationID)
		if err != nil {
			var reason string
			if _, isBiz := err.(*ErrCustomFieldWrite); isBiz {
				reason = sanitizeCustomFieldErrForLog(err)
				s.logf("automacao: coleta rejeitada pelo servidor (execucao=%s): %s", executionID, reason)
			} else {
				reason = "falha de comunicacao com o servidor"
				s.logf("automacao: falha de transporte ao postar campo coletado (execucao=%s): %v", executionID, err)
			}
			report.Issues = append(report.Issues, CollectedSubmitIssue{Field: fieldLabel, Reason: reason})
			continue
		}
		var resolvedDefID string
		if resp != nil && strings.TrimSpace(resp.DefinitionID) != "" {
			resolvedDefID = strings.TrimSpace(resp.DefinitionID)
		} else if items[i].DefinitionID != nil && strings.TrimSpace(*items[i].DefinitionID) != "" {
			resolvedDefID = strings.TrimSpace(*items[i].DefinitionID)
		} else if cfCtx != nil && items[i].Name != nil && strings.TrimSpace(*items[i].Name) != "" {
			rawName := strings.TrimSpace(*items[i].Name)
			if f, ok := cfCtx.rawByName[strings.ToLower(rawName)]; ok {
				resolvedDefID = strings.TrimSpace(f.DefinitionID)
			} else if f, ok := cfCtx.rawByName[rawName]; ok {
				resolvedDefID = strings.TrimSpace(f.DefinitionID)
			}
		}
		if resolvedDefID != "" {
			if report.AcceptedDefinitionIDs == nil {
				report.AcceptedDefinitionIDs = make(map[string]struct{})
			}
			report.AcceptedDefinitionIDs[strings.ToLower(resolvedDefID)] = struct{}{}
		}
		report.Accepted++
	}
	return report
}

func (s *Service) rebuildRecurringSchedules(ctx context.Context, previous, current []AutomationTask) {
	s.startCron()

	// Constrói mapas de diff para evitar remover/recriar jobs que não mudaram.
	prevByID := make(map[string]AutomationTask, len(previous))
	for _, t := range previous {
		prevByID[t.TaskID] = t
	}
	currByID := make(map[string]AutomationTask, len(current))
	for _, t := range current {
		currByID[t.TaskID] = t
	}

	s.mu.Lock()
	cronInstance := s.cron
	// Remove apenas jobs cuja tarefa foi deletada ou alterada.
	for taskID, entryID := range s.cronEntries {
		curr, currExists := currByID[taskID]
		prev, prevExists := prevByID[taskID]
		if !currExists || !prevExists || cronKey(prev) != cronKey(curr) {
			cronInstance.Remove(entryID)
			delete(s.cronEntries, taskID)
		}
	}
	s.mu.Unlock()

	for _, task := range current {
		if !task.TriggerRecurring || strings.TrimSpace(task.ScheduleCron) == "" {
			continue
		}

		// Pula se já existe um job igual para esta tarefa.
		existingPrev, hadPrev := prevByID[task.TaskID]
		existingCurr, hasCurr := currByID[task.TaskID]
		s.mu.RLock()
		_, hasEntry := s.cronEntries[task.TaskID]
		s.mu.RUnlock()
		if hasEntry && hadPrev && hasCurr && cronKey(existingPrev) == cronKey(existingCurr) {
			continue // job não mudou, mantém
		}

		taskCopy := task
		entryID, err := cronInstance.AddFunc(strings.TrimSpace(task.ScheduleCron), func() {
			agentID := strings.TrimSpace(s.getConfig().AgentID)
			taskID := strings.TrimSpace(taskCopy.TaskID)
			// Gate de janela de manutenção ANTES do dedup de marcador (cooldown):
			// fora da janela, adia para o NextStart e sai sem tocar em markers.
			if s.deferPackageActionToWindow(agentID, taskCopy, sourceForTrigger(TriggerTypeRecurring), TriggerTypeRecurring) {
				return
			}
			if s.deferPackageActionOnMetered(agentID, taskCopy, sourceForTrigger(TriggerTypeRecurring), TriggerTypeRecurring) {
				return
			}
			// Dedup persistente: evita reexecucao apos crash do agente no mesmo intervalo do cron.
			// Verifica cooldown de 60s - se a ultima execucao foi ha menos de 60s, pula.
			s.mu.RLock()
			db := s.db
			s.mu.RUnlock()
			if db != nil && agentID != "" && taskID != "" {
				markerKey := "recurring:last:" + taskID
				if lastRun, found, err := db.GetAutomationMarker(agentID, markerKey); err == nil && found {
					if lastTS, parseErr := time.Parse(time.RFC3339, lastRun); parseErr == nil {
						if time.Since(lastTS) < 60*time.Second {
							s.logf("automacao: tarefa recorrente %s pulada - ultima execucao em %s (cooldown)", taskID, lastTS.UTC().Format(time.RFC3339))
							return
						}
					}
				}
			}
			// Circuit breaker: falhas consecutivas pausam a task por failureCooldown.
			// M26: guard de nil (mesmo padrão do bloco de cooldown acima).
			if db != nil {
				if cbRaw, found, err := db.GetAutomationMarker(agentID, "circuit:fail:"+taskID); err == nil && found {
					if cb, ok := parseCircuitBreakerState(cbRaw); ok && circuitBreakerOpen(cb, time.Now().UTC()) {
						s.logf("automacao: tarefa recorrente %s pausada por falhas repetidas (%d) - retoma em %s", taskID, cb.Failures, cb.OpenUntil.UTC().Format(time.RFC3339))
						return
					}
				}
			}
			// Backoff de skips benignos: após consecutiveSkipThreshold skips idênticos,
			// pula slots até SkipUntil (marker skipbackoff).
			if db != nil {
				if skipRaw, found, err := db.GetAutomationMarker(agentID, "skipbackoff:"+taskID); err == nil && found {
					if st, ok := parseSkipBackoffState(skipRaw); ok && time.Now().UTC().Before(st.SkipUntil) {
						s.logf("automacao: tarefa recorrente %s em backoff de skips (%d consecutivos) - retoma em %s", taskID, st.Count, st.SkipUntil.UTC().Format(time.RFC3339))
						return
					}
				}
			}
			// O marcador é atualizado APÓS a execução via callback onComplete,
			// garantindo que falhas não bloqueiem o próximo slot do cron.
			s.executeTaskAsync(ctx, agentID, taskCopy, sourceForTrigger(TriggerTypeRecurring), TriggerTypeRecurring, nil,
				func(success bool) {
					s.mu.RLock()
					db := s.db
					s.mu.RUnlock()
					if db != nil && agentID != "" && taskID != "" {
						markerKey := "recurring:last:" + taskID
						errutil.LogIfErr(db.SetAutomationMarker(agentID, markerKey, time.Now().UTC().Format(time.RFC3339)), "automacao: atualizar marcador recorrente")
					}
				})
		})
		if err != nil {
			s.logf("automacao: cron invalido para tarefa %s: %v", task.TaskID, err)
			continue
		}
		s.mu.Lock()
		s.cronEntries[task.TaskID] = entryID
		s.mu.Unlock()
	}
}

// cronKey produz uma chave estável para comparar se a configuração de cron de uma tarefa mudou.
func cronKey(t AutomationTask) string {
	return t.TaskID + "|" + t.ScheduleCron + "|" + strconv.FormatBool(t.TriggerRecurring)
}

// collectValidMarkerKeys coleta todas as chaves de marcadores legítimas para as tarefas atuais.
// Chaves órfãs (de fingerprints/tasks antigas) serão removidas por cleanupOrphanedMarkers.
func (s *Service) collectValidMarkerKeys(current State) []string {
	keys := make([]string, 0, len(current.Tasks)*2+2)

	fingerprint := current.PolicyFingerprint
	for _, task := range current.Tasks {
		taskID := strings.TrimSpace(task.TaskID)
		if taskID == "" {
			continue
		}
		// C2: chave inclui LastUpdatedAt (mesmo formato dos triggers).
		keys = append(keys, triggerMarkerKeysForTask(fingerprint, task)...)
		if task.TriggerRecurring {
			keys = append(keys, "recurring:last:"+taskID)
		}
		// Estado do anti-loop (Fase 1) e do check-in cycle — sem estas chaves,
		// cleanupOrphanedMarkers apagava o backoff/circuit breaker a cada
		// policy-sync, desativando a proteção anti-loop.
		keys = append(keys,
			"skipbackoff:"+taskID,
			"circuit:fail:"+taskID,
			"checkin:cycle:"+taskID,
		)
	}
	// Marcador de sistema: userLoginHandled da sessão atual.
	keys = append(keys, "_sys:userlogin:handled:"+s.processStartAt.Format(time.RFC3339))

	// Sensores: último disparo por sensor/alvo (sensor:lastrun:<sensorId>:<targetKey>).
	// Sem registrar estas chaves, o cleanupOrphanedMarkers as apagava a cada
	// policy-sync e TODOS os sensores rodariam de novo a cada ~5 min.
	keys = append(keys, s.sensorMarkerKeys()...)

	return keys
}

// cleanupOrphanedMarkers remove marcadores órfãos do SQLite para evitar acúmulo
// de lixo (immediate/checkin de fingerprints antigos, recurring:last de tasks deletadas).
func (s *Service) cleanupOrphanedMarkers(agentID string, current State) {
	if s.db == nil || agentID == "" {
		return
	}
	validKeys := s.collectValidMarkerKeys(current)
	deleted, err := s.db.DeleteAutomationMarkersExcept(agentID, validKeys)
	if err != nil {
		s.logf("automacao: falha ao limpar marcadores orfaos: %v", err)
		return
	}
	if deleted > 0 {
		s.logf("automacao: %d marcadores orfaos removidos para agente %s", deleted, agentID)
	}
}

func (s *Service) runCallbackLoop(ctx context.Context, onBeat func()) {
	ticker := time.NewTicker(callbackPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if onBeat != nil {
				onBeat()
			}
			s.processCallbackQueue(ctx)
		}
	}
}

func (s *Service) processCallbackQueue(ctx context.Context) {
	cfg := s.getConfig()
	agentID := strings.TrimSpace(cfg.AgentID)
	if s.db == nil || agentID == "" || strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.Token) == "" {
		return
	}

	entries, err := s.db.ListDueAutomationCallbacks(agentID, time.Now(), 20)
	if err != nil {
		s.logf("automacao: falha ao listar callbacks pendentes: %v", err)
		return
	}

	for _, entry := range entries {
		var callbackErr error
		switch CallbackType(entry.CallbackType) {
		case CallbackTypeAck:
			var req AckRequest
			if err := json.Unmarshal([]byte(entry.PayloadJSON), &req); err != nil {
				callbackErr = err
			} else {
				callbackErr = s.client.AckExecution(ctx, cfg, entry.CommandID, req, entry.CorrelationID)
			}
		case CallbackTypeResult:
			var req ResultRequest
			if err := json.Unmarshal([]byte(entry.PayloadJSON), &req); err != nil {
				callbackErr = err
			} else {
				callbackErr = s.client.ReportExecutionResult(ctx, cfg, entry.CommandID, req, entry.CorrelationID)
			}
		case CallbackTypeSensorSamples:
			var req SensorResultBatch
			if err := json.Unmarshal([]byte(entry.PayloadJSON), &req); err != nil {
				callbackErr = err
			} else {
				if strings.TrimSpace(req.AgentID) == "" {
					req.AgentID = agentID
				}
				_, callbackErr = s.client.ReportSensorSamples(ctx, cfg, req, entry.CorrelationID)
			}
		default:
			callbackErr = fmt.Errorf("callbackType desconhecido")
		}

		if callbackErr == nil {
			errutil.LogIfErr(s.db.DeleteAutomationCallback(entry.ID), "automation: remover callback processado")
			continue
		}
		// Lote de sensores recusado pelo CONTEÚDO (400): reenviar é inútil e
		// viraria poison pill (reagendado para sempre). Descarta.
		if isSensorBatchRejected(callbackErr) {
			s.logf("sensores: lote recusado pelo servidor, descartado: %v", callbackErr)
			errutil.LogIfErr(s.db.DeleteAutomationCallback(entry.ID), "automation: remover callback de sensores rejeitado")
			continue
		}
		attempts := entry.Attempts + 1
		errutil.LogIfErr(s.db.RescheduleAutomationCallback(entry.ID, attempts, time.Now().Add(callbackBackoff(attempts)), callbackErr.Error()), "automation: reagendar callback")
		if strings.Contains(strings.ToLower(callbackErr.Error()), "404") {
			s.logf("automacao: callback %s rejeitado por 404 para commandId=%s", entry.CallbackType, entry.CommandID)
		}
	}

	// Poda de segurança para lotes legados de sensores na outbox da automação (>7d).
	if pruned, err := s.db.PruneOldAutomationCallbacksByType(agentID, string(CallbackTypeSensorSamples), time.Now().Add(-time.Duration(sensorPendingRetentionDays)*24*time.Hour)); err != nil {
		s.logf("sensores: falha ao podar lotes legados da outbox: %v", err)
	} else if pruned > 0 {
		s.logf("sensores: poda removeu %d lote(s) legado(s) antigos da outbox", pruned)
	}

	s.refreshDerivedState(agentID)
}

func (s *Service) startCron() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cron != nil {
		return
	}
	// M26: cron.Recover evita que um panic em um job derrube o processo inteiro
	// (o panic da goroutine do job propagava e matava o agente).
	// M34: timezone explícita — o cron default usa a TZ local do agente e o
	// contrato do servidor define horários em UTC (datas ISO-8601 UTC), então
	// tasks disparavam fora do horário em máquinas com TZ diferente de UTC.
	// Override possível via DISCOVERY_AUTOMATION_TZ (ex.: "America/Sao_Paulo").
	cronLoc := time.UTC
	if tzName := strings.TrimSpace(os.Getenv("DISCOVERY_AUTOMATION_TZ")); tzName != "" {
		if loc, err := time.LoadLocation(tzName); err == nil {
			cronLoc = loc
		} else {
			log.Printf("[automation] aviso: DISCOVERY_AUTOMATION_TZ invalida (%v) — usando UTC", err)
		}
	}
	s.cron = cron.New(cron.WithLocation(cronLoc), cron.WithChain(cron.Recover(cron.PrintfLogger(log.New(os.Stderr, "", 0)))))
	s.cron.Start()
}

func (s *Service) stopCron() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cron == nil {
		return
	}
	stopCtx := s.cron.Stop()
	<-stopCtx.Done()
	s.cron = nil
	s.cronEntries = make(map[string]cron.EntryID)
}

// ResolveNotificationMode decide como a task notifica o usuario. Um valor
// explicito da policy ("Silent"/"Prompt"/"Toast") vence; vazio (policy anterior
// a esta feature) cai no comportamento legado: RequiresApproval = Prompt, caso
// contrario Toast (notificacoes informativas de inicio e resultado).
func ResolveNotificationMode(task AutomationTask) string {
	switch strings.ToLower(strings.TrimSpace(task.NotificationMode)) {
	case "silent":
		return NotificationModeSilent
	case "prompt":
		return NotificationModePrompt
	case "toast":
		return NotificationModeToast
	case "nativetoast":
		return NotificationModeNativeToast
	}
	if task.RequiresApproval {
		return NotificationModePrompt
	}
	return NotificationModeToast
}

// IsToastNotificationMode informa se o modo e um toast informativo — tanto o
// desenhado pela interface do agent quanto o nativo do sistema.
func IsToastNotificationMode(mode string) bool {
	trimmed := strings.TrimSpace(mode)
	return strings.EqualFold(trimmed, NotificationModeToast) ||
		strings.EqualFold(trimmed, NotificationModeNativeToast)
}

// NotificationSurfaceForMode devolve a superficie do toast informativo:
// "native" para o toast nativo do sistema (mesmo caminho do Chat IA) e "agent"
// para o toast desenhado pela interface do agent.
func NotificationSurfaceForMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), NotificationModeNativeToast) {
		return NotificationSurfaceNative
	}
	return NotificationSurfaceAgent
}

// IsNativeNotificationSurface informa se o metadata da notificacao pede o toast
// nativo do sistema.
func IsNativeNotificationSurface(metadata map[string]any) bool {
	if metadata == nil {
		return false
	}
	value, _ := metadata[NotificationSurfaceMetadataKey].(string)
	return strings.EqualFold(strings.TrimSpace(value), NotificationSurfaceNative)
}

// HasExplicitNotificationMode informa se a policy trouxe o modo novo. Diferencia
// o modo Toast explicito (com escolha Before/After) do legado (sempre ambos).
func HasExplicitNotificationMode(task AutomationTask) bool {
	switch strings.ToLower(strings.TrimSpace(task.NotificationMode)) {
	case "silent", "prompt", "toast", "nativetoast":
		return true
	}
	return false
}

// ResolveToastTiming normaliza o momento do toast informativo. Vazio/invalido =
// "After" (apos a conclusao).
func ResolveToastTiming(task AutomationTask) string {
	if strings.EqualFold(strings.TrimSpace(task.ToastTiming), ToastTimingBefore) {
		return ToastTimingBefore
	}
	return ToastTimingAfter
}

func (s *Service) dispatchExecutionNotification(dispatcher func(AutomationNotificationRequest) AutomationNotificationResponse, task AutomationTask, entry database.AutomationExecutionEntry, result *ExecutionResult, deferSnapshot deferState, welcome psadtWelcomeOptions) AutomationNotificationResponse {
	if dispatcher == nil {
		return AutomationNotificationResponse{}
	}
	notificationMode := ResolveNotificationMode(task)
	if notificationMode == NotificationModeSilent {
		return AutomationNotificationResponse{}
	}

	// Acao que nao e de pacote so notifica quando a tarefa pede confirmacao
	// (Prompt) ou quando o novo modo foi configurado explicitamente. Sem isso,
	// scripts/comandos gerariam ruido de "notify_only" a cada execucao.
	if !isPackageAction(task.ActionType) && notificationMode != NotificationModePrompt && !HasExplicitNotificationMode(task) {
		return AutomationNotificationResponse{}
	}

	// Tarefa sem mudança real no host (o decisor de pacote pulou a operação:
	// já instalado / já atualizado / ausente): NÃO avisa o usuário.
	//
	// Antes, o "install_end" passava sempre pelo dedup ("resultados sempre
	// passam"), então cada policy-sync reexecutava todas as tarefas e cada
	// tarefa já instalada gerava um novo toast "Instalação concluída" — era o
	// loop de notificações em sequência visto na UI. O resultado continua
	// persistido e reportado ao servidor; apenas o toast é omitido.
	if result != nil && isNoOpExecutionResult(*result) {
		s.logf("automacao: notificacao suprimida (tarefa sem mudanca) task=%s event=skip", strings.TrimSpace(entry.TaskID))
		return AutomationNotificationResponse{
			Accepted:    false,
			AgentAction: "suppressed_noop",
			Message:     "notificacao suprimida: execucao sem mudanca no host",
		}
	}

	// Reavaliação por policy-sync: tarefas que NÃO são de pacote
	// (RunScript/CustomCommand) executam de verdade a cada revisão de política
	// e geravam um toast "Tarefa concluída" por ciclo — era o ruído dos
	// coletores (ex.: ColetarAnydesk / Coletar teamviewerID). O resultado
	// continua registrado e reportado ao servidor; execuções agendadas, por
	// login ou manuais seguem notificando normalmente.
	if result != nil && !isPackageAction(task.ActionType) && isPolicySyncReevaluation(entry) {
		s.logf("automacao: notificacao suprimida (policy-sync) task=%s trigger=%s", strings.TrimSpace(entry.TaskID), entry.TriggerType)
		return AutomationNotificationResponse{
			Accepted:    false,
			AgentAction: "suppressed_policy_sync",
			Message:     "notificacao suprimida: reavaliacao por policy-sync",
		}
	}

	// Toast simples: o usuario escolhe se o aviso aparece antes de executar ou
	// apenas apos a conclusao. No legado (modo ausente) mantem-se ambos.
	toastTiming := ResolveToastTiming(task)
	if IsToastNotificationMode(notificationMode) && HasExplicitNotificationMode(task) {
		if toastTiming == ToastTimingAfter && result == nil {
			return AutomationNotificationResponse{}
		}
		if toastTiming == ToastTimingBefore && result != nil {
			return AutomationNotificationResponse{}
		}
	}

	// Rotulo neutro para RunScript/CustomCommand: com o prompt habilitado essas
	// acoes tambem notificam, e "Instalacao concluida" para um script confundia.
	subject := "Instalacao"
	if !isPackageAction(task.ActionType) {
		subject = "Tarefa"
	}

	eventType := "install_start"
	severity := "medium"
	title := subject + " iniciada"
	message := fmt.Sprintf("Tarefa %s iniciada.", strings.TrimSpace(task.Name))
	if result != nil {
		if result.Success {
			if result.ExitCodeSet && (result.ExitCode == 3010 || result.ExitCode == 1641) {
				eventType = "reboot_required"
				severity = "medium"
				title = "Reinicio necessario"
				message = fmt.Sprintf("Tarefa %s concluida. Reinicie para aplicar as alteracoes.", strings.TrimSpace(task.Name))
			} else {
				eventType = "install_end"
				severity = "low"
				title = subject + " concluida"
				message = fmt.Sprintf("Tarefa %s concluida com sucesso.", strings.TrimSpace(task.Name))
			}
		} else {
			eventType = "install_failed"
			severity = "high"
			title = subject + " com falha"
			message = fmt.Sprintf("Tarefa %s falhou.", strings.TrimSpace(task.Name))
		}
	}

	if strings.TrimSpace(task.PackageID) != "" {
		message = message + " Pacote: " + strings.TrimSpace(task.PackageID)
	}

	metadata := map[string]any{
		"executionId":                    entry.ExecutionID,
		"taskId":                         entry.TaskID,
		"taskName":                       entry.TaskName,
		"actionType":                     entry.ActionType,
		"installationType":               entry.InstallationType,
		"packageId":                      entry.PackageID,
		"triggerType":                    entry.TriggerType,
		"sourceType":                     entry.SourceType,
		"status":                         entry.Status,
		"correlationId":                  entry.CorrelationID,
		"deferCount":                     deferSnapshot.Count,
		"deferExhausted":                 deferSnapshot.Exhausted,
		"allowDefer":                     welcome.AllowDefer,
		"deferTimes":                     welcome.DeferTimes,
		"deferRunIntervalSeconds":        int(welcome.DeferRunInterval.Seconds()),
		"deferDays":                      welcome.DeferDays,
		"allowDeferCloseProcesses":       welcome.AllowDeferCloseProcesses,
		"closeProcesses":                 append([]string(nil), welcome.CloseProcesses...),
		"blockExecution":                 welcome.BlockExecution,
		"checkDiskSpace":                 welcome.CheckDiskSpace,
		"requiredDiskSpaceMb":            welcome.RequiredDiskSpaceMB,
		"forceCountdownSeconds":          welcome.ForceCountdownSeconds,
		"closeProcessesCountdownSeconds": welcome.CloseProcessesCountdownSeconds,
		"forceCloseProcessesCountdown":   welcome.ForceCloseProcessesCountdown,
		"promptTimeoutSeconds":           resolveUserPromptTimeoutSeconds(task),
		"defaultAction":                  "continue",
		"usePsadtWelcome":                notificationMode == NotificationModePrompt,
		"notificationMode":               notificationMode,
		NotificationSurfaceMetadataKey:   NotificationSurfaceForMode(notificationMode),
		"toastTiming":                    toastTiming,
	}
	if !deferSnapshot.NextAttempt.IsZero() {
		metadata["nextAttemptAt"] = deferSnapshot.NextAttempt.UTC().Format(time.RFC3339)
	}
	if !deferSnapshot.DeadlineAt.IsZero() {
		metadata["deferDeadlineAt"] = deferSnapshot.DeadlineAt.UTC().Format(time.RFC3339)
	}
	if welcome.DeferTimes > 0 {
		metadata["deferRemaining"] = max(0, welcome.DeferTimes-deferSnapshot.Count)
	}
	if !welcome.DeferDeadline.IsZero() {
		metadata["welcomeDeferDeadlineAt"] = welcome.DeferDeadline.UTC().Format(time.RFC3339)
	}
	if result != nil {
		metadata["success"] = result.Success
		if result.ExitCodeSet {
			metadata["exitCode"] = result.ExitCode
		}
		if strings.TrimSpace(result.ErrorMessage) != "" {
			metadata["error"] = result.ErrorMessage
		}
	}

	notificationID := fmt.Sprintf("automation-%s-%s", strings.TrimSpace(entry.ExecutionID), eventType)

	// Dedup de notificação por tarefa: ciclos de check-in repetem a MESMA
	// tarefa a cada ciclo (ex.: instalação que sempre falha) e, sem isso,
	// geravam ~10 notificações laranjas/vermelhas a cada ~3 min na UI
	// (install_start severity=medium → accent warning). Resultados
	// (install_end/reboot) sempre passam.
	if taskKey := strings.TrimSpace(entry.TaskID); taskKey != "" {
		if !s.executionNotificationAllowed(eventType, taskKey) {
			s.logf("automacao: notificacao suprimida (dedup) task=%s eventType=%s", taskKey, eventType)
			return AutomationNotificationResponse{
				Accepted:    false,
				AgentAction: "suppressed_dedup",
				Message:     "notificação suprimida por deduplicação de ciclo",
			}
		}
	}

	// C1: apenas install_start de tasks com RequiresApproval pede confirmação.
	// Resultados (install_end/install_failed/reboot_required) nunca pedem —
	// antes usavam require_confirmation e geravam modal de "concluído" que
	// exigia interação do usuário (e timeout registrava "deferred").
	// Resultado (install_end/install_failed/reboot) nunca pede confirmacao —
	// apenas o start. Layout "welcome" sinaliza ao App que o prompt deve usar o
	// Welcome nativo do PSADT (Continuar/Adiar) quando o PSADT estiver ligado.
	dispatchMode := "notify_only"
	layout := "toast"
	if result == nil && notificationMode == NotificationModePrompt {
		dispatchMode = "require_confirmation"
		layout = "welcome"
	}

	resp := dispatcher(AutomationNotificationRequest{
		NotificationID: notificationID,
		IdempotencyKey: notificationID,
		Title:          title,
		Message:        message,
		Mode:           dispatchMode,
		Severity:       severity,
		EventType:      eventType,
		Layout:         layout,
		TimeoutSeconds: resolveUserPromptTimeoutSeconds(task),
		Metadata:       metadata,
	})

	// Só registra o estado do dedup quando a notificação foi de fato aceita —
	// se o rollout bloqueou, o usuário não a viu e o próximo ciclo deve
	// tentar novamente. Adiamento não registra: a próxima tentativa precisa
	// voltar a perguntar em vez de cair no silêncio do dedup.
	if resp.Accepted && !isDeferredResult(resp.Result) {
		if taskKey := strings.TrimSpace(entry.TaskID); taskKey != "" {
			s.recordExecutionNotification(eventType, taskKey)
		}
	}
	return resp
}

// automationNotifDedupState guarda o último evento notificado de uma tarefa.
type automationNotifDedupState struct {
	lastEventType string
	lastAt        time.Time
}

const (
	// notifDedupFailureCooldown: intervalo mínimo entre notificações de
	// install_failed da MESMA tarefa (check-in repete a cada ciclo).
	notifDedupFailureCooldown = 24 * time.Hour
	// notifDedupStartCooldown: janela em que um install_start repetido é
	// suprimido quando a tarefa já está em loop de start/falha.
	notifDedupStartCooldown = 6 * time.Hour
)

// automationExecutionNotificationAllowed decide se a notificação de execução
// deve ser despachada. Função pura — testável sem relógio.
//   - install_end / reboot_required: sempre passam (resultado relevante).
//   - install_start: suprimido se a última notificação da tarefa também foi
//     start ou falha (tarefa em loop) e a janela de 6h não expirou.
//   - install_failed: suprimido se a última notificação da tarefa também foi
//     falha e a janela de 24h não expirou.
func automationExecutionNotificationAllowed(last automationNotifDedupState, exists bool, eventType string, now time.Time) bool {
	if !exists {
		return true
	}
	switch eventType {
	case "install_end", "reboot_required", "restart_required":
		return true
	case "install_start":
		if last.lastEventType != "install_start" && last.lastEventType != "install_failed" {
			return true
		}
		return now.Sub(last.lastAt) >= notifDedupStartCooldown
	case "install_failed":
		if last.lastEventType != "install_failed" {
			return true
		}
		return now.Sub(last.lastAt) >= notifDedupFailureCooldown
	default:
		return true
	}
}

// executionNotificationAllowed lê o estado dedup da tarefa sob lock.
func (s *Service) executionNotificationAllowed(eventType, taskKey string) bool {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.notifDedup == nil {
		s.notifDedup = make(map[string]automationNotifDedupState)
	}
	state, exists := s.notifDedup[taskKey]
	return automationExecutionNotificationAllowed(state, exists, eventType, now)
}

// recordExecutionNotification grava o último evento notificado da tarefa.
func (s *Service) recordExecutionNotification(eventType, taskKey string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.notifDedup == nil {
		s.notifDedup = make(map[string]automationNotifDedupState)
	}
	s.notifDedup[taskKey] = automationNotifDedupState{lastEventType: eventType, lastAt: time.Now().UTC()}
}

// resolveExecutionHardTimeout devolve o teto de duração de UMA execução de
// task: timeout declarado pela policy PSADT + margem, ou o piso quando a
// policy não define nada. Não há teto superior fixo de propósito — a policy do
// servidor é autoritativa e o timeout interno do executor (que aplica
// timeoutAction) precisa disparar ANTES do ctx externo. Garante apenas que
// nenhuma execução fique viva indefinidamente.
func resolveExecutionHardTimeout(policy PSADTPolicy) time.Duration {
	if policy.ExecutionTimeoutSeconds > 0 {
		return time.Duration(policy.ExecutionTimeoutSeconds)*time.Second + executionHardTimeoutMargin
	}
	return executionHardTimeoutMin
}

// triggerMarkerKeysForTask retorna as chaves de deduplicação dos gatilhos de
// uma task — exatamente as gravadas por triggerImmediate/triggerOnAgentCheckIn.
func triggerMarkerKeysForTask(fingerprint string, task AutomationTask) []string {
	taskID := strings.TrimSpace(task.TaskID)
	if taskID == "" {
		return nil
	}
	keys := make([]string, 0, 2)
	if task.TriggerImmediate {
		keys = append(keys, "immediate:"+fingerprint+":"+taskID+":"+task.LastUpdatedAt)
	}
	if task.TriggerOnAgentCheckIn {
		keys = append(keys, "checkin:"+fingerprint+":"+taskID+":"+task.LastUpdatedAt)
	}
	return keys
}

// releaseTriggerMarkers libera a deduplicação de trigger de uma task cuja
// execução NÃO chegou ao fim, permitindo que o próximo policy-sync/check-in
// volte a dispará-la. Sem isso, um único restart no meio da execução (ou uma
// falha) desabilita a task para sempre quando ela só tem gatilho Immediate.
func (s *Service) releaseTriggerMarkers(agentID, taskID string) {
	taskID = strings.TrimSpace(taskID)
	if s.db == nil || strings.TrimSpace(agentID) == "" || taskID == "" {
		return
	}
	s.mu.RLock()
	fingerprint := s.state.PolicyFingerprint
	var task AutomationTask
	found := false
	for _, candidate := range s.state.Tasks {
		if strings.TrimSpace(candidate.TaskID) == taskID {
			task = candidate
			found = true
			break
		}
	}
	s.mu.RUnlock()
	if !found {
		return
	}
	for _, key := range triggerMarkerKeysForTask(fingerprint, task) {
		removed, err := s.db.DeleteAutomationMarker(agentID, key)
		if err != nil {
			s.logf("automacao: falha ao liberar marcador de trigger %q: %v", key, err)
			continue
		}
		if removed {
			s.logf("automacao: marcador de trigger liberado task=%s chave=%s (execucao nao concluida) - task volta a ser disparada", taskID, key)
		}
	}
}

// circuitBreakerPaused informa se a task está pausada por falhas consecutivas
// (marker circuit:fail, alimentado por updateAntiLoopState). Passou a ser
// consultado também nos gatilhos immediate/checkin.
func (s *Service) circuitBreakerPaused(agentID, taskID string) bool {
	taskID = strings.TrimSpace(taskID)
	if s.db == nil || strings.TrimSpace(agentID) == "" || taskID == "" {
		return false
	}
	raw, found, err := s.db.GetAutomationMarker(agentID, "circuit:fail:"+taskID)
	if err != nil || !found {
		return false
	}
	cb, ok := parseCircuitBreakerState(raw)
	if !ok || !circuitBreakerOpen(cb, time.Now().UTC()) {
		return false
	}
	s.logf("automacao: task=%s pausada por falhas consecutivas (%d) - retoma em %s", taskID, cb.Failures, cb.OpenUntil.UTC().Format(time.RFC3339))
	return true
}

// reconcileStaleExecutions é o watchdog de execuções presas: encerra linhas que
// nunca receberam status terminal e LIBERA a deduplicação de trigger das tasks
// correspondentes, para que voltem a ser disparadas.
//
// O corte é SEMPRE por tempo (executionStaleTimeout) e nunca "tudo o que já
// existe no startup". A versão anterior reconciliada tudo no boot; com duas
// instâncias de core no mesmo agentID/DB (ex.: discovery-service.exe rodado
// manualmente fora do SCM, ou sobreposição durante restart/self-update) o
// processo novo encerraria a execução EM VOO do antigo E liberaria o gatilho —
// disparando uma execução duplicada concorrente. Pelo corte por tempo, uma
// execução só é reconciliada quando já passou bem além de qualquer duração
// legítima (o caso Brave, de dias, continua sendo recuperado no primeiro
// policy-sync após o boot).
func (s *Service) reconcileStaleExecutions(agentID string) {
	agentID = strings.TrimSpace(agentID)
	if s.db == nil || agentID == "" {
		return
	}
	cutoff := time.Now().UTC().Add(-executionStaleTimeout)
	// Execuções ADIADAS (Deferred) NÃO entram aqui. A linha Deferred é histórica
	// e nunca é atualizada: liberar o gatilho dela a cada restart re-executaria
	// uma task já concluída (defer vale para qualquer ação, inclusive
	// RunScript), e com ORDER BY started_at ASC + LIMIT linhas Deferred antigas
	// dominariam o conjunto e causariam starvation da execução realmente presa.
	// A retomada de adiamento é feita por resumePendingDefers, a partir do
	// estado de defer PERSISTIDO (automation_defer_state).
	statuses := []string{string(ExecutionStatusDispatched), string(ExecutionStatusAcknowledged)}
	entries, err := s.db.ListAutomationExecutionsByStatus(agentID, statuses, cutoff, 100)
	if err != nil {
		s.logf("automacao: watchdog de execucoes falhou ao listar: %v", err)
		return
	}

	// Sem policy carregada não há como recalcular a chave do marcador de
	// trigger: marcar a linha como terminal agora a tiraria do conjunto do
	// watchdog e deixaria o marcador armado para sempre, sem retry. Espera o
	// próximo ciclo (o startup roda antes do primeiro policy-sync).
	s.mu.RLock()
	policyLoaded := len(s.state.Tasks) > 0
	s.mu.RUnlock()
	if !policyLoaded {
		return
	}

	// Execuções EM VOO neste processo nunca são reconciliadas: elas terminam
	// pelo caminho normal (que já grava estado terminal e libera o gatilho).
	s.mu.RLock()
	inFlight := make(map[string]bool, len(s.activeExecutions))
	for id := range s.activeExecutions {
		inFlight[id] = true
	}
	s.mu.RUnlock()

	for _, entry := range entries {
		if inFlight[entry.ExecutionID] {
			continue
		}
		entry.Status = string(ExecutionStatusFailed)
		entry.FinishedAt = time.Now().UTC()
		entry.Success = false
		entry.SuccessSet = true
		entry.ExitCode = 0
		entry.ExitCodeSet = false
		entry.ErrorMessage = "execucao nao concluida (agente reiniciado durante a execucao)"
		if err := s.db.UpsertAutomationExecution(entry); err != nil {
			s.logf("automacao: watchdog falhou ao encerrar execution=%s: %v", entry.ExecutionID, err)
			continue
		}
		s.logf("automacao: watchdog encerrou execucao presa execution=%s task=%s - task volta a ser disparada", entry.ExecutionID, entry.TaskID)
		s.releaseTriggerMarkers(agentID, entry.TaskID)
	}
	if len(entries) > 0 {
		s.refreshDerivedState(agentID)
	}
}

// scheduleDeferRetry (re)agenda a próxima tentativa de uma task adiada.
// Idempotente por task: o timer anterior é parado antes de criar o novo, o que
// evita multiplicação de timers quando o reagendamento roda mais de uma vez na
// mesma janela de adiamento.
func (s *Service) scheduleDeferRetry(agentID string, task AutomationTask, sourceType AutomationExecutionSourceType, triggerType TriggerType, at time.Time) {
	taskID := strings.TrimSpace(task.TaskID)
	if taskID == "" {
		return
	}
	delay := time.Until(at)
	if delay < 0 {
		delay = 0
	}
	taskCopy := task
	s.mu.Lock()
	if existing, ok := s.deferTimers[taskID]; ok && existing != nil {
		existing.Stop()
	}
	s.deferTimers[taskID] = time.AfterFunc(delay, func() {
		s.executeTaskAsync(context.Background(), agentID, taskCopy, sourceType, triggerType, nil, nil)
	})
	s.mu.Unlock()
}

// resumePendingDefers rear-ma os timers de adiamento que sobreviveram ao
// processo anterior. O estado de defer é PERSISTIDO (automation_defer_state e
// deferByTask após loadDeferStateForAgent — que só carrega ciclos ainda
// pendentes), mas o timer não é: sem este rearme, uma task adiada cujo processo
// morreu na janela ficaria sem próxima tentativa, porque o marcador de gatilho
// continua armado e o policy-sync não a redispara.
//
// Deferimento já ESGOTADO (NextAttempt zero, Exhausted) não tem retry a
// agendar: a janela do usuário acabou e a task deve executar — liberamos o
// gatilho para o próximo policy-sync redisparar.
//
// O triggerType do retry original não é persistido; usamos Immediate apenas
// para compor a chave de concorrência e o metadado da execução.
func (s *Service) resumePendingDefers(agentID string) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" || s.db == nil {
		return
	}
	type resumeItem struct {
		task    AutomationTask
		attempt time.Time
	}
	s.mu.RLock()
	items := make([]resumeItem, 0, len(s.deferByTask))
	for _, task := range s.state.Tasks {
		taskID := strings.TrimSpace(task.TaskID)
		if taskID == "" {
			continue
		}
		state, ok := s.deferByTask[taskID]
		if !ok {
			continue
		}
		items = append(items, resumeItem{task: task, attempt: state.NextAttempt})
	}
	s.mu.RUnlock()

	for _, item := range items {
		taskID := strings.TrimSpace(item.task.TaskID)
		if item.attempt.IsZero() {
			// Janela de adiamento esgotada sem retry agendado: a task deve rodar.
			s.logf("automacao: adiamento esgotado da task=%s apos restart - liberando gatilho para execucao", taskID)
			s.releaseTriggerMarkers(agentID, taskID)
			continue
		}
		s.logf("automacao: retomando adiamento da task=%s (proxima tentativa %s) apos restart", taskID, item.attempt.UTC().Format(time.RFC3339))
		s.scheduleDeferRetry(agentID, item.task, sourceForTrigger(TriggerTypeImmediate), TriggerTypeImmediate, item.attempt)
	}
}

func (s *Service) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger(formatMessage(format, args...))
	}
}
