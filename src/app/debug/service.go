package debug

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"

	"discovery/app/core/agentconn"
	"discovery/app/core/platform"
	"discovery/app/core/tlsutil"
	"discovery/app/core/tpmvault"
	"discovery/app/enrollment"
	"discovery/app/netutil"
	"discovery/app/p2pmeta"
	"discovery/app/services/hardwareid"
)

const debugConfigFile = "debug_config.json"

// defaultConfigWatcherInterval é o período do polling de alteração externa do
// debug_config.json (2s). ReadDirectoryChangesW seria mais reativo, mas exige
// handle/IOCP e não compensa para um arquivo lido sob demanda — polling basta.
const defaultConfigWatcherInterval = 2 * time.Second

var guidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsValidAgentID informa se o valor é um GUID válido (aceito como agentId).
func IsValidAgentID(agentID string) bool {
	return guidPattern.MatchString(strings.TrimSpace(agentID))
}

// AgentConn abstracts the agent connection runtime.
type AgentConn interface {
	Reload()
	GetStatus() agentconn.Status
}

// AgentInfoCache exposes the cache invalidation needed by debug actions.
type AgentInfoCache interface {
	Invalidate()
}

// CacheDB exposes the cache invalidation needed by debug actions.
type CacheDB interface {
	CacheDelete(key string) error
}

// Options configures the debug service.
type Options struct {
	Logf               func(string)
	AgentConn          AgentConn
	AgentInfo          AgentInfoCache
	DB                 CacheDB
	NormalizeP2PConfig func(p2pmeta.Config) p2pmeta.Config
	ApplyP2PConfig     func(p2pmeta.Config)
	DefaultP2PConfig   func() p2pmeta.Config
	Version            string
	// HardwareIdentity retorna a identidade de hardware (TPM EK + SMBIOS UUID)
	// usada como fingerprint na Recuperação de Dispositivos. Pode ser nil.
	HardwareIdentity func() hardwareid.Info
	// TPMVault é o cofre TPM 2.0 (token+URL) usado para recuperação
	// pós-formatação. Pode ser nil: o serviço funciona normalmente sem TPM e
	// nenhuma falha do cofre pode impedir o boot/registro do agente.
	TPMVault tpmvault.Vault
	// TPMVaultWritable restringe GRAVAÇÃO/APAGAMENTO do cofre ao processo do
	// serviço (SYSTEM/elevado). A UI (usuário) só lê status; sem elevação o TBS
	// bloqueia NVDefineSpace/NVUndefineSpace. Mantém a escrita/apagamento no
	// debug.Service do serviço, nunca na UI.
	TPMVaultWritable bool
	// OnConfigChanged é chamado sempre que a config de conexão muda em memória
	// (SetConfig, ApplyRuntimeConnectionConfig, segurança remota). Usado pela
	// App para propagar a config às UIs companion via IPC
	// ("debug:config_updated") — sem isso, a cópia em memória da UI fica
	// stale até ser reiniciada. Pode ser nil.
	OnConfigChanged func(Config)
	// ConfigPaths permite injetar os caminhos candidatos do debug_config.json
	// (testes/watcher). Nil usa debugConfigPathCandidates().
	ConfigPaths func() []string
	// WatcherInterval é o período do polling de alteração externa. Zero usa
	// defaultConfigWatcherInterval (2s).
	WatcherInterval time.Duration
	// HardenFileACL aplica a DACL restritiva no arquivo de config. Nil usa
	// platform.HardenSecretFileACL. Injetável para testes (evita icacls em
	// diretórios temporários).
	HardenFileACL func(string) error
	// ValidateFileACL valida dono/DACL/reparse-point antes de adotar alteração
	// externa no watcher. Nil usa platform.VerifyTrustedSecretFileACL.
	ValidateFileACL func(string) error
	// ValidateLoadFileACL valida dono e segurança do diretório pai ao carregar
	// debug_config.json no boot. Nil usa platform.VerifyTrustedSecretFileWritableSafety.
	ValidateLoadFileACL func(string) error
	// EnrollmentDir permite injetar o diretório do lock/convite pendente de
	// enrollment (testes). Nil/"" usa platform.DataDir().
	EnrollmentDir string
}

// Service owns runtime debug configuration and related workflows.
type Service struct {
	mu     sync.RWMutex
	config Config

	logf               func(string)
	agentConn          AgentConn
	agentInfo          AgentInfoCache
	db                 CacheDB
	normalizeP2PConfig func(p2pmeta.Config) p2pmeta.Config
	applyP2PConfig     func(p2pmeta.Config)
	defaultP2PConfig   func() p2pmeta.Config
	version            string
	hardwareIdentity   func() hardwareid.Info
	onConfigChanged    func(Config)
	tpmVault           tpmvault.Vault
	tpmVaultWritable   bool
	enrollmentDir      string

	// persistMu serializa as gravações do arquivo de config: o serviço é o
	// dono único e duas gravações concorrentes não podem intercalar temp/rename.
	persistMu sync.Mutex

	// applyMu serializa as TRANSIÇÕES de config (gravação do RPC x adoção de
	// alteração externa pelo watcher). Sem ele, o watcher podia ler o arquivo
	// ANTES de uma gravação do RPC e adotar esse conteúdo velho DEPOIS,
	// sobrescrevendo em memória a config que o serviço acabou de persistir
	// (memória divergente do disco até a próxima alteração externa).
	// Ordem de aquisição: applyMu → persistMu/watchMu/mu (nunca o inverso).
	applyMu sync.Mutex

	configPathsFn   func() []string
	hardenACL       func(string) error
	validateFileACL func(string) error
	validateLoadACL func(string) error

	// ── Watcher de alteração externa (polling mtime+hash) ──
	watchMu       sync.Mutex
	watchInterval time.Duration
	watchStarted  bool
	watchCancel   context.CancelFunc
	watchDone     chan struct{}
	watchBaseline bool
	signatures    map[string]string
	externalHook  func(Config)
}

// NewService builds a debug service with its dependencies.
func NewService(opts Options) *Service {
	logf := opts.Logf
	if logf == nil {
		logf = func(string) {}
	}
	tlsutil.SetConfigAllowInsecureTLS(false)
	hardenACL := opts.HardenFileACL
	if hardenACL == nil {
		hardenACL = platform.HardenSecretFileACL
	}
	validateFileACL := opts.ValidateFileACL
	if validateFileACL == nil {
		validateFileACL = platform.VerifyTrustedSecretFileACL
	}
	validateLoadACL := opts.ValidateLoadFileACL
	if validateLoadACL == nil {
		validateLoadACL = platform.VerifyTrustedSecretFileWritableSafety
	}
	return &Service{
		logf:               logf,
		agentConn:          opts.AgentConn,
		agentInfo:          opts.AgentInfo,
		db:                 opts.DB,
		normalizeP2PConfig: opts.NormalizeP2PConfig,
		applyP2PConfig:     opts.ApplyP2PConfig,
		defaultP2PConfig:   opts.DefaultP2PConfig,
		version:            strings.TrimSpace(opts.Version),
		hardwareIdentity:   opts.HardwareIdentity,
		onConfigChanged:    opts.OnConfigChanged,
		tpmVault:           opts.TPMVault,
		tpmVaultWritable:   opts.TPMVaultWritable,
		enrollmentDir:      strings.TrimSpace(opts.EnrollmentDir),
		configPathsFn:      opts.ConfigPaths,
		watchInterval:      opts.WatcherInterval,
		hardenACL:          hardenACL,
		validateFileACL:    validateFileACL,
		validateLoadACL:    validateLoadACL,
	}
}

// notifyConfigChanged dispara o callback OnConfigChanged (se configurado)
// após uma mudança de config em memória. Não dispara para config vazia.
func (s *Service) notifyConfigChanged(cfg Config) {
	if s == nil || s.onConfigChanged == nil {
		return
	}
	s.onConfigChanged(cfg)
}

func installerConfigAllowInsecureTLS(cfg InstallerConfig) bool {
	return cfg.AllowInsecureTLS != nil && *cfg.AllowInsecureTLS
}

func (s *Service) applyAllowInsecureTLS(allow bool) {
	s.applyMu.Lock()
	s.mu.Lock()
	cfg := s.config
	cfg.AllowInsecureTLS = allow
	s.config = cfg
	s.mu.Unlock()
	s.applyMu.Unlock()
	tlsutil.SetConfigAllowInsecureTLS(allow)
}

