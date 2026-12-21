package support

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"discovery/app/core/tlsutil"
	"discovery/app/debug"
	"discovery/app/netutil"
	"discovery/app/supportmeta"
)

var guidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

var idempotencyFallbackSeq atomic.Uint64

// newIdempotencyKey gera uma chave (UUID v4) para deduplicação server-side de
// operações mutáveis (create/comment/close). A chave é enviada no header
// Idempotency-Key e o servidor deduplica reenvios com a mesma chave.
func newIdempotencyKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand indisponível: evita colisão sob concorrência com sequência.
		return fmt.Sprintf("%d-%d", time.Now().UnixNano(), idempotencyFallbackSeq.Add(1))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// doPostWithRetry reenvia a MESMA requisição POST (mesma Idempotency-Key) uma vez
// em falha de rede ou HTTP 5xx. É seguro porque o servidor deduplica pela chave.
func doPostWithRetry(ctx context.Context, client *http.Client, req *http.Request) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}

		attemptReq := req
		if attempt > 0 {
			if req.GetBody == nil {
				return nil, fmt.Errorf("requisição sem body reconstruível para retry")
			}
			fresh, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			attemptReq = req.Clone(ctx)
			attemptReq.Body = fresh
		}

		resp, err := client.Do(attemptReq)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 500 && attempt == 0 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			_ = resp.Body.Close()
			continue
		}
		return resp, nil
	}
	return nil, lastErr
}

// doGetWithRetry repete uma requisição GET uma vez em falha de rede ou HTTP 5xx,
// com backoff de 500ms. O request é reconstruído a cada tentativa.
func doGetWithRetry(ctx context.Context, client *http.Client, buildReq func() (*http.Request, error)) (*http.Response, error) {
	return doGetAttempts(ctx, client, 2, buildReq)
}

// doGetAttempts permite reduzir as tentativas quando já existe fallback local:
// offline, o retry dobra o tempo até o dado em cache aparecer.
func doGetAttempts(ctx context.Context, client *http.Client, attempts int, buildReq func() (*http.Request, error)) (*http.Response, error) {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		req, err := buildReq()
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		// Só descarta a resposta para retry quando ainda existe tentativa
		// seguinte. Com attempts=1 a resposta 5xx precisa chegar ao chamador,
		// senão o status real é perdido (virava "HTTP 500" genérico).
		if resp.StatusCode >= 500 && attempt < attempts-1 {
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			_ = resp.Body.Close()
			continue
		}
		return resp, nil
	}
	return nil, lastErr
}

type AgentInfo = supportmeta.AgentInfo

type APIWorkflowState = supportmeta.APIWorkflowState

type TicketPriority = supportmeta.TicketPriority

type APITicket = supportmeta.APITicket

type TicketComment = supportmeta.TicketComment
type TicketAttachment = supportmeta.TicketAttachment

type CreateTicketInput = supportmeta.CreateTicketInput
type TicketTemplateOption = supportmeta.TicketTemplateOption

type TicketDepartmentField = supportmeta.TicketDepartmentField

type TicketFieldValue = supportmeta.TicketFieldValue

type TicketAnswer = supportmeta.TicketAnswer
type TicketTemplateField = supportmeta.TicketTemplateField
type TicketTemplateQuestion = supportmeta.TicketTemplateQuestion

type TicketOptionDepartment = supportmeta.TicketOptionDepartment

type TicketOptionProfile = supportmeta.TicketOptionProfile

type TicketOptions = supportmeta.TicketOptions

type TicketFormFieldOption = supportmeta.TicketFormFieldOption

type TicketFormField = supportmeta.TicketFormField

type TicketFormSchema = supportmeta.TicketFormSchema

type CloseTicketInput = supportmeta.CloseTicketInput

type KnowledgeArticle = supportmeta.KnowledgeArticle

type KnowledgePage = supportmeta.KnowledgePage

type CallAuth = supportmeta.CallAuth

// AgentInfoCache handles cached agent identity values.
type AgentInfoCache interface {
	Get() (AgentInfo, bool)
	Set(AgentInfo)
	Invalidate()
}

// CacheDB exposes the cache operations needed by support.
type CacheDB interface {
	CacheGetJSON(key string, out any) (bool, error)
	CacheSetJSON(key string, value any, ttl time.Duration) error
	CacheDelete(key string) error
}

// Options wires the support service.
type Options struct {
	Logf             func(string)
	Ctx              func() context.Context
	DB               CacheDB
	AgentInfo        AgentInfoCache
	DebugConfig      func() debug.Config
	FeatureEnabled   func(*bool) bool
	SupportEnabled   func() *bool
	KnowledgeEnabled func() *bool
	// AgentInfoFallback devolve clientId/siteId persistidos localmente (cache de
	// configuração do agente) quando /configuration está inacessível. É a última
	// linha de defesa para a consulta offline em instalações que ainda não têm a
	// identidade durável gravada no cache do suporte.
	AgentInfoFallback func() (AgentInfo, bool)
	// NoteAuthorizationRefusal recebe toda resposta HTTP autenticada do suporte
	// e da base de conhecimento. O App usa isso para detectar o 403 "Agent
	// registration is pending (zero-touch)" e ligar o estado de "aguardando
	// liberação do servidor" — sem esse gancho a aba Suporte/Base de
	// Conhecimento mostrava o erro cru do backend (relato 2026-11-17).
	// Opcional (nil-safe).
	NoteAuthorizationRefusal func(resp *http.Response, body []byte)
}

// Service handles support and knowledge base APIs.
type Service struct {
	logf             func(string)
	ctx              func() context.Context
	db               CacheDB
	agentInfo        AgentInfoCache
	debugConfig      func() debug.Config
	featureEnabled   func(*bool) bool
	supportEnabled   func() *bool
	knowledgeEnabled func() *bool

	agentInfoFallback func() (AgentInfo, bool)

	// noteAuthorizationRefusal repassa as respostas HTTP ao App (ver Options).
	noteAuthorizationRefusal func(resp *http.Response, body []byte)

	knowledgeMu          sync.Mutex
	lastKnowledgeRefresh time.Time
	knowledgeRefreshing  bool

	// prefetch da árvore de sub-páginas da base de conhecimento (best-effort).
	pagesPrefetchMu  sync.Mutex
	pagesPrefetching bool
	pagesPrefetched  map[string]string
	// pagesPrefetchFails conta falhas por artigo (fila justa) e
	// pagesPrefetchHTTP é o client reusado pelo prefetch.
	pagesPrefetchFails map[string]int
	pagesPrefetchHTTP  *http.Client

	// prefetch de detalhe/comentários (e campos/respostas) dos chamados para o
	// snapshot offline — sem ele o histórico de comentários só existia no cache
	// depois de o usuário abrir o chamado online.
	ticketsPrefetchMu  sync.Mutex
	ticketsPrefetching bool
	ticketsPrefetched  map[string]string
	// ticketsPrefetchFails conta falhas por chamado: itens que falharam vão
	// para o fim da fila e não prendem o teto por passada.
	ticketsPrefetchFails map[string]int

	// offline é o último estado conhecido da conexão com o servidor. Offline o
	// agente opera em modo somente consulta (sem abrir/editar chamados).
	offlineMu sync.Mutex
	offline   bool
}

// NewService builds a support service.
func NewService(opts Options) *Service {
	logf := opts.Logf
	if logf == nil {
		logf = func(string) {}
	}
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background
	}
	debugConfig := opts.DebugConfig
	if debugConfig == nil {
		debugConfig = func() debug.Config { return debug.Config{} }
	}
	featureEnabled := opts.FeatureEnabled
	if featureEnabled == nil {
		featureEnabled = func(flag *bool) bool { return flag == nil || *flag }
	}
	supportEnabled := opts.SupportEnabled
	if supportEnabled == nil {
		supportEnabled = func() *bool { return nil }
	}
	knowledgeEnabled := opts.KnowledgeEnabled
	if knowledgeEnabled == nil {
		knowledgeEnabled = func() *bool { return nil }
	}
	return &Service{
		logf:                     logf,
		ctx:                      ctx,
		db:                       normalizeCacheDB(opts.DB),
		agentInfo:                opts.AgentInfo,
		agentInfoFallback:        opts.AgentInfoFallback,
		noteAuthorizationRefusal: opts.NoteAuthorizationRefusal,
		debugConfig:              debugConfig,
		featureEnabled:           featureEnabled,
		supportEnabled:           supportEnabled,
		knowledgeEnabled:         knowledgeEnabled,
	}
}

// observeAuthorization responde autenticada observada pelo serviço de suporte.
// O corpo já vem lido pelo chamador (ele precisa dele para o próprio erro); a
// classificação de "aguardando liberação do servidor" usa assinatura, não o
// corpo inteiro. Nil-safe.
func (s *Service) observeAuthorization(resp *http.Response, body []byte) {
	if s == nil || s.noteAuthorizationRefusal == nil || resp == nil {
		return
	}
	s.noteAuthorizationRefusal(resp, body)
}

// SetDB atualiza a referência ao banco de dados de cache.
// Deve ser chamado após a abertura do SQLite, já que o Service
// pode ser construído antes do banco estar disponível.
func (s *Service) SetDB(db CacheDB) {
	s.db = normalizeCacheDB(db)
}

// normalizeCacheDB devolve nil quando db é uma interface com valor tipado nulo
// (ex.: um (*database.DB)(nil) atribuído a CacheDB durante o startup, antes de o
// SQLite abrir). Sem esta normalização a checagem "s.db != nil" passa, mas a
// chamada no ponteiro nulo falha com "database indisponivel" — gerando os
// avisos repetidos de cache do suporte e impedindo o caminho correto de
// "sem cache local".
func normalizeCacheDB(db CacheDB) CacheDB {
	if db == nil {
		return nil
	}
	v := reflect.ValueOf(db)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		if v.IsNil() {
			return nil
		}
	}
	return db
}

func (s *Service) supportLogf(format string, args ...any) {
	s.logf("[support] " + fmt.Sprintf(format, args...))
}

func shortBodyForLog(body []byte) string {
	s := strings.TrimSpace(string(body))
	runes := []rune(s)
	if len(runes) > 400 {
		// Truncar por runes evita cortar um caractere UTF-8 no meio.
		return string(runes[:400]) + "..."
	}
	return s
}

func normalizePriority(v int) int {
	if v < 1 || v > 4 {
		return 2
	}
	return v
}

func priorityIntToLabel(v int) string {
	switch normalizePriority(v) {
	case 1:
		return "Low"
	case 3:
		return "High"
	case 4:
		return "Critical"
	default:
		return "Medium"
	}
}

func priorityLabelToInt(label string) int {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "1", "low", "baixa":
		return 1
	case "3", "high", "alta":
		return 3
	case "4", "critical", "critica", "crítica":
		return 4
	case "2", "medium", "media", "média":
		fallthrough
	default:
		return 2
	}
}

func toInt(values ...any) int {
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

func toBool(values ...any) bool {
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

func extractAgentInfoFromJSON(body []byte, cfg debug.Config) (AgentInfo, error) {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return AgentInfo{}, fmt.Errorf("resposta inválida de /api/v1/agent-auth/me/configuration: %w", err)
	}

	asMap := func(v any) map[string]any {
		m, _ := v.(map[string]any)
		return m
	}
	getStr := func(m map[string]any, keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k]; ok {
				s := strings.TrimSpace(fmt.Sprint(v))
				if s != "" && s != "<nil>" {
					return s
				}
			}
		}
		return ""
	}

	candidates := []map[string]any{raw}
	for _, key := range []string{"data", "agent", "result", "payload"} {
		if m := asMap(raw[key]); m != nil {
			candidates = append(candidates, m)
		}
	}

	info := AgentInfo{}
	for _, c := range candidates {
		if info.AgentID == "" {
			info.AgentID = getStr(c, "agentId", "agentID", "id")
		}
		if info.ClientID == "" {
			info.ClientID = getStr(c, "clientId", "clientID")
		}
		if info.ClientID == "" {
			if client := asMap(c["client"]); client != nil {
				info.ClientID = getStr(client, "id", "clientId", "clientID")
			}
		}
		if info.SiteID == "" {
			info.SiteID = getStr(c, "siteId", "siteID")
		}
		if info.SiteID == "" {
			if site := asMap(c["site"]); site != nil {
				info.SiteID = getStr(site, "id", "siteId", "siteID")
			}
		}
		if info.Hostname == "" {
			info.Hostname = getStr(c, "hostname", "hostName")
		}
		if info.Name == "" {
			info.Name = getStr(c, "displayName", "name")
		}
	}

	if s := strings.TrimSpace(cfg.AgentID); s != "" {
		info.AgentID = s
	}

	info.AgentID = strings.TrimSpace(info.AgentID)
	info.ClientID = strings.TrimSpace(info.ClientID)
	info.SiteID = strings.TrimSpace(info.SiteID)
	info.Hostname = strings.TrimSpace(info.Hostname)
	info.Name = strings.TrimSpace(info.Name)

	return info, nil
}

