package p2pmeta

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

const (
	ModeLibp2pOnly = "libp2p_only"
)

type BootstrapConfig struct {
	BootstrapPeers        []string `json:"bootstrapPeers,omitempty"`
	PreferLAN             bool     `json:"preferLan"`
	CloudBootstrapEnabled bool     `json:"cloudBootstrapEnabled,omitempty"`
	EnableHolePunching    bool     `json:"enableHolePunching,omitempty"`
	StaticRelays          []string `json:"staticRelays,omitempty"`
}

type Config struct {
	Enabled                  bool   `json:"enabled"`
	DiscoveryMode            string `json:"discoveryMode"`
	P2PMode                  string `json:"p2pMode,omitempty"`
	TempTTLHours             int    `json:"tempTtlHours"`
	SeedPercent              int    `json:"seedPercent"`
	MinSeeds                 int    `json:"minSeeds"`
	HTTPListenPortRangeStart int    `json:"httpListenPortRangeStart"`
	HTTPListenPortRangeEnd   int    `json:"httpListenPortRangeEnd"`
	AuthTokenRotationMinutes int    `json:"authTokenRotationMinutes"`
	SharedSecret             string `json:"sharedSecret,omitempty"`
	ChunkSizeBytes           int64  `json:"chunkSizeBytes,omitempty"`
	MaxBandwidthBytesPerSec  int64  `json:"maxBandwidthBytesPerSec,omitempty"`
	// TCPOnly restringe o transporte libp2p ao TCP (desativa QUIC). Default
	// true: QUIC/UDP no Windows apresentou quedas de conexão durante
	// transferências paralelas ("Application error 0x0"). Ponteiro para
	// distinguir "ausente no JSON" (configs antigos → default true) de
	// "explicitamente false" (QUIC reativado). Reativável com false.
	TCPOnly *bool `json:"tcpOnly,omitempty"`
	// MaxParallelChunks sobrescreve o teto de chunks paralelos por download
	// (0 = usa o valor adaptativo padrão, teto 8).
	MaxParallelChunks int             `json:"maxParallelChunks,omitempty"`
	BootstrapConfig   BootstrapConfig `json:"bootstrapConfig,omitempty"`
	// ArtifactServeMode controla se os streams libp2p servidos por este agente
	// (artifact/get, artifact/manifest e discovery/peers) exigem token de
	// acesso emitido por /artifact/access/1.0.0:
	//   "require" (default): token obrigatório e validado.
	//   "legacy":            aceita peers sem token (agentes antigos).
	// Pode ser forçado pela variável DISCOVERY_P2P_ARTIFACT_SERVE_MODE.
	ArtifactServeMode string `json:"artifactServeMode,omitempty"`
	// MDNSEnabled controla o anúncio/descoberta mDNS (UDP 5353). Nil = habilitado
	// por padrão (mantendo compatibilidade com configs antigos), salvo quando o
	// perfil de rede Windows ativo for exclusivamente Público.
	MDNSEnabled *bool `json:"mdnsEnabled,omitempty"`
	// MtlsMode controla a verificação do certificado mTLS dos PEERS no handshake
	// libp2p e nos gates de artefato (mTLS é ENTRE AGENTES, não no HTTP da API):
	//   "off":     não verifica nem exige certificado.
	//   "compat" (default): tenta verificar; peer sem certificado é ACEITO, mas
	//              NÃO é marcado como verificado. É o modo de rollout — a frota
	//              ainda está recebendo certificados pelo enrollment.
	//   "enforce": exige certificado válido da CA interna; rejeita o peer sem ele.
	// Pode ser forçado pela variável DISCOVERY_P2P_MTLS_MODE.
	MtlsMode string `json:"mtlsMode,omitempty"`
}

// MDNSEnabledEffective retorna true quando o mDNS está habilitado por política.
func (c Config) MDNSEnabledEffective() bool {
	return c.MDNSEnabled == nil || *c.MDNSEnabled
}

// ArtifactServeModes lista os valores aceitos em ArtifactServeMode.
const (
	ArtifactServeModeRequire = "require"
	ArtifactServeModeLegacy  = "legacy"
)

// MtlsModes lista os valores aceitos em MtlsMode.
const (
	MtlsModeOff     = "off"
	MtlsModeCompat  = "compat"
	MtlsModeEnforce = "enforce"
)