// LoadPersistedConfig loads debug configuration from disk if available.
//
// A leitura continua aceitando o JSON plano legado de debug_config.json. Ao
// iniciar, também liga o watcher de alteração externa: o serviço é o dono
// único da config persistida, mas um arquivo editado por fora (ex.: suporte
// via editor) é adotado sem exigir restart.
func (s *Service) LoadPersistedConfig() {
	s.StartWatcher()
	for _, path := range s.configPaths() {
		if _, lstatErr := os.Lstat(path); lstatErr == nil {
			if err := s.validateLoadConfigSafety(path); err != nil {
				s.logf("[debug] ALERTA DE SEGURANCA: debug_config.json rejeitado por ACL/owner inseguro (" + path + "): " + err.Error())
				_ = osRename(path, path+".untrusted")
				return
			}
		}
		data, err := osReadFile(path)
		if err != nil {
			continue
		}
		cfg, needsMigration, err := parsePersistedConfigDataWithMigration(data)
		if err != nil {
			s.logf("[debug] configuração persistida ignorada: " + err.Error())
			return
		}

		s.applyMu.Lock()
		s.mu.Lock()
		s.config = cfg
		s.mu.Unlock()
		s.applyMu.Unlock()
		tlsutil.SetConfigAllowInsecureTLS(cfg.AllowInsecureTLS)
		// A.1.5: a DACL restritiva (SYSTEM:F + Administrators:F) vale para o arquivo JÁ
		// existente, não só para o temporário de cada gravação nova.
		if aclErr := s.hardenLoadedConfigACL(path); aclErr != nil {
			s.logf("[debug] aviso: nao foi possivel restringir ACL de " + path + ": " + aclErr.Error())
		}
		if needsMigration {
			if migErr := s.PersistConfig(cfg); migErr != nil {
				s.logf("[debug] aviso: falha ao migrar authToken legado para DPAPI em " + path + ": " + migErr.Error())
			} else {
				s.logf("[debug] authToken legado migrado para DPAPI em " + path)
			}
		}
		s.logf("[debug] configuração carregada de " + path)
		return
	}
}

func (s *Service) validateLoadConfigSafety(path string) error {
	if s == nil || s.validateLoadACL == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	return s.validateLoadACL(path)
}

func (s *Service) validateWatcherConfigACL(path string) error {
	if s == nil || s.validateFileACL == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	return s.validateFileACL(path)
}

// hardenLoadedConfigACL aplica a DACL de segredo no arquivo de config que já
// existe no disco (ver HardenSecretFileACL). Não depende de elevação: quem
// decide é o resultado do SetNamedSecurityInfo, e o caller apenas loga a falha.
func (s *Service) hardenLoadedConfigACL(path string) error {
	if s == nil || s.hardenACL == nil || strings.TrimSpace(path) == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		// Arquivo sumiu entre a leitura e o harden: nada a fazer.
		return nil
	}
	return s.hardenACL(path)
}

// utf8Bom é o Byte Order Mark UTF-8 que editores Windows inserem no início de
// debug_config.json — sem o trim, o json.Unmarshal falha ("invalid character
// 'ï'") e a config externa legítima é descartada.
var utf8Bom = []byte{0xEF, 0xBB, 0xBF}

func trimJSONBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, utf8Bom)
}

// parsePersistedConfigData valida um JSON de debug_config.json antes de adotar
// (leitura inicial e watcher usam a MESMA validação — JSON inválido nunca
// substitui o último estado válido em memória).
func parsePersistedConfigData(data []byte) (Config, error) {
	cfg, _, err := parsePersistedConfigDataWithMigration(data)
	return cfg, err
}

func parsePersistedConfigDataWithMigration(data []byte) (Config, bool, error) {
	data = trimJSONBOM(data)

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("json inválido: %w", err)
	}
	if !isValidDebugScheme(cfg.Scheme) {
		return Config{}, false, fmt.Errorf("scheme inválido: %q", cfg.Scheme)
	}
	needsMigration := false
	if enc := strings.TrimSpace(cfg.AuthTokenDpapi); enc != "" {
		plain, err := unprotectSecretFn(enc)
		if err != nil {
			return Config{}, false, fmt.Errorf("falha ao decifrar authTokenDpapi: %w", err)
		}
		cfg.AuthToken = strings.TrimSpace(plain)
	} else if strings.TrimSpace(cfg.AuthToken) != "" && canUseDPAPI() {
		needsMigration = true
	}
	cfg.AuthTokenDpapi = ""
	cfg.HasAuthToken = false

	normalizeSecurityConfig(&cfg)
	cfg.normalizeApiScheme()
	return cfg, needsMigration, nil
}

// PersistConfig persists debug configuration to disk.
//
// Gravação atômica: o JSON é escrito em um arquivo temporário no MESMO
// diretório (Flush+Sync) e renomeado por cima do debug_config.json. Em
// qualquer erro o arquivo antigo permanece intacto — nunca truncamos o
// original. As gravações são serializadas por persistMu (mutex de processo).
func (s *Service) PersistConfig(cfg Config) error {
	persisted := cfg
	persisted.HasAuthToken = false
	persisted.AuthTokenDpapi = ""
	if token := strings.TrimSpace(cfg.AuthToken); token != "" && canUseDPAPI() {
		enc, err := protectSecretFn(token)
		if err != nil {
			return fmt.Errorf("falha ao proteger authToken via DPAPI: %w", err)
		}
		persisted.AuthTokenDpapi = enc
		persisted.AuthToken = ""
	}
	data, err := json.MarshalIndent(persisted, "", "  ")
	if err != nil {
		return fmt.Errorf("falha ao serializar configuração de debug: %w", err)
	}

	var errs []string
	for _, path := range s.configPaths() {
		dir := filepath.Dir(path)
		if err := osMkdirAll(dir, 0o755); err != nil {
			errs = append(errs, dir+": "+err.Error())
			continue
		}
		if err := s.writeConfigFileAtomic(path, data); err != nil {
			errs = append(errs, path+": "+err.Error())
			continue
		}
		s.notePersistedSignature(path, data)
		s.logf("[debug] configuração salva em " + path)
		return nil
	}

	if len(errs) == 0 {
		return fmt.Errorf("nenhum caminho válido para salvar configuração de debug")
	}
	return fmt.Errorf("falha ao salvar configuração de debug: %s", strings.Join(errs, " | "))
}

// writeConfigFileAtomic serializa a gravação e delega ao writer atômico.
// A DACL é endurecida no ARQUIVO TEMPORÁRIO, antes do rename: a janela em que
// o arquivo final existe com a ACL herdada (Users:(M)) fica fechada. Falha de
// ACL é apenas logada — a escrita em si continua (decisão: o serviço é o dono
// único da config; um host com política restritiva não pode impedir salvar).
func (s *Service) writeConfigFileAtomic(path string, data []byte) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	return atomicWriteFile(path, data, func(tmpPath string) error {
		if s.hardenACL == nil {
			return nil
		}
		if aclErr := s.hardenACL(tmpPath); aclErr != nil {
			s.logf("[debug] aviso: nao foi possivel restringir ACL de " + tmpPath + ": " + aclErr.Error())
		}
		return nil
	})
}

// writeFileAtomic grava data em <dir>/<tmp> e renomeia atomicamente para path.
// O callback beforeRename roda com o temporário já fechado/sincronizado (é o
// ponto para aplicar ACL sem expor o arquivo final). Em erro, o temporário é
// removido e path não é tocado.
func writeFileAtomic(path string, data []byte, beforeRename func(string) error) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	tmp, err := osCreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return fmt.Errorf("criar temporário: %w", err)
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = osRemove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ajustar modo do temporário: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("gravar temporário: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sincronizar temporário: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("fechar temporário: %w", err)
	}
	if beforeRename != nil {
		if err := beforeRename(tmpPath); err != nil {
			return err
		}
	}
	if err := osRename(tmpPath, path); err != nil {
		return fmt.Errorf("rename atômico: %w", err)
	}
	committed = true
	return nil
}

func (s *Service) configPaths() []string {
	if s != nil && s.configPathsFn != nil {
		return s.configPathsFn()
	}
	return debugConfigPathCandidates()
}

// notePersistedSignature registra a assinatura do arquivo que ACABAMOS de
// gravar, para o watcher não tratar a escrita do próprio serviço como
// alteração externa.
func (s *Service) notePersistedSignature(path string, data []byte) {
	sig := ""
	if st, err := os.Stat(path); err == nil {
		sum := sha256.Sum256(data)
		sig = fmt.Sprintf("%d:%x", st.ModTime().UnixNano(), sum)
	}
	s.watchMu.Lock()
	if s.signatures == nil {
		s.signatures = make(map[string]string)
	}
	s.signatures[path] = sig
	s.watchMu.Unlock()
}

// SetExternalConfigApplyHook registra o callback opcional chamado quando uma
// alteração EXTERNA válida é adotada (o App usa esse ponto para reaplicar
// efeitos: invalidar caches, recarregar o agentConn, notificar as UIs). Sem
// hook, o watcher apenas atualiza o estado do serviço. Nil-safe.
func (s *Service) SetExternalConfigApplyHook(hook func(Config)) {
	if s == nil {
		return
	}
	s.watchMu.Lock()
	s.externalHook = hook
	s.watchMu.Unlock()
}

