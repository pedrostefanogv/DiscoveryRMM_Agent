package support

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"discovery/app/debug"
)

// memCacheDB é um CacheDB em memória que imita a tabela "cache" do SQLite local.
type memCacheDB struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemCacheDB() *memCacheDB { return &memCacheDB{data: map[string][]byte{}} }

func (m *memCacheDB) CacheGetJSON(key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (m *memCacheDB) CacheSetJSON(key string, value any, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	m.data[key] = raw
	return nil
}

func (m *memCacheDB) CacheDelete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

// CacheDeletePrefix torna o fake compatível com CachePurger (limpeza de escopo).
func (m *memCacheDB) CacheDeletePrefix(prefix string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key := range m.data {
		if strings.HasPrefix(key, prefix) {
			delete(m.data, key)
		}
	}
	return nil
}

// unreachableAPI devolve o host de um servidor já encerrado (conexão recusada
// imediata), simulando o agente offline sem esperar timeout de rede.
func unreachableAPI(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()
	return host
}

func offlineConfig(apiServer string) debug.Config {
	return debug.Config{ApiScheme: "http", ApiServer: apiServer, AuthToken: "mdz_test", AgentID: lifecycleAgentID}
}

// Regressão do bug relatado: offline, o agente não podia consultar chamados nem
// a base de conhecimento porque /configuration falhava ANTES de chegar ao cache.
// A identidade durável (sem expiração) deve resolver o contexto localmente.
func TestFetchAgentContext_FallsBackToStaleIdentityOffline(t *testing.T) {
	db := newMemCacheDB()
	stale := AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1", SiteID: "site-1"}
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, stale, 0); err != nil {
		t.Fatalf("preparar cache: %v", err)
	}

	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config {
		return offlineConfig(unreachableAPI(t))
	}})

	info, err := svc.GetAgentInfo()
	if err != nil {
		t.Fatalf("esperado fallback offline para a identidade, erro: %v", err)
	}
	if info.ClientID != "client-1" || info.SiteID != "site-1" {
		t.Fatalf("identidade offline inesperada: %+v", info)
	}
}

// Sem identidade durável ainda (instalação antiga), o clientId/siteId
// persistidos na configuração do agente devem cobrir o offline.
func TestFetchAgentContext_FallsBackToPersistedConfigAndPersistsIdentity(t *testing.T) {
	db := newMemCacheDB()
	svc := NewService(Options{
		DB: db,
		DebugConfig: func() debug.Config {
			return offlineConfig(unreachableAPI(t))
		},
		AgentInfoFallback: func() (AgentInfo, bool) {
			return AgentInfo{ClientID: "client-9", SiteID: "site-9"}, true
		},
	})

	info, err := svc.GetAgentInfo()
	if err != nil {
		t.Fatalf("esperado fallback pela configuração persistida, erro: %v", err)
	}
	if info.ClientID != "client-9" {
		t.Fatalf("clientId inesperado: %+v", info)
	}

	var persisted AgentInfo
	found, err := db.CacheGetJSON(agentInfoStaleCacheKey, &persisted)
	if err != nil || !found || persisted.ClientID != "client-9" {
		t.Fatalf("identidade deveria ficar durável para as próximas aberturas: found=%v err=%v %+v", found, err, persisted)
	}
}

// Offline: a listagem de chamados deve cair no snapshot local.
func TestGetSupportTickets_UsesOfflineSnapshot(t *testing.T) {
	db := newMemCacheDB()
	cfg := offlineConfig(unreachableAPI(t))
	backup := []APITicket{{ID: "t-1", Title: "Chamado em cache"}, {ID: "t-2", Title: "Outro"}}
	if err := db.CacheSetJSON(ticketListBackupKey(ticketListCacheKey(cfg)), backup, 0); err != nil {
		t.Fatalf("preparar snapshot: %v", err)
	}
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1"}, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}

	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	tickets, err := svc.GetSupportTickets()
	if err != nil {
		t.Fatalf("esperado snapshot offline de chamados, erro: %v", err)
	}
	if len(tickets) != 2 || tickets[0].ID != "t-1" {
		t.Fatalf("snapshot inesperado: %+v", tickets)
	}
}