// MtlsModeEffective normaliza MtlsMode. Valor ausente/desconhecido cai em
// "compat": ligar "enforce" sem que a frota tenha certificado isola o próprio
// agente da malha (peers legados são recusados) — ver incidente de rollout
// 27/11/2026, quando o mTLS passou a ser exigido sem cobertura da frota.
func (c Config) MtlsModeEffective() string {
	switch strings.ToLower(strings.TrimSpace(c.MtlsMode)) {
	case MtlsModeOff:
		return MtlsModeOff
	case MtlsModeEnforce:
		return MtlsModeEnforce
	default:
		return MtlsModeCompat
	}
}

// MtlsEnforced indica se peer sem certificado válido deve ser REJEITADO.
func (c Config) MtlsEnforced() bool {
	return c.MtlsModeEffective() == MtlsModeEnforce
}

// TCPOnlyEnabled retorna true quando o transporte deve ser restrito ao TCP.
// Default true quando o campo está ausente (nil) — configs antigos sem o
// campo ganham o comportamento seguro automaticamente.
func (c Config) TCPOnlyEnabled() bool {
	return c.TCPOnly == nil || *c.TCPOnly
}

type SeedPlan struct {
	TotalAgents       int `json:"totalAgents"`
	ConfiguredPercent int `json:"configuredPercent"`
	MinSeeds          int `json:"minSeeds"`
	SelectedSeeds     int `json:"selectedSeeds"`
}

// UnmarshalJSON accepts both the documented camelCase payload and the
// PascalCase payload currently returned by the server.
func (p *SeedPlan) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	var result SeedPlan
	if err := decodeP2PJSONField(raw, &result.TotalAgents, "totalAgents", "TotalAgents"); err != nil {
		return err
	}
	if err := decodeP2PJSONField(raw, &result.ConfiguredPercent, "configuredPercent", "ConfiguredPercent"); err != nil {
		return err
	}
	if err := decodeP2PJSONField(raw, &result.MinSeeds, "minSeeds", "MinSeeds"); err != nil {
		return err
	}
	if err := decodeP2PJSONField(raw, &result.SelectedSeeds, "selectedSeeds", "SelectedSeeds"); err != nil {
		return err
	}

	*p = result
	return nil
}

type SeedPlanRecommendation struct {
	SiteID         string   `json:"siteId,omitempty"`
	GeneratedAtUTC string   `json:"generatedAtUtc,omitempty"`
	Plan           SeedPlan `json:"plan"`
}

// UnmarshalJSON accepts both camelCase and PascalCase field names for the
// seed-plan recommendation envelope.
func (r *SeedPlanRecommendation) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	var result SeedPlanRecommendation
	if err := decodeP2PJSONField(raw, &result.SiteID, "siteId", "siteID", "SiteId", "SiteID"); err != nil {
		return err
	}
	if err := decodeP2PJSONField(raw, &result.GeneratedAtUTC, "generatedAtUtc", "generatedAtUTC", "GeneratedAtUtc", "GeneratedAtUTC"); err != nil {
		return err
	}
	if err := decodeP2PJSONField(raw, &result.Plan, "plan", "Plan"); err != nil {
		return err
	}

	*r = result
	return nil
}

type DebugStatus struct {
	Active               bool     `json:"active"`
	DiscoveryMode        string   `json:"discoveryMode"`
	KnownPeers           int      `json:"knownPeers"`
	ListenAddress        string   `json:"listenAddress"`
	TempDir              string   `json:"tempDir"`
	TempTTLHours         int      `json:"tempTtlHours"`
	LastCleanupUTC       string   `json:"lastCleanupUtc"`
	LastDiscoveryTickUTC string   `json:"lastDiscoveryTickUtc"`
	LastError            string   `json:"lastError"`
	CurrentSeedPlan      SeedPlan `json:"currentSeedPlan"`
	Metrics              Metrics  `json:"metrics"`
	MtlsMode             string   `json:"mtlsMode,omitempty"`
	MtlsVerifiedPeers    int      `json:"mtlsVerifiedPeers,omitempty"`
}

type PeerView struct {
	AgentID      string `json:"agentId"`
	ClientID     string `json:"clientId,omitempty"`
	Host         string `json:"host"`
	Address      string `json:"address"`
	Port         int    `json:"port"`
	LibP2PPeerID string `json:"libp2pPeerId,omitempty"`
	LibP2PPort   int    `json:"libp2pPort,omitempty"`
	Source       string `json:"source"`
	LastSeenUTC  string `json:"lastSeenUtc"`
	KnownPeers   int    `json:"knownPeers"`
	ConnectedVia string `json:"connectedVia"`
}