// StartWatcher liga o polling de alteração externa (idempotente).
func (s *Service) StartWatcher() {
	if s == nil {
		return
	}
	s.watchMu.Lock()
	if s.watchStarted {
		s.watchMu.Unlock()
		return
	}
	interval := s.watchInterval
	if interval <= 0 {
		interval = defaultConfigWatcherInterval
	}
	s.watchStarted = true
	s.seedSignaturesLocked()
	ctx, cancel := context.WithCancel(context.Background())
	s.watchCancel = cancel
	done := make(chan struct{})
	s.watchDone = done
	s.watchMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.pollExternalConfigChange()
			}
		}
	}()
	s.logf(fmt.Sprintf("[debug] watcher de config ativo (intervalo=%s)", interval))
}

// StopWatcher encerra o polling e espera a goroutine sair (usado em testes e
// no shutdown).
func (s *Service) StopWatcher() {
	if s == nil {
		return
	}
	s.watchMu.Lock()
	if !s.watchStarted {
		s.watchMu.Unlock()
		return
	}
	cancel := s.watchCancel
	done := s.watchDone
	s.watchStarted = false
	s.watchCancel = nil
	s.watchDone = nil
	s.watchBaseline = false
	s.watchMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// seedSignaturesLocked tira a foto inicial de mtime+hash de cada candidato.
// Chamado com watchMu preso.
func (s *Service) seedSignaturesLocked() {
	if s.signatures == nil {
		s.signatures = make(map[string]string)
	}
	for _, path := range s.configPaths() {
		sig := ""
		if computed, ok := configFileSignature(path); ok {
			sig = computed
		}
		s.signatures[path] = sig
	}
	s.watchBaseline = true
}

// pollExternalConfigChange compara mtime+hash do arquivo atual com a última
// assinatura conhecida. Mudou → recarrega com validação; JSON inválido mantém
// a config em memória (último válido).
//
// applyMu serializa TODO o ciclo (ler o arquivo → validar → publicar em
// memória) com as gravações do próprio serviço (SetConfig/config:set,
// segurança remota, toggle winget). Sem essa serialização o watcher podia ler o
// arquivo ANTES de uma gravação do RPC e adotar esse conteúdo velho DEPOIS,
// sobrescrevendo em memória a config mais nova que o serviço acabou de
// persistir. O hook de reaplicação roda FORA do lock (ele recarrega o
// agentConn e notifica as UIs — I/O não pode bloquear a config).
func (s *Service) pollExternalConfigChange() {
	s.applyMu.Lock()
	cfg, path, adopted := s.pollExternalConfigChangeLocked()
	s.applyMu.Unlock()
	if !adopted {
		return
	}

	s.logf("[debug] configuração recarregada após alteração externa em " + path)

	s.watchMu.Lock()
	hook := s.externalHook
	s.watchMu.Unlock()
	if hook != nil {
		hook(cfg)
	}
}

// pollExternalConfigChangeLocked faz a detecção/adoção. O caller DEVE segurar
// applyMu (é ele que impede a corrida com as gravações do serviço).
func (s *Service) pollExternalConfigChangeLocked() (Config, string, bool) {
	path, sig, ok := s.currentConfigSignature()
	if !ok {
		return Config{}, "", false
	}

	s.watchMu.Lock()
	prev, seen := s.signatures[path]
	s.signatures[path] = sig
	baseline := s.watchBaseline
	s.watchMu.Unlock()

	if !baseline {
		return Config{}, "", false
	}
	if seen && prev == sig {
		return Config{}, "", false
	}
	if sig == "" {
		return Config{}, "", false
	}
	if err := s.validateWatcherConfigACL(path); err != nil {
		s.logf("[debug] ALERTA DE SEGURANCA: alteração externa rejeitada por ACL/owner inseguro em " + path + ": " + err.Error())
		return Config{}, "", false
	}

	data, err := osReadFile(path)
	if err != nil {
		s.logf("[debug] watcher: falha ao ler " + path + ": " + err.Error())
		return Config{}, "", false
	}
	cfg, err := parsePersistedConfigData(data)
	if err != nil {
		s.logf("[debug] watcher: JSON externo inválido em " + path + " — mantendo config em memória: " + err.Error())
		return Config{}, "", false
	}
	if reflect.DeepEqual(s.GetConfig(), cfg) {
		return Config{}, "", false
	}
	s.mu.Lock()
	s.config = cfg
	s.mu.Unlock()
	tlsutil.SetConfigAllowInsecureTLS(cfg.AllowInsecureTLS)
	return cfg, path, true
}

func (s *Service) currentConfigSignature() (string, string, bool) {
	for _, path := range s.configPaths() {
		if sig, ok := configFileSignature(path); ok {
			return path, sig, true
		}
	}
	return "", "", false
}

// configFileSignature devolve "<mtimeNanos>:<sha256>" do arquivo. O hash
// protege contra mtime grosseiro no Windows (dois writes no mesmo tick).
func configFileSignature(path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	data, err := osReadFile(path)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%d:%x", st.ModTime().UnixNano(), sum), true
}

// GetConfig returns the current debug configuration.
func (s *Service) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config
}

// LoadConnectionConfigFromProduction loads bootstrap configuration and applies runtime settings.
func (s *Service) LoadConnectionConfigFromProduction() {
	inst, path, err := s.loadInstallerConfig()
	if err != nil {
		s.applyAllowInsecureTLS(false)
		s.logf("[config] config de produção não encontrado: " + err.Error())
		if s.defaultP2PConfig != nil && s.applyP2PConfig != nil {
			s.applyP2PConfig(s.defaultP2PConfig())
		}
		return
	}
	s.applyAllowInsecureTLS(installerConfigAllowInsecureTLS(inst))
	if s.applyP2PConfig != nil {
		p2pCfg := inst.P2P
		if s.normalizeP2PConfig != nil {
			p2pCfg = s.normalizeP2PConfig(p2pCfg)
		}
		switch {
		case (inst.AutoProvisioning != nil && *inst.AutoProvisioning) || inst.APIKey != "":
			// Cenário de provisionamento: força P2P ativo para zero-touch.
			p2pCfg.Enabled = true
			s.logf("[config] P2P inicializado com enabled=true (auto-provisioning ou deploy token presente)")
		default:
			s.logf(fmt.Sprintf("[config] P2P inicializado com enabled=%v (config.json)", p2pCfg.Enabled))
		}
		s.applyP2PConfig(p2pCfg)
	}

	if inst.ApiServer == "" {
		scheme, server, parseErr := parseInstallerServerURL(inst.ServerURL)
		if parseErr == nil {
			inst.ApiServer = server
			if scheme == "http" {
				v := true
				inst.ApiInsecure = &v
			}
		}
	}

	if inst.ApiServer == "" {
		if strings.TrimSpace(inst.NatsServer) == "" && strings.TrimSpace(inst.NatsWsServer) == "" {
			s.logf("[config] config de produção sem apiScheme/apiServer e sem NATS: " + path)
			return
		}
	}

	if strings.TrimSpace(inst.AuthToken) == "" || strings.TrimSpace(inst.AgentID) == "" {
		s.logf("[config] config de produção carregado sem authToken/agentId (bootstrap pendente): " + path)
		return
	}

	s.ApplyRuntimeConnectionConfig(inst.APIScheme(), inst.ApiServer, inst.AuthToken, inst.AgentID, inst.NatsServer, inst.NatsWsServer)
	s.logf("[config] credenciais carregadas do config de produção: " + path)
}

// ApplyRuntimeConnectionConfig updates runtime connection settings.
func (s *Service) ApplyRuntimeConnectionConfig(apiScheme, apiServer, authToken, agentID, natsServer, natsWsServer string) {
	cfg := s.GetConfig()
	cfg.ApiScheme = strings.TrimSpace(strings.ToLower(apiScheme))
	cfg.ApiServer = strings.TrimSpace(apiServer)
	cfg.AuthToken = strings.TrimSpace(authToken)
	cfg.AgentID = strings.TrimSpace(agentID)
	cfg.NatsServer = strings.TrimSpace(natsServer)
	cfg.NatsWsServer = strings.TrimSpace(natsWsServer)
	// Sincroniza ApiInsecure com base no scheme recebido.
	cfg.ApiInsecure = (cfg.ApiScheme == "http")
	if cfg.NatsServer == "" {
		cfg.NatsServer = deriveNativeNATSServerFromAPI(cfg.ApiServer)
	}
	normalizeSecurityConfig(&cfg)

	if cfg.NatsServer != "" {
		cfg.Scheme = "nats"
		cfg.Server = cfg.NatsServer
	} else if cfg.NatsWsServer != "" {
		cfg.Scheme = "nats"
		cfg.Server = cfg.NatsWsServer
	} else {
		cfg.Scheme = cfg.ApiScheme
		cfg.Server = cfg.ApiServer
	}

	s.applyMu.Lock()
	s.mu.Lock()
	s.config = cfg
	s.mu.Unlock()
	s.applyMu.Unlock()
	tlsutil.SetConfigAllowInsecureTLS(cfg.AllowInsecureTLS)
	s.notifyConfigChanged(cfg)
}

