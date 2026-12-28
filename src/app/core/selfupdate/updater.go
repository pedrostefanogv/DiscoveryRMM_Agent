package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"discovery/app/core/buildinfo"
	"discovery/app/core/errutil"
)

const (
	defaultCheckInterval  = 12 * time.Hour
	initialStartupDelay   = 90 * time.Second
	inactivePolicyRefresh = 30 * time.Minute
	backoffFirstFailure   = 5 * time.Minute
	backoffSecondFailure  = 30 * time.Minute
	backoffThirdOrGreater = 2 * time.Hour
	artifactInstaller     = "Installer"
	reportTimeout         = 30 * time.Second
	manifestTimeout       = 30 * time.Second
	downloadDeadline      = 30 * time.Minute
	signatureTimeout      = 2 * time.Minute
	breakawayFromJobFlag  = 0x01000000 // CREATE_BREAKAWAY_FROM_JOB
	newProcessGroupFlag   = 0x00000200 // CREATE_NEW_PROCESS_GROUP
	pendingInstallFile    = "pending-install.json"
	maxInstallAttempts    = 3
	// installRetryDelay é o intervalo entre tentativas de launch do instalador
	// quando a falha é recuperável (estado pendente preservado). Mais curto que
	// o backoff de falhas de rede para permitir retry rápido do instalador.
	installRetryDelay = 30 * time.Second
	// windowBusyRetryDelay é o intervalo de retry quando o update é adiado
	// porque a janela do agente está aberta/em uso (não minimizada). Evita
	// fechar/reabrir o agente enquanto o usuário está interagindo com ele.
	windowBusyRetryDelay = 5 * time.Minute
	// meteredRetryDelay é o intervalo de fallback quando o update é adiado por
	// rede limitada (o watcher de rede também acorda o loop imediatamente ao voltar
	// para rede ilimitada).
	meteredRetryDelay = 15 * time.Minute
)

// ErrWindowBusy indica que o update foi adiado porque a janela do agente
// está aberta e em uso (não minimizada/oculta no tray). O ciclo periódico
// retenta automaticamente quando a janela for minimizada.
var ErrWindowBusy = errors.New("janela do agente em uso — update adiado até minimizar/ocultar")

// ErrMeteredNetwork indica que o download do self-update foi adiado porque
// a máquina está em uma rede limitada (metered).
var ErrMeteredNetwork = errors.New("rede limitada ativa — download do update adiado")

type Policy struct {
	Enabled                    bool   `json:"enabled"`
	CheckOnStartup             bool   `json:"checkOnStartup"`
	CheckPeriodically          bool   `json:"checkPeriodically"`
	CheckOnSyncManifest        bool   `json:"checkOnSyncManifest"`
	CheckEveryHours            int    `json:"checkEveryHours"`
	PreferredArtifactType      string `json:"preferredArtifactType,omitempty"`
	RequireSignatureValidation bool   `json:"requireSignatureValidation"`
}

func DefaultPolicy() Policy {
	return Policy{
		Enabled:               true,
		CheckOnStartup:        true,
		CheckPeriodically:     true,
		CheckOnSyncManifest:   true,
		CheckEveryHours:       int(defaultCheckInterval / time.Hour),
		PreferredArtifactType: artifactInstaller,
	}
}

func NormalizePolicy(policy Policy) Policy {
	defaults := DefaultPolicy()
	if policy.CheckEveryHours <= 0 {
		policy.CheckEveryHours = defaults.CheckEveryHours
	}
	policy.PreferredArtifactType = normalizeArtifactType(policy.PreferredArtifactType)
	return policy
}