type ArtifactView struct {
	ArtifactID       string `json:"artifactId"`
	ArtifactName     string `json:"artifactName"`
	Version          string `json:"version,omitempty"`
	SizeBytes        int64  `json:"sizeBytes"`
	ModifiedAtUTC    string `json:"modifiedAtUtc"`
	ChecksumSHA256   string `json:"checksumSha256"`
	Available        bool   `json:"available"`
	LastHeartbeatUTC string `json:"lastHeartbeatUtc"`
}

type PeerArtifactIndexView struct {
	PeerAgentID    string         `json:"peerAgentId"`
	PeerHost       string         `json:"peerHost,omitempty"`
	LastUpdatedUTC string         `json:"lastUpdatedUtc"`
	Source         string         `json:"source"`
	Artifacts      []ArtifactView `json:"artifacts"`
}

type ArtifactAvailabilityView struct {
	ArtifactID   string   `json:"artifactId"`
	ArtifactName string   `json:"artifactName"`
	Found        bool     `json:"found"`
	PeerAgentIDs []string `json:"peerAgentIds"`
	PeerCount    int      `json:"peerCount"`
}

type ArtifactAccess struct {
	ArtifactID     string `json:"artifactId"`
	ArtifactName   string `json:"artifactName"`
	URL            string `json:"url"`
	ChecksumSHA256 string `json:"checksumSha256"`
	SizeBytes      int64  `json:"sizeBytes"`
	ExpiresAtUTC   string `json:"expiresAtUtc"`
}

type Metrics struct {
	PublishedArtifacts    int   `json:"publishedArtifacts"`
	ReplicationsStarted   int   `json:"replicationsStarted"`
	ReplicationsSucceeded int   `json:"replicationsSucceeded"`
	ReplicationsFailed    int   `json:"replicationsFailed"`
	BytesServed           int64 `json:"bytesServed"`
	BytesDownloaded       int64 `json:"bytesDownloaded"`
	QueuedReplications    int   `json:"queuedReplications"`
	ActiveReplications    int   `json:"activeReplications"`
	AutoDistributionRuns  int   `json:"autoDistributionRuns"`
	CatalogRefreshRuns    int   `json:"catalogRefreshRuns"`
	ChunkedDownloads      int   `json:"chunkedDownloads"`
	ChunksDownloaded      int64 `json:"chunksDownloaded"`
	StaleManifestDetected int   `json:"staleManifestDetected"`
	// PreloadSkippedFinalState conta pré-cargas P2P evitadas porque o pacote já
	// estava em estado final (instalado/sem update pendente) — mede tráfego não
	// transferido. Cumulativo desde o início do processo (como os demais).
	PreloadSkippedFinalState int64 `json:"preloadSkippedFinalState"`
}

// HostLoad descreve capacidade e carga atual do host para eleição de fetcher e paralelismo dinâmico.
type HostLoad struct {
	CPUCores        int     `json:"cpuCores"`
	RamGB           float64 `json:"ramGb"`
	CPUPercent      float64 `json:"cpuPercent"`
	MemoryPercent   float64 `json:"memoryPercent"`
	DiskBusyPercent float64 `json:"diskBusyPercent"`
}

// ArtifactPresenceItem descreve um artifact em cache no agent para telemetria.
type ArtifactPresenceItem struct {
	ArtifactID   string `json:"artifactId"`
	ArtifactName string `json:"artifactName"`
	Sha256       string `json:"sha256"`
	SizeBytes    int64  `json:"sizeBytes"`
	CachedAtUtc  string `json:"cachedAtUtc,omitempty"`
}

type TelemetryPayload struct {
	AgentID           string                 `json:"agentId,omitempty"`
	SiteID            string                 `json:"siteId,omitempty"`
	CollectedAtUTC    string                 `json:"collectedAtUtc"`
	Metrics           Metrics                `json:"metrics"`
	CurrentSeedPlan   SeedPlan               `json:"currentSeedPlan"`
	Artifacts         []ArtifactPresenceItem `json:"artifacts,omitempty"`
	HostLoad          *HostLoad              `json:"hostLoad,omitempty"`
	KnownPeers        int                    `json:"knownPeers"`
	ConnectedPeers    int                    `json:"connectedPeers"`
	MtlsMode          string                 `json:"mtlsMode,omitempty"`
	MtlsVerifiedPeers int                    `json:"mtlsVerifiedPeers,omitempty"`
}