// ApplyRemoteConnectionSecurity updates TLS pinning and transport hardening values from /me/configuration.
// It persists the updated runtime config and forces reconnect so new policies apply immediately.
func (s *Service) ApplyRemoteConnectionSecurity(natsServerHost, natsServerHostInternal string, natsUseWssExternal, enforceTLSHashValidation, handshakeEnabled *bool, apiTLSCertHash, natsTLSCertHash string) (bool, error) {
	// applyMu: a leitura de s.config, a mutação, a publicação em memória e a
	// persistência são UMA transição (o watcher externo não pode adotar um
	// arquivo lido antes desta gravação).
	s.applyMu.Lock()
	s.mu.Lock()
	cfg := s.config

	nextNatsServerHost := strings.TrimSpace(natsServerHost)
	nextNatsServerHostInternal := strings.TrimSpace(natsServerHostInternal)
	nextApiTLSCertHash := strings.ToUpper(strings.TrimSpace(apiTLSCertHash))
	nextNatsTLSCertHash := strings.ToUpper(strings.TrimSpace(natsTLSCertHash))

	changed := false
	if cfg.NatsServerHost != nextNatsServerHost {
		cfg.NatsServerHost = nextNatsServerHost
		changed = true
	}
	if cfg.NatsServerHostInternal != nextNatsServerHostInternal {
		cfg.NatsServerHostInternal = nextNatsServerHostInternal
		changed = true
	}
	if natsUseWssExternal != nil && cfg.NatsUseWssExternal != *natsUseWssExternal {
		cfg.NatsUseWssExternal = *natsUseWssExternal
		changed = true
	}
	if cfg.ApiTlsCertHash != nextApiTLSCertHash {
		cfg.ApiTlsCertHash = nextApiTLSCertHash
		changed = true
	}
	if cfg.NatsTlsCertHash != nextNatsTLSCertHash {
		cfg.NatsTlsCertHash = nextNatsTLSCertHash
		changed = true
	}
	if enforceTLSHashValidation != nil && cfg.EnforceTlsHashValidation != *enforceTLSHashValidation {
		cfg.EnforceTlsHashValidation = *enforceTLSHashValidation
		changed = true
	}
	if handshakeEnabled != nil && cfg.HandshakeEnabled != *handshakeEnabled {
		cfg.HandshakeEnabled = *handshakeEnabled
		changed = true
	}

	normalizeSecurityConfig(&cfg)
	s.config = cfg
	s.mu.Unlock()
	tlsutil.SetConfigAllowInsecureTLS(cfg.AllowInsecureTLS)

	if !changed {
		s.applyMu.Unlock()
		return false, nil
	}

	persistErr := s.PersistConfig(cfg)
	s.applyMu.Unlock()
	if persistErr != nil {
		s.logf("[debug] falha ao persistir atualização de segurança remota: " + persistErr.Error())
	}
	if s.agentConn != nil {
		s.logf("[debug] recarregando conexão após atualização de segurança remota")
		s.agentConn.Reload()
	}
	s.notifyConfigChanged(cfg)

	if persistErr != nil {
		return true, persistErr
	}
	return true, nil
}

// ApplyP2PWingetInstallEnabledRemote aplica o toggle de instalação winget via
// P2P vindo da API remota. Só persiste e persiste se houver mudança real de
// valor, evitando reload desnecessário da conexão a cada sync. Quando o valor
// é nil, mantém o valor atual (e o default true do agente).
func (s *Service) ApplyP2PWingetInstallEnabledRemote(enabled *bool) (bool, error) {
	if s == nil {
		return false, nil
	}
	s.applyMu.Lock()
	s.mu.Lock()
	cfg := s.config
	if enabled == nil {
		s.mu.Unlock()
		s.applyMu.Unlock()
		return false, nil
	}

	changed := false
	current := cfg.P2PWingetInstallEnabled()
	if current != *enabled {
		v := *enabled
		cfg.AutomationP2PWingetInstallEnabled = &v
		changed = true
	}
	normalizeSecurityConfig(&cfg)
	s.config = cfg
	s.mu.Unlock()

	if !changed {
		s.applyMu.Unlock()
		return false, nil
	}

	persistErr := s.PersistConfig(cfg)
	s.applyMu.Unlock()
	if persistErr != nil {
		s.logf("[p2p-winget] falha ao persistir atualização remota: " + persistErr.Error())
		return true, persistErr
	}
	// Não força reload: é uma flag local de comportamento, não de transporte.
	s.logf(fmt.Sprintf("[p2p-winget] automationP2pWingetInstallEnabled=%t aplicado pela API", *enabled))
	s.notifyConfigChanged(s.GetConfig())
	return true, nil
}

// tpmRecoveryPolicy devolve a política efetiva do cofre TPM: só true quando o
// servidor enviou explicitamente tpmRecoveryEnabled=true. nil/false = no-op
// (não grava e, para nil, também não apaga) — servidor antigo sem o campo
// preserva o comportamento atual.
func (s *Service) tpmRecoveryPolicy() bool {
	if s == nil {
		return false
	}
	cfg := s.GetConfig()
	return cfg.TpmRecoveryEnabled != nil && *cfg.TpmRecoveryEnabled
}

// tpmVaultWritesEnabled indica se ESTE processo pode gravar/apagar o cofre.
// A UI (usuário, sem elevação) só lê status; o TBS bloqueia NVDefineSpace/
// NVUndefineSpace sem elevação. Assim a gravação/apagamento ficam restritos ao
// debug.Service do serviço (SYSTEM).
func (s *Service) tpmVaultWritesEnabled() bool {
	return s != nil && s.tpmVaultWritable
}

// ApplyTpmRecoveryRemote aplica a política herdável tpmRecoveryEnabled vinda da
// API remota, no molde de ApplyP2PWingetInstallEnabledRemote: nil = no-op;
// valor igual ao atual = no-op; mudança = persiste e age no cofre.
// true -> grava/renova o registro com a credencial efetiva; false -> apaga.
func (s *Service) ApplyTpmRecoveryRemote(enabled *bool) (bool, error) {
	if s == nil || enabled == nil {
		return false, nil
	}
	s.applyMu.Lock()
	s.mu.Lock()
	cfg := s.config
	// "Desconhecido" (nil, ex.: debug_config.json apagado pela formatação) NÃO é
	// o mesmo que "explicitamente false": como false APAGA o registro do TPM, o
	// primeiro valor que o servidor enviar conta como mudança — inclusive false,
	// para que desligar a política realmente apague um cofre herdado de uma
	// instalação anterior (máquina formatada/reinstalada).
	known := cfg.TpmRecoveryEnabled != nil
	changed := false
	if !known || *cfg.TpmRecoveryEnabled != *enabled {
		v := *enabled
		cfg.TpmRecoveryEnabled = &v
		changed = true
	}
	normalizeSecurityConfig(&cfg)
	s.config = cfg
	s.mu.Unlock()

	if !changed {
		s.applyMu.Unlock()
		return false, nil
	}

	persistErr := s.PersistConfig(cfg)
	s.applyMu.Unlock()
	if persistErr != nil {
		s.logf("[tpm-vault] falha ao persistir atualização remota: " + persistErr.Error())
		return true, persistErr
	}

	if *enabled {
		if err := s.SyncVaultFromCurrentConfig(); err != nil {
			s.logf("[tpm-vault] falha ao gravar cofre: " + err.Error())
		}
	} else {
		if err := s.EraseTPMVault("disabled-by-policy"); err != nil {
			s.logf("[tpm-vault] falha ao apagar cofre: " + err.Error())
		} else {
			s.logf("[tpm-vault] cofre apagado por politica do servidor")
		}
	}
	s.notifyConfigChanged(s.GetConfig())
	return true, nil
}

// SyncVaultFromCurrentConfig grava/renova o registro do cofre com a credencial
// efetiva em memória. Só age quando a política efetiva é true e o agente está
// provisionado (ApiServer/AuthToken/AgentID); é idempotente e nunca se
// realimenta do próprio TPM. Erros do cofre são devolvidos para o chamador
// logar — nunca propagam para o boot.
func (s *Service) SyncVaultFromCurrentConfig() error {
	if s == nil || s.tpmVault == nil {
		return nil
	}
	if !s.tpmVaultWritesEnabled() {
		s.logf("[tpm-vault] gravacao ignorada: cofre somente leitura fora do modo servico")
		return nil
	}
	cfg := s.GetConfig()
	if strings.TrimSpace(cfg.ApiServer) == "" || strings.TrimSpace(cfg.AuthToken) == "" || strings.TrimSpace(cfg.AgentID) == "" {
		return nil
	}
	if cfg.TpmRecoveryEnabled == nil || !*cfg.TpmRecoveryEnabled {
		return nil
	}
	value, err := tpmvault.FormatValue(cfg.AuthToken, cfg.ApiServer, cfg.APIScheme() == "http")
	if err != nil {
		return err
	}
	rec := tpmvault.Record{
		Schema:           tpmvault.Schema,
		APIURL:           value,
		AllowInsecureTLS: cfg.AllowInsecureTLS,
	}
	if err := s.tpmVault.Save(rec); err != nil {
		return err
	}
	s.logf(fmt.Sprintf("[tpm-vault] registro gravado (host=%s token=%s)", rec.Host(), tpmvault.TokenPrefix(rec.Token())))
	return nil
}