type Updater struct {
	ApiScheme     string
	ApiServer     string
	GetToken      func() string
	GetAgentID    func() string
	GetPolicy     func() Policy
	GetApiScheme  func() string
	GetApiServer  func() string
	TempDir       string
	Logf          func(string, ...any)
	InvalidateCh  <-chan bool
	IsMaintenance func() bool

	// InstallerLogPath é o caminho para o log do instalador NSIS.
	// Ex.: C:\ProgramData\Discovery\logs\installer.log
	// Usado pelo ResumePendingInstallReport para correlacionar execuções.
	InstallerLogPath string

	// ServiceMode indica que este Updater roda no core do serviço Windows
	// (sessão 0/SYSTEM). Nesse modo o instalador é lançado SEMPRE por
	// CreateProcess — ShellExecuteEx("runas") nunca é usado. A detecção
	// automática (SCM/--service) também cobre o caso em que o campo não é
	// preenchido; ver isServiceModeProcess em launch_windows.go.
	ServiceMode bool

	// OnSelfUpdateInstall é um callback opcional que, se definido, é chamado
	// ANTES do launchInstaller para mostrar UI (ex.: PSADT Welcome + Progress)
	// e executar o instalador de forma controlada (sem defer, sem cancelar).
	// O callback recebe (ctx, exePath, targetVersion) e deve:
	//   - Mostrar progresso visual (Welcome sem AllowDefer + Progress)
	//   - Executar o instalador com /S /UPDATE
	//   - Retornar nil em caso de sucesso, ou erro
	// Se o callback retornar erro, o fluxo trata como InstallFailed (sem fallback).
	// Se OnSelfUpdateInstall for nil, usa launchInstaller direto (comportamento legado).
	OnSelfUpdateInstall func(ctx context.Context, exePath string, targetVersion string) error

	// OnArtifactReady é chamado após um download HTTP bem-sucedido para
	// publicar o artifact no P2P. Recebe: path, artifactID (releaseID ou "sha256:<hex>"),
	// sha256 e version. É best-effort — falhas não interrompem o update.
	OnArtifactReady func(ctx context.Context, path, artifactID, sha256, version string) error

	// FindPeersByReleaseID consulta o P2P por peers que possuem o artifact
	// com o artifactID especificado. Retorna lista de agentIDs.
	FindPeersByReleaseID func(ctx context.Context, artifactID string) ([]string, error)

	// DownloadFromPeer baixa o artifact pelo artifactID de um peer específico.
	// Retorna o path do arquivo baixado.
	DownloadFromPeer func(ctx context.Context, artifactID, peerID string) (string, error)

	// CanInstallNow é um callback opcional que indica se é seguro lançar o
	// instalador agora. Deve retornar false quando a janela do agente está
	// aberta e possivelmente em uso pelo usuário (visível e não minimizada).
	// Quando retorna false, o update é adiado (ErrWindowBusy) e retentado no
	// próximo ciclo. Se nil, o update nunca é adiado por estado de janela.
	CanInstallNow func() bool

	// IsMeteredNetwork é um callback opcional que informa se a rede atual é
	// limitada (metered). Quando retorna true e force=false, o check/download
	// é adiado (ErrMeteredNetwork) até voltar para rede ilimitada.
	IsMeteredNetwork func() (bool, string)

	// installing é um flag atômico que previne execuções concorrentes de
	// CheckAndUpdate. Quando true, um instalador já foi lançado e o processo
	// está aguardando o NSIS fazer taskkill. Chamadas concorrentes (ex.:
	// InvalidateCh durante o download/launch) são ignoradas.
	installing atomic.Bool

	// lastCheckAtUTC armazena o timestamp da última verificação de update
	// concluída (UTC). Usado pelo frontend para exibir ao usuário.
	lastCheckAtUTC atomic.Value // time.Time

	// ── Telemetria ──
	// lastError armazena a última mensagem de erro do ciclo de update.
	lastError atomic.Value // string
	// lastInstallerExitCode armazena o exit code do último instalador (watchdog).
	lastInstallerExitCode atomic.Int32
	// hasInstallerRun é true após o watchdog capturar pelo menos um exit code.
	hasInstallerRun atomic.Bool
	// lastLaunchedPID armazena o PID do último instalador lançado (watchdog).
	lastLaunchedPID atomic.Uint32
	// pendingTargetVersion armazena a versão alvo do pending state atual.
	pendingTargetVersion atomic.Value // string

	// ── Estado de adiamento (janela em uso / rede limitada) ──
	// deferred é true quando o último check foi adiado porque a janela do
	// agente estava aberta/em uso ou porque a rede está limitada.
	deferred          atomic.Bool
	deferredByMetered atomic.Bool
	deferredReason    atomic.Value // string
	deferredSinceUTC  atomic.Value // time.Time

	// ── Contadores de telemetria (Fase 3.1) ──
	// downloadOK: downloads concluídos com sucesso.
	// launchOK: instalador lançado com sucesso (sobreviveu ao startup).
	// launchFail: falha ao lançar o instalador.
	// installComplete: instalador terminou com exit code 0 (watchdog).
	downloadOK      atomic.Int64
	launchOK        atomic.Int64
	launchFail      atomic.Int64
	installComplete atomic.Int64
}

// windowBusy retorna true se a janela do agente está aberta/em uso e o
// update deve ser adiado. Sem callback configurado, nunca adia.
func (u *Updater) windowBusy() bool {
	return u.CanInstallNow != nil && !u.CanInstallNow()
}