type DistributionStatus struct {
	ArtifactID     string   `json:"artifactId"`
	ArtifactName   string   `json:"artifactName,omitempty"`
	PeerCount      int      `json:"peerCount"`
	PeerAgentIDs   []string `json:"peerAgentIds,omitempty"`
	LastUpdatedUTC string   `json:"lastUpdatedUtc,omitempty"`
}

type AuditEvent struct {
	TimestampUTC string `json:"timestampUtc"`
	Action       string `json:"action"`
	ArtifactName string `json:"artifactName,omitempty"`
	PeerAgentID  string `json:"peerAgentId,omitempty"`
	Source       string `json:"source,omitempty"`
	Success      bool   `json:"success"`
	Message      string `json:"message"`
}

type OnboardingRequest struct {
	ServerURL    string `json:"serverUrl"`
	DeployKey    string `json:"deployKey"`
	ExpiresAtUTC string `json:"expiresAtUtc"`
	SourceAgent  string `json:"sourceAgent"`
	Nonce        string `json:"nonce"`
	Signature    string `json:"signature"`
}

type OnboardingResult struct {
	AgentID    string `json:"agentId"`
	Registered bool   `json:"registered"`
	Message    string `json:"message"`
}

type OnboardingAuditEvent struct {
	TimestampUTC  string `json:"timestampUtc"`
	SourceAgentID string `json:"sourceAgentId"`
	TargetAgentID string `json:"targetAgentId,omitempty"`
	ServerURL     string `json:"serverUrl"`
	Success       bool   `json:"success"`
	Message       string `json:"message"`
}

// ProvisioningTokenResponse é o payload retornado pelo servidor em
// POST /api/v1/agent-auth/me/zero-touch/deploy-token.
// O campo Token (prefixo mdz_zt_...) é o valor bruto single-use que o peer
// usa como Bearer token no endpoint de registro — nunca é armazenado no banco,
// apenas o seu hash SHA-256. TokenID é o GUID do registro na tabela
// deploy_tokens, útil para rastreamento/revogação administrativa.
type ProvisioningTokenResponse struct {
	Token     string `json:"token"`
	TokenID   string `json:"tokenId"`
	ExpiresAt string `json:"expiresAt"` // RFC3339
	MaxUses   int    `json:"maxUses"`
}

// AutoProvisioningStats agrega contadores e eventos de auditoria do lado do
// agente que realizou provisionamentos (peer configurado que entregou ofertas).
type AutoProvisioningStats struct {
	Enabled          bool                   `json:"enabled"`
	TotalProvisioned int64                  `json:"totalProvisioned"`
	RecentEvents     []OnboardingAuditEvent `json:"recentEvents"`
}

type CachedSeedPlan struct {
	Plan         SeedPlanRecommendation
	FetchedAtUTC time.Time
}

func decodeP2PJSONField[T any](raw map[string]json.RawMessage, out *T, keys ...string) error {
	for _, key := range keys {
		data, ok := raw[key]
		if !ok {
			continue
		}
		if err := json.Unmarshal(data, out); err != nil {
			return err
		}
		return nil
	}
	return nil
}

func CanonicalArtifactID(artifactID, artifactName, sourceURL string) string {
	if id := strings.TrimSpace(artifactID); id != "" {
		return id
	}
	if rawURL := strings.TrimSpace(strings.ToLower(sourceURL)); rawURL != "" {
		sum := sha256.Sum256([]byte(rawURL))
		return "urlsha256:" + hex.EncodeToString(sum[:])
	}
	name := SanitizeArtifactName(artifactName)
	if name != "" {
		return "name:" + strings.ToLower(name)
	}
	return ""
}

// SanitizeArtifactName sanitiza um nome de artifact para uso seguro em paths.
func SanitizeArtifactName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	replacer := strings.NewReplacer("\\", "-", "/", "-", ":", "-", "*", "-", "?", "-", "\"", "-", "<", "-", ">", "-", "|", "-")
	return strings.TrimSpace(replacer.Replace(trimmed))
}