// EraseTPMVault apaga o registro do cofre (nil-safe; nil vault = no-op nil).
// Fora do processo do serviço é no-op: a UI nunca apaga o cofre.
func (s *Service) EraseTPMVault(reason string) error {
	if s == nil || s.tpmVault == nil {
		return nil
	}
	if !s.tpmVaultWritesEnabled() {
		s.logf("[tpm-vault] apagamento ignorado: cofre somente leitura fora do modo servico")
		return nil
	}
	if err := s.tpmVault.Erase(); err != nil {
		return err
	}
	s.logf("[tpm-vault] registro apagado (reason=" + strings.TrimSpace(reason) + ")")
	return nil
}

// GetTPMVaultStatus devolve o status mascarado do cofre (nunca o token).
// Nil-safe: sem cofre injetado explica o motivo em LastError.
func (s *Service) GetTPMVaultStatus() tpmvault.Status {
	if s == nil {
		return tpmvault.Status{LastError: "servico de debug indisponivel"}
	}
	if s.tpmVault == nil {
		return tpmvault.Status{
			Enabled:   s.tpmRecoveryPolicy(),
			Available: false,
			LastError: "cofre TPM nao foi injetado neste processo",
		}
	}
	st := s.tpmVault.Status()
	st.Enabled = s.tpmRecoveryPolicy()
	return st
}

// extractAgentIdentityRouting extrai agentId/clientId/siteId de uma resposta de
// identidade do agente (/api/v1/agent-auth/me), tolerante a variações de caixa,
// aliases e wrappers (data/result/payload).
func extractAgentIdentityRouting(body []byte) (agentID, clientID, siteID string, err error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", "", "", fmt.Errorf("resposta JSON invalida: %w", err)
	}
	tryExtract := func(m map[string]any) (string, string, string) {
		a := firstNonEmptyAnyString(m["agentId"], m["agentID"], m["id"])
		c := firstNonEmptyAnyString(m["clientId"], m["clientID"], m["client_id"])
		s := firstNonEmptyAnyString(m["siteId"], m["siteID"], m["site_id"])
		return strings.TrimSpace(a), strings.TrimSpace(c), strings.TrimSpace(s)
	}
	agentID, clientID, siteID = tryExtract(raw)
	if agentID != "" {
		return agentID, clientID, siteID, nil
	}
	for _, key := range []string{"data", "result", "payload"} {
		nested, ok := raw[key].(map[string]any)
		if !ok {
			continue
		}
		agentID, clientID, siteID = tryExtract(nested)
		if agentID != "" {
			return agentID, clientID, siteID, nil
		}
	}
	return "", "", "", fmt.Errorf("resposta sem agentId")
}

// tpmBootstrapRetryBaseDelay define o backoff inicial para tentativas
// transitórias de rede/5xx em tryBootstrapFromTPMVault (sobrescritível em testes).
var tpmBootstrapRetryBaseDelay = 2 * time.Second

func newTPMVaultBootstrapHTTPClient(allowInsecureTLS bool) *http.Client {
	if allowInsecureTLS && !tlsutil.AllowInsecureTLS() {
		var base *http.Transport
		if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
			base = dt.Clone()
		} else {
			base = &http.Transport{}
		}
		base.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true,
		}
		return &http.Client{
			Timeout:   10 * time.Second,
			Transport: base,
		}
	}
	return tlsutil.NewHTTPClient(10 * time.Second)
}

// tryBootstrapFromTPMVault tenta recuperar token+URL do cofre TPM quando o
// config.json não tem credenciais utilizáveis (máquina formatada/reinstalada).
// A recuperação é token-only: GET /api/v1/agent-auth/me com APENAS o Bearer
// token (sem X-Agent-ID — ver a mudança de middleware da WS6).
//
// Devolve true SOMENTE quando as credenciais foram recuperadas, persistidas e
// aplicadas em runtime. Qualquer falha (cofre ausente/indisponível, rede,
// 401/403) devolve false e NUNCA apaga o registro: o fluxo atual
// (provisionamento/deploy token) segue normalmente.
func (s *Service) tryBootstrapFromTPMVault(ctx context.Context, inst InstallerConfig, path string) bool {
	if s == nil || s.tpmVault == nil {
		return false
	}
	rec, ok, err := s.tpmVault.Load()
	if err != nil {
		s.logf("[tpm-vault] sem registro utilizavel (" + err.Error() + ")")
		return false
	}
	if !ok {
		s.logf("[tpm-vault] sem registro utilizavel (ausente)")
		return false
	}
	host := strings.TrimSpace(rec.Host())
	token := strings.TrimSpace(rec.Token())
	if host == "" || token == "" {
		s.logf("[tpm-vault] sem registro utilizavel (registro incompleto)")
		return false
	}
	scheme := "https"
	if rec.Insecure() {
		scheme = "http"
	}
	target := scheme + "://" + host + "/api/v1/agent-auth/me"
	client := newTPMVaultBootstrapHTTPClient(rec.AllowInsecureTLS)
	defer client.CloseIdleConnections()

	const maxAttempts = 3
	var (
		respStatus int
		body       []byte
	)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if reqErr != nil {
			s.logf("[tpm-vault] credenciais do TPM inacessiveis: " + reqErr.Error())
			return false
		}
		// Token-only: SEM X-Agent-ID (o middleware aceita o fallback pelo token).
		if hdrErr := netutil.SetAgentAuthHeaders(req, token); hdrErr != nil {
			s.logf("[tpm-vault] credenciais do TPM inacessiveis: " + hdrErr.Error())
			return false
		}

		resp, doErr := client.Do(req)
		if doErr != nil {
			if attempt < maxAttempts && ctx.Err() == nil {
				backoff := tpmBootstrapRetryBaseDelay * (1 << uint(attempt-1))
				s.logf(fmt.Sprintf("[tpm-vault] tentativa %d/%d falhou (%v) — retry em %s", attempt, maxAttempts, doErr, backoff))
				select {
				case <-ctx.Done():
					return false
				case <-time.After(backoff):
					continue
				}
			}
			s.logf("[tpm-vault] credenciais do TPM inacessiveis: " + doErr.Error())
			return false
		}

		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			if attempt < maxAttempts && ctx.Err() == nil {
				backoff := tpmBootstrapRetryBaseDelay * (1 << uint(attempt-1))
				s.logf(fmt.Sprintf("[tpm-vault] leitura da resposta %d/%d falhou (%v) — retry em %s", attempt, maxAttempts, readErr, backoff))
				select {
				case <-ctx.Done():
					return false
				case <-time.After(backoff):
					continue
				}
			}
			s.logf("[tpm-vault] credenciais do TPM inacessiveis: " + readErr.Error())
			return false
		}

		respStatus = resp.StatusCode
		body = respBody

		if respStatus == http.StatusUnauthorized || respStatus == http.StatusForbidden {
			s.logf(fmt.Sprintf("[tpm-vault] credenciais do TPM rejeitadas: HTTP %d", respStatus))
			return false
		}
		if respStatus >= 500 && attempt < maxAttempts && ctx.Err() == nil {
			backoff := tpmBootstrapRetryBaseDelay * (1 << uint(attempt-1))
			s.logf(fmt.Sprintf("[tpm-vault] servidor respondeu HTTP %d (tentativa %d/%d) — retry em %s", respStatus, attempt, maxAttempts, backoff))
			select {
			case <-ctx.Done():
				return false
			case <-time.After(backoff):
				continue
			}
		}
		break
	}

	if respStatus < 200 || respStatus >= 300 {
		s.logf(fmt.Sprintf("[tpm-vault] credenciais do TPM inacessiveis: HTTP %d: %s", respStatus, netutil.SanitizeHTTPErrorBody(respStatus, string(body))))
		return false
	}
	agentID, clientID, siteID, err := extractAgentIdentityRouting(body)
	if err != nil {
		s.logf("[tpm-vault] resposta de identidade invalida: " + err.Error())
		return false
	}
	if !IsValidAgentID(agentID) {
		s.logf("[tpm-vault] resposta de identidade sem agentId valido")
		return false
	}
	insecure := scheme == "http"
	tlsAllow := rec.AllowInsecureTLS
	inst.ApiScheme = scheme
	inst.ApiServer = host
	inst.ApiInsecure = &insecure
	inst.AllowInsecureTLS = &tlsAllow
	inst.AuthToken = token
	inst.AgentID = agentID
	inst.ClientID = clientID
	inst.SiteID = siteID
	if tlsAllow {
		s.applyAllowInsecureTLS(true)
	}
	if _, persistErr := persistInstallerConfig(path, inst); persistErr != nil {
		s.logf("[tpm-vault] falha ao persistir credenciais recuperadas: " + persistErr.Error())
		return false
	}
	// Credenciais recuperadas do TPM constituem vínculo: grava o lock
	// persistente (se ainda não existir) para bloquear novos registros.
	if err := s.writeEnrollmentLock(enrollment.LockRecord{
		AgentID:   agentID,
		ServerURL: scheme + "://" + host,
		Source:    "tpm-vault",
	}); err != nil {
		s.logf("[tpm-vault] aviso: falha ao gravar lock persistente: " + err.Error())
	}
	s.ApplyRuntimeConnectionConfig(scheme, host, token, agentID, inst.NatsServer, inst.NatsWsServer)
	s.logf(fmt.Sprintf("[tpm-vault] credenciais recuperadas do TPM (host=%s, agentId=%s)", host, agentID))
	if s.agentConn != nil {
		s.agentConn.Reload()
	}
	return true
}