// markDeferred registra que o update foi adiado por janela em uso.
func (u *Updater) markDeferred() {
	if !u.deferred.Swap(true) {
		u.deferredSinceUTC.Store(time.Now().UTC())
		u.logf("[selfupdate] update adiado: janela do agente em uso (visivel e nao minimizada)")
	}
	u.deferredReason.Store(ErrWindowBusy.Error())
}

// clearDeferred limpa o estado de adiamento (janela liberada).
func (u *Updater) clearDeferred() {
	u.deferredByMetered.Store(false)
	if u.deferred.Swap(false) {
		u.logf("[selfupdate] adiamento liberado — update volta a ser elegivel")
	}
}

// markDeferredByMetered registra que o update foi adiado por rede limitada.
func (u *Updater) markDeferredByMetered(reason string) {
	if strings.TrimSpace(reason) == "" {
		reason = ErrMeteredNetwork.Error()
	}
	u.deferredByMetered.Store(true)
	if !u.deferred.Swap(true) {
		u.deferredSinceUTC.Store(time.Now().UTC())
		u.logf("[selfupdate] update adiado por rede limitada (%s)", reason)
	}
	u.deferredReason.Store(reason)
}

// IsDeferred retorna true se o último check foi adiado por janela em uso ou rede limitada.
func (u *Updater) IsDeferred() bool { return u.deferred.Load() }

// IsDeferredByMetered retorna true se o último check foi adiado por rede limitada.
func (u *Updater) IsDeferredByMetered() bool { return u.deferredByMetered.Load() }