const (
	// agentInfoCacheTTL é o TTL do cache "quente" da identidade resolvida.
	agentInfoCacheTTL = 24 * time.Hour
	// agentInfoStaleCacheKey guarda a última identidade válida SEM expiração.
	// O cache "agent_info" expira em 24h e o CacheGet apaga a entrada vencida;
	// sem essa cópia durável, um agente offline por mais de um dia perdia
	// clientId/siteId e TANTO os chamados QUANTO a base de conhecimento falhavam
	// em /configuration antes de chegar aos caches de conteúdo.
	agentInfoStaleCacheKey = "agent_info_stale"
	// ticketListBackupTTL: snapshot local da listagem de chamados, sem
	// expiração, para consulta offline. É sobrescrito a cada listagem exitosa.
	ticketListBackupTTL = 0
	// ticketScopeControlKey guarda o escopo local ativo para limpar snapshots
	// órfãos quando o agente muda de servidor/ID (transferência/reinstalação).
	ticketScopeControlKey = "tickets:active_scope"
)

// apiScheme devolve o scheme efetivo da API: prefere o campo legado (já
// sincronizado por normalizeApiScheme) e cai para o canônico APIScheme()
// quando ele está vazio/inválido — antes um ApiScheme vazio gerava "://".
func apiScheme(cfg debug.Config) string {
	if s := strings.TrimSpace(strings.ToLower(cfg.ApiScheme)); s == "http" || s == "https" {
		return s
	}
	return cfg.APIScheme()
}

// ticketListCacheKey identifica a listagem de chamados desta instalação usando
// apenas dados locais (apiScheme/apiServer/agentId) — não depende de
// clientId/siteId, que só existem depois de uma resposta do servidor. Assim o
// backup continua legível mesmo quando /configuration está inacessível.
// ticketScope é o escopo local (scheme/servidor/agentId) usado nas chaves.
// Mantido sempre no nível da máquina para que cleanupOldTicketScope apague todo
// o escopo anterior (incluindo todos os usuários em PC compartilhado).
func ticketScope(cfg debug.Config) string {
	parts := []string{
		apiScheme(cfg),
		strings.TrimSpace(strings.ToLower(cfg.ApiServer)),
		strings.TrimSpace(strings.ToLower(cfg.AgentID)),
	}
	for i, p := range parts {
		parts[i] = url.QueryEscape(p)
	}
	return strings.Join(parts, ":")
}

// extractJWTSubjectUnverified lê apenas a claim "sub" do payload JWT em memória
// como fallback de particionamento de cache quando ClientUserID não foi enviado.
func extractJWTSubjectUnverified(tok string) string {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return strings.TrimSpace(claims.Sub)
}

// normalizeUserScope define o segmento de usuário no cache offline:
//   - sem usuário nem token -> "machine" (escopo legado da máquina), cacheAllowed=true
//   - ClientUserID preenchido (ou "sub" extraível do JWT) -> "u:<id>", cacheAllowed=true
//   - token presente sem ClientUserID/sub -> "", cacheAllowed=false (NUNCA vaza em "machine")
func normalizeUserScope(auth CallAuth) (string, bool) {
	uid := strings.TrimSpace(auth.ClientUserID)
	if uid != "" {
		return "u:" + url.QueryEscape(strings.ToLower(uid)), true
	}
	if tok := strings.TrimSpace(auth.ClientUserAccessToken); tok != "" {
		if sub := extractJWTSubjectUnverified(tok); sub != "" {
			return "u:" + url.QueryEscape(strings.ToLower(sub)), true
		}
		return "", false
	}
	return "machine", true
}

func setSupportAuthHeaders(req *http.Request, cfg debug.Config, agentIDOverride string, auth CallAuth) error {
	aid := cfg.AgentID
	if strings.TrimSpace(agentIDOverride) != "" {
		aid = agentIDOverride
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.AuthToken, aid); err != nil {
		return err
	}
	if tok := strings.TrimSpace(auth.ClientUserAccessToken); tok != "" {
		req.Header.Set("X-Client-User-Token", "Bearer "+tok)
	}
	return nil
}

// ticketListCacheKey identifica a listagem de chamados desta instalação usando
// apenas dados locais (apiScheme/apiServer/agentId) + escopo do usuário final.
func ticketListCacheKeyForScope(cfg debug.Config, userScope string) string {
	if strings.TrimSpace(userScope) == "" {
		return ""
	}
	return "tickets:list:" + ticketScope(cfg) + ":" + userScope
}

func ticketListCacheKey(cfg debug.Config) string {
	return ticketListCacheKeyForScope(cfg, "machine")
}

// ticketListBackupKey produz a chave do snapshot offline a partir da chave de
// listagem. Fica FORA do prefixo "tickets:list:" para nunca ser confundido com
// cache quente e sobreviver a limpezas de cache por prefixo.
func ticketListBackupKey(cacheKey string) string {
	if strings.TrimSpace(cacheKey) == "" {
		return ""
	}
	return "tickets:backup:" + strings.TrimPrefix(cacheKey, "tickets:")
}

func ticketDetailBackupKeyForScope(cfg debug.Config, ticketID, userScope string) string {
	if strings.TrimSpace(userScope) == "" {
		return ""
	}
	return "tickets:backup:detail:" + ticketScope(cfg) + ":" + userScope + ":" + url.QueryEscape(strings.ToLower(strings.TrimSpace(ticketID)))
}

func ticketDetailBackupKey(cfg debug.Config, ticketID string) string {
	return ticketDetailBackupKeyForScope(cfg, ticketID, "machine")
}

func ticketCommentsBackupKeyForScope(cfg debug.Config, ticketID, userScope string) string {
	if strings.TrimSpace(userScope) == "" {
		return ""
	}
	return "tickets:backup:comments:" + ticketScope(cfg) + ":" + userScope + ":" + url.QueryEscape(strings.ToLower(strings.TrimSpace(ticketID)))
}

func ticketCommentsBackupKey(cfg debug.Config, ticketID string) string {
	return ticketCommentsBackupKeyForScope(cfg, ticketID, "machine")
}

func ticketFieldsBackupKeyForScope(cfg debug.Config, ticketID, userScope string) string {
	if strings.TrimSpace(userScope) == "" {
		return ""
	}
	return "tickets:backup:fields:" + ticketScope(cfg) + ":" + userScope + ":" + url.QueryEscape(strings.ToLower(strings.TrimSpace(ticketID)))
}

func ticketFieldsBackupKey(cfg debug.Config, ticketID string) string {
	return ticketFieldsBackupKeyForScope(cfg, ticketID, "machine")
}

func ticketAnswersBackupKeyForScope(cfg debug.Config, ticketID, userScope string) string {
	if strings.TrimSpace(userScope) == "" {
		return ""
	}
	return "tickets:backup:answers:" + ticketScope(cfg) + ":" + userScope + ":" + url.QueryEscape(strings.ToLower(strings.TrimSpace(ticketID)))
}

func ticketAnswersBackupKey(cfg debug.Config, ticketID string) string {
	return ticketAnswersBackupKeyForScope(cfg, ticketID, "machine")
}

// saveTicketBackup grava um snapshot local sem expiração (best-effort).
func (s *Service) saveTicketBackup(key string, value any) {
	if s.db == nil || strings.TrimSpace(key) == "" {
		return
	}
	if err := s.db.CacheSetJSON(key, value, ticketListBackupTTL); err != nil {
		log.Printf("[support] aviso: falha ao salvar snapshot local (%s): %v", key, err)
	}
}

// saveTicketListSnapshot grava o snapshot da listagem + a data em que foi
// gravado (exibida no aviso de modo somente consulta).
func (s *Service) saveTicketListSnapshot(cacheKey string, tickets []APITicket) {
	backupKey := ticketListBackupKey(cacheKey)
	if backupKey == "" {
		return
	}
	s.saveTicketBackup(backupKey, tickets)
	if s.db == nil {
		return
	}
	if err := s.db.CacheSetJSON(ticketSnapshotSavedAtKey(backupKey), time.Now().UTC().Format(time.RFC3339), 0); err != nil {
		log.Printf("[support] aviso: falha ao salvar data do snapshot de chamados: %v", err)
	}
}

func ticketSnapshotSavedAtKey(backupKey string) string { return backupKey + ":savedAt" }

// ── Prefetch de detalhe/comentários dos chamados (cache offline) ──────────

const (
	// ticketPrefetchWorkers limita o paralelismo do prefetch.
	ticketPrefetchWorkers = 4
	// ticketPrefetchMaxPerPass limita quantos chamados são prefetchados por
	// passada — evita rajada de N+1 em tenants com centenas de chamados.
	ticketPrefetchMaxPerPass = 200
	// ticketPrefetchBigBatch: acima deste nº de candidatos a passada começa
	// com atraso para não competir com o startup/primeira carga da UI.
	ticketPrefetchBigBatch = 20
	// ticketPrefetchStartDelay é aplicado a lotes grandes.
	ticketPrefetchStartDelay = 10 * time.Second
)

// selectTicketsForPrefetch devolve todos os chamados com ID válido.
// IMPORTANTE: NÃO filtrar por "já avaliado/fechado" — o histórico de
// comentários precisa estar disponível offline também nos chamados encerrados
// e avaliados (o usuário abre o detalhe para consultar o histórico). O único
// filtro é de custo (teto por passada + client/endpoints), não de negócio.
func selectTicketsForPrefetch(tickets []APITicket) []APITicket {
	out := make([]APITicket, 0, len(tickets))
	for _, t := range tickets {
		if strings.TrimSpace(t.ID) == "" {
			continue
		}
		out = append(out, t)
	}
	return out
}

// scheduleTicketDetailPrefetch agenda (best-effort, em background) o cache do
// detalhe + histórico de comentários + campos/respostas de cada chamado.
// Deve ser chamado só no caminho de REDE da listagem (snapshot offline não
// deve disparar refetch).
func (s *Service) scheduleTicketDetailPrefetch(tickets []APITicket) {
	s.scheduleTicketDetailPrefetchWithAuth(tickets, CallAuth{})
}

func (s *Service) scheduleTicketDetailPrefetchWithAuth(tickets []APITicket, auth CallAuth) {
	if s.db == nil || len(tickets) == 0 {
		return
	}
	userScope, ok := normalizeUserScope(auth)
	if !ok {
		return
	}
	candidates := selectTicketsForPrefetch(tickets)
	if len(candidates) == 0 {
		return
	}
	s.ticketsPrefetchMu.Lock()
	if s.ticketsPrefetching {
		s.ticketsPrefetchMu.Unlock()
		return
	}
	s.ticketsPrefetching = true
	if s.ticketsPrefetched == nil {
		s.ticketsPrefetched = map[string]string{}
	}
	if s.ticketsPrefetchFails == nil {
		s.ticketsPrefetchFails = map[string]int{}
	}
	s.ticketsPrefetchMu.Unlock()

	go func() {
		defer func() {
			s.ticketsPrefetchMu.Lock()
			s.ticketsPrefetching = false
			s.ticketsPrefetchMu.Unlock()
		}()
		s.prefetchTicketDetailsWithAuth(candidates, userScope, auth)
	}()
}

func (s *Service) prefetchTicketDetails(tickets []APITicket) {
	s.prefetchTicketDetailsWithAuth(tickets, "machine", CallAuth{})
}