func (s *Service) testAgentAPIConnectivity(ctx context.Context, apiScheme, apiServer, authToken, agentID string) error {
	apiScheme = strings.TrimSpace(strings.ToLower(apiScheme))
	apiServer = strings.TrimSpace(apiServer)
	authToken = strings.TrimSpace(authToken)
	agentID = strings.TrimSpace(agentID)

	if apiScheme == "" || apiServer == "" {
		return fmt.Errorf("apiScheme/apiServer ausente")
	}
	if authToken == "" || agentID == "" {
		return fmt.Errorf("authToken/agentId ausentes")
	}

	target := apiScheme + "://" + apiServer + "/api/v1/agent-auth/me/configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("falha ao criar requisicao: %w", err)
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, authToken, agentID); err != nil {
		return err
	}

	resp, err := tlsutil.NewHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return fmt.Errorf("falha ao conectar na API %s: %w", target, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		preview := strings.TrimSpace(string(body))
		return fmt.Errorf("API HTTP %s: %s", resp.Status, preview)
	}

	return nil
}

// syncVaultAfterBootstrap renova o registro do cofre depois de credenciais
// válidas no config OU recém-registradas. Sem isto, uma ROTAÇÃO DE TOKEN (novo
// token emitido e o anterior revogado pelo servidor) deixava o cofre com o token
// morto: em máquina formatada a recuperação falharia com 401 para sempre, porque
// ApplyTpmRecoveryRemote(true) não roda de novo quando a política já está true.
//
// No-op quando a política efetiva não é true e quando o registro é idêntico
// (o Save do cofre compara o registro desselado). Nunca propaga erro: o cofre é
// acessório e não pode quebrar o bootstrap.
func (s *Service) syncVaultAfterBootstrap() {
	if err := s.SyncVaultFromCurrentConfig(); err != nil {
		s.logf("[tpm-vault] falha ao renovar cofre apos bootstrap: " + err.Error())
	}
}

// BootstrapAgentCredentialsFromInstallerConfig registers the agent when needed and persists token+agentId.
func (s *Service) BootstrapAgentCredentialsFromInstallerConfig(ctx context.Context) {
	// Serializa convite, bootstrap legado e zero-touch no mesmo processo. Sem
	// isso, o loop zero-touch poderia comecar durante o POST do convite e criar
	// outro agente antes de o lock persistente existir.
	releaseRegistrationGate := enrollment.AcquireRegistrationGate()
	defer releaseRegistrationGate()

	// Convite pendente (instalador /ENROLL=, arquivo .dagent ou deep link):
	// tem prioridade sobre o bootstrap legado; se existir, o fluxo de deploy
	// token não roda nesta inicialização.
	if s.tryPendingEnrollmentInvite(ctx) {
		return
	}

	inst, path, err := s.loadInstallerConfig()
	if err != nil {
		s.logf("[installer-bootstrap] sem bootstrap de instalador: " + err.Error())
		// Sem arquivo ainda é possível subir pelo cofre TPM (máquina formatada).
		// Falha do cofre apenas loga e o fluxo atual segue.
		s.tryBootstrapFromTPMVault(ctx, InstallerConfig{}, "")
		return
	}
	s.applyAllowInsecureTLS(installerConfigAllowInsecureTLS(inst))

	scheme := inst.APIScheme()
	server := inst.ApiServer
	if server == "" {
		// Fallback: deriva de serverUrl legado (instalador NSIS).
		parsedScheme, parsedServer, err := parseInstallerServerURL(inst.ServerURL)
		if err != nil {
			s.logf("[installer-bootstrap] serverUrl invalida no config do instalador: " + err.Error())
			s.tryBootstrapFromTPMVault(ctx, inst, path)
			return
		}
		scheme = parsedScheme
		server = parsedServer
		inst.ApiServer = parsedServer
		if parsedScheme == "http" {
			v := true
			inst.ApiInsecure = &v
		}
	}

	// Vínculo persistente: checado ANTES de qualquer rede. Erro de leitura é
	// fail-closed (trata como vinculado).
	locked, lockErr := s.enrollmentLocked()
	if lockErr != nil {
		s.logf("[installer-bootstrap] falha ao verificar vinculo persistente (registro bloqueado): " + lockErr.Error())
		locked = true
	}

	if strings.TrimSpace(inst.AuthToken) != "" && strings.TrimSpace(inst.AgentID) != "" {
		// Instalação já vinculada (inclusive upgrade de versão anterior ao lock):
		// grava o lock persistente para que novos registros fiquem bloqueados.
		if !locked {
			if err := s.writeEnrollmentLock(enrollment.LockRecord{
				AgentID:   inst.AgentID,
				ServerURL: scheme + "://" + server,
				Source:    "legacy",
			}); err != nil {
				s.logf("[installer-bootstrap] aviso: falha ao gravar lock persistente: " + err.Error())
			} else {
				locked = true
			}
		}

		s.ApplyRuntimeConnectionConfig(scheme, server, inst.AuthToken, inst.AgentID, inst.NatsServer, inst.NatsWsServer)
		s.logf("[installer-bootstrap] credenciais presentes no config de producao (" + path + ")")
		if s.agentConn != nil {
			s.agentConn.Reload()
		}

		testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.testAgentAPIConnectivity(testCtx, scheme, server, inst.AuthToken, inst.AgentID)
		cancel()
		if err == nil {
			if strings.TrimSpace(inst.APIKey) != "" {
				inst.APIKey = ""
				writePath, err := persistInstallerConfig(path, inst)
				if err != nil {
					s.logf("[installer-bootstrap] falha ao limpar deploy token: " + err.Error())
				} else {
					if writePath != path {
						if err := scrubInstallerConfigSource(path, inst); err != nil {
							s.logf("[installer-bootstrap] aviso: falha ao limpar deploy token no config de origem: " + err.Error())
						}
					}
					if overridePath := findInstallerOverridePath(); overridePath != "" && overridePath != path {
						if err := scrubInstallerConfigSource(overridePath, inst); err != nil {
							s.logf("[installer-bootstrap] aviso: falha ao limpar deploy token no override: " + err.Error())
						}
					}
				}
			}
			s.logf("[installer-bootstrap] credenciais validas; deploy token removido")
			// Renova o cofre se token/URL/scheme mudaram desde o último bootstrap
			// (ex.: rotação de token no servidor).
			s.syncVaultAfterBootstrap()
			return
		}
		// FALHA DE AUTH: o fallback automático de re-registro foi REMOVIDO.
		// Credenciais inválidas NÃO podem virar um novo registro (evita duplicar
		// agente e consumir deploy token).
		s.logf("[installer-bootstrap] credenciais invalidas (re-registro automatico desativado): " + err.Error())
		// Recuperação token-only do TPM não é um novo registro: pode renovar
		// credenciais já vinculadas (rotação/format como antes).
		if s.tryBootstrapFromTPMVault(ctx, inst, path) {
			return
		}
		return
	}

	// Sem authToken+agentId utilizáveis no config: tenta o cofre TPM ANTES de
	// desistir (recuperação token-only). Só quando o cofre devolve um registro
	// válido confirmado pelo /me; falha não apaga nada e o fluxo atual segue.
	if s.tryBootstrapFromTPMVault(ctx, inst, path) {
		return
	}

	if locked {
		s.logf("[installer-bootstrap] vinculo persistente presente; novo registro bloqueado")
		return
	}

	if strings.TrimSpace(inst.APIKey) == "" {
		s.logf("[installer-bootstrap] deploy token ausente; não foi possível registrar agente")
		return
	}

	s.logf("[installer-bootstrap] registrando agente em " + scheme + "://" + server + "/api/v1/agent-register")

	const maxRetries = 3
	var (
		token, agentID, clientID, siteID, resolvedScheme string
		registerErr                                      error
	)
	for attempt := 1; attempt <= maxRetries; attempt++ {
		token, agentID, clientID, siteID, resolvedScheme, registerErr = s.registerAgentFromDeployToken(ctx, scheme, server, inst.APIKey, false)
		if registerErr == nil {
			break
		}
		if attempt < maxRetries {
			backoff := time.Duration(1<<uint(attempt)) * time.Second // 2s, 4s, 8s
			s.logf(fmt.Sprintf("[installer-bootstrap] tentativa %d/%d falhou: %v — retry em %v", attempt, maxRetries, registerErr, backoff))
			select {
			case <-ctx.Done():
				s.logf("[installer-bootstrap] contexto cancelado durante retry")
				return
			case <-time.After(backoff):
			}
		}
	}
	if registerErr != nil {
		s.logf(fmt.Sprintf("[installer-bootstrap] falha ao obter credenciais apos %d tentativas: %v", maxRetries, registerErr))
		return
	}

	inst.ApiScheme = resolvedScheme
	inst.ApiServer = server
	inst.AuthToken = token
	inst.AgentID = agentID
	inst.APIKey = ""
	if resolvedScheme == "http" {
		v := true
		inst.ApiInsecure = &v
	}
	if strings.TrimSpace(clientID) != "" {
		inst.ClientID = strings.TrimSpace(clientID)
	}
	if strings.TrimSpace(siteID) != "" {
		inst.SiteID = strings.TrimSpace(siteID)
	}
	writePath, err := persistInstallerConfig(path, inst)
	if err != nil {
		s.logf("[installer-bootstrap] falha ao persistir config de producao: " + err.Error())
		return
	}
	if writePath != path {
		if err := scrubInstallerConfigSource(path, inst); err != nil {
			s.logf("[installer-bootstrap] aviso: falha ao limpar deploy token no config de origem: " + err.Error())
		}
	}
	if overridePath := findInstallerOverridePath(); overridePath != "" && overridePath != path {
		if err := scrubInstallerConfigSource(overridePath, inst); err != nil {
			s.logf("[installer-bootstrap] aviso: falha ao limpar deploy token no override: " + err.Error())
		}
	}

	// Lock persistente DEPOIS do config durável (o fallback de re-registro em
	// falha de auth não existe mais; o lock fecha a porta para novos registros).
	if err := s.writeEnrollmentLock(enrollment.LockRecord{
		AgentID:   agentID,
		ServerURL: resolvedScheme + "://" + server,
		Source:    "installer",
	}); err != nil {
		s.logf("[installer-bootstrap] falha ao gravar lock persistente: " + err.Error())
	}

	s.ApplyRuntimeConnectionConfig(inst.APIScheme(), inst.ApiServer, inst.AuthToken, inst.AgentID, inst.NatsServer, inst.NatsWsServer)

	s.logf("[installer-bootstrap] credenciais aplicadas com sucesso (leitura: " + path + ", persistencia: " + writePath + ", agentId=" + agentID + ", clientId=" + clientID + ", siteId=" + siteID + ")")
	if s.agentConn != nil {
		s.agentConn.Reload()
	}
	// Registro novo token (o anterior foi revogado): o cofre precisa refletir isso.
	s.syncVaultAfterBootstrap()
}