// DeferredReason retorna o motivo do adiamento (string vazia se não adiado).
func (u *Updater) DeferredReason() string {
	if v := u.deferredReason.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// DeferredSince retorna o timestamp UTC desde quando o update está adiado.
func (u *Updater) DeferredSince() time.Time {
	if v := u.deferredSinceUTC.Load(); v != nil {
		return v.(time.Time)
	}
	return time.Time{}
}

// IsChecking retorna true se há uma verificação de update em andamento.
func (u *Updater) IsChecking() bool {
	return u.installing.Load()
}

// LastCheckAt retorna o timestamp da última verificação concluída.
// Retorna zero time se nunca houve verificação.
func (u *Updater) LastCheckAt() time.Time {
	if v := u.lastCheckAtUTC.Load(); v != nil {
		return v.(time.Time)
	}
	return time.Time{}
}

// LastError retorna a última mensagem de erro do ciclo de update.
// Retorna string vazia se não houve erro.
func (u *Updater) LastError() string {
	if v := u.lastError.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// LastInstallerExitCode retorna o exit code do último instalador executado.
// Retorna -1 se nunca houve instalação.
func (u *Updater) LastInstallerExitCode() int32 {
	if !u.hasInstallerRun.Load() {
		return -1
	}
	return u.lastInstallerExitCode.Load()
}

// PendingTargetVersion retorna a versão alvo do pending state atual.
// Retorna string vazia se não há update pendente.
func (u *Updater) PendingTargetVersion() string {
	if v := u.pendingTargetVersion.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// ── Contadores de telemetria ──

// DownloadOKCount retorna o número de downloads concluídos com sucesso.
func (u *Updater) DownloadOKCount() int64 { return u.downloadOK.Load() }

// LaunchOKCount retorna o número de instaladores lançados com sucesso.
func (u *Updater) LaunchOKCount() int64 { return u.launchOK.Load() }

// LaunchFailCount retorna o número de falhas ao lançar o instalador.
func (u *Updater) LaunchFailCount() int64 { return u.launchFail.Load() }

// InstallCompleteCount retorna o número de instalações concluídas (exit 0).
func (u *Updater) InstallCompleteCount() int64 { return u.installComplete.Load() }

// incDownloadOK incrementa o contador de downloads concluídos.
func (u *Updater) incDownloadOK() { u.downloadOK.Add(1) }

// incLaunchOK incrementa o contador de launches bem-sucedidos.
func (u *Updater) incLaunchOK() { u.launchOK.Add(1) }

// incLaunchFail incrementa o contador de falhas de launch.
func (u *Updater) incLaunchFail() { u.launchFail.Add(1) }

// incInstallComplete incrementa o contador de instalações concluídas.
func (u *Updater) incInstallComplete() { u.installComplete.Add(1) }

type UpdateManifest struct {
	ReleaseID              *string `json:"releaseId"`
	Revision               string  `json:"revision"`
	Enabled                bool    `json:"enabled"`
	Channel                string  `json:"channel"`
	CurrentVersion         string  `json:"currentVersion"`
	LatestVersion          *string `json:"latestVersion"`
	MinimumRequiredVersion *string `json:"minimumRequiredVersion"`
	UpdateAvailable        bool    `json:"updateAvailable"`
	Mandatory              bool    `json:"mandatory"`
	RolloutEligible        bool    `json:"rolloutEligible"`
	DirectUpdateSupported  bool    `json:"directUpdateSupported"`
	Platform               string  `json:"platform"`
	Architecture           string  `json:"architecture"`
	ArtifactType           string  `json:"artifactType"`
	FileName               *string `json:"fileName"`
	Sha256                 *string `json:"sha256"`
	SizeBytes              *int64  `json:"sizeBytes"`
	PublishedAtUtc         *string `json:"publishedAtUtc"`
	ReleaseNotes           *string `json:"releaseNotes"`
	Message                string  `json:"message"`
}

type reportOpts struct {
	ReleaseID      *string
	CurrentVersion string
	TargetVersion  string
	Message        string
	CorrelationID  string
}

type reportPayload struct {
	AgentID string               `json:"agentId"`
	Request reportPayloadRequest `json:"request"`
}

type reportPayloadRequest struct {
	ReleaseID      *string `json:"releaseId"`
	EventType      string  `json:"eventType"`
	CurrentVersion string  `json:"currentVersion"`
	TargetVersion  string  `json:"targetVersion"`
	Message        string  `json:"message"`
	CorrelationID  string  `json:"correlationId"`
	OccurredAtUTC  string  `json:"occurredAtUtc"`
}

type pendingInstallState struct {
	ReleaseID       *string `json:"releaseId,omitempty"`
	CurrentVersion  string  `json:"currentVersion"`
	TargetVersion   string  `json:"targetVersion"`
	CorrelationID   string  `json:"correlationId"`
	RecordedAtUTC   string  `json:"recordedAtUtc"`
	InstallAttempts int     `json:"installAttempts"`
	PreviousCommit  string  `json:"previousCommit,omitempty"`
	TargetCommit    string  `json:"targetCommit,omitempty"`
	InstalledCommit string  `json:"installedCommit"`
	InstallerPath   string  `json:"installerPath,omitempty"`
	InstallerPID    uint32  `json:"installerPid,omitempty"`
}

func (u *Updater) Run(ctx context.Context, checkInterval time.Duration) {
	if checkInterval <= 0 {
		checkInterval = defaultCheckInterval
	}

	failures := 0
	startupPending := u.policy().CheckOnStartup
	delay := u.nextDelay(checkInterval, startupPending)
	timer := time.NewTimer(delay)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			u.logf("self-update finalizado")
			return
		case <-timer.C:
			policy := u.policy()
			var err error
			if !policy.Enabled {
				u.logf("self-update agendado ignorado: policy disabled")
			} else if u.IsMaintenance != nil && u.IsMaintenance() {
				u.logf("self-update agendado ignorado: agente em modo de manutencao")
			} else if startupPending {
				err = u.CheckAndUpdate(ctx, false)
			} else if policy.CheckPeriodically {
				err = u.CheckAndUpdate(ctx, false)
			} else {
				u.logf("self-update agendado ignorado: periodic check disabled")
			}
			startupPending = false
			if errors.Is(err, ErrWindowBusy) {
				failures = 0
				delay = windowBusyRetryDelay
				u.logf("update adiado (janela em uso); retry em %s", delay)
			} else if errors.Is(err, ErrMeteredNetwork) {
				failures = 0
				delay = meteredRetryDelay
				u.logf("update adiado (rede limitada); retry em %s", delay)
			} else if err != nil {
				failures++
				delay = backoffForFailures(failures)
				u.logf("ciclo self-update com falha (consecutivas=%d, proximo em %s): %v", failures, delay, err)
			} else if u.hasPendingInstallRetry() {
				// Falha de launch recuperável: agenda retry rápido do instalador.
				failures = 0
				delay = installRetryDelay
				u.logf("retry de instalador pendente agendado em %s", delay)
			} else {
				failures = 0
				delay = u.nextDelay(checkInterval, false)
			}
			timer.Reset(delay)
		case force := <-u.InvalidateCh:
			policy := u.policy()
			if !policy.Enabled {
				u.logf("self-update invalidado ignorado: policy disabled")
				delay = u.nextDelay(checkInterval, startupPending)
			} else if !force && u.IsMaintenance != nil && u.IsMaintenance() {
				u.logf("self-update invalidado ignorado: agente em modo de manutencao")
				delay = u.nextDelay(checkInterval, startupPending)
			} else if !force && !policy.CheckOnSyncManifest {
				u.logf("self-update invalidado ignorado: sync-manifest trigger disabled")
				delay = u.nextDelay(checkInterval, startupPending)
			} else {
				if force {
					u.logf("self-update forcado externamente; ignorando guards de versao e elegibilidade")
				} else {
					u.logf("self-update invalidado externamente; antecipando check")
				}
				err := u.CheckAndUpdate(ctx, force)
				startupPending = false
				if errors.Is(err, ErrWindowBusy) {
					// Janela em uso: não conta como falha (sem backoff progressivo).
					// Retenta em intervalo curto até a janela ser minimizada.
					failures = 0
					delay = windowBusyRetryDelay
					u.logf("update adiado (janela em uso); retry em %s", delay)
				} else if errors.Is(err, ErrMeteredNetwork) {
					failures = 0
					delay = meteredRetryDelay
					u.logf("update adiado (rede limitada); retry em %s", delay)
				} else if err != nil {
					failures++
					delay = backoffForFailures(failures)
					u.logf("ciclo antecipado com falha (consecutivas=%d, proximo em %s): %v", failures, delay, err)
				} else if u.hasPendingInstallRetry() {
					failures = 0
					delay = installRetryDelay
					u.logf("retry de instalador pendente agendado em %s", delay)
				} else {
					failures = 0
					delay = u.nextDelay(checkInterval, false)
				}
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(delay)
		}
	}
}

func (u *Updater) nextDelay(fallback time.Duration, startupPending bool) time.Duration {
	policy := u.policy()
	if !policy.Enabled {
		return inactivePolicyRefresh
	}
	if startupPending && policy.CheckOnStartup {
		return initialStartupDelay
	}
	if !policy.CheckPeriodically {
		return inactivePolicyRefresh
	}
	interval := time.Duration(policy.CheckEveryHours) * time.Hour
	if interval <= 0 {
		interval = fallback
	}
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	return interval
}

func (u *Updater) CheckAndUpdate(ctx context.Context, force bool) error {
	// ── Previne execuções concorrentes ──
	// Quando o InvalidateCh dispara durante um download/launch em andamento,
	// o segundo CheckAndUpdate faria download duplicado e incrementaria o
	// contador de tentativas incorretamente. A trava é liberada pelo
	// ResumePendingInstallReport no próximo startup (após NSIS taskkill).
	if !force && u.installing.Load() {
		u.logf("[selfupdate] check ignorado: instalador ja em andamento")
		return nil
	}

	// ── Gate: janela do agente em uso ──
	// Se a janela está aberta (visível e não minimizada), o usuário pode estar
	// interagindo com o agente. Adia o update para não fechar/reabrir a janela
	// em uso. O ciclo periódico retenta quando a janela for minimizada/oculta.
	// force=true (comando explícito do servidor/admin) ignora o gate.
	if !force && u.windowBusy() {
		u.markDeferred()
		return ErrWindowBusy
	}

	if u.IsMeteredNetwork != nil {
		if metered, reason := u.IsMeteredNetwork(); metered {
			if !force {
				u.markDeferredByMetered(reason)
				return ErrMeteredNetwork
			}
			u.logf("[selfupdate] aviso: executando update forcado em rede limitada (%s)", reason)
		}
	}
	u.clearDeferred()

	// ── Retry de instalador pendente ──
	// Se um launch anterior falhou mas o estado pendente foi preservado (com
	// tentativas restantes), re-lança o instalador já baixado em vez de baixar
	// de novo. Isso implementa o retry com backoff de 30s (Fase 2.3).
	if !force && u.hasPendingInstallRetry() {
		state, err := u.loadPendingInstallState()
		if err == nil && state.InstallerPath != "" {
			u.logf("[selfupdate] retry de instalador pendente (tentativa %d/%d target=%s)",
				state.InstallAttempts, maxInstallAttempts, state.TargetVersion)
			u.installing.Store(true)
			launchErr := u.launchInstallerWithUI(ctx, state.InstallerPath, state.TargetVersion)
			if launchErr != nil {
				u.installing.Store(false)
				return u.handleLaunchFailure(ctx, state.InstallerPath, state.TargetVersion, launchErr)
			}
			u.logf("[selfupdate] retry de instalador iniciado em background: %s", state.InstallerPath)
			return nil
		}
	}

	// Registra timestamp de verificação concluída (exceto quando ignorado por
	// instalação em andamento — o timestamp é atualizado quando o ciclo termina).
	u.lastCheckAtUTC.Store(time.Now().UTC())

	policy := u.policy()
	if !force && !policy.Enabled {
		u.logf("[selfupdate] check ignorado: policy disabled")
		return nil
	}

	token := strings.TrimSpace(u.getToken())
	agentID := strings.TrimSpace(u.getAgentID())
	if token == "" {
		u.logf("[selfupdate] check ignorado: token vazio")
		return nil
	}
	if agentID == "" {
		u.logf("[selfupdate] check ignorado: agentId vazio")
		return nil
	}

	currentVersion := strings.TrimSpace(buildinfo.Version)
	if currentVersion == "" {
		currentVersion = "0.0.0"
	}
	currentCommit := strings.TrimSpace(buildinfo.Commit)
	correlationID := uuid.NewString()
	mode := "periodic"
	if force {
		mode = "forcado"
	}
	u.logf("[selfupdate] iniciando check (mode=%s current=%s commit=%s correlationId=%s)", mode, currentVersion, currentCommit, correlationID)

	// M-fix loop: versão/commit EFETIVOS — buildinfo "0.0.0"/"unknown" (build
	// sem -X buildinfo) é substituído pelo último install confirmado (marker),
	// para que o contrato version+commit do dono funcione.
	effVersion, effCommit := u.effectiveCurrent(currentVersion, currentCommit)

	// ── Fase 1: Consulta versao/commit do servidor (leve, ~200 bytes) ──
	// Se o servidor nao tiver o endpoint /version, faz fallback para o fluxo
	// antigo (download direto sem pre-check).
	if !force {
		serverInfo, err := u.fetchAgentVersion(ctx)
		if err != nil {
			u.logf("[selfupdate] aviso: endpoint /version indisponivel (%v) — usando fluxo sem pre-check", err)
			// Fallback: usa fluxo antigo sem decisao version+commit.
			return u.checkAndUpdateFallback(ctx, force, effVersion, correlationID)
		}
		serverVersion := strings.TrimSpace(serverInfo.Version)
		serverCommit := strings.TrimSpace(serverInfo.CommitHash)
		serverSHA256 := strings.TrimSpace(serverInfo.Sha256)

		u.logf("[selfupdate] servidor: version=%s commit=%s sha256=%s", serverVersion, serverCommit, shortHash(serverSHA256))

		// Circuit breaker (fix loop homologação): limpa o guard se a situação se
		// resolveu e pausa o check quando o binário instalado não reporta a
		// versão (build sem -X buildinfo) — evita loop infinito de instalação.
		u.clearGuardIfResolved(effVersion, serverVersion)
		if blocked, msg := u.guardBlocksCheck(effVersion, serverVersion); blocked {
			u.logf("[selfupdate] CRITICO: %s", msg)
			u.lastError.Store(msg)
			return nil
		}

		// Contrato do dono (M-fix loop): versão diferente → update; versão
		// igual com commit diferente → update (rebuild); ambos iguais → skip.
		// A comparação usa a versão/commit EFETIVOS (marker quando o buildinfo
		// não é confiável).
		if sameBuildInstalled(serverVersion, serverCommit, effVersion, effCommit) {
			u.logf("[selfupdate] skip: mesmo build (server=%s/%s eff=%s/%s currentBuildinfo=%s/%s)",
				serverVersion, serverCommit, effVersion, effCommit, currentVersion, currentCommit)
			return nil
		}

		// ── Trava instalação ANTES do download ──
		// Previne que InvalidateCh dispare um segundo CheckAndUpdate.
		// Só é liberada no próximo startup (ResumePendingInstallReport)
		// ou em clearPendingInstallState (caminho de erro).
		u.installing.Store(true)

		// Usa o SHA256 do servidor para P2P artifactID preciso.
		publicSHA256 := serverSHA256
		tempPath, fileSha256, fromP2P, err := u.downloadFromCacheOrPublic(ctx, publicSHA256)
		if err != nil {
			u.logf("[selfupdate] download falhou: %v", err)
			u.lastError.Store(err.Error())
			u.installing.Store(false)
			return err
		}
		u.logf("[selfupdate] download concluido: tempPath=%s sha256=%s fromP2P=%v", tempPath, shortHash(fileSha256), fromP2P)

		targetVersion := extractFileVersion(tempPath)
		if targetVersion == "" {
			targetVersion = serverVersion
		}
		// Se extractFileVersion retornou uma versão inferior à do servidor (ex.: NSIS
		// VIProductVersion desatualizado), prefere serverVersion que é a fonte canônica.
		if targetVersion != serverVersion && serverVersion != "" &&
			compareVersions(targetVersion, serverVersion) < 0 {
			u.logf("[selfupdate] versao PE=%s inferior a server=%s — usando serverVersion", targetVersion, serverVersion)
			targetVersion = serverVersion
		}
		u.logf("[selfupdate] versao alvo: %s (current=%s serverCommit=%s)", targetVersion, currentVersion, serverCommit)

		// ── Validação de versão: skip se alvo é inferior à versão atual ──
		// Isso evita loop de instalação quando extractFileVersion (PE) diverge de
		// buildinfo.Version (ldflags), por exemplo quando INFO_FILEVERSION do NSIS
		// não reflete o productVersion correto.
		// IMPORTANTE: NÃO bloqueia quando targetVersion == currentVersion (pode ser rebuild).
		if !force && compareVersions(targetVersion, currentVersion) < 0 &&
			compareVersions(serverVersion, currentVersion) <= 0 {
			u.logf("[selfupdate] ja esta na versao mais recente (current=%s > target=%s, server=%s) — ignorando",
				currentVersion, targetVersion, serverVersion)
			u.installing.Store(false)
			errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar temp mesma versao")
			return nil
		}

		// Publica no P2P (apenas se veio de HTTP — P2P já está indexado).
		if !fromP2P {
			artifactID := "selfupdate:" + strings.ToLower(fileSha256)
			if u.OnArtifactReady != nil {
				_ = u.OnArtifactReady(ctx, tempPath, artifactID, fileSha256, targetVersion)
			}
		}

		// ── Verifica maxInstallAttempts ANTES de persistir ──
		// Evita que o contador vá de 3 para 4 quando o InvalidateCh dispara
		// um novo ciclo antes do ResumePendingInstallReport rodar no startup.
		if existing, loadErr := u.loadPendingInstallState(); loadErr == nil &&
			existing.TargetVersion == targetVersion &&
			existing.CurrentVersion == currentVersion &&
			existing.InstallAttempts >= maxInstallAttempts {
			u.logf("[selfupdate] maximo de %d tentativas ja atingido para target=%s — abortando",
				maxInstallAttempts, targetVersion)
			u.clearPendingInstallState()
			errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar temp max attempts")
			u.reportInstallFailed(ctx, existing, "max-install-attempts: "+strconv.Itoa(existing.InstallAttempts)+" tentativas")
			return fmt.Errorf("max install attempts reached for %s", targetVersion)
		}

		if err := u.persistPendingInstallState(pendingInstallState{
			CurrentVersion: currentVersion,
			TargetVersion:  targetVersion,
			CorrelationID:  correlationID,
			RecordedAtUTC:  time.Now().UTC().Format(time.RFC3339),
			PreviousCommit: effCommit,
			TargetCommit:   serverCommit,
			// M-fix loop: grava o commit que está sendo INSTALADO (oferecido
			// pelo servidor) para o marker pós-install.
			InstalledCommit: serverCommit,
			InstallerPath:   tempPath,
		}); err != nil {
			u.installing.Store(false)
			u.lastError.Store("persistencia falhou: " + err.Error())
			errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar temp apos falha de persistencia")
			return err
		}

		u.pendingTargetVersion.Store(targetVersion)

		// Circuit breaker (M-loop): registra a instalação lançada para esta
		// versão do servidor — alimenta o guard anti-loop.
		u.guardRecordInstall(serverVersion)

		if err := u.launchInstallerWithUI(ctx, tempPath, targetVersion); err != nil {
			return u.handleLaunchFailure(ctx, tempPath, targetVersion, err)
		}

		u.logf("installer iniciado em background: %s", tempPath)
		return nil
	}

	// ── Forced mode: ignora version+commit check, sempre baixa ──
	return u.checkAndUpdateFallback(ctx, force, effVersion, correlationID)
}

// checkAndUpdateFallback executa o fluxo antigo de download+install sem pre-check
// version+commit. Usado em modo forcado ou quando o endpoint /version nao existe.
// currentVersion aqui é a versão EFETIVA (marker quando buildinfo não confiável).
func (u *Updater) checkAndUpdateFallback(ctx context.Context, force bool, currentVersion, correlationID string) error {
	u.logf("[selfupdate] usando fluxo fallback (mode=forcado=%v current=%s)", force, currentVersion)

	// Trava instalação ANTES do download.
	u.installing.Store(true)

	publicSHA256, shaErr := u.fetchPublicSHA256(ctx)
	if shaErr != nil {
		u.logf("[selfupdate] aviso: nao foi possivel obter SHA256 do servidor: %v", shaErr)
	}

	tempPath, fileSha256, fromP2P, err := u.downloadFromCacheOrPublic(ctx, publicSHA256)
	if err != nil {
		u.logf("[selfupdate] download falhou: %v", err)
		u.lastError.Store(err.Error())
		u.installing.Store(false)
		return err
	}
	u.logf("[selfupdate] download concluido: tempPath=%s sha256=%s fromP2P=%v", tempPath, shortHash(fileSha256), fromP2P)

	// C1: divergência/ausência de hash no caminho fallback é FATAL —
	// o instalador nunca é executado sem verificação de integridade.
	if verr := u.verifyInstallerSHA256(publicSHA256, fileSha256); verr != nil {
		u.logf("[selfupdate] %v — removendo arquivo e abortando update", verr)
		u.lastError.Store(verr.Error())
		u.installing.Store(false)
		errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar download com sha256 divergente/ausente")
		return verr
	}

	targetVersion := extractFileVersion(tempPath)
	if targetVersion == "" {
		u.logf("[selfupdate] aviso: nao conseguiu extrair versao do arquivo, usando currentVersion=%s", currentVersion)
		targetVersion = currentVersion
	}
	u.logf("[selfupdate] versao alvo determinada: %s (current=%s)", targetVersion, currentVersion)

	if !force && compareVersions(targetVersion, currentVersion) <= 0 {
		u.logf("[selfupdate] ja esta na versao mais recente (current=%s >= target=%s)", currentVersion, targetVersion)
		u.installing.Store(false)
		errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar temp mesma versao")
		return nil
	}

	// Publica no P2P (apenas se veio de HTTP — P2P já está indexado).
	if !fromP2P {
		artifactID := "selfupdate:" + strings.ToLower(fileSha256)
		if u.OnArtifactReady != nil {
			_ = u.OnArtifactReady(ctx, tempPath, artifactID, fileSha256, targetVersion)
		}
	}

	currentCommit := strings.TrimSpace(buildinfo.Commit)
	_, effCommit := u.effectiveCurrent(currentVersion, currentCommit)
	// ── Verifica maxInstallAttempts ANTES de persistir ──
	if existing, loadErr := u.loadPendingInstallState(); loadErr == nil &&
		existing.TargetVersion == targetVersion &&
		existing.CurrentVersion == currentVersion &&
		existing.InstallAttempts >= maxInstallAttempts {
		u.logf("[selfupdate] maximo de %d tentativas ja atingido para target=%s — abortando",
			maxInstallAttempts, targetVersion)
		u.clearPendingInstallState()
		errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar temp max attempts")
		u.reportInstallFailed(ctx, existing, "max-install-attempts: "+strconv.Itoa(existing.InstallAttempts)+" tentativas")
		return fmt.Errorf("max install attempts reached for %s", targetVersion)
	}
	if err := u.persistPendingInstallState(pendingInstallState{
		CurrentVersion:  currentVersion,
		TargetVersion:   targetVersion,
		CorrelationID:   correlationID,
		RecordedAtUTC:   time.Now().UTC().Format(time.RFC3339),
		PreviousCommit:  effCommit,
		InstalledCommit: currentCommit,
		InstallerPath:   tempPath,
	}); err != nil {
		u.installing.Store(false)
		u.lastError.Store("persistencia falhou: " + err.Error())
		errutil.LogIfErr(os.Remove(tempPath), "selfupdate: limpar temp apos falha de persistencia")
		return err
	}

	u.pendingTargetVersion.Store(targetVersion)

	// Circuit breaker (M-loop): registra no caminho fallback também.
	u.guardRecordInstall(targetVersion)

	if err := u.launchInstallerWithUI(ctx, tempPath, targetVersion); err != nil {
		return u.handleLaunchFailure(ctx, tempPath, targetVersion, err)
	}

	u.logf("installer iniciado em background: %s", tempPath)
	return nil
}

func (u *Updater) getToken() string {
	if u.GetToken == nil {
		return ""
	}
	return u.GetToken()
}

func (u *Updater) getAgentID() string {
	if u.GetAgentID == nil {
		return ""
	}
	return u.GetAgentID()
}

func (u *Updater) apiScheme() string {
	if u.GetApiScheme != nil {
		return strings.TrimSpace(u.GetApiScheme())
	}
	return strings.TrimSpace(u.ApiScheme)
}

func (u *Updater) apiServer() string {
	if u.GetApiServer != nil {
		return strings.TrimSpace(u.GetApiServer())
	}
	return strings.TrimSpace(u.ApiServer)
}

func (u *Updater) policy() Policy {
	if u.GetPolicy == nil {
		return DefaultPolicy()
	}
	return NormalizePolicy(u.GetPolicy())
}

func (u *Updater) logf(format string, args ...any) {
	if u.Logf != nil {
		u.Logf(format, args...)
	}
}

// safeGo dispara uma goroutine com recover para evitar crash do processo
// principal em goroutines de watchdog/monitoramento.
func (u *Updater) safeGo(fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				u.logf("[selfupdate] PANIC em goroutine: %v", r)
			}
		}()
		fn()
	}()
}