func (s *Service) prefetchTicketDetailsWithAuth(tickets []APITicket, userScope string, auth CallAuth) {
	type job struct {
		id        string
		prefetchK string
		updatedAt string
		fails     int
	}
	jobs := make([]job, 0, len(tickets))
	for _, t := range tickets {
		id := strings.TrimSpace(t.ID)
		if id == "" {
			continue
		}
		prefetchK := userScope + ":" + id
		updatedAt := strings.TrimSpace(t.UpdatedAt)
		s.ticketsPrefetchMu.Lock()
		already := s.ticketsPrefetched[prefetchK] == updatedAt
		fails := s.ticketsPrefetchFails[prefetchK]
		s.ticketsPrefetchMu.Unlock()
		if already {
			continue
		}
		jobs = append(jobs, job{id: id, prefetchK: prefetchK, updatedAt: updatedAt, fails: fails})
	}
	if len(jobs) == 0 {
		return
	}
	// Itens que já falharam vão para o fim da fila: o teto por passada nunca
	// prende a fila em itens problemáticos e o progresso é garantido.
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].fails < jobs[j].fails })
	if len(jobs) > ticketPrefetchMaxPerPass {
		jobs = jobs[:ticketPrefetchMaxPerPass]
	}
	// Lote grande começa com atraso para não competir com o startup.
	if len(jobs) > ticketPrefetchBigBatch {
		time.Sleep(ticketPrefetchStartDelay)
	}

	sem := make(chan struct{}, ticketPrefetchWorkers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, failed := 0, 0
	for _, j := range jobs {
		if s.isOffline() {
			break
		}
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if s.isOffline() {
				return
			}
			// markReach=false: o prefetch não altera online/offline.
			// Detalhe E comentários precisam entrar no cache; campos e respostas
			// são best-effort.
			if _, err := s.getSupportTicketDetailsWithAuth(j.id, false, auth); err != nil {
				s.recordTicketPrefetchFailure(j.prefetchK)
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			if _, err := s.getTicketCommentsWithAuth(j.id, false, auth); err != nil {
				s.recordTicketPrefetchFailure(j.prefetchK)
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			_, _ = s.getTicketFieldsWithAuth(j.id, false, auth)
			_, _ = s.getTicketAnswersWithAuth(j.id, false, auth)

			s.ticketsPrefetchMu.Lock()
			s.ticketsPrefetched[j.prefetchK] = j.updatedAt
			delete(s.ticketsPrefetchFails, j.prefetchK)
			s.ticketsPrefetchMu.Unlock()
			mu.Lock()
			ok++
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	s.supportLogf("prefetch de chamados (%s): %d ok, %d falha(s) de %d candidato(s)", userScope, ok, failed, len(jobs))
}

// recordTicketPrefetchFailure incrementa o contador de falhas do chamado — na
// próxima passada ele vai para o fim da fila e não bloqueia os demais.
func (s *Service) recordTicketPrefetchFailure(key string) {
	s.ticketsPrefetchMu.Lock()
	if s.ticketsPrefetchFails == nil {
		s.ticketsPrefetchFails = map[string]int{}
	}
	s.ticketsPrefetchFails[key]++
	s.ticketsPrefetchMu.Unlock()
}

func (s *Service) ticketSnapshotSavedAt(cacheKey string) string {
	backupKey := ticketListBackupKey(cacheKey)
	if backupKey == "" {
		return ""
	}
	var savedAt string
	if !s.readTicketBackup(ticketSnapshotSavedAtKey(backupKey), &savedAt) {
		return ""
	}
	return strings.TrimSpace(savedAt)
}

// readTicketBackup lê um snapshot local (stale-if-error).
func (s *Service) readTicketBackup(key string, out any) bool {
	if s.db == nil || strings.TrimSpace(key) == "" {
		return false
	}
	found, err := s.db.CacheGetJSON(key, out)
	return err == nil && found
}

// readTicketListBackup lê o snapshot local de chamados (stale-if-error).
func (s *Service) readTicketListBackup(cacheKey string) ([]APITicket, bool) {
	backupKey := ticketListBackupKey(cacheKey)
	if backupKey == "" {
		return nil, false
	}
	var backup []APITicket
	if !s.readTicketBackup(backupKey, &backup) {
		return nil, false
	}
	if backup == nil {
		backup = []APITicket{}
	}
	return backup, true
}

// hasTicketBackup informa se já existe snapshot local para a chave — usado
// para encurtar o timeout/retry quando o fallback offline está disponível.
func (s *Service) hasTicketBackup(key string) bool {
	if s.db == nil || strings.TrimSpace(key) == "" {
		return false
	}
	var raw json.RawMessage
	found, err := s.db.CacheGetJSON(key, &raw)
	return err == nil && found
}

func (s *Service) readCachedTicketDetail(key string) (APITicket, bool) {
	var cached APITicket
	if !s.readTicketBackup(key, &cached) || strings.TrimSpace(cached.ID) == "" {
		return APITicket{}, false
	}
	return cached, true
}

func (s *Service) readCachedTicketComments(key string) ([]TicketComment, bool) {
	var cached []TicketComment
	if !s.readTicketBackup(key, &cached) {
		return nil, false
	}
	if cached == nil {
		cached = []TicketComment{}
	}
	return cached, true
}

// cleanupOldTicketScope remove snapshots do escopo anterior quando o agente
// muda de servidor/ID — evita crescimento indefinido do SQLite com dados que
// nunca mais serão lidos.
func (s *Service) cleanupOldTicketScope(scope string) {
	if s.db == nil || strings.TrimSpace(scope) == "" {
		return
	}
	purger, ok := s.db.(CachePurger)
	if !ok {
		return
	}
	var previous string
	if found, err := s.db.CacheGetJSON(ticketScopeControlKey, &previous); err == nil && found {
		previous = strings.TrimSpace(previous)
		if previous != "" && previous != scope {
			for _, prefix := range []string{
				"tickets:list:",
				"tickets:backup:list:",
				"tickets:backup:detail:",
				"tickets:backup:comments:",
				"tickets:backup:fields:",
				"tickets:backup:answers:",
			} {
				if err := purger.CacheDeletePrefix(prefix + previous); err != nil {
					log.Printf("[support] aviso: falha ao limpar cache %s<escopo>: %v", prefix, err)
				}
			}
			// O escopo mudou: o bookkeeping em memória do prefetch também é do
			// escopo antigo — sem isso o cache do novo escopo não seria criado.
			s.resetTicketPrefetchState()
			s.supportLogf("escopo local de chamados mudou; snapshots antigos removidos")
		}
	}
	_ = s.db.CacheSetJSON(ticketScopeControlKey, scope, 0)
}

// InvalidateAgentContext descarta a identidade resolvida (memória + cache
// quente + cópia durável). Deve ser chamado quando clientId/siteId/agentId
// mudam (transferência de site/reprovisionamento): sem isso a página mostraria,
// por até 24h, conteúdo do escopo antigo.
func (s *Service) InvalidateAgentContext() {
	if s.agentInfo != nil {
		s.agentInfo.Invalidate()
	}
	// Contexto novo (servidor/site) não deve herdar o estado offline anterior
	// nem o bookkeeping do prefetch do escopo antigo.
	s.markReachable()
	s.resetTicketPrefetchState()
	s.resetKnowledgePagesPrefetchState()
	if s.db == nil {
		return
	}
	for _, key := range []string{"agent_info", agentInfoStaleCacheKey} {
		if err := s.db.CacheDelete(key); err != nil {
			log.Printf("[support] aviso: falha ao invalidar contexto do agente (%s): %v", key, err)
		}
	}
}

// resetTicketPrefetchState limpa o bookkeeping em memória do prefetch de
// chamados (troca de escopo/reprovisionamento).
func (s *Service) resetTicketPrefetchState() {
	s.ticketsPrefetchMu.Lock()
	s.ticketsPrefetched = nil
	s.ticketsPrefetchFails = nil
	s.ticketsPrefetchMu.Unlock()
}

// persistStaleAgentInfo grava uma cópia SEM expiração da identidade resolvida
// (clientId/siteId/agentId) para que chamados e knowledge continuem consultáveis
// durante longos períodos offline.
func (s *Service) persistStaleAgentInfo(info AgentInfo) {
	if s.db == nil || strings.TrimSpace(info.ClientID) == "" {
		return
	}
	if err := s.db.CacheSetJSON(agentInfoStaleCacheKey, info, 0); err != nil {
		log.Printf("[support] aviso: falha ao salvar identidade durável (agent_info_stale): %v", err)
	}
}

// readStaleAgentInfo lê a identidade durável gravada sem expiração.
func (s *Service) readStaleAgentInfo() (AgentInfo, bool) {
	if s.db == nil {
		return AgentInfo{}, false
	}
	var cached AgentInfo
	found, err := s.db.CacheGetJSON(agentInfoStaleCacheKey, &cached)
	if err != nil || !found || strings.TrimSpace(cached.ClientID) == "" {
		return AgentInfo{}, false
	}
	return cached, true
}

// offlineAgentInfo resolve a identidade localmente quando o servidor não
// responde: primeiro a cópia durável do próprio cache, depois clientId/siteId
// persistidos na configuração do agente. Sem isso, toda a consulta offline
// (chamados e base de conhecimento) morria em /configuration.
func (s *Service) offlineAgentInfo(cause error) (AgentInfo, error) {
	s.markUnreachable()
	if stale, ok := s.readStaleAgentInfo(); ok {
		s.supportLogf("servidor inacessivel (%v) — usando identidade local em cache (agentId=%s clientId=%s siteId=%s)", cause, stale.AgentID, stale.ClientID, stale.SiteID)
		if s.agentInfo != nil {
			s.agentInfo.Set(stale)
		}
		return stale, nil
	}
	if s.agentInfoFallback != nil {
		if info, ok := s.agentInfoFallback(); ok && strings.TrimSpace(info.ClientID) != "" {
			s.supportLogf("servidor inacessivel (%v) — usando clientId/siteId persistidos da configuração do agente (clientId=%s siteId=%s)", cause, info.ClientID, info.SiteID)
			s.persistStaleAgentInfo(info)
			if s.agentInfo != nil {
				s.agentInfo.Set(info)
			}
			return info, nil
		}
	}
	return AgentInfo{}, cause
}

// ErrOfflineReadOnly é devolvido quando o agente está offline e a operação
// exigiria escrita no servidor. Offline o agente é somente consulta.
var ErrOfflineReadOnly = errors.New("agente offline: modo somente consulta")

// markReachability aplica o estado de conectividade apenas quando o chamador
// participa dessa decisão. O prefetch usa markReach=false para não mascarar o
// estado online/offline observado pelas operações do usuário.
func (s *Service) markReachability(markReach, reachable bool) {
	if !markReach {
		return
	}
	if reachable {
		s.markReachable()
	} else {
		s.markUnreachable()
	}
}

// NotifyConnectivity informa o estado do transporte (NATS) ao serviço de
// suporte. Ao cair, o serviço entra imediatamente em modo somente consulta —
// sem esperar uma operação de suporte falhar para descobrir que está offline.
// Na volta não força "reachable": uma falha real da API HTTP continua mandando
// (a próxima operação bem-sucedida é que reabre a escrita).
func (s *Service) NotifyConnectivity(connected bool) {
	if connected {
		return
	}
	s.markUnreachable()
}

func (s *Service) markReachable() {
	s.offlineMu.Lock()
	s.offline = false
	s.offlineMu.Unlock()
}

func (s *Service) markUnreachable() {
	s.offlineMu.Lock()
	s.offline = true
	s.offlineMu.Unlock()
}

func (s *Service) isOffline() bool {
	s.offlineMu.Lock()
	defer s.offlineMu.Unlock()
	return s.offline
}

// ensureOnline bloqueia mutações quando a conexão com o servidor está
// indisponível: offline o agente consulta, mas não abre/edita chamados.
func (s *Service) ensureOnline(action string) error {
	if s.isOffline() {
		return fmt.Errorf("%w: %s indisponível", ErrOfflineReadOnly, action)
	}
	return nil
}

// transportError converte falha de rede em modo somente consulta (marca a
// conexão como indisponível); erros não-rede mantêm a mensagem original.
func (s *Service) transportError(action string, err error) error {
	if err == nil {
		return nil
	}
	if isNetworkError(err) {
		s.markUnreachable()
		return fmt.Errorf("%w: %s (%v)", ErrOfflineReadOnly, action, err)
	}
	return fmt.Errorf("falha ao %s: %w", action, err)
}

func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	// Cancelamento é shutdown/navegação, não falta de conectividade: não deve
	// colocar o agente em modo somente consulta.
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

// fetchAgentContext resolves clientId/siteId from /api/v1/agent-auth/me (cached).
func (s *Service) fetchAgentContext() (AgentInfo, error) {
	if s.agentInfo != nil {
		if info, ok := s.agentInfo.Get(); ok {
			if strings.TrimSpace(info.ClientID) != "" {
				return info, nil
			}
			s.supportLogf("cache em memória sem clientId; ignorando e recarregando do servidor")
			s.agentInfo.Invalidate()
		}
	}

	if s.db != nil {
		var cached AgentInfo
		found, err := s.db.CacheGetJSON("agent_info", &cached)
		if err == nil && found {
			if strings.TrimSpace(cached.ClientID) != "" {
				// Reforça a cópia durável (sem expiração) usada no fallback offline.
				s.persistStaleAgentInfo(cached)
				if s.agentInfo != nil {
					s.agentInfo.Set(cached)
				}
				return cached, nil
			}
			s.supportLogf("cache SQLite sem clientId; removendo entrada e atualizando do servidor")
			if delErr := s.db.CacheDelete("agent_info"); delErr != nil {
				log.Printf("[support] aviso: falha ao limpar cache SQLite agent_info inválido: %v", delErr)
			}
		}
	}

	cfg := s.debugConfig()
	cfg.ApiServer = strings.TrimSpace(cfg.ApiServer)
	if cfg.ApiServer == "" || strings.TrimSpace(cfg.AuthToken) == "" {
		err := fmt.Errorf("configuração de servidor API incompleta: preencha apiServer e token no Debug")
		s.supportLogf("falha ao resolver contexto do agente: %v", err)
		return AgentInfo{}, err
	}
	scheme := apiScheme(cfg)

	ctx := s.ctxOrBackground()
	target := scheme + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/configuration"
	// Com identidade durável disponível basta uma tentativa curta: offline, o
	// retry só adia a exibição do cache (o fallback cobre a falha).
	attempts, timeout := 2, 10*time.Second
	if _, ok := s.readStaleAgentInfo(); ok {
		attempts, timeout = 1, 4*time.Second
	}
	resp, err := doGetAttempts(ctx, tlsutil.NewHTTPClient(timeout), attempts, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.AuthToken, cfg.AgentID); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		wrapped := fmt.Errorf("falha ao conectar em %s: %w", target, err)
		s.supportLogf("erro HTTP ao resolver contexto do agente: %v", wrapped)
		return s.offlineAgentInfo(wrapped)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 403 de agente pendente: é AQUI que a pendência aparece primeiro
		// (fetchAgentContext é chamado antes de tickets/KB em cada tela).
		s.observeAuthorization(resp, body)
		wrapped := fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
		s.supportLogf("/api/v1/agent-auth/me/configuration retornou erro: %v", wrapped)
		return s.offlineAgentInfo(wrapped)
	}
	s.observeAuthorization(resp, body)

	info, err := extractAgentInfoFromJSON(body, cfg)
	if err != nil {
		s.supportLogf("falha ao decodificar /api/v1/agent-auth/me/configuration: %v", err)
		return s.offlineAgentInfo(err)
	}
	if info.ClientID == "" {
		err := fmt.Errorf("clientId não retornado por /api/v1/agent-auth/me/configuration: verifique token/escopo do agente")
		s.supportLogf("%v | resposta=%s", err, shortBodyForLog(body))
		return s.offlineAgentInfo(err)
	}

	if s.agentInfo != nil {
		s.agentInfo.Set(info)
	}
	if s.db != nil {
		if err := s.db.CacheSetJSON("agent_info", info, agentInfoCacheTTL); err != nil {
			log.Printf("[support] aviso: falha ao salvar no cache SQLite (agent_info): %v", err)
		}
	}
	s.persistStaleAgentInfo(info)
	s.markReachable()
	s.supportLogf("contexto do agente resolvido: agentId=%s clientId=%s siteId=%s", info.AgentID, info.ClientID, info.SiteID)

	return info, nil
}

// GetAgentInfo resolves and returns the current agent identifiers from the server.
func (s *Service) GetAgentInfo() (AgentInfo, error) {
	return s.fetchAgentContext()
}

// SupportTicketList é o retorno da listagem para o binding da UI: além dos
// chamados, informa se eles vieram do snapshot offline (stale) e quando o
// snapshot foi gravado (CachedAt). Offline a tela entra em modo somente consulta.
type SupportTicketList struct {
	Tickets  []APITicket `json:"tickets"`
	Stale    bool        `json:"stale"`
	CachedAt string      `json:"cachedAt,omitempty"`
}

// GetSupportTickets returns tickets linked to this agent (filtered by agentId).
func (s *Service) GetSupportTickets() ([]APITicket, error) {
	result, err := s.GetSupportTicketList()
	return result.Tickets, err
}

// GetSupportTicketList devolve a listagem + indicador de cache offline.
func (s *Service) GetSupportTicketList() (SupportTicketList, error) {
	return s.GetSupportTicketListWithAuth(CallAuth{})
}

func (s *Service) GetSupportTicketListWithAuth(auth CallAuth) (SupportTicketList, error) {
	if !s.featureEnabled(s.supportEnabled()) {
		s.supportLogf("suporte desabilitado pela configuração do agente")
		return SupportTicketList{Tickets: []APITicket{}}, nil
	}

	s.supportLogf("listando chamados vinculados ao agente")
	cfg := s.debugConfig()
	userScope, cacheAllowed := normalizeUserScope(auth)
	cacheKey := ""
	if cacheAllowed {
		cacheKey = ticketListCacheKeyForScope(cfg, userScope)
	}
	s.cleanupOldTicketScope(ticketScope(cfg))

	info, err := s.fetchAgentContext()
	if err != nil {
		s.supportLogf("falha ao obter contexto para listagem de chamados: %v", err)
		if backup, ok := s.readTicketListBackup(cacheKey); ok {
			s.markUnreachable()
			s.supportLogf("servidor inacessivel (%v) — usando snapshot local de chamados (%d chamado(s))", err, len(backup))
			return SupportTicketList{Tickets: backup, Stale: true, CachedAt: s.ticketSnapshotSavedAt(cacheKey)}, nil
		}
		return SupportTicketList{}, err
	}
	if strings.TrimSpace(info.ClientID) == "" {
		err := fmt.Errorf("clientId não resolvido: verifique a configuração do agente")
		s.supportLogf("%v (agentId=%s)", err, info.AgentID)
		return SupportTicketList{}, err
	}

	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets"
	// Com snapshot local, uma tentativa curta basta: offline o retry só adia a
	// exibição dos dados em cache.
	attempts, timeout := 2, 15*time.Second
	// Checagem leve de existência: ler/deserializar o snapshot inteiro só para
	// decidir o timeout era desperdício (a lista pode ter centenas de chamados).
	if s.hasTicketBackup(ticketListBackupKey(cacheKey)) {
		attempts, timeout = 1, 8*time.Second
	}
	resp, err := doGetAttempts(ctx, tlsutil.NewHTTPClient(timeout), attempts, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		wrapped := fmt.Errorf("falha ao buscar chamados: %w", err)
		s.supportLogf("erro HTTP ao listar chamados: %v", wrapped)
		if backup, ok := s.readTicketListBackup(cacheKey); ok {
			s.markUnreachable()
			s.supportLogf("servidor inacessivel (%v) — usando snapshot local de chamados (%d chamado(s))", wrapped, len(backup))
			return SupportTicketList{Tickets: backup, Stale: true, CachedAt: s.ticketSnapshotSavedAt(cacheKey)}, nil
		}
		return SupportTicketList{}, wrapped
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Agente provisionado aguardando liberação do servidor (403 do
		// zero-touch): alimenta o estado de onboarding para a aba Suporte
		// mostrar a tela de espera em vez do erro cru (relato 2026-11-17).
		s.observeAuthorization(resp, body)
		wrapped := fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
		s.supportLogf("erro na listagem de chamados: %v", wrapped)
		// Só falha de servidor justifica servir o snapshot: 4xx indica problema
		// real de credencial/rota e não deve ser mascarado por dados antigos.
		if resp.StatusCode >= 500 {
			if backup, ok := s.readTicketListBackup(cacheKey); ok {
				s.markUnreachable()
				s.supportLogf("HTTP %s — usando snapshot local de chamados (%d chamado(s))", resp.Status, len(backup))
				return SupportTicketList{Tickets: backup, Stale: true, CachedAt: s.ticketSnapshotSavedAt(cacheKey)}, nil
			}
		}
		return SupportTicketList{}, wrapped
	}

	var tickets []APITicket
	if err := json.Unmarshal(body, &tickets); err != nil {
		var envelope struct {
			Items []APITicket `json:"items"`
			Data  []APITicket `json:"data"`
		}
		if err2 := json.Unmarshal(body, &envelope); err2 == nil {
			if envelope.Items != nil {
				tickets = envelope.Items
			} else {
				tickets = envelope.Data
			}
		} else {
			return SupportTicketList{}, fmt.Errorf("resposta inválida ao listar chamados: %w", err)
		}
	}
	if tickets == nil {
		tickets = []APITicket{}
	}

	s.markReachable()
	// Snapshot offline sem expiração: consulta local quando /configuration ou
	// /tickets estiverem inacessíveis.
	if cacheAllowed {
		s.saveTicketListSnapshot(cacheKey, tickets)
		// Cacheia detalhe + comentários de cada chamado para consulta offline.
		s.scheduleTicketDetailPrefetchWithAuth(tickets, auth)
	}

	s.supportLogf("listagem concluída: %d chamado(s) retornado(s)", len(tickets))
	return SupportTicketList{Tickets: tickets}, nil
}

// GetTicketOptions returns departments and workflow profiles for the agent ticket
// form (department picker). Without a department the server cannot compute SLA.
func (s *Service) GetTicketOptions() (TicketOptions, error) {
	return s.GetTicketOptionsWithAuth(CallAuth{})
}

func (s *Service) GetTicketOptionsWithAuth(auth CallAuth) (TicketOptions, error) {
	s.supportLogf("carregando opções de chamado (departamentos/perfis)")
	info, err := s.fetchAgentContext()
	if err != nil {
		return TicketOptions{}, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/options"
	resp, err := doGetWithRetry(ctx, tlsutil.NewHTTPClient(10*time.Second), func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, info.AgentID, auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		return TicketOptions{}, fmt.Errorf("falha ao buscar opções de chamado: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TicketOptions{}, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var options TicketOptions
	if err := json.Unmarshal(body, &options); err != nil {
		return TicketOptions{}, fmt.Errorf("resposta inválida ao buscar opções de chamado: %w", err)
	}
	if options.Departments == nil {
		options.Departments = []TicketOptionDepartment{}
	}
	if options.WorkflowProfiles == nil {
		options.WorkflowProfiles = []TicketOptionProfile{}
	}
	s.supportLogf("opções carregadas: %d departamento(s), %d perfil(is)", len(options.Departments), len(options.WorkflowProfiles))
	return options, nil
}

// GetTicketDepartmentFields retorna os campos personalizados públicos de um
// departamento. Eles valem para todo chamado do departamento (com ou sem
// template) e são validados obrigatoriamente pelo servidor na abertura.
func (s *Service) GetTicketDepartmentFields(departmentID string) ([]TicketDepartmentField, error) {
	return s.GetTicketDepartmentFieldsWithAuth(departmentID, CallAuth{})
}

func (s *Service) GetTicketDepartmentFieldsWithAuth(departmentID string, auth CallAuth) ([]TicketDepartmentField, error) {
	departmentID = strings.TrimSpace(departmentID)
	if !guidPattern.MatchString(departmentID) {
		return nil, fmt.Errorf("departmentId inválido")
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/departments/" + departmentID + "/fields"
	resp, err := doGetWithRetry(ctx, tlsutil.NewHTTPClient(10*time.Second), func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("falha ao buscar campos do departamento: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var fields []TicketDepartmentField
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, fmt.Errorf("resposta inválida ao buscar campos do departamento: %w", err)
	}
	if fields == nil {
		fields = []TicketDepartmentField{}
	}
	s.supportLogf("campos do departamento carregados: %d campo(s)", len(fields))
	return fields, nil
}

// GetTicketDepartmentFormSchema retorna o schema do formulário de abertura de
// chamado do departamento escolhido. O agent não tem lista fixa de campos nem
// de opções: ele renderiza exatamente o que o servidor devolver (categoria,
// prioridade, visibilidade, valor padrão e opções). As opções podem variar por
// departamento (modelos ativos e histórico do próprio departamento), por isso a
// busca acontece só depois da seleção do departamento.
func (s *Service) GetTicketDepartmentFormSchema(departmentID string) (TicketFormSchema, error) {
	return s.GetTicketDepartmentFormSchemaWithAuth(departmentID, CallAuth{})
}

func (s *Service) GetTicketDepartmentFormSchemaWithAuth(departmentID string, auth CallAuth) (TicketFormSchema, error) {
	departmentID = strings.TrimSpace(departmentID)
	if !guidPattern.MatchString(departmentID) {
		return TicketFormSchema{}, fmt.Errorf("departmentId inválido")
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/departments/" + departmentID + "/form-schema"
	resp, err := doGetWithRetry(ctx, tlsutil.NewHTTPClient(10*time.Second), func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		return TicketFormSchema{}, fmt.Errorf("falha ao buscar o formulário do departamento: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TicketFormSchema{}, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var schema TicketFormSchema
	if err := json.Unmarshal(body, &schema); err != nil {
		return TicketFormSchema{}, fmt.Errorf("resposta inválida ao buscar o formulário do departamento: %w", err)
	}
	schema = supportmeta.NormalizeTicketFormSchema(schema)
	s.supportLogf("formulário do departamento carregado: %d campo(s)", len(schema.Fields))
	return schema, nil
}

// GetTicketFields retorna os campos personalizados do departamento do chamado
// com os valores gravados (detalhe do agent, somente leitura).
func (s *Service) GetTicketFields(ticketID string) ([]TicketFieldValue, error) {
	return s.GetTicketFieldsWithAuth(ticketID, CallAuth{})
}

func (s *Service) GetTicketFieldsWithAuth(ticketID string, auth CallAuth) ([]TicketFieldValue, error) {
	return s.getTicketFieldsWithAuth(ticketID, true, auth)
}

func (s *Service) getTicketFields(ticketID string, markReach bool) ([]TicketFieldValue, error) {
	return s.getTicketFieldsWithAuth(ticketID, markReach, CallAuth{})
}

// getTicketFieldsWithAuth é a variante interna. markReach=false (prefetch) evita que
// uma leitura de fundo altere o estado online/offline do serviço.
func (s *Service) getTicketFieldsWithAuth(ticketID string, markReach bool, auth CallAuth) ([]TicketFieldValue, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return nil, fmt.Errorf("ticketId inválido")
	}

	cfg := s.debugConfig()
	userScope, cacheAllowed := normalizeUserScope(auth)
	backupKey := ""
	if cacheAllowed {
		backupKey = ticketFieldsBackupKeyForScope(cfg, ticketID, userScope)
	}
	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/fields"
	attempts, timeout := 2, 10*time.Second
	if s.hasTicketBackup(backupKey) {
		attempts, timeout = 1, 6*time.Second
	}
	resp, err := doGetAttempts(ctx, tlsutil.NewHTTPClient(timeout), attempts, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		var cached []TicketFieldValue
		if s.readTicketBackup(backupKey, &cached) {
			s.markReachability(markReach, false)
			s.supportLogf("servidor inacessivel (%v) — usando campos locais do chamado %s", err, ticketID)
			return cached, nil
		}
		return nil, fmt.Errorf("falha ao buscar campos do chamado: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			var cached []TicketFieldValue
			if s.readTicketBackup(backupKey, &cached) {
				s.markReachability(markReach, false)
				s.supportLogf("HTTP %s — usando campos locais do chamado %s", resp.Status, ticketID)
				return cached, nil
			}
		}
		return nil, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var fields []TicketFieldValue
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, fmt.Errorf("resposta inválida ao buscar campos do chamado: %w", err)
	}
	if fields == nil {
		fields = []TicketFieldValue{}
	}
	s.markReachability(markReach, true)
	if cacheAllowed {
		s.saveTicketBackup(backupKey, fields)
	}
	return fields, nil
}

// GetTicketAnswers retorna as respostas do mini questionário do template de um
// chamado (detalhe do agent, somente leitura).
func (s *Service) GetTicketAnswers(ticketID string) ([]TicketAnswer, error) {
	return s.GetTicketAnswersWithAuth(ticketID, CallAuth{})
}

func (s *Service) GetTicketAnswersWithAuth(ticketID string, auth CallAuth) ([]TicketAnswer, error) {
	return s.getTicketAnswersWithAuth(ticketID, true, auth)
}

func (s *Service) getTicketAnswers(ticketID string, markReach bool) ([]TicketAnswer, error) {
	return s.getTicketAnswersWithAuth(ticketID, markReach, CallAuth{})
}

// getTicketAnswersWithAuth é a variante interna (markReach=false no prefetch).
func (s *Service) getTicketAnswersWithAuth(ticketID string, markReach bool, auth CallAuth) ([]TicketAnswer, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return nil, fmt.Errorf("ticketId inválido")
	}

	cfg := s.debugConfig()
	userScope, cacheAllowed := normalizeUserScope(auth)
	backupKey := ""
	if cacheAllowed {
		backupKey = ticketAnswersBackupKeyForScope(cfg, ticketID, userScope)
	}
	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/answers"
	attempts, timeout := 2, 10*time.Second
	if s.hasTicketBackup(backupKey) {
		attempts, timeout = 1, 6*time.Second
	}
	resp, err := doGetAttempts(ctx, tlsutil.NewHTTPClient(timeout), attempts, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		var cached []TicketAnswer
		if s.readTicketBackup(backupKey, &cached) {
			s.markReachability(markReach, false)
			s.supportLogf("servidor inacessivel (%v) — usando respostas locais do chamado %s", err, ticketID)
			return cached, nil
		}
		return nil, fmt.Errorf("falha ao buscar respostas do chamado: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			var cached []TicketAnswer
			if s.readTicketBackup(backupKey, &cached) {
				s.markReachability(markReach, false)
				s.supportLogf("HTTP %s — usando respostas locais do chamado %s", resp.Status, ticketID)
				return cached, nil
			}
		}
		return nil, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var answers []TicketAnswer
	if err := json.Unmarshal(body, &answers); err != nil {
		return nil, fmt.Errorf("resposta inválida ao buscar respostas do chamado: %w", err)
	}
	if answers == nil {
		answers = []TicketAnswer{}
	}
	s.markReachability(markReach, true)
	if cacheAllowed {
		s.saveTicketBackup(backupKey, answers)
	}
	return answers, nil
}

// CreateSupportTicket opens a new ticket linked to this agent.
func (s *Service) CreateSupportTicket(input CreateTicketInput) (APITicket, error) {
	return s.CreateSupportTicketWithAuth(input, CallAuth{})
}

func (s *Service) CreateSupportTicketWithAuth(input CreateTicketInput, auth CallAuth) (APITicket, error) {
	if !s.featureEnabled(s.supportEnabled()) {
		// Mesmo gate da listagem: não criar chamado com suporte desabilitado.
		s.supportLogf("suporte desabilitado pela configuração do agente")
		return APITicket{}, fmt.Errorf("suporte desabilitado pela configuração do agente")
	}

	if err := s.ensureOnline("abrir chamado"); err != nil {
		s.supportLogf("criação bloqueada: %v", err)
		return APITicket{}, err
	}

	s.supportLogf("criando chamado: title=%q priority=%d category=%q", strings.TrimSpace(input.Title), input.Priority, strings.TrimSpace(input.Category))
	info, err := s.fetchAgentContext()
	if err != nil {
		s.supportLogf("falha ao obter contexto para criação de chamado: %v", err)
		return APITicket{}, err
	}
	if strings.TrimSpace(info.ClientID) == "" {
		err := fmt.Errorf("clientId não resolvido: verifique a configuração do agente")
		s.supportLogf("%v (agentId=%s)", err, info.AgentID)
		return APITicket{}, err
	}
	// A resolução do contexto pode ter descoberto que estamos offline (usou o
	// cache durável). Bloqueia antes de gastar o timeout do POST.
	if err := s.ensureOnline("abrir chamado"); err != nil {
		return APITicket{}, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()

	type createReq struct {
		DepartmentID      *string        `json:"departmentId,omitempty"`
		WorkflowProfileID *string        `json:"workflowProfileId,omitempty"`
		Title             string         `json:"title"`
		Description       string         `json:"description"`
		Priority          *string        `json:"priority,omitempty"`
		Category          *string        `json:"category,omitempty"`
		TemplateID        *string        `json:"templateId,omitempty"`
		CustomFieldValues map[string]any `json:"customFieldValues,omitempty"`
		TemplateAnswers   map[string]any `json:"templateAnswers,omitempty"`
	}

	payload := createReq{
		Title:       strings.TrimSpace(input.Title),
		Description: strings.TrimSpace(input.Description),
	}
	if t := strings.TrimSpace(input.TemplateID); t != "" {
		payload.TemplateID = &t
	}
	if len(input.CustomFields) > 0 {
		payload.CustomFieldValues = input.CustomFields
	}
	if len(input.TemplateAnswers) > 0 {
		payload.TemplateAnswers = input.TemplateAnswers
	}
	if c := strings.TrimSpace(input.Category); c != "" {
		payload.Category = &c
	}
	if d := strings.TrimSpace(input.DepartmentID); d != "" {
		payload.DepartmentID = &d
	}
	if p := strings.TrimSpace(input.WorkflowProfileID); p != "" {
		payload.WorkflowProfileID = &p
	}
	if input.Priority > 0 {
		pri := priorityIntToLabel(input.Priority)
		payload.Priority = &pri
	}

	reqBody, err := json.Marshal(payload)
	if err != nil {
		wrapped := fmt.Errorf("erro ao serializar chamado: %w", err)
		s.supportLogf("falha ao serializar payload de chamado: %v", wrapped)
		return APITicket{}, wrapped
	}

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(reqBody))
	if err != nil {
		wrapped := fmt.Errorf("URL inválida: %w", err)
		s.supportLogf("falha ao montar request de criação: %v", wrapped)
		return APITicket{}, wrapped
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newIdempotencyKey())
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return APITicket{}, err
	}

	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(15*time.Second), req)
	if err != nil {
		wrapped := s.transportError("criar chamado", err)
		s.supportLogf("erro HTTP ao criar chamado: %v", wrapped)
		return APITicket{}, wrapped
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	s.observeAuthorization(resp, respBody)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		wrapped := fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(respBody)))
		s.supportLogf("erro na criação do chamado: %v | payload=%s | resposta=%s", wrapped, shortBodyForLog(reqBody), shortBodyForLog(respBody))
		return APITicket{}, wrapped
	}

	s.markReachable()
	var ticket APITicket
	if err := json.Unmarshal(respBody, &ticket); err != nil {
		wrapped := fmt.Errorf("resposta inválida ao criar chamado: %w", err)
		s.supportLogf("falha ao decodificar resposta da criação: %v | resposta=%s", wrapped, shortBodyForLog(respBody))
		return APITicket{}, wrapped
	}
	s.supportLogf("chamado criado com sucesso: ticketId=%s", ticket.ID)
	return ticket, nil
}

// GetSupportTicketDetails returns a single ticket if it belongs to the authenticated agent.
func (s *Service) GetSupportTicketDetails(ticketID string) (APITicket, error) {
	return s.GetSupportTicketDetailsWithAuth(ticketID, CallAuth{})
}

func (s *Service) GetSupportTicketDetailsWithAuth(ticketID string, auth CallAuth) (APITicket, error) {
	return s.getSupportTicketDetailsWithAuth(ticketID, true, auth)
}

func (s *Service) getSupportTicketDetails(ticketID string, markReach bool) (APITicket, error) {
	return s.getSupportTicketDetailsWithAuth(ticketID, markReach, CallAuth{})
}

// getSupportTicketDetailsWithAuth é a variante interna (markReach=false no prefetch).
func (s *Service) getSupportTicketDetailsWithAuth(ticketID string, markReach bool, auth CallAuth) (APITicket, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return APITicket{}, fmt.Errorf("ticketId inválido")
	}

	cfg := s.debugConfig()
	userScope, cacheAllowed := normalizeUserScope(auth)
	backupKey := ""
	if cacheAllowed {
		backupKey = ticketDetailBackupKeyForScope(cfg, ticketID, userScope)
	}
	ctx := s.ctxOrBackground()

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID
	attempts, timeout := 2, 10*time.Second
	if s.hasTicketBackup(backupKey) {
		attempts, timeout = 1, 6*time.Second
	}
	resp, err := doGetAttempts(ctx, tlsutil.NewHTTPClient(timeout), attempts, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		if cached, ok := s.readCachedTicketDetail(backupKey); ok {
			s.markReachability(markReach, false)
			s.supportLogf("servidor inacessivel (%v) — usando detalhe local do chamado %s", err, ticketID)
			return cached, nil
		}
		return APITicket{}, fmt.Errorf("falha ao buscar ticket: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			if cached, ok := s.readCachedTicketDetail(backupKey); ok {
				s.markReachability(markReach, false)
				s.supportLogf("HTTP %s — usando detalhe local do chamado %s", resp.Status, ticketID)
				return cached, nil
			}
		}
		return APITicket{}, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var ticket APITicket
	if err := json.Unmarshal(body, &ticket); err != nil {
		var envelope struct {
			Ticket *APITicket `json:"ticket"`
			Data   *APITicket `json:"data"`
			Item   *APITicket `json:"item"`
		}
		if err2 := json.Unmarshal(body, &envelope); err2 == nil {
			switch {
			case envelope.Ticket != nil:
				ticket = *envelope.Ticket
			case envelope.Data != nil:
				ticket = *envelope.Data
			case envelope.Item != nil:
				ticket = *envelope.Item
			default:
				return APITicket{}, fmt.Errorf("resposta inválida: ticket não encontrado no payload")
			}
		} else {
			return APITicket{}, fmt.Errorf("resposta inválida: %w", err)
		}
	}

	s.markReachability(markReach, true)
	if strings.TrimSpace(ticket.ID) != "" {
		s.saveTicketBackup(backupKey, ticket)
	}

	return ticket, nil
}

func parseWorkflowStatesFromBody(body []byte) ([]APIWorkflowState, error) {
	var states []APIWorkflowState
	if err := json.Unmarshal(body, &states); err == nil {
		return states, nil
	}

	var envelope struct {
		Items []APIWorkflowState `json:"items"`
		Data  []APIWorkflowState `json:"data"`
		State []APIWorkflowState `json:"states"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}

	switch {
	case envelope.Items != nil:
		return envelope.Items, nil
	case envelope.Data != nil:
		return envelope.Data, nil
	case envelope.State != nil:
		return envelope.State, nil
	default:
		return []APIWorkflowState{}, nil
	}
}

// GetTicketWorkflowStates returns available workflow states for tickets.
func (s *Service) GetTicketWorkflowStates() ([]APIWorkflowState, error) {
	return s.GetTicketWorkflowStatesWithAuth(CallAuth{})
}

func (s *Service) GetTicketWorkflowStatesWithAuth(auth CallAuth) ([]APIWorkflowState, error) {
	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()

	// Caminho único suportado pelo endpoint do agent.
	target := apiScheme(cfg) + "://" + strings.TrimSpace(cfg.ApiServer) + "/api/v1/agent-auth/me/tickets/workflow-states"
	resp, err := doGetWithRetry(ctx, tlsutil.NewHTTPClient(10*time.Second), func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("falha ao buscar estados de workflow: %w", err)
	}

	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	states, err := parseWorkflowStatesFromBody(body)
	if err != nil {
		return nil, fmt.Errorf("resposta inválida de estados de workflow: %w", err)
	}
	if states == nil {
		states = []APIWorkflowState{}
	}

	sort.SliceStable(states, func(i, j int) bool {
		if states[i].DisplayOrder == states[j].DisplayOrder {
			return strings.ToLower(states[i].Name) < strings.ToLower(states[j].Name)
		}
		return states[i].DisplayOrder < states[j].DisplayOrder
	})

	s.supportLogf("workflow states carregados: %d estado(s)", len(states))
	return states, nil
}

// GetTicketComments returns comments for a given ticket.
func (s *Service) GetTicketComments(ticketID string) ([]TicketComment, error) {
	return s.GetTicketCommentsWithAuth(ticketID, CallAuth{})
}

func (s *Service) GetTicketCommentsWithAuth(ticketID string, auth CallAuth) ([]TicketComment, error) {
	return s.getTicketCommentsWithAuth(ticketID, true, auth)
}

func (s *Service) getTicketComments(ticketID string, markReach bool) ([]TicketComment, error) {
	return s.getTicketCommentsWithAuth(ticketID, markReach, CallAuth{})
}

// getTicketCommentsWithAuth é a variante interna (markReach=false no prefetch).
func (s *Service) getTicketCommentsWithAuth(ticketID string, markReach bool, auth CallAuth) ([]TicketComment, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return nil, fmt.Errorf("ticketId inválido")
	}
	cfg := s.debugConfig()
	userScope, cacheAllowed := normalizeUserScope(auth)
	backupKey := ""
	if cacheAllowed {
		backupKey = ticketCommentsBackupKeyForScope(cfg, ticketID, userScope)
	}
	ctx := s.ctxOrBackground()

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/comments"
	attempts, timeout := 2, 10*time.Second
	if s.hasTicketBackup(backupKey) {
		attempts, timeout = 1, 6*time.Second
	}
	resp, err := doGetAttempts(ctx, tlsutil.NewHTTPClient(timeout), attempts, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		if cached, ok := s.readCachedTicketComments(backupKey); ok {
			s.markReachability(markReach, false)
			s.supportLogf("servidor inacessivel (%v) — usando comentários locais do chamado %s", err, ticketID)
			return cached, nil
		}
		return nil, fmt.Errorf("falha ao buscar comentários: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			if cached, ok := s.readCachedTicketComments(backupKey); ok {
				s.markReachability(markReach, false)
				s.supportLogf("HTTP %s — usando comentários locais do chamado %s", resp.Status, ticketID)
				return cached, nil
			}
		}
		return nil, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var comments []TicketComment
	if err := json.Unmarshal(body, &comments); err != nil {
		var envelope struct {
			Items []TicketComment `json:"items"`
			Data  []TicketComment `json:"data"`
		}
		if err2 := json.Unmarshal(body, &envelope); err2 == nil {
			if envelope.Items != nil {
				comments = envelope.Items
			} else {
				comments = envelope.Data
			}
		} else {
			return nil, fmt.Errorf("resposta inválida: %w", err)
		}
	}
	// Opção de produto (a): notas internas não vazam para o agente.
	visible := make([]TicketComment, 0, len(comments))
	for _, c := range comments {
		if c.IsInternal {
			continue
		}
		visible = append(visible, c)
	}
	s.markReachability(markReach, true)
	s.saveTicketBackup(backupKey, visible)
	return visible, nil
}

// AddTicketCommentWithOptions adds a PUBLIC comment and returns the created one.
// Notas internas são exclusivas do portal (opção de produto a).
func (s *Service) AddTicketCommentWithOptions(ticketID, content string) (TicketComment, error) {
	return s.AddTicketCommentWithOptionsAuth(ticketID, content, CallAuth{})
}

func (s *Service) AddTicketCommentWithOptionsAuth(ticketID, content string, auth CallAuth) (TicketComment, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return TicketComment{}, fmt.Errorf("ticketId inválido")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return TicketComment{}, fmt.Errorf("content não pode ser vazio")
	}
	if err := s.ensureOnline("adicionar comentário"); err != nil {
		s.supportLogf("comentário bloqueado: %v", err)
		return TicketComment{}, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()

	payload := map[string]any{
		"content": content,
	}
	body, _ := json.Marshal(payload)

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/comments"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return TicketComment{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newIdempotencyKey())
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return TicketComment{}, err
	}

	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(10*time.Second), req)
	if err != nil {
		return TicketComment{}, s.transportError("enviar comentário", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	s.observeAuthorization(resp, respBody)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TicketComment{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(respBody)))
	}

	s.markReachable()
	var created TicketComment
	if len(respBody) == 0 {
		return created, nil
	}
	if err := json.Unmarshal(respBody, &created); err != nil {
		return TicketComment{}, fmt.Errorf("resposta inválida ao criar comentário: %w", err)
	}
	return created, nil
}

// ticketAPIErrorMessage extrai a mensagem legivel do corpo de erro da API
// (ProblemDetails) — sem isso a UI mostraria o JSON cru ("{\"error\":...)").
func ticketAPIErrorMessage(status int, raw string) string {
	var payload struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &payload) == nil {
		code := strings.TrimSpace(payload.Code)
		msg := strings.TrimSpace(payload.Message)
		if msg == "" {
			msg = strings.TrimSpace(payload.Error)
		}
		if code != "" && msg != "" {
			if strings.Contains(msg, code) {
				return msg
			}
			return code + ": " + msg
		}
		if msg != "" {
			return msg
		}
		if code != "" {
			return code
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Sprintf("o servidor recusou a operação (HTTP %d)", status)
	}
	if len(trimmed) > 300 {
		trimmed = trimmed[:300] + "..."
	}
	return trimmed
}

// ── Anexos de chamado (agent) ─────────────────────────────────────────────
//
// O agent precisa anexar arquivos/prints AO COMENTAR um chamado. O fluxo e o
// mesmo do console: prepare (URL pre-assinada) -> PUT direto no storage ->
// complete. O backend valida tipos/tamanho (TicketAttachmentSettings) e grava
// o anexo no CHAMADO (EntityType "Ticket").

// TicketAttachmentSettings espelha a policy devolvida pela API.
//
// MaxFileSizeBytes é o limite geral (chat IA/LLM, anexos de comentário e chat
// de suporte). MaxLargeFileSizeBytes é o limite da "parte dedicada" do chamado
// (anexos do repositório do Ticket) — antes era um teto fixo no agent e ficava
// desalinhado do console. Servidores antigos não devolvem o campo novo (zero):
// a UI cai em MaxFileSizeBytes nesse caso.
type TicketAttachmentSettings struct {
	Enabled               bool     `json:"enabled"`
	FilterMode            string   `json:"filterMode,omitempty"`
	AllowedContentTypes   []string `json:"allowedContentTypes"`
	BlockedContentTypes   []string `json:"blockedContentTypes,omitempty"`
	MaxFileSizeBytes      int64    `json:"maxFileSizeBytes"`
	MaxLargeFileSizeBytes int64    `json:"maxLargeFileSizeBytes"`
	PresignedUploadURLTTL int      `json:"presignedUploadUrlTtlMinutes"`
}

// AIAttachmentSettings é a policy de anexos do chat IA/LLM
// (GET /me/ai-chat/attachment-settings). Mesma auth de agent; a autoridade da
// validação continua sendo o servidor.
type AIAttachmentSettings struct {
	Enabled             bool     `json:"enabled"`
	FilterMode          string   `json:"filterMode,omitempty"`
	AllowedContentTypes []string `json:"allowedContentTypes"`
	ImageContentTypes   []string `json:"imageContentTypes,omitempty"`
	MaxFileSizeBytes    int64    `json:"maxFileSizeBytes"`
}

// DefaultAIAttachmentSettings é o espelho da política padrão do servidor para
// o chat IA, usado quando a consulta falha (servidor antigo/rede). Não inclui
// executáveis: apenas imagens que o LLM consegue interpretar.
func DefaultAIAttachmentSettings() AIAttachmentSettings {
	return AIAttachmentSettings{
		Enabled:             true,
		AllowedContentTypes: []string{"image/png", "image/jpeg", "image/webp", "image/gif"},
		MaxFileSizeBytes:    10 * 1024 * 1024,
	}
}

// normalizeAIAttachmentSettings preenche resposta vazia/parcial com o padrão,
// sem ligar o seletor à força: um "enabled=false" explícito do servidor vale.
func normalizeAIAttachmentSettings(settings AIAttachmentSettings) AIAttachmentSettings {
	defaults := DefaultAIAttachmentSettings()
	if strings.EqualFold(settings.FilterMode, "denylist") && len(settings.ImageContentTypes) > 0 {
		settings.AllowedContentTypes = settings.ImageContentTypes
	} else if len(settings.AllowedContentTypes) == 0 {
		settings.AllowedContentTypes = defaults.AllowedContentTypes
	}
	if settings.MaxFileSizeBytes <= 0 {
		settings.MaxFileSizeBytes = defaults.MaxFileSizeBytes
	}
	return settings
}

type ticketPresignedUpload struct {
	AttachmentID string `json:"attachmentId"`
	ObjectKey    string `json:"objectKey"`
	UploadURL    string `json:"uploadUrl"`
	HTTPMethod   string `json:"httpMethod"`
}

// GetTicketAttachmentSettings devolve a policy vigente (tipos/tamanho/habilitado).
func (s *Service) GetTicketAttachmentSettings() (TicketAttachmentSettings, error) {
	return s.GetTicketAttachmentSettingsWithAuth(CallAuth{})
}

func (s *Service) GetTicketAttachmentSettingsWithAuth(auth CallAuth) (TicketAttachmentSettings, error) {
	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/attachment-settings"
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return TicketAttachmentSettings{}, err
	}
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return TicketAttachmentSettings{}, err
	}
	resp, err := tlsutil.NewHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return TicketAttachmentSettings{}, s.transportError("ler configuração de anexos", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TicketAttachmentSettings{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}
	var settings TicketAttachmentSettings
	if err := json.Unmarshal(body, &settings); err != nil {
		return TicketAttachmentSettings{}, fmt.Errorf("resposta inválida de configuração de anexos: %w", err)
	}
	s.markReachable()
	return settings, nil
}

// UploadTicketAttachment sobe um anexo do chamado (prepare -> PUT -> complete) e
// devolve o ID do anexo criado.
func (s *Service) UploadTicketAttachment(ticketID, fileName, contentType string, data []byte) (string, error) {
	return s.UploadTicketAttachmentWithAuth(ticketID, fileName, contentType, data, CallAuth{})
}

func (s *Service) UploadTicketAttachmentWithAuth(ticketID, fileName, contentType string, data []byte, auth CallAuth) (string, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return "", fmt.Errorf("ticketId inválido")
	}
	if strings.TrimSpace(fileName) == "" || len(data) == 0 {
		return "", fmt.Errorf("arquivo inválido")
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()
	base := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/attachments"

	payload, _ := json.Marshal(map[string]any{
		"fileName":    fileName,
		"contentType": contentType,
		"sizeBytes":   len(data),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/presigned-upload", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return "", err
	}
	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(15*time.Second), req)
	if err != nil {
		return "", s.transportError("preparar anexo", err)
	}
	prepareBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(prepareBody)))
	}
	var prepared ticketPresignedUpload
	if err := json.Unmarshal(prepareBody, &prepared); err != nil || prepared.UploadURL == "" {
		return "", fmt.Errorf("resposta inválida ao preparar o anexo")
	}

	method := strings.ToUpper(strings.TrimSpace(prepared.HTTPMethod))
	if method == "" {
		method = http.MethodPut
	}
	putReq, err := http.NewRequestWithContext(ctx, method, prepared.UploadURL, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	putReq.Header.Set("Content-Type", contentType)
	putResp, err := tlsutil.NewHTTPClient(60 * time.Second).Do(putReq)
	if err != nil {
		return "", s.transportError("enviar anexo ao storage", err)
	}
	putResp.Body.Close()
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		return "", fmt.Errorf("storage recusou o upload (HTTP %d)", putResp.StatusCode)
	}

	completePayload, _ := json.Marshal(map[string]any{
		"attachmentId": prepared.AttachmentID,
		"objectKey":    prepared.ObjectKey,
		"fileName":     fileName,
		"contentType":  contentType,
		"sizeBytes":    len(data),
	})
	completeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/complete-upload", bytes.NewReader(completePayload))
	if err != nil {
		return "", err
	}
	completeReq.Header.Set("Content-Type", "application/json")
	if err := setSupportAuthHeaders(completeReq, cfg, "", auth); err != nil {
		return "", err
	}
	completeResp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(30*time.Second), completeReq)
	if err != nil {
		return "", s.transportError("confirmar anexo", err)
	}
	completeBody, _ := io.ReadAll(completeResp.Body)
	completeResp.Body.Close()
	if completeResp.StatusCode < 200 || completeResp.StatusCode >= 300 {
		return "", fmt.Errorf("%s", ticketAPIErrorMessage(completeResp.StatusCode, string(completeBody)))
	}

	s.markReachable()
	return prepared.AttachmentID, nil
}

// GetAIChatAttachmentSettings devolve a policy de anexos do CHAT IA/LLM.
// Mesma autenticação de agent do restante de /agent-auth/me; o endpoint novo
// ainda pode não existir em servidores antigos (erro => fallback no chamador).
func (s *Service) GetAIChatAttachmentSettings() (AIAttachmentSettings, error) {
	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/ai-chat/attachment-settings"
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return AIAttachmentSettings{}, err
	}
	if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.AuthToken, cfg.AgentID); err != nil {
		return AIAttachmentSettings{}, err
	}
	resp, err := tlsutil.NewHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return AIAttachmentSettings{}, s.transportError("ler configuração de anexos do chat IA", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AIAttachmentSettings{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}
	var settings AIAttachmentSettings
	if err := json.Unmarshal(body, &settings); err != nil {
		return AIAttachmentSettings{}, fmt.Errorf("resposta inválida de configuração de anexos do chat: %w", err)
	}
	s.markReachable()
	return normalizeAIAttachmentSettings(settings), nil
}

// ── Anexos de COMENTÁRIO (conversa) ───────────────────────────────────────
//
// Mesmo fluxo do anexo de chamado (prepare -> PUT -> complete), porém ligado ao
// COMENTÁRIO (EntityType "TicketComment" no backend): limites/tipos próprios
// (10 MB, imagens + PDF por padrão) e miniatura no webview.

// GetTicketCommentAttachmentSettings devolve a policy do nível conversa.
func (s *Service) GetTicketCommentAttachmentSettings() (TicketAttachmentSettings, error) {
	return s.GetTicketCommentAttachmentSettingsWithAuth(CallAuth{})
}

func (s *Service) GetTicketCommentAttachmentSettingsWithAuth(auth CallAuth) (TicketAttachmentSettings, error) {
	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/comment-attachment-settings"
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return TicketAttachmentSettings{}, err
	}
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return TicketAttachmentSettings{}, err
	}
	resp, err := tlsutil.NewHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return TicketAttachmentSettings{}, s.transportError("ler configuração de anexos de comentário", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TicketAttachmentSettings{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}
	var settings TicketAttachmentSettings
	if err := json.Unmarshal(body, &settings); err != nil {
		return TicketAttachmentSettings{}, fmt.Errorf("resposta inválida de configuração de anexos: %w", err)
	}
	s.markReachable()
	return settings, nil
}

// UploadTicketCommentAttachment sobe um anexo do COMENTÁRIO e devolve o ID.
func (s *Service) UploadTicketCommentAttachment(ticketID, commentID, fileName, contentType string, data []byte) (string, error) {
	return s.UploadTicketCommentAttachmentWithAuth(ticketID, commentID, fileName, contentType, data, CallAuth{})
}

func (s *Service) UploadTicketCommentAttachmentWithAuth(ticketID, commentID, fileName, contentType string, data []byte, auth CallAuth) (string, error) {
	ticketID = strings.TrimSpace(ticketID)
	commentID = strings.TrimSpace(commentID)
	if !guidPattern.MatchString(ticketID) || !guidPattern.MatchString(commentID) {
		return "", fmt.Errorf("identificador inválido")
	}
	if strings.TrimSpace(fileName) == "" || len(data) == 0 {
		return "", fmt.Errorf("arquivo inválido")
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()
	base := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID +
		"/comments/" + commentID + "/attachments"

	payload, _ := json.Marshal(map[string]any{
		"fileName":    fileName,
		"contentType": contentType,
		"sizeBytes":   len(data),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/presigned-upload", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return "", err
	}
	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(15*time.Second), req)
	if err != nil {
		return "", s.transportError("preparar anexo do comentário", err)
	}
	prepareBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(prepareBody)))
	}
	var prepared ticketPresignedUpload
	if err := json.Unmarshal(prepareBody, &prepared); err != nil || prepared.UploadURL == "" {
		return "", fmt.Errorf("resposta inválida ao preparar o anexo")
	}

	method := strings.ToUpper(strings.TrimSpace(prepared.HTTPMethod))
	if method == "" {
		method = http.MethodPut
	}
	putReq, err := http.NewRequestWithContext(ctx, method, prepared.UploadURL, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	putReq.Header.Set("Content-Type", contentType)
	putResp, err := tlsutil.NewHTTPClient(60 * time.Second).Do(putReq)
	if err != nil {
		return "", s.transportError("enviar anexo do comentário ao storage", err)
	}
	putResp.Body.Close()
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		return "", fmt.Errorf("storage recusou o upload (HTTP %d)", putResp.StatusCode)
	}

	completePayload, _ := json.Marshal(map[string]any{
		"attachmentId": prepared.AttachmentID,
		"objectKey":    prepared.ObjectKey,
		"fileName":     fileName,
		"contentType":  contentType,
		"sizeBytes":    len(data),
	})
	completeReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/complete-upload", bytes.NewReader(completePayload))
	if err != nil {
		return "", err
	}
	completeReq.Header.Set("Content-Type", "application/json")
	if err := setSupportAuthHeaders(completeReq, cfg, "", auth); err != nil {
		return "", err
	}
	completeResp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(30*time.Second), completeReq)
	if err != nil {
		return "", s.transportError("confirmar anexo do comentário", err)
	}
	completeBody, _ := io.ReadAll(completeResp.Body)
	completeResp.Body.Close()
	if completeResp.StatusCode < 200 || completeResp.StatusCode >= 300 {
		return "", fmt.Errorf("%s", ticketAPIErrorMessage(completeResp.StatusCode, string(completeBody)))
	}

	s.markReachable()
	return prepared.AttachmentID, nil
}

// DownloadTicketCommentAttachment baixa um anexo do comentário.
func (s *Service) DownloadTicketCommentAttachment(ticketID, commentID, attachmentID string) ([]byte, string, error) {
	return s.DownloadTicketCommentAttachmentWithAuth(ticketID, commentID, attachmentID, CallAuth{})
}

func (s *Service) DownloadTicketCommentAttachmentWithAuth(ticketID, commentID, attachmentID string, auth CallAuth) ([]byte, string, error) {
	ticketID = strings.TrimSpace(ticketID)
	commentID = strings.TrimSpace(commentID)
	attachmentID = strings.TrimSpace(attachmentID)
	if !guidPattern.MatchString(ticketID) || !guidPattern.MatchString(commentID) || !guidPattern.MatchString(attachmentID) {
		return nil, "", fmt.Errorf("identificador inválido")
	}

	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID +
		"/comments/" + commentID + "/attachments/" + attachmentID + "/download"
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return nil, "", err
	}
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return nil, "", err
	}
	resp, err := tlsutil.NewHTTPClient(60 * time.Second).Do(req)
	if err != nil {
		return nil, "", s.transportError("baixar anexo do comentário", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, "", fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	s.markReachable()
	return data, contentType, nil
}

// DownloadTicketCommentAttachmentToFile faz streaming de um anexo do comentário direto para destPath (sem carregar em RAM).
func (s *Service) DownloadTicketCommentAttachmentToFile(ticketID, commentID, attachmentID, destPath string) error {
	return s.DownloadTicketCommentAttachmentToFileWithAuth(ticketID, commentID, attachmentID, destPath, CallAuth{})
}

func (s *Service) DownloadTicketCommentAttachmentToFileWithAuth(ticketID, commentID, attachmentID, destPath string, auth CallAuth) error {
	ticketID = strings.TrimSpace(ticketID)
	commentID = strings.TrimSpace(commentID)
	attachmentID = strings.TrimSpace(attachmentID)
	if !guidPattern.MatchString(ticketID) || !guidPattern.MatchString(commentID) || !guidPattern.MatchString(attachmentID) {
		return fmt.Errorf("identificador inválido")
	}

	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID +
		"/comments/" + commentID + "/attachments/" + attachmentID + "/download"
	return s.streamDownloadToFileWithAuth(target, "baixar anexo do comentário", destPath, auth)
}

// DownloadTicketAttachmentToFile faz streaming de um anexo do chamado direto para destPath (sem carregar em RAM).
func (s *Service) DownloadTicketAttachmentToFile(ticketID, attachmentID, destPath string) error {
	return s.DownloadTicketAttachmentToFileWithAuth(ticketID, attachmentID, destPath, CallAuth{})
}

func (s *Service) DownloadTicketAttachmentToFileWithAuth(ticketID, attachmentID, destPath string, auth CallAuth) error {
	ticketID = strings.TrimSpace(ticketID)
	attachmentID = strings.TrimSpace(attachmentID)
	if !guidPattern.MatchString(ticketID) || !guidPattern.MatchString(attachmentID) {
		return fmt.Errorf("identificador inválido")
	}

	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID +
		"/attachments/" + attachmentID + "/download"
	return s.streamDownloadToFileWithAuth(target, "baixar anexo", destPath, auth)
}

func (s *Service) streamDownloadToFile(target, action, destPath string) error {
	return s.streamDownloadToFileWithAuth(target, action, destPath, CallAuth{})
}

func (s *Service) streamDownloadToFileWithAuth(target, action, destPath string, auth CallAuth) error {
	cfg := s.debugConfig()
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return err
	}
	resp, err := tlsutil.NewHTTPClient(90 * time.Second).Do(req)
	if err != nil {
		return s.transportError(action, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		s.observeAuthorization(resp, body)
		return fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}

	tmpPath := destPath + ".part"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("não foi possível criar arquivo de destino: %w", err)
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return closeErr
	}
	if n == 0 {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("anexo vazio")
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("não foi possível salvar o anexo: %w", err)
	}
	s.markReachable()
	return nil
}

// GetTicketAttachments lista os anexos do chamado na visao CONSOLIDADA
// (repositório do chamado + conversa), paginada no servidor. Antes o agent só
// enxergava os anexos de conversa grudados nos comentários; os do repositório
// nao apareciam em lugar nenhum.
func (s *Service) GetTicketAttachments(ticketID string) ([]TicketAttachment, error) {
	return s.GetTicketAttachmentsWithAuth(ticketID, CallAuth{})
}

func (s *Service) GetTicketAttachmentsWithAuth(ticketID string, auth CallAuth) ([]TicketAttachment, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return nil, fmt.Errorf("ticketId inválido")
	}

	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID +
		"/attachments/all?limit=200"
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return nil, err
	}
	resp, err := tlsutil.NewHTTPClient(20 * time.Second).Do(req)
	if err != nil {
		return nil, s.transportError("listar anexos do chamado", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}

	// O endpoint devolve CursorPageDto<T> ({ items, hasMore, nextCursor }).
	var page struct {
		Items []TicketAttachment `json:"items"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		var direct []TicketAttachment
		if err2 := json.Unmarshal(body, &direct); err2 != nil {
			return nil, fmt.Errorf("resposta inválida de anexos: %w", err)
		}
		return direct, nil
	}
	s.markReachable()
	return page.Items, nil
}

// DownloadTicketAttachment baixa um anexo do chamado (o webview nao carrega o
// token do agent, entao os bytes vem por aqui).
func (s *Service) DownloadTicketAttachment(ticketID, attachmentID string) ([]byte, string, error) {
	return s.DownloadTicketAttachmentWithAuth(ticketID, attachmentID, CallAuth{})
}

func (s *Service) DownloadTicketAttachmentWithAuth(ticketID, attachmentID string, auth CallAuth) ([]byte, string, error) {
	ticketID = strings.TrimSpace(ticketID)
	attachmentID = strings.TrimSpace(attachmentID)
	if !guidPattern.MatchString(ticketID) || !guidPattern.MatchString(attachmentID) {
		return nil, "", fmt.Errorf("identificador inválido")
	}

	cfg := s.debugConfig()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID +
		"/attachments/" + attachmentID + "/download"
	req, err := http.NewRequestWithContext(s.ctxOrBackground(), http.MethodGet, target, nil)
	if err != nil {
		return nil, "", err
	}
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return nil, "", err
	}
	resp, err := tlsutil.NewHTTPClient(60 * time.Second).Do(req)
	if err != nil {
		return nil, "", s.transportError("baixar anexo", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return nil, "", fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(body)))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	s.markReachable()
	return data, contentType, nil
}

// AddTicketComment adds a comment to a ticket.
func (s *Service) AddTicketComment(ticketID, author, content string) error {
	_ = author
	_, err := s.AddTicketCommentWithOptions(ticketID, content)
	if err != nil {
		return err
	}
	return nil
}

// CloseSupportTicket closes a ticket with optional rating/comment/final workflow state.
func (s *Service) CloseSupportTicket(ticketID string, input CloseTicketInput) (APITicket, error) {
	return s.CloseSupportTicketWithAuth(ticketID, input, CallAuth{})
}

func (s *Service) CloseSupportTicketWithAuth(ticketID string, input CloseTicketInput, auth CallAuth) (APITicket, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return APITicket{}, fmt.Errorf("ticketId inválido")
	}

	workflowStateID := strings.TrimSpace(input.WorkflowStateID)
	if workflowStateID != "" && !guidPattern.MatchString(workflowStateID) {
		return APITicket{}, fmt.Errorf("workflowStateId inválido")
	}

	if input.Rating != nil {
		if *input.Rating < 1 || *input.Rating > 5 {
			return APITicket{}, fmt.Errorf("rating inválido: informe valor entre 1 e 5")
		}
	}
	if err := s.ensureOnline("fechar chamado"); err != nil {
		s.supportLogf("fechamento bloqueado: %v", err)
		return APITicket{}, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()

	payload := map[string]any{}
	// 0 = "sem avaliação": o backend valida a nota no intervalo 1..5, então
	// só enviamos o campo quando há nota real (evita 422/erro de validação).
	if input.Rating != nil && *input.Rating > 0 {
		payload["rating"] = *input.Rating
	}
	if c := strings.TrimSpace(input.Comment); c != "" {
		// O backend (CloseAndRateMyTicketCommand) lê o campo "feedback";
		// "comment" era ignorado e a avaliação perdia a observação.
		payload["feedback"] = c
	}
	if workflowStateID != "" {
		payload["workflowStateId"] = workflowStateID
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return APITicket{}, fmt.Errorf("erro ao serializar payload de fechamento: %w", err)
	}

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/close"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return APITicket{}, fmt.Errorf("URL inválida: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newIdempotencyKey())
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return APITicket{}, err
	}

	s.supportLogf("fechando chamado %s", ticketID)
	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(15*time.Second), req)
	if err != nil {
		return APITicket{}, s.transportError("fechar chamado", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	s.observeAuthorization(resp, respBody)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return APITicket{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(respBody)))
	}

	// O /close devolve um resumo ({ticketId, closed, workflowStateId, rating}),
	// não a entidade completa. Decodificar isso como APITicket gerava um ticket
	// vazio (id "") e a UI quebrava ao renderizar o detalhe. Reler sempre os
	// detalhes garante closedAt/rating/workflowStateId atualizados.
	s.supportLogf("chamado %s fechado; buscando detalhes atualizados (%d bytes de resposta)", ticketID, len(respBody))
	ticket, err := s.GetSupportTicketDetailsWithAuth(ticketID, auth)
	if err != nil {
		return APITicket{}, err
	}
	s.supportLogf("chamado fechado com sucesso: ticketId=%s", ticket.ID)
	return ticket, nil
}

// ReopenSupportTicket reabre um chamado encerrado do agent e devolve o ticket
// atualizado. A API valida que o chamado pertence ao agent, volta ao estado
// inicial, limpa ClosedAt e descarta a avaliação anterior (reabrir invalida o
// CSAT do fechamento antigo).
func (s *Service) ReopenSupportTicket(ticketID, reason string) (APITicket, error) {
	return s.ReopenSupportTicketWithAuth(ticketID, reason, CallAuth{})
}

func (s *Service) ReopenSupportTicketWithAuth(ticketID, reason string, auth CallAuth) (APITicket, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return APITicket{}, fmt.Errorf("ticketId inválido")
	}
	if err := s.ensureOnline("reabrir chamado"); err != nil {
		s.supportLogf("reabertura bloqueada: %v", err)
		return APITicket{}, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()

	payload := map[string]any{}
	if r := strings.TrimSpace(reason); r != "" {
		// Motivo vai para o activity log da reabertura.
		payload["reason"] = r
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return APITicket{}, fmt.Errorf("erro ao serializar payload de reabertura: %w", err)
	}

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/reopen"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return APITicket{}, fmt.Errorf("URL inválida: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newIdempotencyKey())
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return APITicket{}, err
	}

	s.supportLogf("reabrindo chamado %s", ticketID)
	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(15*time.Second), req)
	if err != nil {
		return APITicket{}, s.transportError("reabrir chamado", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	s.observeAuthorization(resp, respBody)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return APITicket{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(respBody)))
	}

	ticket, err := s.GetSupportTicketDetailsWithAuth(ticketID, auth)
	if err != nil {
		return APITicket{}, err
	}
	s.supportLogf("chamado reaberto com sucesso: ticketId=%s", ticket.ID)
	return ticket, nil
}