// Toda listagem bem-sucedida deve gravar o snapshot que alimenta o offline.
func TestGetSupportTickets_PersistsOfflineSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/configuration"):
			_, _ = w.Write([]byte(`{"agentId":"` + lifecycleAgentID + `","clientId":"client-1","siteId":"site-1"}`))
		case strings.HasSuffix(r.URL.Path, "/tickets"):
			_, _ = w.Write([]byte(`[{"id":"t-1","title":"Chamado"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	if _, err := svc.GetSupportTickets(); err != nil {
		t.Fatalf("listagem online falhou: %v", err)
	}

	var stored []APITicket
	found, err := db.CacheGetJSON(ticketListBackupKey(ticketListCacheKey(cfg)), &stored)
	if err != nil || !found || len(stored) != 1 || stored[0].ID != "t-1" {
		t.Fatalf("snapshot não persistido: found=%v err=%v %+v", found, err, stored)
	}
}

// Offline: a base de conhecimento deve usar o backup local já existente, que
// antes era inalcançável porque o contexto do agente falhava primeiro.
func TestGetKnowledgeArticles_UsesOfflineBackupWithStaleIdentity(t *testing.T) {
	db := newMemCacheDB()
	cfg := offlineConfig(unreachableAPI(t))
	info := AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1", SiteID: "site-1"}
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, info, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}
	listKey := "knowledge:list:" + knowledgeCacheScope(cfg, info) + ":" + url.QueryEscape("")
	backup := []KnowledgeArticle{{ID: "k-1", Title: "Artigo offline", Content: "conteudo"}}
	if err := db.CacheSetJSON(knowledgeBackupKey(listKey), backup, 0); err != nil {
		t.Fatalf("preparar backup: %v", err)
	}

	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	articles, err := svc.GetKnowledgeArticles("")
	if err != nil {
		t.Fatalf("esperado backup offline de knowledge, erro: %v", err)
	}
	if len(articles) != 1 || articles[0].ID != "k-1" {
		t.Fatalf("backup de knowledge inesperado: %+v", articles)
	}
}

// 4xx é problema real (credencial/rota) e NÃO pode ser mascarado pelo snapshot.
func TestGetSupportTickets_DoesNotMaskAuthErrorWithSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/configuration") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"agentId":"` + lifecycleAgentID + `","clientId":"client-1","siteId":"site-1"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()

	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	if err := db.CacheSetJSON(ticketListBackupKey(ticketListCacheKey(cfg)), []APITicket{{ID: "t-1", Title: "antigo"}}, 0); err != nil {
		t.Fatalf("preparar snapshot: %v", err)
	}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	if _, err := svc.GetSupportTickets(); err == nil {
		t.Fatal("HTTP 401 deveria propagar erro em vez de servir o snapshot")
	}
}

// 5xx (servidor fora do ar) justifica o snapshot offline.
func TestGetSupportTickets_UsesSnapshotOnServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/configuration") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"agentId":"` + lifecycleAgentID + `","clientId":"client-1","siteId":"site-1"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	if err := db.CacheSetJSON(ticketListBackupKey(ticketListCacheKey(cfg)), []APITicket{{ID: "t-9", Title: "snapshot"}}, 0); err != nil {
		t.Fatalf("preparar snapshot: %v", err)
	}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	tickets, err := svc.GetSupportTickets()
	if err != nil {
		t.Fatalf("500 deveria usar o snapshot: %v", err)
	}
	if len(tickets) != 1 || tickets[0].ID != "t-9" {
		t.Fatalf("snapshot inesperado: %+v", tickets)
	}
}

// A listagem usada pela UI precisa sinalizar quando veio do snapshot offline.
func TestGetSupportTicketList_FlagsStaleFromSnapshot(t *testing.T) {
	db := newMemCacheDB()
	cfg := offlineConfig(unreachableAPI(t))
	if err := db.CacheSetJSON(ticketListBackupKey(ticketListCacheKey(cfg)), []APITicket{{ID: "t-1"}}, 0); err != nil {
		t.Fatalf("preparar snapshot: %v", err)
	}
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1"}, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	res, err := svc.GetSupportTicketList()
	if err != nil {
		t.Fatalf("listagem offline falhou: %v", err)
	}
	if !res.Stale {
		t.Fatal("snapshot offline deveria ser marcado como stale")
	}
	if len(res.Tickets) != 1 || res.Tickets[0].ID != "t-1" {
		t.Fatalf("chamados inesperados: %+v", res.Tickets)
	}
}

// Comentários precisam continuar visíveis offline (antes a conversa mostrava
// erro cru de timeout).
func TestGetTicketComments_UsesOfflineSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/comments") {
			_, _ = w.Write([]byte(`[{"id":"c-1","content":"comentario local","author":"agente"}]`))
			return
		}
		http.NotFound(w, r)
	}))
	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	if _, err := svc.GetTicketComments(lifecycleTicketID); err != nil {
		t.Fatalf("comentários online falharam: %v", err)
	}
	srv.Close()

	comments, err := svc.GetTicketComments(lifecycleTicketID)
	if err != nil {
		t.Fatalf("comentários offline deveriam vir do snapshot: %v", err)
	}
	if len(comments) != 1 || comments[0].ID != "c-1" {
		t.Fatalf("comentários inesperados: %+v", comments)
	}
}

// O detalhe do chamado também precisa abrir offline.
func TestGetSupportTicketDetails_UsesOfflineSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, lifecycleTicketID) {
			_, _ = w.Write([]byte(`{"id":"` + lifecycleTicketID + `","title":"Detalhe local"}`))
			return
		}
		http.NotFound(w, r)
	}))
	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	if _, err := svc.GetSupportTicketDetails(lifecycleTicketID); err != nil {
		t.Fatalf("detalhe online falhou: %v", err)
	}
	srv.Close()

	ticket, err := svc.GetSupportTicketDetails(lifecycleTicketID)
	if err != nil {
		t.Fatalf("detalhe offline deveria vir do snapshot: %v", err)
	}
	if ticket.ID != lifecycleTicketID || ticket.Title != "Detalhe local" {
		t.Fatalf("detalhe inesperado: %+v", ticket)
	}
}

// A listagem de knowledge precisa sinalizar a origem offline.
func TestGetKnowledgeBaseArticleList_FlagsStaleFromBackup(t *testing.T) {
	db := newMemCacheDB()
	cfg := offlineConfig(unreachableAPI(t))
	info := AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1", SiteID: "site-1"}
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, info, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}
	listKey := "knowledge:list:" + knowledgeCacheScope(cfg, info) + ":" + url.QueryEscape("")
	backup := []KnowledgeArticle{{ID: "k-1", Title: "Artigo offline", Content: "conteudo"}}
	if err := db.CacheSetJSON(knowledgeBackupKey(listKey), backup, 0); err != nil {
		t.Fatalf("preparar backup: %v", err)
	}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	res, err := svc.GetKnowledgeBaseArticleList()
	if err != nil {
		t.Fatalf("knowledge offline falhou: %v", err)
	}
	if !res.Stale {
		t.Fatal("backup offline deveria ser marcado como stale")
	}
	if len(res.Articles) != 1 || res.Articles[0].ID != "k-1" {
		t.Fatalf("artigos inesperados: %+v", res.Articles)
	}
}

// Offline o agente é somente consulta: abrir chamado e comentar são bloqueados
// antes de qualquer requisição.
func TestOffline_ReadOnlyBlocksMutations(t *testing.T) {
	db := newMemCacheDB()
	cfg := offlineConfig(unreachableAPI(t))
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1"}, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}
	if err := db.CacheSetJSON(ticketListBackupKey(ticketListCacheKey(cfg)), []APITicket{{ID: "t-1"}}, 0); err != nil {
		t.Fatalf("preparar snapshot: %v", err)
	}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	// A listagem offline marca a conexão como indisponível.
	if _, err := svc.GetSupportTicketList(); err != nil {
		t.Fatalf("listagem offline falhou: %v", err)
	}

	if _, err := svc.AddTicketCommentWithOptions(lifecycleTicketID, "oi"); !errors.Is(err, ErrOfflineReadOnly) {
		t.Fatalf("comentário offline deveria ser bloqueado: %v", err)
	}
	if _, err := svc.CreateSupportTicket(CreateTicketInput{Title: "t", Description: "d", Priority: 2}); !errors.Is(err, ErrOfflineReadOnly) {
		t.Fatalf("abertura offline deveria ser bloqueada: %v", err)
	}
	if _, err := svc.CloseSupportTicket(lifecycleTicketID, CloseTicketInput{}); !errors.Is(err, ErrOfflineReadOnly) {
		t.Fatalf("fechamento offline deveria ser bloqueado: %v", err)
	}
}

// Invalidar o contexto (transferência de site) descarta a identidade durável.
func TestInvalidateAgentContext_DropsDurableIdentity(t *testing.T) {
	db := newMemCacheDB()
	cfg := offlineConfig(unreachableAPI(t))
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1"}, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	if _, err := svc.GetAgentInfo(); err != nil {
		t.Fatalf("primeiro GetAgentInfo deveria usar o cache: %v", err)
	}
	svc.InvalidateAgentContext()

	if _, err := svc.GetAgentInfo(); err == nil {
		t.Fatal("após invalidar não deveria haver identidade offline")
	}
}

// Troca de escopo deve remover os snapshots antigos (senão o SQLite só cresce).
func TestCleanupOldTicketScope_RemovesPreviousScope(t *testing.T) {
	db := newMemCacheDB()
	oldCfg := debug.Config{ApiScheme: "http", ApiServer: "old:1", AuthToken: "t", AgentID: lifecycleAgentID}
	oldKey := ticketListBackupKey(ticketListCacheKey(oldCfg))
	if err := db.CacheSetJSON(oldKey, []APITicket{{ID: "old"}}, 0); err != nil {
		t.Fatalf("preparar snapshot antigo: %v", err)
	}
	if err := db.CacheSetJSON(ticketScopeControlKey, ticketScope(oldCfg), 0); err != nil {
		t.Fatalf("preparar escopo ativo: %v", err)
	}

	newCfg := debug.Config{ApiScheme: "http", ApiServer: "new:2", AuthToken: "t", AgentID: lifecycleAgentID}
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return newCfg }})
	svc.cleanupOldTicketScope(ticketScope(newCfg))

	var dummy []APITicket
	if found, _ := db.CacheGetJSON(oldKey, &dummy); found {
		t.Fatal("snapshot do escopo anterior deveria ter sido removido")
	}
}

// Campos personalizados do chamado também precisam abrir offline.
func TestGetTicketFields_UsesOfflineSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/fields") {
			_, _ = w.Write([]byte(`[{"definitionId":"d-1","label":"Setor","dataType":"Text","valueJson":"\"TI\""}]`))
			return
		}
		http.NotFound(w, r)
	}))
	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	if _, err := svc.GetTicketFields(lifecycleTicketID); err != nil {
		t.Fatalf("campos online falharam: %v", err)
	}
	srv.Close()

	fields, err := svc.GetTicketFields(lifecycleTicketID)
	if err != nil {
		t.Fatalf("campos offline deveriam vir do snapshot: %v", err)
	}
	if len(fields) != 1 || fields[0].Label != "Setor" {
		t.Fatalf("campos inesperados: %+v", fields)
	}
}

// Enriquecimento de uma lista vinda do backup NÃO pode disparar N detalhes remotos.
func TestKnowledgeEnrichOffline_NoNetworkCalls(t *testing.T) {
	var detailHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/knowledge/") {
			atomic.AddInt32(&detailHits, 1)
			http.Error(w, "detail unavailable", http.StatusInternalServerError)
			return
		}
		http.Error(w, "list unavailable", http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	info := AgentInfo{AgentID: lifecycleAgentID, ClientID: "client-1", SiteID: "site-1"}
	if err := db.CacheSetJSON(agentInfoStaleCacheKey, info, 0); err != nil {
		t.Fatalf("preparar identidade: %v", err)
	}
	listKey := "knowledge:list:" + knowledgeCacheScope(cfg, info) + ":" + url.QueryEscape("")
	// Artigo SEM content: seria exatamente o caso que dispara o N+1.
	backup := []KnowledgeArticle{{ID: "k-1", Title: "Sem conteudo"}}
	if err := db.CacheSetJSON(knowledgeBackupKey(listKey), backup, 0); err != nil {
		t.Fatalf("preparar backup: %v", err)
	}

	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})
	res, err := svc.GetKnowledgeBaseArticleList()
	if err != nil {
		t.Fatalf("listagem offline falhou: %v", err)
	}
	if !res.Stale || len(res.Articles) != 1 {
		t.Fatalf("esperado backup stale com 1 artigo: stale=%v artigos=%d", res.Stale, len(res.Articles))
	}
	if got := atomic.LoadInt32(&detailHits); got != 0 {
		t.Fatalf("enriquecimento offline não deveria chamar detalhes remotos (chamadas=%d)", got)
	}
}

// Cancelamento (shutdown/navegação) não pode virar "offline"; timeout sim.
func TestIsNetworkError_CancellationIsNotOffline(t *testing.T) {
	if isNetworkError(context.Canceled) {
		t.Fatal("context.Canceled não deveria ser tratado como falta de conexão")
	}
	if !isNetworkError(context.DeadlineExceeded) {
		t.Fatal("context.DeadlineExceeded deveria ser tratado como rede")
	}
}

// A limpeza de escopo do knowledge também remove as datas dos backups antigos.
func TestCleanupOldKnowledgeScope_RemovesMeta(t *testing.T) {
	db := newMemCacheDB()
	oldScope := "http:old:1:client:site:agent"
	metaKey := "knowledge:backup:meta:" + oldScope + ":" + url.QueryEscape("")
	if err := db.CacheSetJSON(metaKey, "2026-01-01T00:00:00Z", 0); err != nil {
		t.Fatalf("preparar meta: %v", err)
	}
	if err := db.CacheSetJSON(knowledgeScopeControlKey, oldScope, 0); err != nil {
		t.Fatalf("preparar escopo ativo: %v", err)
	}

	svc := NewService(Options{DB: db})
	svc.cleanupOldKnowledgeScope("http:new:2:client:site:agent")

	var ts string
	if found, _ := db.CacheGetJSON(metaKey, &ts); found {
		t.Fatal("data do backup do escopo anterior deveria ter sido removida")
	}
}

func waitForCacheKey(t *testing.T, db *memCacheDB, key string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		db.mu.Lock()
		_, ok := db.data[key]
		db.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("chave esperada não foi gravada no cache a tempo: %s", key)
}

func waitForPrefetchIdle(t *testing.T, svc *Service) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		svc.ticketsPrefetchMu.Lock()
		busy := svc.ticketsPrefetching
		svc.ticketsPrefetchMu.Unlock()
		if !busy {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("prefetch de chamados não finalizou a tempo")
}

func TestMultiUserOfflineCache_IsolatesAllTicketDataAndNeverLeaksTokens(t *testing.T) {
	const (
		ticketSharedID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		ticketAliceID  = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		ticketBobID    = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		ticketMachID   = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

		tokAlice = "eyJhbGciOiJub25lIn0.eyJzdWIiOiJjdS1hbGljZSJ9.sig_alice_secret"
		tokBob   = "eyJhbGciOiJub25lIn0.eyJzdWIiOiJjdS1ib2IifQ.sig_bob_secret"
	)

	authAlice := CallAuth{ClientUserAccessToken: tokAlice, ClientUserID: "cu-alice"}
	authBob := CallAuth{ClientUserAccessToken: tokBob, ClientUserID: "cu-bob"}
	authMachine := CallAuth{}

	var mu sync.Mutex
	seenUserHeaders := []string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		if strings.HasSuffix(p, "/configuration") {
			_, _ = w.Write([]byte(`{"agentId":"` + lifecycleAgentID + `","clientId":"client-1","siteId":"site-1"}`))
			return
		}

		userHdr := r.Header.Get("X-Client-User-Token")
		mu.Lock()
		seenUserHeaders = append(seenUserHeaders, userHdr)
		mu.Unlock()

		var actor string
		switch userHdr {
		case "Bearer " + tokAlice:
			actor = "alice"
		case "Bearer " + tokBob:
			actor = "bob"
		case "":
			actor = "machine"
		default:
			http.Error(w, "unexpected token", http.StatusUnauthorized)
			return
		}

		switch {
		case p == "/api/v1/agent-auth/me/tickets":
			switch actor {
			case "alice":
				_, _ = w.Write([]byte(`[{"id":"` + ticketAliceID + `","title":"Alice Ticket","updatedAt":"2026-01-01T00:00:00Z"},{"id":"` + ticketSharedID + `","title":"Shared Alice View","updatedAt":"2026-01-01T00:00:00Z"}]`))
			case "bob":
				_, _ = w.Write([]byte(`[{"id":"` + ticketBobID + `","title":"Bob Ticket","updatedAt":"2026-01-01T00:00:00Z"},{"id":"` + ticketSharedID + `","title":"Shared Bob View","updatedAt":"2026-01-01T00:00:00Z"}]`))
			case "machine":
				_, _ = w.Write([]byte(`[{"id":"` + ticketMachID + `","title":"Machine Ticket","updatedAt":"2026-01-01T00:00:00Z"},{"id":"` + ticketSharedID + `","title":"Shared Machine View","updatedAt":"2026-01-01T00:00:00Z"}]`))
			}
		case strings.HasSuffix(p, "/comments"):
			_, _ = w.Write([]byte(`[{"id":"c-` + actor + `","author":"` + actor + `","content":"comment for ` + actor + `","isInternal":false}]`))
		case strings.HasSuffix(p, "/fields"):
			_, _ = w.Write([]byte(`[{"definitionId":"d-1","label":"Owner","dataType":"Text","valueJson":"\"` + actor + `\""}]`))
		case strings.HasSuffix(p, "/answers"):
			_, _ = w.Write([]byte(`[{"id":"a-1","questionKey":"owner","questionLabel":"Owner","valueText":"` + actor + `"}]`))
		case strings.HasPrefix(p, "/api/v1/agent-auth/me/tickets/"):
			id := strings.TrimPrefix(p, "/api/v1/agent-auth/me/tickets/")
			_, _ = w.Write([]byte(`{"id":"` + id + `","title":"Detail ` + actor + ` ` + id[:8] + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	cfg := offlineConfig(strings.TrimPrefix(srv.URL, "http://"))
	db := newMemCacheDB()
	svc := NewService(Options{DB: db, DebugConfig: func() debug.Config { return cfg }})

	// 1. Machine fallback, Alice, and Bob all fetch online and prefetch details/comments/fields/answers.
	for _, tc := range []struct {
		name      string
		auth      CallAuth
		userScope string
		ticketID  string
	}{
		{"machine", authMachine, "machine", ticketMachID},
		{"alice", authAlice, "u:cu-alice", ticketAliceID},
		{"bob", authBob, "u:cu-bob", ticketBobID},
	} {
		list, err := svc.GetSupportTicketListWithAuth(tc.auth)
		if err != nil {
			t.Fatalf("%s online list failed: %v", tc.name, err)
		}
		if len(list.Tickets) != 2 || list.Tickets[0].ID != tc.ticketID {
			t.Fatalf("%s online list mismatch: %+v", tc.name, list.Tickets)
		}
		waitForCacheKey(t, db, ticketAnswersBackupKeyForScope(cfg, tc.ticketID, tc.userScope))
		waitForCacheKey(t, db, ticketAnswersBackupKeyForScope(cfg, ticketSharedID, tc.userScope))
		waitForPrefetchIdle(t, svc)
	}

	// Verify X-Client-User-Token was sent on HTTP requests and NEVER persisted to cache DB.
	mu.Lock()
	headersCopy := append([]string(nil), seenUserHeaders...)
	mu.Unlock()
	var sawAliceHdr, sawBobHdr, sawEmptyHdr bool
	for _, h := range headersCopy {
		switch h {
		case "Bearer " + tokAlice:
			sawAliceHdr = true
		case "Bearer " + tokBob:
			sawBobHdr = true
		case "":
			sawEmptyHdr = true
		}
	}
	if !sawAliceHdr || !sawBobHdr || !sawEmptyHdr {
		t.Fatalf("expected X-Client-User-Token headers for alice, bob, and machine; alice=%v bob=%v machine=%v", sawAliceHdr, sawBobHdr, sawEmptyHdr)
	}

	db.mu.Lock()
	for k, v := range db.data {
		if strings.Contains(k, tokAlice) || strings.Contains(k, tokBob) ||
			strings.Contains(string(v), tokAlice) || strings.Contains(string(v), tokBob) {
			db.mu.Unlock()
			t.Fatalf("user access token leaked into cache DB entry %q: %s", k, string(v))
		}
	}
	db.mu.Unlock()

	// Verify prefetch bookkeeping partitioned by userScope + ":" + ticketId.
	svc.ticketsPrefetchMu.Lock()
	_, hasSharedAlice := svc.ticketsPrefetched["u:cu-alice:"+ticketSharedID]
	_, hasSharedBob := svc.ticketsPrefetched["u:cu-bob:"+ticketSharedID]
	_, hasSharedMach := svc.ticketsPrefetched["machine:"+ticketSharedID]
	svc.ticketsPrefetchMu.Unlock()
	if !hasSharedAlice || !hasSharedBob || !hasSharedMach {
		t.Fatalf("expected distinct prefetch keys per userScope, got alice=%v bob=%v machine=%v", hasSharedAlice, hasSharedBob, hasSharedMach)
	}

	// 2. Take server offline: Bob's earlier login/prefetch must NOT wipe Alice's or machine's offline cache,
	//    and each identity sees ONLY its own cached tickets, details, comments, fields, and answers.
	srv.Close()

	checkOfflineActor := func(name string, auth CallAuth, wantTicketID, wantSharedTitle, wantActorStr, forbiddenTicketID string) {
		t.Helper()
		list, err := svc.GetSupportTicketListWithAuth(auth)
		if err != nil {
			t.Fatalf("%s offline list failed: %v", name, err)
		}
		if !list.Stale || len(list.Tickets) != 2 || list.Tickets[0].ID != wantTicketID || list.Tickets[1].Title != wantSharedTitle {
			t.Fatalf("%s offline list leaked/corrupted: %+v", name, list)
		}

		detail, err := svc.GetSupportTicketDetailsWithAuth(ticketSharedID, auth)
		if err != nil || !strings.Contains(detail.Title, wantActorStr) {
			t.Fatalf("%s offline detail mismatch: detail=%+v err=%v", name, detail, err)
		}
		comments, err := svc.GetTicketCommentsWithAuth(ticketSharedID, auth)
		if err != nil || len(comments) != 1 || comments[0].Content != "comment for "+wantActorStr {
			t.Fatalf("%s offline comments mismatch: comments=%+v err=%v", name, comments, err)
		}
		fields, err := svc.GetTicketFieldsWithAuth(ticketSharedID, auth)
		if err != nil || len(fields) != 1 || fields[0].ValueJSON == nil || *fields[0].ValueJSON != `"`+wantActorStr+`"` {
			t.Fatalf("%s offline fields mismatch: fields=%+v err=%v", name, fields, err)
		}
		answers, err := svc.GetTicketAnswersWithAuth(ticketSharedID, auth)
		if err != nil || len(answers) != 1 || answers[0].ValueText != wantActorStr {
			t.Fatalf("%s offline answers mismatch: answers=%+v err=%v", name, answers, err)
		}

		// Cross-user isolation: requesting another user's ticket ID offline must fail, never leak!
		if _, err := svc.GetSupportTicketDetailsWithAuth(forbiddenTicketID, auth); err == nil {
			t.Fatalf("%s offline detail leaked forbidden ticket %s", name, forbiddenTicketID)
		}
		if _, err := svc.GetTicketCommentsWithAuth(forbiddenTicketID, auth); err == nil {
			t.Fatalf("%s offline comments leaked forbidden ticket %s", name, forbiddenTicketID)
		}
		if _, err := svc.GetTicketFieldsWithAuth(forbiddenTicketID, auth); err == nil {
			t.Fatalf("%s offline fields leaked forbidden ticket %s", name, forbiddenTicketID)
		}
		if _, err := svc.GetTicketAnswersWithAuth(forbiddenTicketID, auth); err == nil {
			t.Fatalf("%s offline answers leaked forbidden ticket %s", name, forbiddenTicketID)
		}
	}

	checkOfflineActor("alice", authAlice, ticketAliceID, "Shared Alice View", "alice", ticketBobID)
	checkOfflineActor("bob", authBob, ticketBobID, "Shared Bob View", "bob", ticketAliceID)
	checkOfflineActor("machine", authMachine, ticketMachID, "Shared Machine View", "machine", ticketAliceID)

	// 3. Opaque token without ClientUserID or JWT sub must NEVER read or write "machine" cache.
	opaqueAuth := CallAuth{ClientUserAccessToken: "opaque-token-without-sub"}
	if _, err := svc.GetSupportTicketListWithAuth(opaqueAuth); err == nil {
		t.Fatal("opaque user token without sub must not fall back to machine offline ticket list")
	}
	if _, err := svc.GetSupportTicketDetailsWithAuth(ticketMachID, opaqueAuth); err == nil {
		t.Fatal("opaque user token without sub must not read machine offline ticket details")
	}
}