// GetAgentStatus returns the current agent connectivity status.
func (s *Service) GetAgentStatus() AgentStatus {
	if s.agentConn == nil {
		return AgentStatus{}
	}
	src := s.agentConn.GetStatus()
	return AgentStatus{
		Connected: src.Connected,
		AgentID:   src.AgentID,
		Server:    src.Server,
		LastEvent: src.LastEvent,
		Transport: src.Transport,
	}
}

// SetConfig validates, stores and persists the debug connection settings.
func (s *Service) SetConfig(cfg Config) error {
	cfg.ApiScheme = strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
	cfg.ApiServer = strings.TrimSpace(cfg.ApiServer)
	cfg.NatsServer = strings.TrimSpace(cfg.NatsServer)
	cfg.NatsWsServer = strings.TrimSpace(cfg.NatsWsServer)
	if cfg.NatsServer == "" {
		cfg.NatsServer = deriveNativeNATSServerFromAPI(cfg.ApiServer)
	}
	cfg.AgentID = strings.TrimSpace(cfg.AgentID)
	cfg.AuthToken = strings.TrimSpace(cfg.AuthToken)
	normalizeSecurityConfig(&cfg)

	cfg.normalizeApiScheme()

	// Sincroniza ApiInsecure com ApiScheme (mantém compatibilidade com debug UI que ainda usa ApiScheme).
	cfg.ApiInsecure = (cfg.ApiScheme == "http")

	if cfg.ApiServer != "" {
		if cfg.ApiScheme != "http" && cfg.ApiScheme != "https" {
			return fmt.Errorf("apiScheme invalido: use 'http' ou 'https'")
		}
	}

	if cfg.NatsServer != "" || cfg.NatsWsServer != "" {
		if !guidPattern.MatchString(cfg.AgentID) {
			return fmt.Errorf("agentId inválido para NATS: informe um GUID válido")
		}
	}

	if cfg.ApiServer == "" && cfg.NatsServer == "" && cfg.NatsWsServer == "" {
		return fmt.Errorf("configure pelo menos um servidor (API ou NATS)")
	}

	if cfg.NatsServer != "" {
		cfg.Scheme = "nats"
		cfg.Server = cfg.NatsServer
	} else if cfg.NatsWsServer != "" {
		cfg.Scheme = "nats"
		cfg.Server = cfg.NatsWsServer
	} else if cfg.ApiServer != "" {
		cfg.Scheme = cfg.APIScheme()
		cfg.Server = cfg.ApiServer
	}

	s.logf(fmt.Sprintf("[debug] atualizando configuracao: api=%s://%s nats=%s natsWs=%s agentId=%s",
		cfg.APIScheme(), cfg.ApiServer, cfg.NatsServer, cfg.NatsWsServer, cfg.AgentID))

	// applyMu: publicar em memória + persistir é UMA transição de estado. O
	// watcher de alteração externa toma o mesmo lock para ler+adotar o arquivo,
	// então ele nunca publica em memória um conteúdo lido antes desta gravação.
	s.applyMu.Lock()
	s.mu.Lock()
	s.config = cfg
	s.mu.Unlock()
	tlsutil.SetConfigAllowInsecureTLS(cfg.AllowInsecureTLS)

	if s.agentInfo != nil {
		s.agentInfo.Invalidate()
	}

	if s.db != nil {
		// agent_info_stale guarda a identidade durável usada no offline; se a
		// conexão mudou (servidor/agentId), ela também precisa ser descartada.
		for _, key := range []string{"agent_info", "agent_info_stale"} {
			if err := s.db.CacheDelete(key); err != nil {
				log.Printf("[debug] aviso: falha ao limpar cache SQLite (%s): %v", key, err)
			}
		}
	}

	persistErr := s.PersistConfig(cfg)
	s.applyMu.Unlock()
	if persistErr != nil {
		s.logf("[debug] falha ao persistir configuracao: " + persistErr.Error())
		return persistErr
	}
	if s.agentConn != nil {
		s.logf("[debug] solicitando reload da conexão do agente")
		s.agentConn.Reload()
	}
	s.logf("[debug] configuração aplicada com sucesso")
	s.notifyConfigChanged(cfg)
	return nil
}

// AdoptExternalConfig adota uma config recebida de outro processo (ex.: o
// core do serviço, via evento IPC "debug:config_updated" na UI companion).
// Atualiza SOMENTE a memória — o processo emissor já persistiu o arquivo — e
// NÃO dispara OnConfigChanged (evita loop de broadcast). Nil-safe.
func (s *Service) AdoptExternalConfig(cfg Config) {
	if s == nil {
		return
	}
	cfg.ApiScheme = strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
	cfg.ApiServer = strings.TrimSpace(cfg.ApiServer)
	cfg.NatsServer = strings.TrimSpace(cfg.NatsServer)
	cfg.NatsWsServer = strings.TrimSpace(cfg.NatsWsServer)
	cfg.AgentID = strings.TrimSpace(cfg.AgentID)
	cfg.AuthToken = strings.TrimSpace(cfg.AuthToken)
	normalizeSecurityConfig(&cfg)
	cfg.normalizeApiScheme()

	s.applyMu.Lock()
	s.mu.Lock()
	s.config = cfg
	s.mu.Unlock()
	s.applyMu.Unlock()
	tlsutil.SetConfigAllowInsecureTLS(cfg.AllowInsecureTLS)
	s.logf("[debug] config adotada de processo externo (memória, sem persistir)")
}

func newHTTPClientWithInsecureTLS(timeout time.Duration, allowInsecureTLS bool) *http.Client {
	var base *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		base = dt.Clone()
	} else {
		base = &http.Transport{}
	}
	base.TLSClientConfig = &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: allowInsecureTLS,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: base,
	}
}