// RateSupportTicket envia a avaliação (CSAT 1..5) e o feedback de um chamado
// encerrado, devolvendo o ticket atualizado.
func (s *Service) RateSupportTicket(ticketID string, rating int, feedback string) (APITicket, error) {
	return s.RateSupportTicketWithAuth(ticketID, rating, feedback, CallAuth{})
}

func (s *Service) RateSupportTicketWithAuth(ticketID string, rating int, feedback string, auth CallAuth) (APITicket, error) {
	ticketID = strings.TrimSpace(ticketID)
	if !guidPattern.MatchString(ticketID) {
		return APITicket{}, fmt.Errorf("ticketId inválido")
	}
	if rating < 1 || rating > 5 {
		return APITicket{}, fmt.Errorf("rating inválido: informe valor entre 1 e 5")
	}
	if err := s.ensureOnline("avaliar chamado"); err != nil {
		s.supportLogf("avaliação bloqueada: %v", err)
		return APITicket{}, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()

	payload := map[string]any{"rating": rating}
	if f := strings.TrimSpace(feedback); f != "" {
		payload["feedback"] = f
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return APITicket{}, fmt.Errorf("erro ao serializar payload de avaliação: %w", err)
	}

	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/tickets/" + ticketID + "/rating"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return APITicket{}, fmt.Errorf("URL inválida: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newIdempotencyKey())
	if err := setSupportAuthHeaders(req, cfg, "", auth); err != nil {
		return APITicket{}, err
	}

	s.supportLogf("avaliando chamado %s (rating=%d)", ticketID, rating)
	resp, err := doPostWithRetry(ctx, tlsutil.NewHTTPClient(15*time.Second), req)
	if err != nil {
		return APITicket{}, s.transportError("enviar avaliação", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	s.observeAuthorization(resp, respBody)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return APITicket{}, fmt.Errorf("%s", ticketAPIErrorMessage(resp.StatusCode, string(respBody)))
	}

	ticket, err := s.GetSupportTicketDetailsWithAuth(ticketID, auth)
	if err != nil {
		return APITicket{}, err
	}
	s.supportLogf("avaliação registrada: ticketId=%s rating=%d", ticket.ID, rating)
	return ticket, nil
}

// CloseAgentTicket closes an agent ticket via MCP tool.
func (s *Service) CloseAgentTicket(ticketID string, rating *int, comment, workflowStateID string) (json.RawMessage, error) {
	ticket, err := s.CloseSupportTicket(ticketID, CloseTicketInput{
		Rating:          rating,
		Comment:         comment,
		WorkflowStateID: workflowStateID,
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(ticket)
}

// GetAgentInfoJSON returns the agent info as JSON (for MCP tools).
func (s *Service) GetAgentInfoJSON() (json.RawMessage, error) {
	info, err := s.fetchAgentContext()
	if err != nil {
		return nil, err
	}
	return json.Marshal(info)
}

// maxListedTickets limita quantos chamados a tool list_tickets devolve a IA.
// Sem o limite, um histórico grande de chamados encerrados enchia o resultado
// (o loop de chat trunca tool results em 16 KB) e a verificação de duplicidade
// podia não enxergar o chamado aberto relevante.
const maxListedTickets = 30

// ticketListDescriptionChars limita a descrição resumida de cada chamado.
const ticketListDescriptionChars = 160

// ticketListSummary é a projeção enxuta de um chamado devolvida por
// list_tickets. Campos pesados (submissionSnapshotMarkdown, rating, ids de
// escopo) ficam de fora: o detalhe completo está em get_ticket_details.
type ticketListSummary struct {
	ID              string         `json:"id"`
	Title           string         `json:"title"`
	Description     string         `json:"description,omitempty"`
	Priority        TicketPriority `json:"priority"`
	Category        *string        `json:"category,omitempty"`
	WorkflowStateID string         `json:"workflowStateId,omitempty"`
	IsOpen          bool           `json:"isOpen"`
	CreatedAt       string         `json:"createdAt"`
	ClosedAt        *string        `json:"closedAt,omitempty"`
}

// compactTicketList devolve os chamados ABERTOS primeiro (criados mais
// recentes primeiro dentro de cada grupo), com descrição resumida e limite de
// itens. `total`, `openCount`, `returned` e `truncated` permitem à IA saber se
// o recorte ficou incompleto — sem isso ela poderia concluir, errado, que não
// existe chamado aberto sobre o assunto.
func compactTicketList(tickets []APITicket) map[string]any {
	open := make([]APITicket, 0, len(tickets))
	closed := make([]APITicket, 0, len(tickets))
	for _, t := range tickets {
		if ticketIsOpen(t) {
			open = append(open, t)
		} else {
			closed = append(closed, t)
		}
	}

	ordered := make([]APITicket, 0, len(tickets))
	ordered = append(ordered, open...)
	ordered = append(ordered, closed...)

	returned := len(ordered)
	if returned > maxListedTickets {
		returned = maxListedTickets
	}
	summaries := make([]ticketListSummary, 0, returned)
	for _, t := range ordered[:returned] {
		desc := strings.TrimSpace(t.Description)
		if r := []rune(desc); len(r) > ticketListDescriptionChars {
			desc = string(r[:ticketListDescriptionChars]) + "…"
		}
		summaries = append(summaries, ticketListSummary{
			ID:              t.ID,
			Title:           t.Title,
			Description:     desc,
			Priority:        t.Priority,
			Category:        t.Category,
			WorkflowStateID: t.WorkflowStateID,
			IsOpen:          ticketIsOpen(t),
			CreatedAt:       t.CreatedAt,
			ClosedAt:        t.ClosedAt,
		})
	}

	return map[string]any{
		"total":     len(ordered),
		"openCount": len(open),
		"returned":  len(summaries),
		"truncated": len(ordered) > len(summaries),
		"tickets":   summaries,
	}
}

// ticketIsOpen define "chamado aberto" = sem data de encerramento (ClosedAt).
// Mesma regra ensinada no prompt da IA; centralizada aqui para não divergir.
func ticketIsOpen(t APITicket) bool {
	return t.ClosedAt == nil || strings.TrimSpace(*t.ClosedAt) == ""
}

// ListAgentTickets returns agent tickets as JSON (for MCP tools).
func (s *Service) ListAgentTickets() (json.RawMessage, error) {
	result, err := s.GetSupportTicketList()
	if err != nil {
		return nil, err
	}
	// Resultado resumido e com abertos primeiro: o mesmo payload alimenta a
	// verificação de chamado duplicado feita pela IA antes de create_ticket.
	out := compactTicketList(result.Tickets)
	// `stale` avisa a IA que a lista veio do snapshot offline: dados antigos
	// não devem ser tratados como verdade absoluta na checagem de duplicidade.
	out["stale"] = result.Stale
	return json.Marshal(out)
}

// GetAgentTicketDetails returns one agent ticket as JSON (for MCP tools).
func (s *Service) GetAgentTicketDetails(ticketID string) (json.RawMessage, error) {
	ticket, err := s.GetSupportTicketDetails(ticketID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ticket)
}

// AddAgentTicketComment adds a comment to an agent ticket via MCP tool.
func (s *Service) AddAgentTicketComment(ticketID, content string) (json.RawMessage, error) {
	comment, err := s.AddTicketCommentWithOptions(ticketID, content)
	if err != nil {
		return nil, err
	}
	return json.Marshal(comment)
}

// CreateAgentTicket creates a ticket via MCP tool. templateID e os campos
// personalizados são opcionais (abertura normal continua funcionando).
func (s *Service) CreateAgentTicket(title, description string, priority int, category, templateID, departmentID, customFieldsJSON, templateAnswersJSON string) (json.RawMessage, error) {
	input := CreateTicketInput{
		Title:       title,
		Description: description,
		Priority:    priority,
		Category:    category,
		TemplateID:  templateID,
		// Departamento é obrigatório na API: define responsável (auto-atribuição)
		// e perfil/SLA do chamado.
		DepartmentID: departmentID,
	}
	if strings.TrimSpace(customFieldsJSON) != "" {
		fields := map[string]any{}
		if err := json.Unmarshal([]byte(customFieldsJSON), &fields); err != nil {
			return nil, fmt.Errorf("customFields inválido: %w", err)
		}
		input.CustomFields = fields
	}
	if strings.TrimSpace(templateAnswersJSON) != "" {
		answers := map[string]any{}
		if err := json.Unmarshal([]byte(templateAnswersJSON), &answers); err != nil {
			return nil, fmt.Errorf("templateAnswers inválido: %w", err)
		}
		input.TemplateAnswers = answers
	}
	ticket, err := s.CreateSupportTicket(input)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ticket)
}

// ListAgentTicketTemplates returns the ticket templates available to this agent.
func (s *Service) ListAgentTicketTemplates() (json.RawMessage, error) {
	if !s.featureEnabled(s.supportEnabled()) {
		s.supportLogf("suporte desabilitado pela configuração do agente")
		return json.Marshal([]TicketTemplateOption{})
	}

	info, err := s.fetchAgentContext()
	if err != nil {
		return nil, err
	}

	cfg := s.debugConfig()
	ctx := s.ctxOrBackground()
	target := apiScheme(cfg) + "://" + cfg.ApiServer + "/api/v1/agent-auth/me/ticket-templates"
	resp, err := doGetWithRetry(ctx, tlsutil.NewHTTPClient(10*time.Second), func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		if err := netutil.SetAgentAuthHeadersWithAgentID(req, cfg.AuthToken, info.AgentID); err != nil {
			return nil, err
		}
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("falha ao buscar templates de chamado: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var templates []TicketTemplateOption
	if err := json.Unmarshal(body, &templates); err != nil {
		return nil, fmt.Errorf("resposta inválida ao listar templates: %w", err)
	}
	if templates == nil {
		templates = []TicketTemplateOption{}
	}
	return json.Marshal(templates)
}

// extractStr delega para a implementação canônica do supportmeta.
func extractStr(raw map[string]any, key string) string {
	return supportmeta.ExtractStr(raw, key)
}

func (s *Service) ctxOrBackground() context.Context {
	if ctx := s.ctx(); ctx != nil {
		return ctx
	}
	return context.Background()
}