// TestConnection tests connectivity to configured servers and returns diagnostic info.
func (s *Service) TestConnection(cfg Config) (string, error) {
	cfg.ApiScheme = strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
	cfg.ApiServer = strings.TrimSpace(cfg.ApiServer)
	cfg.NatsServer = strings.TrimSpace(cfg.NatsServer)
	cfg.NatsWsServer = strings.TrimSpace(cfg.NatsWsServer)
	if cfg.NatsServer == "" {
		cfg.NatsServer = deriveNativeNATSServerFromAPI(cfg.ApiServer)
	}
	cfg.AgentID = strings.TrimSpace(cfg.AgentID)
	cfg.AuthToken = strings.TrimSpace(cfg.AuthToken)

	var results []string

	if cfg.ApiServer != "" {
		scheme := cfg.APIScheme()
		s.logf(fmt.Sprintf("[debug-test] testando API: %s://%s", scheme, cfg.ApiServer))
		if cfg.AuthToken == "" || cfg.AgentID == "" {
			return "", fmt.Errorf("authToken/agentId obrigatorios para testar endpoint /api/v1/agent-auth")
		}
		target := scheme + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/configuration"
		client := newHTTPClientWithInsecureTLS(10*time.Second, cfg.AllowInsecureTLS)
		defer client.CloseIdleConnections()
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			return "", fmt.Errorf("URL invalida para API: %w", err)
		}
		if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.AuthToken, cfg.AgentID); err != nil {
			return "", err
		}

		resp, err := client.Do(req)
		if err != nil {
			wrapped := fmt.Errorf("falha ao conectar na API %s: %w", target, err)
			s.logf("[debug-test] " + wrapped.Error())
			return "", wrapped
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			wrapped := fmt.Errorf("erro ao ler resposta da API (%s): %w", resp.Status, err)
			s.logf("[debug-test] " + wrapped.Error())
			return "", wrapped
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			wrapped := fmt.Errorf("API HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
			s.logf("[debug-test] " + wrapped.Error())
			return "", wrapped
		}

		var pretty interface{}
		if json.Unmarshal(body, &pretty) == nil {
			if formatted, err := json.MarshalIndent(pretty, "", "  "); err == nil {
				results = append(results, "=== Servidor API ===\n"+string(formatted))
			} else {
				results = append(results, "=== Servidor API ===\n"+string(body))
			}
		} else {
			results = append(results, "=== Servidor API ===\n"+string(body))
		}
		s.logf("[debug-test] teste API concluído com sucesso")
	}

	if cfg.NatsServer != "" || cfg.NatsWsServer != "" {
		if !guidPattern.MatchString(cfg.AgentID) {
			err := fmt.Errorf("agentId invalido para NATS: informe um GUID valido")
			s.logf("[debug-test] " + err.Error())
			return "", err
		}

		if cfg.NatsServer != "" {
			s.logf(fmt.Sprintf("[debug-test] testando NATS: %s", cfg.NatsServer))
			out, err := agentconn.FetchNATSInfo(cfg.NatsServer, 10*time.Second, cfg.AuthToken)
			if err != nil {
				wrapped := fmt.Errorf("falha ao conectar no NATS %s: %w", cfg.NatsServer, err)
				s.logf("[debug-test] " + wrapped.Error())
				return "", wrapped
			}
			results = append(results, "=== Servidor NATS ===\n"+out)
			s.logf("[debug-test] teste NATS concluido com sucesso")
		}

		if cfg.NatsWsServer != "" {
			s.logf(fmt.Sprintf("[debug-test] testando NATS WS: %s", cfg.NatsWsServer))
			out, err := agentconn.FetchNATSInfo(cfg.NatsWsServer, 10*time.Second, cfg.AuthToken)
			if err != nil {
				wrapped := fmt.Errorf("falha ao conectar no NATS WS %s: %w", cfg.NatsWsServer, err)
				s.logf("[debug-test] " + wrapped.Error())
				return "", wrapped
			}
			results = append(results, "=== Servidor NATS WS ===\n"+out)
			s.logf("[debug-test] teste NATS WS concluido com sucesso")
		}
	}

	if len(results) == 0 {
		return "", fmt.Errorf("nenhum servidor configurado para testar")
	}

	return strings.Join(results, "\n\n"), nil
}

// GetRealtimeStatus queries /api/v1/agent-auth/me/realtime/status from the configured HTTP server.
func (s *Service) GetRealtimeStatus() (RealtimeStatus, error) {
	cfg := s.GetConfig()
	cfg.ApiScheme = strings.TrimSpace(strings.ToLower(cfg.ApiScheme))
	cfg.ApiServer = strings.TrimSpace(cfg.ApiServer)
	if cfg.ApiServer == "" {
		return RealtimeStatus{}, fmt.Errorf("servidor API nao configurado")
	}
	scheme := cfg.APIScheme()
	if scheme != "http" && scheme != "https" {
		return RealtimeStatus{}, fmt.Errorf("apiScheme invalido: use http ou https")
	}

	target := scheme + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/realtime/status"
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return RealtimeStatus{}, fmt.Errorf("URL invalida: %w", err)
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.AuthToken, cfg.AgentID); err != nil {
		return RealtimeStatus{}, err
	}

	resp, err := tlsutil.NewHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return RealtimeStatus{}, fmt.Errorf("falha ao conectar em %s: %w", target, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return RealtimeStatus{}, fmt.Errorf("erro ao ler resposta (%s): %w", resp.Status, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RealtimeStatus{}, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var out RealtimeStatus
	if err := json.Unmarshal(body, &out); err != nil {
		return RealtimeStatus{}, fmt.Errorf("resposta invalida de /api/v1/agent-auth/me/realtime/status: %w", err)
	}
	return out, nil
}

func isValidDebugScheme(s string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	return s == "http" || s == "https" || s == "nats"
}

func deriveNativeNATSServerFromAPI(apiServer string) string {
	server := strings.TrimSpace(apiServer)
	if server == "" {
		return ""
	}

	if strings.Contains(server, "://") {
		if parsed, err := url.Parse(server); err == nil && strings.TrimSpace(parsed.Host) != "" {
			server = strings.TrimSpace(parsed.Host)
		}
	}

	if host, _, err := net.SplitHostPort(server); err == nil {
		server = host
	}

	server = strings.TrimSpace(strings.Trim(server, "[]"))
	if server == "" {
		return ""
	}

	return "nats://" + net.JoinHostPort(server, "4222")
}

func normalizeSecurityConfig(cfg *Config) {
	if cfg == nil {
		return
	}
	cfg.NatsServerHost = strings.TrimSpace(cfg.NatsServerHost)
	cfg.ApiTlsCertHash = strings.ToUpper(strings.TrimSpace(cfg.ApiTlsCertHash))
	cfg.NatsTlsCertHash = strings.ToUpper(strings.TrimSpace(cfg.NatsTlsCertHash))
	if !cfg.HandshakeEnabled {
		// Mantemos handshake seguro ativo por padrao para evitar downgrade silencioso.
		cfg.HandshakeEnabled = true
	}
	if cfg.AutomationP2PWingetInstallEnabled == nil {
		// Instalação de winget via P2P habilitada por padrão; pode ser desligada
		// explicitamente ou sobrescrita pela configuração remota da API.
		enabled := true
		cfg.AutomationP2PWingetInstallEnabled = &enabled
	}
}

func debugConfigPathCandidates() []string {
	paths := make([]string, 0, 4)

	if runtime.GOOS == "windows" {
		// 1o: C:\ProgramData\Discovery (compartilhado entre usuarios)
		programData := strings.TrimSpace(osGetenv("ProgramData"))
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return []string{filepath.Join(programData, "Discovery", debugConfigFile)}
	}

	if exe, err := osExecutable(); err == nil && strings.TrimSpace(exe) != "" {
		paths = append(paths, filepath.Join(filepath.Dir(exe), debugConfigFile))
	}

	if home, err := osUserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		paths = append(paths, filepath.Join(home, ".discovery", debugConfigFile))
	}

	paths = append(paths, filepath.Join(".", debugConfigFile))
	return lo.Uniq(paths)
}

// os wrappers to simplify tests.
var (
	osReadFile    = os.ReadFile
	osMkdirAll    = os.MkdirAll
	osExecutable  = os.Executable
	osUserHomeDir = os.UserHomeDir
	osGetenv      = os.Getenv

	osCreateTemp = os.CreateTemp
	osRename     = os.Rename
	osRemove     = os.Remove

	// atomicWriteFile é o writer atômico injetável (testes simulam falha de
	// escrita/rename sem tocar no arquivo original).
	atomicWriteFile = writeFileAtomic

	protectSecretFn   = platform.ProtectSecret
	unprotectSecretFn = platform.UnprotectSecret
	canUseDPAPI       = func() bool { return runtime.GOOS == "windows" }
)
