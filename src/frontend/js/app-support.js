"use strict";

var currentTicketId = '';
var currentTicket = null;
var workflowStatesCache = null;
var workflowStatesCacheKey = '';
var workflowStatesLoadedAt = 0;
var workflowStatesById = {};
var WORKFLOW_STATES_CACHE_TTL_MS = 10 * 60 * 1000;
// Departamentos/perfis para o picker do formulario de abertura de chamado.
var ticketOptionsCache = { departments: [], workflowProfiles: [] };

// Campos do formulario de abertura fornecidos pelo SERVIDOR para o
// departamento escolhido. Nada e fixo aqui: o servidor define quais campos
// existem (e se estao visiveis) e quais opcoes cada um tem.
var ticketFormSchemaFields = [];
var ticketFormSchemaDepartmentId = '';
// Preenchimento pendente do modelo (categoria/prioridade) que chegou antes do
// schema do departamento: aplicado assim que o servidor responder.
var ticketFormSchemaPrefill = {};
// Sequencia das buscas de schema: resposta de um departamento antigo nao pode
// sobrescrever a selecao atual (usuario pode trocar rapido de departamento).
var ticketFormSchemaRequestSeq = 0;

// Requisicoes do formulario do departamento em transito (campos + schema).
// Enquanto nao terminam, o formulario esta incompleto: enviar nessa janela
// pulava a validacao dos campos obrigatorios (nao havia campo renderizado).
var ticketDepartmentFormLoads = {};
var ticketDepartmentFormLoadSeq = 0;

// Snapshot volatil da sessao: substituido a cada carga e NUNCA persistido.
var supportTicketsAll = [];

// Offline o agente opera em modo somente consulta: controles de escrita ficam
// desabilitados enquanto a listagem vier do cache.
var supportOfflineReadOnly = false;
// Autenticação corporativa do usuário final (SSO / AD Broker).
var portalAuthState = null;
var portalAuthBusy = false;
var portalAuthBarEl = null;
var portalAuthGateEl = null;
var portalAuthSelectedProviderId = '';

function portalAuthErrorIsRequired(err) {
  var s = String(err || '').toLowerCase();
  return s.indexOf('end_user_auth_required') >= 0 || s.indexOf('http 401') >= 0 && s.indexOf('autentica') >= 0;
}

function portalAuthErrorIsCrossTenant(err) {
  return String(err || '').toLowerCase().indexOf('cross_tenant_user_mismatch') >= 0;
}

function portalAuthPolicy(state) {
  return (state && state.policy) ? state.policy : {};
}

function portalAuthIsAuthenticated(state) {
  return !!(state && state.status === 'authenticated' && state.user && state.user.id);
}

function portalAuthIsRequiredMode(state) {
  var pol = portalAuthPolicy(state);
  return !!(pol.clientPortalEnabled && String(pol.agentUserAuthMode || '').toLowerCase() === 'required');
}

function portalAuthMethodBadge(state) {
  if (!portalAuthIsAuthenticated(state)) {
    return { cls: 'portal-auth-badge--machine', label: 'Sessão da máquina' };
  }
  var method = String((state.user && state.user.authMethod) || '').toLowerCase();
  if (method === 'ad_agent_asserted') {
    return { cls: 'portal-auth-badge--ad', label: 'AD Automático' };
  }
  return { cls: 'portal-auth-badge--sso', label: 'SSO Corporativo' };
}

function portalUserInitials(user) {
  var src = String((user && (user.fullName || user.email)) || 'U').trim();
  var parts = src.split(/[\s@._-]+/).filter(Boolean);
  if (!parts.length) return 'U';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0].charAt(0) + parts[1].charAt(0)).toUpperCase();
}

function ticketOriginBadgeHtml(t) {
  if (!t || !t.originKind) return '';
  var kind = String(t.originKind);
  if (kind === 'my_ticket') {
    var m = String(t.requesterAuthMethod || '').toLowerCase();
    var suffix = m === 'ad_agent_asserted' ? ' (AD)' : (m ? ' (SSO)' : '');
    return '<span class="ticket-origin-badge ticket-origin-badge--mine">' + escapeHtml('Minha conta' + suffix) + '</span>';
  }
  if (kind === 'machine_legacy') {
    return '<span class="ticket-origin-badge ticket-origin-badge--machine">Da máquina</span>';
  }
  return '';
}

function ensurePortalAuthContainers() {
  var supportPanel = document.querySelector('#supportView .support-panel');
  var statusBar = document.getElementById('supportStatusBar');
  if (!supportPanel || !statusBar) return;
  if (!portalAuthBarEl) {
    portalAuthBarEl = document.getElementById('portalAuthBar');
    if (!portalAuthBarEl) {
      portalAuthBarEl = document.createElement('div');
      portalAuthBarEl.id = 'portalAuthBar';
      portalAuthBarEl.className = 'portal-auth-bar hidden';
      statusBar.insertAdjacentElement('afterend', portalAuthBarEl);
    }
  }
  if (!portalAuthGateEl) {
    portalAuthGateEl = document.getElementById('portalAuthGate');
    if (!portalAuthGateEl) {
      portalAuthGateEl = document.createElement('div');
      portalAuthGateEl.id = 'portalAuthGate';
      portalAuthGateEl.className = 'portal-auth-gate hidden';
      portalAuthBarEl.insertAdjacentElement('afterend', portalAuthGateEl);
    }
  }
}

function updatePortalAuthGateAndControls() {
  var blockedByPolicy = portalAuthIsRequiredMode(portalAuthState) && !portalAuthIsAuthenticated(portalAuthState);
  var newBtn = document.getElementById('newTicketBtn');
  if (newBtn) {
    if (blockedByPolicy) newBtn.disabled = true;
    else if (!supportOfflineReadOnly && !supportServerDisconnected) newBtn.disabled = false;
  }
  if (!portalAuthGateEl) return;
  if (!blockedByPolicy) {
    portalAuthGateEl.classList.add('hidden');
    portalAuthGateEl.innerHTML = '';
    return;
  }
  var pol = portalAuthPolicy(portalAuthState);
  var providers = Array.isArray(pol.providers) ? pol.providers : [];
  var errText = portalAuthState && portalAuthState.lastError ? String(portalAuthState.lastError) : '';
  var desc = 'A política da empresa exige autenticação com sua conta corporativa para visualizar e abrir chamados neste computador.';
  if (errText && portalAuthErrorIsCrossTenant(errText)) {
    desc = 'A conta informada não pertence ao cliente deste computador. Entre com uma conta da organização correta.';
  }
  var btnLabel = providers.length ? 'Entrar com conta corporativa' : 'Autenticar automaticamente (AD/SSO)';
  portalAuthGateEl.innerHTML =
    '<div class="portal-auth-gate-title">Autenticação corporativa obrigatória</div>' +
    '<div class="portal-auth-gate-desc">' + escapeHtml(desc) + '</div>' +
    '<div class="portal-auth-actions">' +
      '<button id="portalAuthGateSignInBtn" class="btn primary" type="button"' + (portalAuthBusy ? ' disabled' : '') + '>' + escapeHtml(btnLabel) + '</button>' +
    '</div>';
  portalAuthGateEl.classList.remove('hidden');
  var gateBtn = document.getElementById('portalAuthGateSignInBtn');
  if (gateBtn) {
    gateBtn.addEventListener('click', function () {
      if (providers.length) handleStartPortalLogin();
      else handleTryTransparentPortalLogin();
    });
  }
}

function renderPortalAuthBar(state) {
  portalAuthState = state || null;
  ensurePortalAuthContainers();
  if (!portalAuthBarEl) return;
  var pol = portalAuthPolicy(state);
  var authed = portalAuthIsAuthenticated(state);
  var providers = Array.isArray(pol.providers) ? pol.providers : [];
  // Oculta a barra apenas quando o portal está desabilitado e não há sessão nem provedores.
  if (!pol.clientPortalEnabled && !authed && !providers.length && !(state && (state.canSilentSso || state.canAdAssert))) {
    portalAuthBarEl.classList.add('hidden');
    updatePortalAuthGateAndControls();
    return;
  }
  portalAuthBarEl.classList.remove('hidden');
  var badge = portalAuthMethodBadge(state);
  var userHtml = '';
  var actionsHtml = '';

  if (authed && state.user) {
    var displayName = state.user.fullName || state.user.email || 'Usuário autenticado';
    var email = state.user.email || '';
    userHtml =
      '<div class="portal-auth-user">' +
        '<div class="portal-auth-avatar" aria-hidden="true">' + escapeHtml(portalUserInitials(state.user)) + '</div>' +
        '<div class="portal-auth-info">' +
          '<div class="portal-auth-name-row">' +
            '<span class="portal-auth-name">' + escapeHtml(displayName) + '</span>' +
            '<span class="portal-auth-badge ' + badge.cls + '">' + escapeHtml(badge.label) + '</span>' +
          '</div>' +
          (email ? '<div class="portal-auth-email">' + escapeHtml(email) + '</div>' : '') +
        '</div>' +
      '</div>';
    actionsHtml =
      '<div class="portal-auth-actions">' +
        (providers.length ? '<button id="portalSwitchUserBtn" class="btn subtle btn-sm" type="button"' + (portalAuthBusy ? ' disabled' : '') + '>Trocar usuário</button>' : '') +
        '<button id="portalLogoutBtn" class="btn subtle btn-sm" type="button"' + (portalAuthBusy ? ' disabled' : '') + '>Sair</button>' +
      '</div>';
  } else {
    var hintUpn = pol.windowsUpn ? 'Conta Windows detectada: ' + pol.windowsUpn : 'Chamados identificados apenas pelo equipamento';
    userHtml =
      '<div class="portal-auth-user">' +
        '<div class="portal-auth-avatar" aria-hidden="true">PC</div>' +
        '<div class="portal-auth-info">' +
          '<div class="portal-auth-name-row">' +
            '<span class="portal-auth-name">Sem conta corporativa conectada</span>' +
            '<span class="portal-auth-badge ' + badge.cls + '">' + escapeHtml(badge.label) + '</span>' +
          '</div>' +
          '<div class="portal-auth-email">' + escapeHtml(hintUpn) + '</div>' +
        '</div>' +
      '</div>';

    var selectorHtml = '';
    if (providers.length > 1) {
      if (!portalAuthSelectedProviderId || !providers.some(function (p) { return p.id === portalAuthSelectedProviderId; })) {
        var def = providers.find(function (p) { return p.isDefault; }) || providers[0];
        portalAuthSelectedProviderId = def ? def.id : '';
      }
      selectorHtml = '<select id="portalProviderSelect" class="portal-auth-provider-select">' +
        providers.map(function (p) {
          var sel = p.id === portalAuthSelectedProviderId ? ' selected' : '';
          return '<option value="' + escapeHtml(p.id) + '"' + sel + '>' + escapeHtml(p.displayName || p.providerType || 'SSO') + '</option>';
        }).join('') +
      '</select>';
    }
    var signInBtn = providers.length
      ? '<button id="portalSignInBtn" class="btn primary btn-sm" type="button"' + (portalAuthBusy ? ' disabled' : '') + '>' + (portalAuthBusy ? 'Autenticando…' : 'Entrar com conta corporativa') + '</button>'
      : '';
    var ssoRetryBtn = (state && (state.canSilentSso || state.canAdAssert))
      ? '<button id="portalTryTransparentBtn" class="btn subtle btn-sm" type="button"' + (portalAuthBusy ? ' disabled' : '') + '>SSO Automático</button>'
      : '';
    actionsHtml = '<div class="portal-auth-actions">' + selectorHtml + signInBtn + ssoRetryBtn + '</div>';
  }

  portalAuthBarEl.innerHTML = userHtml + actionsHtml;

  var selEl = document.getElementById('portalProviderSelect');
  if (selEl) {
    selEl.addEventListener('change', function () {
      portalAuthSelectedProviderId = selEl.value;
    });
  }
  var signInEl = document.getElementById('portalSignInBtn');
  if (signInEl) signInEl.addEventListener('click', handleStartPortalLogin);
  var switchEl = document.getElementById('portalSwitchUserBtn');
  if (switchEl) switchEl.addEventListener('click', handleSwitchPortalUser);
  var logoutEl = document.getElementById('portalLogoutBtn');
  if (logoutEl) logoutEl.addEventListener('click', handleLogoutPortalUser);
  var transparentEl = document.getElementById('portalTryTransparentBtn');
  if (transparentEl) transparentEl.addEventListener('click', handleTryTransparentPortalLogin);

  updatePortalAuthGateAndControls();
}

function selectedPortalProviderId() {
  var pol = portalAuthPolicy(portalAuthState);
  var providers = Array.isArray(pol.providers) ? pol.providers : [];
  if (portalAuthSelectedProviderId && providers.some(function (p) { return p.id === portalAuthSelectedProviderId; })) {
    return portalAuthSelectedProviderId;
  }
  var def = providers.find(function (p) { return p.isDefault; }) || providers[0];
  return def ? def.id : '';
}

async function refreshPortalAuthBar(fetchRemote) {
  var api = appApi();
  if (!api) return;
  try {
    var st = null;
    if (fetchRemote && typeof api.RefreshPortalPolicy === 'function') {
      st = await api.RefreshPortalPolicy();
    } else if (typeof api.GetPortalAuthState === 'function') {
      st = await api.GetPortalAuthState();
    }
    if (st) renderPortalAuthBar(st);
  } catch (err) {
    if (typeof api.GetPortalAuthState === 'function') {
      try { renderPortalAuthBar(await api.GetPortalAuthState()); } catch (e) {}
    }
  }
}

async function handleStartPortalLogin() {
  var api = appApi();
  if (!api || typeof api.StartPortalLogin !== 'function' || portalAuthBusy) return;
  portalAuthBusy = true;
  renderPortalAuthBar(portalAuthState);
  try {
    var next = await api.StartPortalLogin(selectedPortalProviderId());
    renderPortalAuthBar(next);
    showToast('Autenticação corporativa concluída.', 'success');
    loadSupportTickets({ keepView: true });
  } catch (err) {
    if (portalAuthErrorIsCrossTenant(err)) {
      showToast('Conta pertence a outra organização (cross-tenant). Use uma conta válida deste cliente.', 'error');
    } else {
      showToast('Falha na autenticação SSO: ' + String(err), 'error');
    }
    await refreshPortalAuthBar(false);
  } finally {
    portalAuthBusy = false;
    renderPortalAuthBar(portalAuthState);
  }
}

async function handleTryTransparentPortalLogin() {
  var api = appApi();
  if (!api || typeof api.TryTransparentPortalLogin !== 'function' || portalAuthBusy) return;
  portalAuthBusy = true;
  renderPortalAuthBar(portalAuthState);
  try {
    var next = await api.TryTransparentPortalLogin();
    renderPortalAuthBar(next);
    if (portalAuthIsAuthenticated(next)) {
      showToast('Sessão corporativa conectada automaticamente.', 'success');
      loadSupportTickets({ keepView: true });
    } else {
      showToast('SSO automático indisponível; entre manualmente com sua conta.', 'error');
    }
  } catch (err) {
    showToast('Falha no SSO automático: ' + String(err), 'error');
  } finally {
    portalAuthBusy = false;
    renderPortalAuthBar(portalAuthState);
  }
}

async function handleSwitchPortalUser() {
  var api = appApi();
  if (!api || typeof api.SwitchPortalUser !== 'function' || portalAuthBusy) return;
  portalAuthBusy = true;
  renderPortalAuthBar(portalAuthState);
  try {
    var next = await api.SwitchPortalUser(selectedPortalProviderId());
    renderPortalAuthBar(next);
    if (typeof closeTicketDetail === 'function') closeTicketDetail();
    loadSupportTickets({ keepView: false });
    showToast('Usuário alterado com sucesso.', 'success');
  } catch (err) {
    if (portalAuthErrorIsCrossTenant(err)) {
      showToast('Conta pertence a outra organização (cross-tenant).', 'error');
    } else {
      showToast('Não foi possível trocar de usuário: ' + String(err), 'error');
    }
    await refreshPortalAuthBar(false);
  } finally {
    portalAuthBusy = false;
    renderPortalAuthBar(portalAuthState);
  }
}

async function handleLogoutPortalUser() {
  var api = appApi();
  if (!api || typeof api.LogoutPortalUser !== 'function' || portalAuthBusy) return;
  portalAuthBusy = true;
  renderPortalAuthBar(portalAuthState);
  try {
    var next = await api.LogoutPortalUser();
    renderPortalAuthBar(next);
    if (typeof closeTicketDetail === 'function') closeTicketDetail();
    loadSupportTickets({ keepView: false });
    showToast('Sessão do portal encerrada.', 'info');
  } catch (err) {
    showToast('Erro ao encerrar sessão: ' + String(err), 'error');
  } finally {
    portalAuthBusy = false;
    renderPortalAuthBar(portalAuthState);
  }
}
// Offline de TRANSPORTE (sem comunicação com o servidor), derivado dos eventos
// de conectividade: bloqueia a escrita mesmo antes de a listagem voltar do
// cache (ex.: conexão cai com a página já aberta).
var supportServerDisconnected = false;
// Data do snapshot exibida no aviso (preenchida quando a listagem veio do cache).
var supportStaleCachedAt = '';
var SUPPORT_WRITE_CONTROLS = [
  'newTicketBtn', 'submitTicketBtn', 'submitCommentBtn', 'commentInput',
  'openCloseTicketBtn', 'closeTicketBtn', 'reopenTicketBtn',
  'submitRatingBtn', 'clearRatingPanelBtn', 'clearRatingBtn',
];

function applySupportOfflineMode() {
  var offline = !!supportOfflineReadOnly || !!supportServerDisconnected;
  var portalBlocked = portalAuthIsRequiredMode(portalAuthState) && !portalAuthIsAuthenticated(portalAuthState);
  SUPPORT_WRITE_CONTROLS.forEach(function (id) {
    var el = document.getElementById(id);
    if (el) el.disabled = offline || (id === 'newTicketBtn' && portalBlocked);
  });
  // Aviso explícito no composer, além do botão desabilitado: deixa claro que
  // não é possível enviar comentário enquanto não houver comunicação.
  var hint = document.getElementById('commentOfflineHint');
  if (hint) hint.classList.toggle('hidden', !offline);
  // O botao de abrir chamado tem DUAS condicoes (online E departamento
  // escolhido): o dono do estado final e updateTicketOpenFieldsVisibility().
  updateTicketOpenFieldsVisibility();
}

function formatCacheAge(iso) {
  if (!iso) return '';
  try {
    if (typeof formatDate === 'function') {
      return formatDate(iso, '') || String(iso);
    }
  } catch (_) { /* usa o valor cru */ }
  return String(iso);
}

// Mostra/esconde o aviso e aplica o bloqueio de escrita.
function renderSupportCacheState(result) {
  var stale = !!(result && result.stale);
  supportOfflineReadOnly = stale;
  supportStaleCachedAt = stale ? (result && result.cachedAt) || '' : '';
  applySupportOfflineMode();
  updateSupportOfflineBanner();
}

// updateSupportOfflineBanner centraliza o aviso: aparece quando a listagem veio
// do cache OU quando não há comunicação com o servidor.
function updateSupportOfflineBanner() {
  var banner = document.getElementById('supportStaleBanner');
  if (!banner) return;
  var offline = !!supportOfflineReadOnly || !!supportServerDisconnected;
  if (!offline) {
    banner.classList.add('hidden');
    banner.textContent = '';
    return;
  }
  var msg;
  if (supportOfflineReadOnly) {
    // Listagem veio do snapshot: informa também a data do cache.
    msg = translate('support.staleCache');
    var when = formatCacheAge(supportStaleCachedAt);
    if (when) msg += ' ' + translate('cache.updatedAt', { time: when });
  } else {
    // Apenas transporte offline (lista ainda não recarregada do cache).
    msg = translate('support.serverOffline');
  }
  banner.textContent = msg;
  banner.classList.remove('hidden');
}

// initSupportConnectivity liga o bloqueio/aviso ao estado real de conexão
// (evento do backend, com a mesma histerese anti-flicker do indicador).
var supportConnectivityBound = false;

function initSupportConnectivity() {
  // Idempotente: initSupport pode ser reexecutado sem duplicar listeners.
  if (supportConnectivityBound) return;
  if (!(window.wails && typeof window.wails.on === 'function')) return;
  supportConnectivityBound = true;
  var handler = function (data) {
    // Evento sem "connected" booleano é IGNORADO (payload parcial/versão
    // antiga): assumir offline aqui colocava o suporte em somente-consulta
    // mesmo com o servidor no ar.
    if (!data || typeof data.connected !== 'boolean') return;
    var connected = !!data.connected;
    var shown = typeof window.__statusConnectedHysteresis === 'function'
      ? window.__statusConnectedHysteresis(connected)
      : connected;
    var wasDisconnected = supportServerDisconnected;
    supportServerDisconnected = !shown;
    applySupportOfflineMode();
    updateSupportOfflineBanner();
    // Reconectou: recarrega a lista para sair do modo somente consulta.
    if (!supportServerDisconnected && wasDisconnected && supportOfflineReadOnly) {
      loadSupportTickets({ keepView: true });
    }
  };
  window.wails.on('agent:connectivity', handler);
  window.wails.on('agent:status_snapshot', handler);
}
// Cache local id->chamado usado pelo clique no card. Chamados fechados E ja
// avaliados nao entram aqui: nao ha mais acao pendente neles (requisito de
// produto). Se um filtro explicito exibir um deles, o detalhe e buscado ao vivo.
var supportTicketsById = {};
var ticketFilters = { query: '', status: '__default', priority: 'all' };
// Evita que uma interacao com os filtros sobrescreva a mensagem de erro de
// carregamento por "nenhum chamado".
var supportTicketsLoadFailed = false;
// Filtros vivem apenas na sessão: ao iniciar o agent a lista sempre abre no
// padrão "Abertos e aguardando avaliação" (não há restauração de localStorage).

var closeTicketStarsWidget = null;
var ratingStarsWidget = null;

var priorityLabels = { 1: 'Baixa', 2: 'Media', 3: 'Alta', 4: 'Critica' };
var priorityClasses = { 1: 'p-baixa', 2: 'p-media', 3: 'p-alta', 4: 'p-critica' };

// ── Classificacao do chamado ───────────────────────────────────────────────

function resolveTicketState(ticket) {
  if (!ticket) return null;
  if (ticket.workflowState) return ticket.workflowState;
  var stateId = ticket.workflowStateId || '';
  return stateId ? (workflowStatesById[stateId] || null) : null;
}

function stateNameLooksFinal(name) {
  var normalized = String(name || '').toLowerCase();
  return normalized.indexOf('fechado') >= 0
    || normalized.indexOf('encerrado') >= 0
    || normalized.indexOf('closed') >= 0
    || normalized.indexOf('resolvido') >= 0;
}

function getTicketRating(ticket) {
  if (!ticket) return 0;
  var value = Number(ticket.rating);
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function isTicketRated(ticket) {
  return getTicketRating(ticket) > 0;
}

function ticketHasFinalState(ticket) {
  if (!ticket) return false;
  if (ticket.closedAt) return true;
  var state = resolveTicketState(ticket);
  if (state && state.isFinal) return true;
  if (state && stateNameLooksFinal(state.name)) return true;
  // Ultimo recurso: sem estados carregados, uma avaliacao registrada implica
  // que o chamado passou por fechamento.
  return isTicketRated(ticket);
}

function isTicketClosed(ticket) {
  return ticketHasFinalState(ticket);
}

function isTicketAwaitingRating(ticket) {
  return isTicketClosed(ticket) && !isTicketRated(ticket);
}

function ticketStatusInfo(t) {
  var rootStyles = getComputedStyle(document.documentElement);
  var fallbackColor = rootStyles.getPropertyValue('--success').trim() || '#2d7a44';
  var closedColor = rootStyles.getPropertyValue('--muted').trim() || fallbackColor;
  var state = resolveTicketState(t);
  if (state) {
    return {
      name: (state.name) ? state.name : translate('support.defaultOpenStatus'),
      color: (state.color) ? state.color : fallbackColor,
      isFinal: ticketHasFinalState(t)
    };
  }
  if (ticketHasFinalState(t)) {
    return { name: translate('support.closedStatus'), color: closedColor, isFinal: true };
  }
  return { name: translate('support.defaultOpenStatus'), color: fallbackColor, isFinal: false };
}

function ticketLastActivityText(t) {
  if (t.closedAt) return translate('support.closedAt', { date: formatDate(t.closedAt, '') });
  if (t.updatedAt && t.updatedAt !== t.createdAt) return translate('support.updatedAt', { date: formatDate(t.updatedAt, '') });
  return '';
}

// ── Ordenacao e filtros ────────────────────────────────────────────────────

function ticketClosedTimestamp(t) {
  var raw = t && (t.closedAt || t.updatedAt || t.createdAt);
  var ts = raw ? Date.parse(raw) : NaN;
  return Number.isFinite(ts) ? ts : 0;
}

function ticketCreatedTimestamp(t) {
  var ts = t && t.createdAt ? Date.parse(t.createdAt) : NaN;
  return Number.isFinite(ts) ? ts : 0;
}

// Grupos: 0 = fechado aguardando avaliacao, 1 = aberto, 2 = fechado e avaliado.
function ticketSortGroup(t) {
  if (isTicketAwaitingRating(t)) return 0;
  if (!isTicketClosed(t)) return 1;
  return 2;
}

function compareTickets(a, b) {
  var groupA = ticketSortGroup(a);
  var groupB = ticketSortGroup(b);
  if (groupA !== groupB) return groupA - groupB;
  // Fechados aguardando avaliacao: mais antigos primeiro.
  if (groupA === 0) return ticketClosedTimestamp(a) - ticketClosedTimestamp(b);
  // Abertos: mais recentes primeiro.
  if (groupA === 1) return ticketCreatedTimestamp(b) - ticketCreatedTimestamp(a);
  // Fechados e avaliados: mais recentes primeiro.
  return ticketClosedTimestamp(b) - ticketClosedTimestamp(a);
}

function sortTickets(list) {
  return (list || []).slice().sort(function (a, b) {
    var cmp = compareTickets(a, b);
    if (cmp !== 0) return cmp;
    return String(a.id || '').localeCompare(String(b.id || ''));
  });
}

function normalizeSearchText(value) {
  var text = String(value == null ? '' : value).toLowerCase();
  try {
    if (typeof text.normalize === 'function') {
      text = text.normalize('NFD').replace(/[\u0300-\u036f]/g, '');
    }
  } catch (e) {
    // mantem o texto original (ambiente sem String.normalize)
  }
  return text;
}

// Termos da busca: cada palavra e um termo. Todos precisam estar presentes
// (AND), em QUALQUER ordem/posicao — "erro sistema" e "sistema erro" dao o
// mesmo resultado.
function ticketSearchTerms() {
  return normalizeSearchText(ticketFilters.query)
    .split(/\s+/)
    .filter(function (term) { return term.length > 0; });
}

function ticketMatchesQuery(ticket, terms) {
  if (!terms || !terms.length) return true;
  var state = resolveTicketState(ticket);
  var haystack = normalizeSearchText([
    ticket.title,
    ticket.description,
    ticket.category,
    ticket.id,
    ticket.id ? String(ticket.id).substring(0, 8) : '',
    state ? state.name : ''
  ].join(' '));
  return terms.every(function (term) { return haystack.indexOf(term) >= 0; });
}

// Normaliza preservando o COMPRIMENTO (ponto a ponto), para mapear os indices
// do texto original na hora de destacar os termos.
function foldSearchTextPreserveLength(text) {
  var raw = String(text == null ? '' : text);
  var out = '';
  for (var i = 0; i < raw.length; i++) {
    var ch = raw.charAt(i);
    var base = ch;
    try {
      if (typeof ch.normalize === 'function') {
        var decomposed = ch.normalize('NFD').replace(/[\u0300-\u036f]/g, '');
        if (decomposed.length) base = decomposed.charAt(0);
      }
    } catch (e) {
      // mantem o caractere original
    }
    out += base.toLowerCase();
  }
  return out;
}

// Destaca (com <mark>) os termos encontrados no texto, sem quebrar o escape.
function highlightSearchTerms(text, terms) {
  var raw = text == null ? '' : String(text);
  if (!raw || !terms || !terms.length) return escapeHtml(raw);

  var folded = foldSearchTextPreserveLength(raw);
  var ranges = [];
  terms.forEach(function (term) {
    if (!term) return;
    var from = 0;
    while (from + term.length <= folded.length) {
      var idx = folded.indexOf(term, from);
      if (idx < 0) break;
      ranges.push([idx, idx + term.length]);
      from = idx + Math.max(1, term.length);
    }
  });
  if (!ranges.length) return escapeHtml(raw);

  ranges.sort(function (a, b) { return a[0] - b[0]; });
  var merged = [];
  ranges.forEach(function (range) {
    var last = merged[merged.length - 1];
    if (last && range[0] <= last[1]) {
      if (range[1] > last[1]) last[1] = range[1];
    } else {
      merged.push([range[0], range[1]]);
    }
  });

  var html = '';
  var cursor = 0;
  merged.forEach(function (range) {
    html += escapeHtml(raw.slice(cursor, range[0]));
    html += '<mark class="search-hit">' + escapeHtml(raw.slice(range[0], range[1])) + '</mark>';
    cursor = range[1];
  });
  html += escapeHtml(raw.slice(cursor));
  return html;
}

// Trecho da descricao em volta do primeiro termo encontrado, para o card
// mostrar ONDE a busca casou quando o termo nao aparece no titulo/categoria.
function descriptionSnippet(description, terms) {
  var raw = description == null ? '' : String(description);
  if (!raw || !terms || !terms.length) return '';
  var folded = foldSearchTextPreserveLength(raw);
  var at = -1;
  var matchLength = 0;
  terms.forEach(function (term) {
    if (!term) return;
    var idx = folded.indexOf(term);
    if (idx >= 0 && (at < 0 || idx < at)) {
      at = idx;
      matchLength = term.length;
    }
  });
  if (at < 0) return '';

  var matchEnd = at + matchLength;
  var sliceStart = Math.max(0, at - 60);
  var sliceEnd = Math.min(raw.length, at + 90);
  var snippet = raw.slice(sliceStart, sliceEnd);

  // Corte em limite de palavra, mas nunca removendo o trecho que casou (senao
  // o destaque sumiria do snippet).
  if (sliceStart > 0) {
    var firstSpace = snippet.indexOf(' ');
    if (firstSpace > 0 && sliceStart + firstSpace + 1 <= at) {
      snippet = snippet.slice(firstSpace + 1);
      sliceStart = sliceStart + firstSpace + 1;
    }
  }
  if (sliceEnd < raw.length) {
    var lastSpace = snippet.lastIndexOf(' ');
    if (lastSpace > 0 && sliceStart + lastSpace >= matchEnd) {
      snippet = snippet.slice(0, lastSpace);
      sliceEnd = sliceStart + lastSpace;
    }
  }
  return (sliceStart > 0 ? '…' : '') + snippet.trim() + (sliceEnd < raw.length ? '…' : '');
}

function ticketMatchesStatusFilter(ticket, status) {
  if (!status || status === '__default') return !(isTicketClosed(ticket) && isTicketRated(ticket));
  if (status === '__awaiting') return isTicketAwaitingRating(ticket);
  if (status === '__open') return !isTicketClosed(ticket);
  if (status === '__closed') return isTicketClosed(ticket);
  if (status === '__all') return true;
  var stateId = ticket.workflowStateId || (ticket.workflowState ? ticket.workflowState.id : '');
  return stateId === status;
}

function filterTickets(list) {
  var terms = ticketSearchTerms();
  return (list || []).filter(function (t) {
    if (!ticketMatchesStatusFilter(t, ticketFilters.status)) return false;
    if (ticketFilters.priority !== 'all' && String(t.priority) !== String(ticketFilters.priority)) return false;
    return ticketMatchesQuery(t, terms);
  });
}

function buildStatusFilterOptions(states) {
  var options = [
    { value: '__default', label: translate('support.filterDefault') },
    { value: '__awaiting', label: translate('support.filterAwaiting') },
    { value: '__open', label: translate('support.filterOpenOnly') },
    { value: '__closed', label: translate('support.filterClosedOnly') },
    { value: '__all', label: translate('support.filterAll') }
  ];
  (states || []).forEach(function (s) {
    if (!s || !s.id) return;
    options.push({ value: s.id, label: s.name || s.id.substring(0, 8) });
  });
  return options;
}

function renderTicketFilterControls(states) {
  if (ticketStatusFilterEl) {
    var options = buildStatusFilterOptions(states);
    ticketStatusFilterEl.innerHTML = options.map(function (o) {
      return '<option value="' + escapeHtmlAttr(o.value) + '">' + escapeHtml(o.label) + '</option>';
    }).join('');
    var previousStatus = ticketFilters.status || '__default';
    var current = previousStatus;
    if (!options.some(function (o) { return o.value === current; })) current = '__default';
    ticketFilters.status = current;
    ticketStatusFilterEl.value = current;
    if (previousStatus !== current) updateTicketFiltersToggle();
  }
  if (ticketPriorityFilterEl) {
    if (!ticketPriorityFilterEl.options.length) {
      var priorityOptions = [{ value: 'all', label: translate('support.filterAllPriorities') }];
      [1, 2, 3, 4].forEach(function (p) {
        priorityOptions.push({ value: String(p), label: ticketPriorityLabel(p) });
      });
      ticketPriorityFilterEl.innerHTML = priorityOptions.map(function (o) {
        return '<option value="' + escapeHtmlAttr(o.value) + '">' + escapeHtml(o.label) + '</option>';
      }).join('');
    }
    if (['all', '1', '2', '3', '4'].indexOf(String(ticketFilters.priority)) < 0) {
      ticketFilters.priority = 'all';
    }
    ticketPriorityFilterEl.value = ticketFilters.priority || 'all';
  }
}

function clearTicketFilters() {
  ticketFilters.query = '';
  ticketFilters.status = '__default';
  ticketFilters.priority = 'all';
  if (ticketSearchInputEl) ticketSearchInputEl.value = '';
  if (ticketStatusFilterEl) ticketStatusFilterEl.value = '__default';
  if (ticketPriorityFilterEl) ticketPriorityFilterEl.value = 'all';
  renderSupportTicketList(supportTicketsAll);
  updateTicketFiltersToggle();
}

// Algum filtro fora do padrao? (mantem o icone destacado mesmo recolhido)
function hasActiveTicketFilters() {
  return !!ticketFilters.query
    || ticketFilters.priority !== 'all'
    || (!!ticketFilters.status && ticketFilters.status !== '__default');
}

function updateTicketFiltersToggle() {
  if (toggleTicketFiltersBtnEl) {
    toggleTicketFiltersBtnEl.classList.toggle('active', hasActiveTicketFilters());
  }
}

function setTicketFiltersPanelVisible(visible) {
  if (!ticketFiltersPanelEl) return;
  ticketFiltersPanelEl.classList.toggle('hidden', !visible);
  if (toggleTicketFiltersBtnEl) {
    toggleTicketFiltersBtnEl.setAttribute('aria-expanded', String(visible));
    toggleTicketFiltersBtnEl.classList.toggle('open', visible);
  }
}

function toggleTicketFiltersPanel() {
  if (!ticketFiltersPanelEl) return;
  setTicketFiltersPanelVisible(ticketFiltersPanelEl.classList.contains('hidden'));
}

// ── Modal de fechamento ────────────────────────────────────────────────────

function showCloseTicketModal() {
  if (closeTicketModalEl) closeTicketModalEl.classList.remove('hidden');
  resetRating();
}

function hideCloseTicketModal() {
  if (closeTicketModalEl) closeTicketModalEl.classList.add('hidden');
}

function showSupportList() {
  if (supportListViewEl) supportListViewEl.classList.remove("hidden");
  if (supportDetailViewEl) supportDetailViewEl.classList.add("hidden");
  if (supportNewTicketViewEl) supportNewTicketViewEl.classList.add("hidden");
  if (supportStatusBarEl) supportStatusBarEl.classList.remove("hidden");
}

function showSupportDetail() {
  if (supportListViewEl) supportListViewEl.classList.add("hidden");
  if (supportDetailViewEl) supportDetailViewEl.classList.remove("hidden");
  if (supportNewTicketViewEl) supportNewTicketViewEl.classList.add("hidden");
  if (supportStatusBarEl) supportStatusBarEl.classList.add("hidden");
}

function clearNewTicketKbSuggestions() {
  var box = document.getElementById('newTicketKbSuggestions');
  if (!box) return;
  box.innerHTML = '';
  box.classList.add('hidden');
}

var newTicketKbDebounceTimer = null;
var newTicketKbLoadingPromise = null;

function renderNewTicketKbSuggestions(articles) {
  var box = document.getElementById('newTicketKbSuggestions');
  if (!box) return;
  if (!Array.isArray(articles) || articles.length === 0) {
    clearNewTicketKbSuggestions();
    return;
  }
  box.innerHTML = '';
  var header = document.createElement('div');
  header.style.cssText = 'font-size:11px;font-weight:600;color:var(--text-muted);margin-bottom:6px;';
  header.textContent = 'Artigos que podem ajudar:';
  box.appendChild(header);

  articles.slice(0, 3).forEach(function (article) {
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.style.cssText = 'display:block;width:100%;text-align:left;padding:5px 8px;margin-bottom:4px;border-radius:6px;border:1px solid var(--border,rgba(255,255,255,0.08));background:transparent;color:var(--text-primary,inherit);font-size:12px;cursor:pointer;';
    btn.textContent = article.title || 'Artigo da Base de Conhecimento';
    btn.addEventListener('click', function () {
      var kbTab = document.getElementById('tabKnowledge');
      if (kbTab) kbTab.click();
      if (typeof openKnowledgeArticleById === 'function' && article.id) {
        openKnowledgeArticleById(article.id);
      }
    });
    box.appendChild(btn);
  });
  box.classList.remove('hidden');
}

function scheduleNewTicketKbSuggestions(rawQuery) {
  if (newTicketKbDebounceTimer) {
    clearTimeout(newTicketKbDebounceTimer);
    newTicketKbDebounceTimer = null;
  }
  var query = String(rawQuery || '').trim();
  if (query.length < 3) {
    clearNewTicketKbSuggestions();
    return;
  }
  newTicketKbDebounceTimer = setTimeout(async function () {
    try {
      if (typeof knowledgeArticles !== 'undefined' && Array.isArray(knowledgeArticles) && knowledgeArticles.length === 0 && typeof loadKnowledgeBase === 'function') {
        if (!newTicketKbLoadingPromise) {
          newTicketKbLoadingPromise = Promise.resolve(loadKnowledgeBase()).finally(function () {
            newTicketKbLoadingPromise = null;
          });
        }
        await newTicketKbLoadingPromise;
      }
      if (typeof filterKnowledgeArticles === 'function') {
        var matches = filterKnowledgeArticles(query);
        renderNewTicketKbSuggestions(matches);
      }
    } catch (e) {
      // Silencioso: sugestao de KB e opcional
    }
  }, 300);
}

function updateSupportTabBadge(tickets) {
  var badge = document.getElementById('tabSupportBadge');
  if (!badge) return;
  var list = Array.isArray(tickets) ? tickets : [];
  var openCount = list.filter(function (t) {
    if (!t) return false;
    var st = String(t.status || t.workflowStateName || '').toLowerCase();
    return !t.closedAt && st !== 'closed' && st !== 'fechado' && st !== 'resolved' && st !== 'resolvido' && st !== 'cancelled' && st !== 'cancelado';
  }).length;
  if (openCount > 0) {
    badge.textContent = openCount > 99 ? '99+' : String(openCount);
    badge.classList.remove('hidden');
  } else {
    badge.textContent = '';
    badge.classList.add('hidden');
  }
}

function showNewTicketForm() {
  if (supportListViewEl) supportListViewEl.classList.add("hidden");
  if (supportDetailViewEl) supportDetailViewEl.classList.add("hidden");
  if (supportNewTicketViewEl) supportNewTicketViewEl.classList.remove("hidden");
  // O cabecalho unificado (busca/filtros/acoes) nao faz sentido no formulario.
  if (supportStatusBarEl) supportStatusBarEl.classList.add("hidden");
  hideTicketFormStatus();
  clearNewTicketKbSuggestions();
  // Reabrir o formulario comeca limpo: o departamento e escolhido de novo e e
  // ele que libera os demais campos (modelo/campos do servidor/descricao).
  var departmentSelect = document.getElementById('ticketDepartment');
  if (departmentSelect) departmentSelect.value = '';
  clearTicketOpenFields();
  updateTicketOpenFieldsVisibility();
  // Campos do departamento sao recarregados a cada abertura do formulario
  // (evita cache velho quando um campo e adicionado no servidor).
  departmentFieldsCache = {};
  // Sem departamento selecionado o modelo fica desabilitado.
  renderTicketTemplateOptions();
  loadTicketOptions();
  loadTicketTemplates();
}

function escapeOptionLabel(value) {
  var el = document.createElement('div');
  el.textContent = value == null ? '' : String(value);
  return el.innerHTML;
}

// Carrega os departamentos do cliente do agente para o formulario. Sem
// departamento o servidor nao calcula SLA. O perfil de workflow deixou de ser
// informado na abertura (o servidor aplica o padrao do departamento).
function loadTicketOptions() {
  var api = appApi();
  if (!api || typeof api.GetTicketOptions !== 'function') return;
  api.GetTicketOptions().then(function (options) {
    ticketOptionsCache = options || { departments: [], workflowProfiles: [] };
    var deptSelect = document.getElementById('ticketDepartment');
    if (deptSelect) {
      var html = '<option value="">' + escapeHtml(translate('support.select')) + '</option>';
      (ticketOptionsCache.departments || []).forEach(function (d) {
        html += '<option value="' + escapeHtmlAttr(d.id) + '">' + escapeOptionLabel(d.name) + '</option>';
      });
      deptSelect.innerHTML = html;
    }
    // Reconstruir a lista zera a selecao: reaplica o gating e descarta um
    // schema que tenha ficado de um departamento anterior.
    updateTicketOpenFieldsVisibility();
    if (!selectedDepartmentId()) clearTicketFormSchema();
  }).catch(function (err) {
    console.warn('[support] falha ao carregar departamentos:', err);
  });
}

// ── Schema do formulario de abertura (fornecido pelo servidor) ─────────────
//
// O agent NAO tem lista fixa de campos/opcoes. Depois que o usuario escolhe o
// departamento, buscamos o schema do departamento no servidor e renderizamos
// exatamente o que vier: campos invisiveis (ou sem opcoes) nao aparecem. Assim,
// cada departamento pode ter campos e opcoes diferentes (modelos ativos e
// historico do proprio departamento).

function ticketSchemaFieldInputId(key) {
  return 'ticketSchemaField_' + String(key || '');
}

function ticketSchemaFieldIsVisible(field) {
  if (!field || !field.key) return false;
  if (field.visible === false) return false;
  var type = String(field.type || 'select').toLowerCase();
  if (type === 'select') {
    return Array.isArray(field.options) && field.options.length > 0;
  }
  return true;
}

function renderTicketFormSchema(schema) {
  var container = document.getElementById('ticketFormSchemaFields');
  var received = schema && Array.isArray(schema.fields) ? schema.fields : [];
  ticketFormSchemaFields = received.filter(ticketSchemaFieldIsVisible);
  if (!container) return;

  var html = '';
  ticketFormSchemaFields.forEach(function (field) {
    var id = ticketSchemaFieldInputId(field.key);
    var type = String(field.type || 'select').toLowerCase();
    var options = Array.isArray(field.options) ? field.options : [];
    var defaultValue = field.defaultValue == null ? '' : String(field.defaultValue);

    html += '<div class="form-field">';
    html += '<label for="' + escapeHtmlAttr(id) + '">' + escapeOptionLabel(field.label || field.key);
    if (field.required) html += ' *';
    html += '</label>';

    if (type === 'select') {
      html += '<select id="' + escapeHtmlAttr(id) + '">';
      html += '<option value="">' + escapeHtml(translate('support.select')) + '</option>';
      options.forEach(function (option) {
        var value = option && option.value != null ? String(option.value) : '';
        var label = option && option.label ? String(option.label) : value;
        html += '<option value="' + escapeHtmlAttr(value) + '"' +
          (value === defaultValue ? ' selected' : '') + '>' + escapeOptionLabel(label) + '</option>';
      });
      html += '</select>';
    } else if (type === 'textarea') {
      html += '<textarea id="' + escapeHtmlAttr(id) + '" rows="3"></textarea>';
    } else {
      html += '<input id="' + escapeHtmlAttr(id) + '" type="text"';
      if (defaultValue) html += ' value="' + escapeHtmlAttr(defaultValue) + '"';
      html += '/>';
    }
    html += '</div>';
  });

  container.innerHTML = html;
  container.classList.toggle('hidden', ticketFormSchemaFields.length === 0);
  container.classList.toggle('form-row-single', ticketFormSchemaFields.length === 1);

  // Modelo escolhido antes da resposta da API: aplica o preenchimento que
  // ficou na fila agora que os campos existem.
  Object.keys(ticketFormSchemaPrefill).forEach(function (key) {
    applyTicketFormSchemaValue(key, ticketFormSchemaPrefill[key]);
  });
}

function readTicketFormSchemaValue(key) {
  var el = document.getElementById(ticketSchemaFieldInputId(key));
  if (!el) return '';
  return String(el.value == null ? '' : el.value).trim();
}

// Aplica um valor no campo do schema, se ele ja estiver renderizado. Valor
// fora da lista do servidor (modelo com categoria propria) entra como opcao
// extra para nao ser perdido.
function applyTicketFormSchemaValue(key, value) {
  var el = document.getElementById(ticketSchemaFieldInputId(key));
  if (!el) return false;
  var next = String(value);
  if (el.tagName === 'SELECT') {
    var found = false;
    for (var i = 0; i < el.options.length; i++) {
      if (el.options[i].value === next) { found = true; break; }
    }
    if (!found) {
      var option = document.createElement('option');
      option.value = next;
      option.textContent = next;
      el.appendChild(option);
    }
  }
  el.value = next;
  return true;
}

// Preenchimento vindo do modelo (categoria/prioridade). Fica na fila mesmo que
// os campos ainda nao existam (schema do departamento em transito).
function setTicketFormSchemaValue(key, value) {
  if (!key || value == null || value === '') return;
  ticketFormSchemaPrefill[key] = String(value);
  applyTicketFormSchemaValue(key, value);
}

function collectTicketFormSchemaMissing() {
  var missing = [];
  ticketFormSchemaFields.forEach(function (field) {
    if (!field.required) return;
    if (readTicketFormSchemaValue(field.key) === '') missing.push(field.label || field.key);
  });
  return missing;
}

function clearTicketFormSchema() {
  ticketFormSchemaRequestSeq += 1;
  ticketFormSchemaDepartmentId = '';
  ticketFormSchemaPrefill = {};
  renderTicketFormSchema(null);
}

function clearTicketOpenFields() {
  if (ticketTemplateSelectEl) ticketTemplateSelectEl.value = '';
  lastAppliedTemplateId = '';
  clearTicketTemplateExtra();
  clearDepartmentFields();
  clearTicketFormSchema();
}

// Mostra o restante do formulario (modelo, titulo, campos do servidor,
// descricao e envio) somente com departamento escolhido. Sem departamento o
// servidor nao calcula SLA e nao ha schema para renderizar.
// Controle das requisicoes do formulario do departamento (campos + schema).
function beginTicketDepartmentFormLoad(departmentId) {
  var id = ++ticketDepartmentFormLoadSeq;
  ticketDepartmentFormLoads[id] = String(departmentId || '');
  updateTicketOpenFieldsVisibility();
  return id;
}

function endTicketDepartmentFormLoad(id) {
  delete ticketDepartmentFormLoads[id];
  updateTicketOpenFieldsVisibility();
}

// Um departamento com carga em transito nao pode liberar o envio: sem os
// campos renderizados a validacao de obrigatorios nao tem o que validar.
function ticketDepartmentFormIsLoading(departmentId) {
  var current = String(departmentId || '');
  for (var id in ticketDepartmentFormLoads) {
    if (ticketDepartmentFormLoads[id] === current) return true;
  }
  return false;
}

function renderTextWithLinks(container, text) {
  if (!container) return;
  var raw = String(text || '');
  container.textContent = '';
  if (!raw) return;
  var re = /(https?:\/\/[^\s<>"')]+)/g;
  var last = 0;
  var m;
  while ((m = re.exec(raw)) !== null) {
    if (m.index > last) {
      container.appendChild(document.createTextNode(raw.slice(last, m.index)));
    }
    var url = m[1];
    var a = document.createElement('a');
    a.href = url;
    a.textContent = url;
    a.className = 'support-inline-link';
    a.rel = 'noopener noreferrer';
    a.addEventListener('click', function (ev) {
      ev.preventDefault();
      if (window.wails && typeof window.wails.openURL === 'function') {
        window.wails.openURL(url);
      } else {
        window.open(url, '_blank', 'noopener');
      }
    });
    container.appendChild(a);
    last = re.lastIndex;
  }
  if (last < raw.length) {
    container.appendChild(document.createTextNode(raw.slice(last)));
  }
}

function updateTicketOpenFieldsVisibility() {
  var departmentId = selectedDepartmentId();
  var hasDepartment = !!departmentId;
  var section = document.getElementById('ticketOpenFields');
  if (section) section.classList.toggle('hidden', !hasDepartment);
  var loading = hasDepartment && ticketDepartmentFormIsLoading(departmentId);
  if (section) {
    var loader = document.getElementById('ticketDeptLoadingHint');
    if (loading) {
      if (!loader) {
        loader = document.createElement('div');
        loader.id = 'ticketDeptLoadingHint';
        loader.className = 'meta';
        loader.textContent = 'Carregando campos do departamento...';
        section.insertBefore(loader, section.firstChild);
      }
    } else if (loader) {
      loader.remove();
    }
  }
  var btn = document.getElementById('submitTicketBtn');
  if (btn) {
    var offline = !!supportOfflineReadOnly || !!supportServerDisconnected;
    btn.disabled = !hasDepartment || offline || loading;
  }
}

function loadTicketDepartmentFormSchema(departmentId) {
  var api = appApi();
  if (!departmentId || !api || typeof api.GetTicketDepartmentFormSchema !== 'function') {
    clearTicketFormSchema();
    return;
  }
  // Mesmo departamento ja renderizado: nao repete o round-trip (reabrir o
  // formulario com o departamento ja escolhido).
  if (ticketFormSchemaDepartmentId === departmentId && ticketFormSchemaFields.length) return;
  ticketFormSchemaRequestSeq += 1;
  var seq = ticketFormSchemaRequestSeq;
  var loadId = beginTicketDepartmentFormLoad(departmentId);
  api.GetTicketDepartmentFormSchema(departmentId).then(function (schema) {
    // Resposta de um departamento ja trocado nao pode sobrescrever a tela.
    if (seq !== ticketFormSchemaRequestSeq || selectedDepartmentId() !== departmentId) return;
    ticketFormSchemaDepartmentId = departmentId;
    renderTicketFormSchema(schema);
  }).catch(function (err) {
    if (seq !== ticketFormSchemaRequestSeq) return;
    console.warn('[support] falha ao carregar o formulario do departamento:', err);
    clearTicketFormSchema();
  }).finally(function () {
    endTicketDepartmentFormLoad(loadId);
  });
}

// ── Modelos (templates) de abertura de chamado ─────────────────────────────

var ticketTemplatesCache = [];

function templatePriorityToInt(priority) {
  var map = {
    '1': 1, 'low': 1, 'baixa': 1,
    '2': 2, 'medium': 2, 'media': 2, 'média': 2,
    '3': 3, 'high': 3, 'alta': 3,
    '4': 4, 'critical': 4, 'critica': 4, 'crítica': 4
  };
  return map[String(priority || '').trim().toLowerCase()] || 0;
}

function loadTicketTemplates() {
  var api = appApi();
  if (!api || typeof api.GetTicketTemplates !== 'function' || !ticketTemplateSelectEl) return;
  api.GetTicketTemplates().then(function (templates) {
    ticketTemplatesCache = Array.isArray(templates) ? templates : [];
    renderTicketTemplateOptions();
  }).catch(function (err) {
    console.warn('[support] falha ao carregar modelos de chamado:', err);
    renderTicketTemplateOptions();
  });
}

// O departamento vem primeiro: o modelo so fica disponivel depois dele e a
// lista e filtrada pelo departamento (modelos sem departamento valem para
// qualquer um). Assim nao ha como escolher um modelo de outro departamento.
function renderTicketTemplateOptions() {
  if (!ticketTemplateSelectEl) return;
  var departmentId = selectedDepartmentId();
  if (!departmentId) {
    ticketTemplateSelectEl.innerHTML =
      '<option value="">' + escapeHtml(translate('support.templateSelectDepartment')) + '</option>';
    ticketTemplateSelectEl.value = '';
    ticketTemplateSelectEl.disabled = true;
    return;
  }
  var available = ticketTemplatesCache.filter(function (t) {
    return t && t.id && (!t.departmentId || t.departmentId === departmentId);
  });
  var previous = ticketTemplateSelectEl.value;
  var html = '<option value="">' + escapeHtml(translate('support.templateNone')) + '</option>';
  available.forEach(function (t) {
    // O texto humano e o Title; Name e apenas a chave identificadora.
    html += '<option value="' + escapeHtmlAttr(t.id) + '">' + escapeHtml(t.title || t.name || t.id) + '</option>';
  });
  ticketTemplateSelectEl.innerHTML = html;
  // Preserva a escolha do usuario: a lista pode ser reconstruida depois de uma
  // resposta assincrona (loadTicketTemplates) e nao pode descartar a selecao.
  var keepPrevious = available.some(function (t) { return t.id === previous; });
  ticketTemplateSelectEl.value = keepPrevious ? previous : '';
  ticketTemplateSelectEl.disabled = false;
}

function findTicketTemplate(id) {
  for (var i = 0; i < ticketTemplatesCache.length; i++) {
    if (ticketTemplatesCache[i] && ticketTemplatesCache[i].id === id) return ticketTemplatesCache[i];
  }
  return null;
}

function clearTicketTemplateExtra() {
  if (!ticketTemplateExtraEl) return;
  ticketTemplateExtraEl.innerHTML = '';
  ticketTemplateExtraEl.classList.add('hidden');
}

function templateInputId(prefix, key) {
  return 'tpl-' + prefix + '-' + String(key || '').replace(/[^a-zA-Z0-9_-]/g, '');
}

// ── Mascara leve (mesmos tokens do console: 9=digito, A=letra, *=alfanumerico)

var MASK_TOKEN_PATTERNS = { '9': /[0-9]/, 'A': /[A-Za-z]/, '*': /[A-Za-z0-9]/ };

function isMaskToken(ch) { return ch === '9' || ch === 'A' || ch === '*'; }

function matchesMaskToken(token, ch) {
  var pattern = MASK_TOKEN_PATTERNS[token];
  return pattern ? pattern.test(ch) : false;
}

// Formata o valor digitado segundo a mascara (largura fixa, ignorando excessos
// invalidos). A autoridade de validacao continua no servidor.
function applyFieldMask(mask, raw) {
  var trimmed = String(mask || '').trim();
  if (!trimmed) return raw == null ? '' : String(raw);
  var chars = String(raw == null ? '' : raw).split('');
  var out = '';
  var cursor = 0;
  for (var i = 0; i < trimmed.length; i++) {
    var token = trimmed.charAt(i);
    if (isMaskToken(token)) {
      while (cursor < chars.length && !matchesMaskToken(token, chars[cursor])) cursor++;
      if (cursor >= chars.length) break;
      out += chars[cursor];
      cursor++;
    } else {
      if (cursor >= chars.length) break;
      out += token;
    }
  }
  return out;
}

// Numeros mascarados (ex.: "R$ 9.999.999,99"): normaliza pt-BR/en-US para o
// valor que o Number() entende e formata o rascunho para exibicao.
function normalizeNumericDraft(draft) {
  var raw = String(draft == null ? '' : draft).trim();
  if (!raw) return '';
  var cleaned = raw.replace(/[^\d,.-]/g, '');
  if (!cleaned) return '';
  var lastComma = cleaned.lastIndexOf(',');
  var lastDot = cleaned.lastIndexOf('.');
  var negative = cleaned.charAt(0) === '-';
  var body = cleaned.replace(/-/g, '');
  var normalized;
  if (lastComma >= 0 && lastComma > lastDot) {
    normalized = body.replace(/\./g, '').replace(',', '.');
  } else {
    normalized = body.replace(/,/g, '');
  }
  return (negative ? '-' : '') + normalized;
}

function maskUsesCommaDecimals(mask) {
  return /,\s*9+\s*$/.test(String(mask || ''));
}

// Normaliza considerando tipo e locale da mascara: em Integer, ponto/virgula
// sao separadores de milhar; em Decimal com mascara pt-BR (sufixo ",99") o
// ponto e milhar e a virgula e decimal. Evita "1.234" virar 1,23.
function normalizeNumericDraftForMask(mask, draft, dataType) {
  var raw = String(draft == null ? '' : draft).trim();
  if (!raw) return '';
  if (dataType === 'Integer') {
    // Usa so a parte inteira (antes do separador decimal da mascara, se houver).
    var integerRaw = maskUsesCommaDecimals(mask) ? raw.split(',')[0] : raw;
    var digits = integerRaw.replace(/[^\d-]/g, '');
    return (digits === '' || digits === '-') ? '' : digits;
  }
  if (!maskUsesCommaDecimals(mask)) return normalizeNumericDraft(raw);

  var cleaned = raw.replace(/[^\d,.-]/g, '');
  if (!cleaned) return '';
  var negative = cleaned.charAt(0) === '-';
  var body = cleaned.replace(/-/g, '');
  var commaAt = body.lastIndexOf(',');
  var integerText;
  var decimalText = '';
  if (commaAt >= 0) {
    integerText = body.slice(0, commaAt).replace(/\./g, '');
    decimalText = body.slice(commaAt + 1).replace(/\D/g, '');
  } else {
    integerText = body.replace(/\./g, '');
  }
  var normalized = integerText + (decimalText ? '.' + decimalText : '');
  if (!normalized) return '';
  return (negative ? '-' : '') + normalized;
}

function maskNumericDraft(mask, draft, dataType) {
  var trimmedMask = String(mask || '').trim();
  var normalized = normalizeNumericDraftForMask(trimmedMask, draft, dataType);
  if (!normalized) return '';
  if (!trimmedMask) return normalized;

  var prefixMatch = /^[^9A*]*/.exec(trimmedMask);
  var prefix = prefixMatch ? prefixMatch[0] : '';
  var decimalSuffix = /,9+\s*$/.exec(trimmedMask);
  var decimals = decimalSuffix ? decimalSuffix[0].replace(/[^9]/g, '').length : 0;
  var negative = normalized.charAt(0) === '-';
  var parts = normalized.replace('-', '').split('.');
  var integerPart = parts[0] || '';
  var decimalPart = parts[1] || '';
  var grouped = integerPart.replace(/\B(?=(\d{3})+(?!\d))/g, '.');
  var decimalText = decimals > 0 ? ',' + decimalPart.padEnd(decimals, '0').slice(0, decimals) : '';
  return (negative ? '-' : '') + prefix + grouped + decimalText;
}

// Orientação humana para regex/máscara (port do fieldFormatHints do console):
// o usuário final nunca deve ver a regex crua.

var KNOWN_FORMAT_EXAMPLES = [
  { test: /@/, example: 'nome@empresa.com' },
  { test: /\[A-Za-z0-9\]\{12\}|\\d\{14\}/, example: 'XX.XXX.XXX/XXXX-00' },
  { test: /\\d\{11\}/, example: '000.000.000-00' },
  { test: /\\d\{8\}|\\d\{5\}-\?\\d\{3\}/, example: '00000-000' },
  { test: /\(\?\\d\{2\}|\\d\{4,5\}/, example: '(00) 00000-0000' },
  { test: /https\?:/, example: 'https://exemplo.com' },
  { test: /\\d\{4\}.*\\d\{2\}|\\d{1,2}\/\\d{1,2}/, example: 'dd/mm/aaaa' }
];

function fieldMaskPlaceholder(mask) {
  var trimmed = String(mask || '').trim();
  if (!trimmed) return '';
  return trimmed.replace(/9/g, '0').replace(/A/g, 'A').replace(/\*/g, 'X');
}

function exampleFromRegex(regex) {
  if (!regex) return null;
  for (var i = 0; i < KNOWN_FORMAT_EXAMPLES.length; i++) {
    if (KNOWN_FORMAT_EXAMPLES[i].test.test(regex)) return KNOWN_FORMAT_EXAMPLES[i].example;
  }
  return null;
}

// Linha de orientação do campo: helpText/description + exemplo (máscara ou
// regex conhecida). Sem regex crua.
function describeFieldFormat(source) {
  var help = ((source && (source.helpText || source.description)) || '').trim();
  var maskExample = fieldMaskPlaceholder(source && source.inputMask);
  var regexExample = maskExample ? null : exampleFromRegex(source && source.validationRegex);
  var parts = [];
  if (help) parts.push(help);
  if (maskExample) parts.push('ex.: ' + maskExample);
  else if (regexExample) parts.push('ex.: ' + regexExample);
  return parts.length > 0 ? parts.join(' · ') : '';
}

// Mensagem de erro com orientação: "Label: informe um valor como X."
function describeFieldFormatError(label, source) {
  var maskExample = fieldMaskPlaceholder(source && source.inputMask);
  var example = maskExample || exampleFromRegex(source && source.validationRegex);
  if (example) return translate('support.formatLike', { label: label || '', example: example });
  return translate('support.formatMismatch', { label: label || '' });
}

function attachInputMasks(containerEl) {
  if (!containerEl) return;
  containerEl.querySelectorAll('input[data-input-mask]').forEach(function (el) {
    var mask = el.getAttribute('data-input-mask');
    if (!mask) return;
    el.addEventListener('input', function () {
      var next = applyFieldMask(mask, el.value);
      if (el.value !== next) el.value = next;
    });
  });

  // Numericos: formata ao sair do campo (digitar continua livre) e o valor e
  // normalizado no envio.
  containerEl.querySelectorAll('input[data-number-mask]').forEach(function (el) {
    var mask = el.getAttribute('data-number-mask');
    if (!mask) return;
    var type = el.getAttribute('data-number-type') || 'Decimal';
    var format = function () {
      var next = maskNumericDraft(mask, el.value, type);
      if (next && el.value !== next) el.value = next;
    };
    el.addEventListener('blur', format);
    el.addEventListener('change', format);
  });
}

// Min/max dos campos numéricos no cliente: o type="text" mascarado perde os
// limites nativos, então validamos aqui (o servidor continua validando).
function numericBoundsFailures(items, prefix) {
  var failures = [];
  (items || []).forEach(function (item) {
    if (!item || (item.minValue == null && item.maxValue == null)) return;
    var dataType = String(item.dataType || '');
    if (dataType !== 'Integer' && dataType !== 'Decimal') return;
    var key = prefix === 'field' ? item.definitionId : item.key;
    if (!key) return;
    var value = readTemplateControlValue(templateInputId(prefix, key), dataType);
    if (value === undefined) return;
    var num = Number(value);
    if (!Number.isFinite(num)) return;
    if (item.minValue != null && num < Number(item.minValue)) {
      failures.push(translate('support.minValueHint', { label: item.label || key, min: Number(item.minValue) }));
      return;
    }
    if (item.maxValue != null && num > Number(item.maxValue)) {
      failures.push(translate('support.maxValueHint', { label: item.label || key, max: Number(item.maxValue) }));
    }
  });
  return failures;
}

// validationRegex do servidor aplicada no cliente (semântica de substring,
// igual ao Regex.IsMatch). Regex incompatível com JS é ignorada com aviso e a
// mensagem de erro mostra o formato esperado.
function regexValidationFailures(items, prefix) {
  var failures = [];
  (items || []).forEach(function (item) {
    if (!item || !item.validationRegex) return;
    // O servidor aplica validationRegex apenas em Text (ValidateTextInternal).
    if (String(item.dataType || 'Text') !== 'Text') return;
    var key = prefix === 'field' ? item.definitionId : item.key;
    if (!key) return;
    var value = readTemplateControlValue(templateInputId(prefix, key), item.dataType);
    if (value === undefined) return;
    var text = Array.isArray(value) ? value.join(', ') : String(value);
    var regex = null;
    try {
      regex = new RegExp(item.validationRegex);
    } catch (e) {
      console.warn('[support] validationRegex incompativel com JS (ignorada):', item.validationRegex);
      return;
    }
    if (!regex.test(text)) {
      failures.push(describeFieldFormatError(item.label || item.name || key, item));
    }
  });
  return failures;
}

// Controles por CustomFieldDataType da API (Text, Integer, Decimal, Boolean,
// Date, DateTime, Dropdown, ListBox).
function buildTemplateFieldControl(item, idAttr) {
  var dataType = String((item && item.dataType) || 'Text');
  var required = !!(item && item.isRequired);
  var options = (item && Array.isArray(item.options)) ? item.options : [];

  // Limites do campo viram atributos HTML (o servidor continua validando).
  var bounds = '';
  if (item && item.minValue !== null && item.minValue !== undefined) bounds += ' min="' + Number(item.minValue) + '"';
  if (item && item.maxValue !== null && item.maxValue !== undefined) bounds += ' max="' + Number(item.maxValue) + '"';
  var lengths = '';
  if (item && item.minLength !== null && item.minLength !== undefined) lengths += ' minlength="' + Number(item.minLength) + '"';
  if (item && item.maxLength !== null && item.maxLength !== undefined) lengths += ' maxlength="' + Number(item.maxLength) + '"';
  var maskAttr = (item && item.inputMask)
    ? ' data-input-mask="' + escapeHtmlAttr(item.inputMask) + '"'
    : '';
  // Exemplo visual da máscara dentro do controle (mesmo do site).
  var maskExample = fieldMaskPlaceholder(item && item.inputMask);
  var maskPlaceholderAttr = maskExample
    ? ' placeholder="' + escapeHtmlAttr(maskExample) + '"'
    : '';

  // Dropdown é SEMPRE select (com ou sem opções), igual ao site: com a lista
  // vazia ele mostra só o placeholder em vez de virar um campo de texto.
  if (dataType === 'Dropdown') {
    var selectHtml = '<select id="' + idAttr + '"' + (required ? ' required' : '') + '><option value="">' + escapeHtml(translate('support.select')) + '</option>';
    options.forEach(function (o) {
      selectHtml += '<option value="' + escapeHtmlAttr(o) + '">' + escapeHtml(o) + '</option>';
    });
    return selectHtml + '</select>';
  }
  if (dataType === 'ListBox') {
    // Mesma UI do site: com opções cadastradas vira checkboxes; sem opções,
    // texto separado por vírgula. (Antes o agent usava <select multiple>, que
    // escondia a seleção e divergia da tela do chamado.)
    if (!options.length) {
      return '<textarea id="' + idAttr + '" rows="2"></textarea>';
    }
    var groupHtml = '<div class="ticket-checkbox-group" id="' + idAttr + '" role="group"' +
      ' aria-label="' + escapeHtmlAttr(item.label || item.name || '') + '"' +
      (required ? ' aria-required="true"' : '') + '>';
    options.forEach(function (o) {
      groupHtml += listBoxOptionHtml(o, false);
    });
    return groupHtml + '</div>';
  }
  if (dataType === 'Boolean') {
    return '<select id="' + idAttr + '"' + (required ? ' required' : '') + '>' +
      '<option value="">' + escapeHtml(translate('support.select')) + '</option>' +
      '<option value="true">' + escapeHtml(translate('support.yes')) + '</option>' +
      '<option value="false">' + escapeHtml(translate('support.no')) + '</option>' +
      '</select>';
  }
  var numberMask = (item && item.inputMask)
    ? ' data-number-mask="' + escapeHtmlAttr(item.inputMask) + '"'
    : '';
  if (dataType === 'Integer') {
    return numberMask
      ? '<input id="' + idAttr + '" type="text" inputmode="numeric"' + numberMask + ' data-number-type="Integer"' + maskPlaceholderAttr + (required ? ' required' : '') + ' />'
      : '<input id="' + idAttr + '" type="number" step="1"' + bounds + (required ? ' required' : '') + ' />';
  }
  if (dataType === 'Decimal') {
    return numberMask
      ? '<input id="' + idAttr + '" type="text" inputmode="decimal"' + numberMask + ' data-number-type="Decimal"' + maskPlaceholderAttr + (required ? ' required' : '') + ' />'
      // step="any" igual ao site: o servidor valida os limites, o controle não
      // deve recusar decimais com mais casas.
      : '<input id="' + idAttr + '" type="number" step="any"' + bounds + (required ? ' required' : '') + ' />';
  }
  if (dataType === 'Date') return '<input id="' + idAttr + '" type="date"' + (required ? ' required' : '') + ' />';
  if (dataType === 'DateTime') return '<input id="' + idAttr + '" type="datetime-local"' + (required ? ' required' : '') + ' />';
  return '<input id="' + idAttr + '" type="text"' + lengths + maskAttr + maskPlaceholderAttr + (required ? ' required' : '') + ' />';
}

// HTML interno de uma opção de ListBox (checkbox + rótulo + marcação de valor
// legado). Compartilhado pelo render e pelo preenchimento de valores antigos.
function listBoxOptionInnerHtml(option, legacy) {
  return '<input type="checkbox" value="' + escapeHtmlAttr(option) + '" />' +
    '<span>' + escapeHtml(option) + '</span>' +
    (legacy ? '<span class="meta">' + escapeHtml(translate('support.currentValue')) + '</span>' : '');
}

function listBoxOptionHtml(option, legacy) {
  return '<label class="ticket-checkbox-option">' + listBoxOptionInnerHtml(option, legacy) + '</label>';
}

// Campos em si: cada item sai como .form-field puro — sem caixa, sem recuo e
// sem título — para ficar alinhado aos demais campos do formulário. O modelo em
// uso (quando houver) já aparece no select "Modelo de chamado" acima, então
// repetir "Modelo: X" aqui só duplicava a informação.
function renderTemplateFields(prefix, items) {
  var html = '';
  (Array.isArray(items) ? items : []).forEach(function (item) {
    if (!item) return;
    var key = prefix === 'field' ? item.definitionId : item.key;
    if (!key) return;
    var idAttr = templateInputId(prefix, key);
    var label = item.label || item.name || key;
    var isListBox = String(item.dataType || '') === 'ListBox';
    var hasOptions = Array.isArray(item.options) && item.options.length > 0;
    var formatHint = describeFieldFormat({
      inputMask: item.inputMask,
      validationRegex: item.validationRegex,
      helpText: item.helpText,
      description: item.description
    });
    // Grupo de checkboxes não é "labelável": o rótulo fica só ao lado do grupo
    // (igual ao site) e o texto de ajuda padrão orienta a seleção.
    if (!formatHint && isListBox) {
      formatHint = translate(hasOptions ? 'support.selectOneOrMore' : 'support.commaSeparatedValues');
    }
    var labelFor = (!isListBox || !hasOptions) ? ' for="' + idAttr + '"' : '';
    html += '<div class="form-field">' +
      '<label' + labelFor + '>' + escapeHtml(label) + (item.isRequired ? ' *' : '') + '</label>' +
      buildTemplateFieldControl(item, idAttr) +
      (formatHint ? '<div class="meta">' + escapeHtml(formatHint) + '</div>' : '') +
      '</div>';
  });
  return html;
}

function renderTicketTemplateExtra(template) {
  if (!ticketTemplateExtraEl) return;
  var html = template ? renderTemplateFields('q', template.questions) : '';
  if (!html) {
    clearTicketTemplateExtra();
    return;
  }
  ticketTemplateExtraEl.innerHTML = html;
  ticketTemplateExtraEl.classList.remove('hidden');
  attachInputMasks(ticketTemplateExtraEl);
}

// ── Campos personalizados do departamento ──────────────────────────────────
// Valem para TODO chamado do departamento (com ou sem template), por isso sao
// carregados do endpoint do departamento — nao apenas dos campos do template.

var currentDepartmentFields = [];

function clearDepartmentFields() {
  currentDepartmentFields = [];
  if (!ticketDepartmentFieldsEl) return;
  ticketDepartmentFieldsEl.innerHTML = '';
  ticketDepartmentFieldsEl.classList.add('hidden');
}

function parseTemplateDefaults(defaultsJson) {
  if (!defaultsJson) return {};
  try {
    var parsed = typeof defaultsJson === 'string' ? JSON.parse(defaultsJson) : defaultsJson;
    return (parsed && typeof parsed === 'object') ? parsed : {};
  } catch (e) {
    return {};
  }
}

function setTemplateControlValue(idAttr, dataType, value) {
  var el = document.getElementById(idAttr);
  if (!el || value === null || value === undefined) return;
  if (dataType === 'ListBox') {
    var wanted = Array.isArray(value) ? value.map(String) : [String(value)];
    // Grupo de checkboxes identificado pela classe: textarea também tem
    // querySelectorAll e não pode entrar aqui (o valor seria perdido e os
    // labels cairiam dentro do textarea).
    if (el.classList && el.classList.contains('ticket-checkbox-group')) {
      var boxes = el.querySelectorAll('input[type="checkbox"]');
      var found = {};
      for (var b = 0; b < boxes.length; b++) {
        boxes[b].checked = wanted.indexOf(boxes[b].value) >= 0;
        found[boxes[b].value] = true;
      }
      // Valor que não está mais cadastrado continua selecionável como
      // "(valor atual)" — mesmo comportamento do site.
      wanted.forEach(function (option) {
        if (found[option]) return;
        var label = document.createElement('label');
        label.className = 'ticket-checkbox-option';
        label.innerHTML = listBoxOptionInnerHtml(option, true);
        el.appendChild(label);
        var input = label.querySelector('input[type="checkbox"]');
        if (input) input.checked = true;
      });
      return;
    }
    if (el.tagName === 'SELECT') {
      for (var i = 0; i < el.options.length; i++) {
        el.options[i].selected = wanted.indexOf(el.options[i].value) >= 0;
      }
      return;
    }
    el.value = wanted.join(', ');
    return;
  }
  if (dataType === 'Boolean') {
    el.value = (value === true || value === 'true') ? 'true' : 'false';
    return;
  }
  var numberMask = el.getAttribute ? el.getAttribute('data-number-mask') : '';
  if (numberMask) {
    el.value = maskNumericDraft(numberMask, String(value), dataType);
    return;
  }
  el.value = String(value);
  // Defaults/valores restaurados tambem precisam respeitar a mascara.
  var mask = el.getAttribute ? el.getAttribute('data-input-mask') : '';
  if (mask) el.value = applyFieldMask(mask, el.value);
}

// Le os valores atuais dos campos antes de um re-render (para nao apagar o que
// o usuario digitou quando ele troca o modelo).
function readDepartmentFieldValuesSnapshot() {
  var snapshot = {};
  currentDepartmentFields.forEach(function (field) {
    if (!field || !field.definitionId) return;
    var value = readTemplateControlValue(templateInputId('field', field.definitionId), field.dataType);
    if (value !== undefined) snapshot[field.definitionId] = value;
  });
  return snapshot;
}

function renderDepartmentFields(fields, defaultsJson) {
  var previousValues = readDepartmentFieldValuesSnapshot();
  currentDepartmentFields = Array.isArray(fields) ? fields : [];
  if (!ticketDepartmentFieldsEl || !currentDepartmentFields.length) {
    clearDepartmentFields();
    return;
  }
  // Sem caixa/título: os campos do departamento aparecem como os demais.
  ticketDepartmentFieldsEl.innerHTML = renderTemplateFields('field', currentDepartmentFields);
  ticketDepartmentFieldsEl.classList.remove('hidden');
  attachInputMasks(ticketDepartmentFieldsEl);

  // Restaura o que ja havia sido digitado...
  currentDepartmentFields.forEach(function (field) {
    if (!field || !field.definitionId) return;
    if (Object.prototype.hasOwnProperty.call(previousValues, field.definitionId)) {
      setTemplateControlValue(templateInputId('field', field.definitionId), field.dataType, previousValues[field.definitionId]);
    }
  });

  // ...e aplica os defaults do modelo somente nos campos ainda vazios.
  var defaults = parseTemplateDefaults(defaultsJson);
  currentDepartmentFields.forEach(function (field) {
    if (!field || !field.definitionId) return;
    if (Object.prototype.hasOwnProperty.call(previousValues, field.definitionId)) return;
    if (Object.prototype.hasOwnProperty.call(defaults, field.definitionId)) {
      setTemplateControlValue(templateInputId('field', field.definitionId), field.dataType, defaults[field.definitionId]);
    }
  });
}

function selectedTemplateDefaultsJson() {
  var template = findTicketTemplate(ticketTemplateSelectEl ? ticketTemplateSelectEl.value : '');
  return template ? template.customFieldDefaultsJson : '';
}

function selectedDepartmentId() {
  var select = document.getElementById('ticketDepartment');
  return select ? select.value : '';
}

var departmentFieldsCache = {};
// TTL curto: campo criado no servidor aparece sem precisar reiniciar o app.
var DEPARTMENT_FIELDS_CACHE_TTL_MS = 2 * 60 * 1000;
// Perfil (scheme|server|agentId) e ultimo modelo aplicado: usados para
// invalidar caches quando o agente troca de servidor e para nao sobrescrever
// texto digitado pelo usuario.
var lastSupportProfileKey = '';
var lastAppliedTemplateId = '';

function loadDepartmentFields(departmentId) {
  var api = appApi();
  if (!departmentId || !api || typeof api.GetTicketDepartmentFields !== 'function') {
    clearDepartmentFields();
    return;
  }
  var requested = departmentId;
  var cached = departmentFieldsCache[requested];
  if (cached && cached.fields && (Date.now() - Number(cached.at || 0)) <= DEPARTMENT_FIELDS_CACHE_TTL_MS) {
    renderDepartmentFields(cached.fields, selectedTemplateDefaultsJson());
    return;
  }
  var loadId = beginTicketDepartmentFormLoad(requested);
  api.GetTicketDepartmentFields(departmentId).then(function (fields) {
    var list = Array.isArray(fields) ? fields : [];
    departmentFieldsCache[requested] = { fields: list, at: Date.now() };
    // Ignora resposta tardia de um departamento que nao esta mais selecionado.
    if (selectedDepartmentId() !== requested) return;
    renderDepartmentFields(list, selectedTemplateDefaultsJson());
  }).catch(function (err) {
    console.warn('[support] falha ao carregar campos do departamento:', err);
    clearDepartmentFields();
  }).finally(function () {
    endTicketDepartmentFormLoad(loadId);
  });
}

function collectDepartmentFieldValues() {
  var result = { values: {}, missing: [] };
  currentDepartmentFields.forEach(function (field) {
    if (!field || !field.definitionId) return;
    var value = readTemplateControlValue(templateInputId('field', field.definitionId), field.dataType);
    if (value === undefined) {
      if (field.isRequired) result.missing.push(field.label || field.name || field.definitionId);
      return;
    }
    result.values[field.definitionId] = value;
  });
  return result;
}

// Preenche o campo apenas se o usuario nao tiver mexido nele: vazio ou ainda
// com o valor do template aplicado anteriormente.
function prefillIfUntouched(el, nextValue, previousValue) {
  if (!el || !nextValue) return;
  var current = String(el.value || '').trim();
  if (current === '' || (previousValue != null && current === String(previousValue))) {
    el.value = nextValue;
  }
}

function applyTicketTemplate(templateId) {
  var template = findTicketTemplate(templateId);
  var previousTemplate = findTicketTemplate(lastAppliedTemplateId);
  if (!template) {
    clearTicketTemplateExtra();
    lastAppliedTemplateId = '';
    // Sem modelo, os campos do departamento continuam valendo.
    loadDepartmentFields(selectedDepartmentId());
    return;
  }
  // Prefill sem sobrescrever o que o usuario ja digitou.
  prefillIfUntouched(
    document.getElementById('ticketTitle'),
    template.title,
    previousTemplate ? previousTemplate.title : null);
  prefillIfUntouched(
    document.getElementById('ticketDescription'),
    template.description,
    previousTemplate ? previousTemplate.description : null);
  // Pre-preenche os campos definidos pelo servidor (o modelo traz categoria e
  // prioridade). O valor entra mesmo que nao esteja na lista do departamento.
  setTicketFormSchemaValue('category', template.category);
  var priority = templatePriorityToInt(template.priority);
  if (priority) setTicketFormSchemaValue('priority', String(priority));
  // O departamento NAO e alterado pelo modelo: ele foi escolhido antes e o
  // modelo ja foi filtrado por ele.
  renderTicketTemplateExtra(template);
  // Os campos sao do departamento (nao do template): recarrega para o
  // departamento efetivo, aplicando os defaults do modelo.
  loadDepartmentFields(selectedDepartmentId());
  lastAppliedTemplateId = template.id;
}

function hasNumberMask(el) {
  return !!(el && el.getAttribute && el.getAttribute('data-number-mask'));
}

function readTemplateControlValue(idAttr, dataType) {
  var el = document.getElementById(idAttr);
  if (!el) return undefined;
  if (dataType === 'ListBox') {
    // Com opções o controle é um grupo de checkboxes; sem opções é textarea
    // (valores separados por vírgula) — mesma regra do site.
    if (el.classList && el.classList.contains('ticket-checkbox-group')) {
      var checked = [];
      var boxes = el.querySelectorAll('input[type="checkbox"]');
      for (var b = 0; b < boxes.length; b++) {
        if (boxes[b].checked) checked.push(boxes[b].value);
      }
      return checked.length ? checked : undefined;
    }
    if (el.tagName !== 'SELECT') {
      var text = String(el.value || '').trim();
      if (!text) return undefined;
      return text.split(',').map(function (part) { return part.trim(); }).filter(Boolean);
    }
    var selected = [];
    for (var i = 0; i < el.options.length; i++) {
      if (el.options[i].selected) selected.push(el.options[i].value);
    }
    return selected.length ? selected : undefined;
  }
  var raw = el.value;
  if (raw === '' || raw === null || raw === undefined) return undefined;
  if (dataType === 'Integer') {
    var intRaw = hasNumberMask(el)
      ? normalizeNumericDraftForMask(el.getAttribute('data-number-mask'), raw, dataType)
      : raw;
    var intValue = parseInt(intRaw, 10);
    return Number.isFinite(intValue) ? intValue : undefined;
  }
  if (dataType === 'Decimal') {
    var decRaw = hasNumberMask(el)
      ? normalizeNumericDraftForMask(el.getAttribute('data-number-mask'), raw, dataType)
      : raw;
    var decValue = parseFloat(decRaw);
    return Number.isFinite(decValue) ? decValue : undefined;
  }
  if (dataType === 'Boolean') return raw === 'true';
  return raw;
}

function collectTicketTemplateExtra(template) {
  var result = { templateAnswers: {}, missing: [] };
  if (!template) return result;
  (template.questions || []).forEach(function (q) {
    if (!q || !q.key) return;
    var value = readTemplateControlValue(templateInputId('q', q.key), q.dataType);
    if (value === undefined) {
      if (q.isRequired) result.missing.push(q.label || q.key);
      return;
    }
    result.templateAnswers[q.key] = value;
  });
  return result;
}

function ticketPriorityLabel(p) { return priorityLabels[p] || 'N/A'; }
function ticketPriorityClass(p) { return priorityClasses[p] || 'p-media'; }

function renderStars(rating) {
  if (rating === null || rating === undefined || rating === '') return '';
  var value = Number(rating);
  if (!Number.isFinite(value) || value <= 0) return '';
  var full = Math.min(5, Math.floor(value));
  return '★★★★★'.slice(0, full) + '☆☆☆☆☆'.slice(0, 5 - full) + ' (' + value + '/5)';
}

// ── Estados de workflow (nome/cor/isFinal) ─────────────────────────────────

function buildWorkflowProfileKey(cfg) {
  if (!cfg) return 'default';
  var scheme = String(cfg.apiScheme || '').trim().toLowerCase();
  var server = String(cfg.apiServer || '').trim().toLowerCase();
  var agentId = String(cfg.agentId || '').trim().toLowerCase();
  return [scheme, server, agentId].join('|');
}

function workflowStatesStorageKey(profileKey) {
  return 'discovery.support.workflow-states.v1.' + profileKey;
}

function readWorkflowStatesLocal(profileKey) {
  try {
    if (!window.localStorage) return null;
    var raw = window.localStorage.getItem(workflowStatesStorageKey(profileKey));
    if (!raw) return null;

    var payload = JSON.parse(raw);
    if (!payload || !Array.isArray(payload.states) || !payload.expiresAt) {
      window.localStorage.removeItem(workflowStatesStorageKey(profileKey));
      return null;
    }

    if (Date.now() > Number(payload.expiresAt)) {
      window.localStorage.removeItem(workflowStatesStorageKey(profileKey));
      return null;
    }

    return payload.states;
  } catch (e) {
    return null;
  }
}

function writeWorkflowStatesLocal(profileKey, states) {
  try {
    if (!window.localStorage) return;
    var payload = {
      states: Array.isArray(states) ? states : [],
      expiresAt: Date.now() + WORKFLOW_STATES_CACHE_TTL_MS,
    };
    window.localStorage.setItem(workflowStatesStorageKey(profileKey), JSON.stringify(payload));
  } catch (e) {
    // ignore storage quota/privacy errors
  }
}

function indexWorkflowStates(states) {
  workflowStatesById = {};
  (states || []).forEach(function (s) {
    if (s && s.id) workflowStatesById[s.id] = s;
  });
}

// ensureWorkflowStates resolve a lista de estados uma unica vez por perfil,
// reaproveitando cache em memoria + localStorage. E usada tanto pelo seletor de
// estado final do modal quanto pela classificacao/filtro da listagem.
async function ensureWorkflowStates(force) {
  var profileKey = 'default';
  try {
    var cfg = await appApi().GetDebugConfig();
    profileKey = buildWorkflowProfileKey(cfg);
  } catch (e) {
    profileKey = 'default';
  }

  if (profileKey !== lastSupportProfileKey) {
    // Servidor/agente mudou: caches de campos/modelos do perfil antigo nao valem.
    lastSupportProfileKey = profileKey;
    departmentFieldsCache = {};
    ticketTemplatesCache = [];
    lastAppliedTemplateId = '';
  }

  // Um resultado vazio tambem e cacheavel: sem isso um cliente sem estados
  // configurados refaz a chamada a cada carga da lista/detalhe.
  if (!force && workflowStatesCacheKey === profileKey && workflowStatesCache !== null
    && (Date.now() - workflowStatesLoadedAt) < WORKFLOW_STATES_CACHE_TTL_MS) {
    indexWorkflowStates(workflowStatesCache);
    return workflowStatesCache;
  }

  var localStates = readWorkflowStatesLocal(profileKey);
  if (!force && localStates !== null) {
    workflowStatesCache = localStates;
    workflowStatesCacheKey = profileKey;
    workflowStatesLoadedAt = Date.now();
    indexWorkflowStates(workflowStatesCache);
    return workflowStatesCache;
  }

  try {
    var states = await appApi().GetTicketWorkflowStates();
    workflowStatesCache = Array.isArray(states) ? states : [];
    workflowStatesCacheKey = profileKey;
    workflowStatesLoadedAt = Date.now();
    writeWorkflowStatesLocal(profileKey, workflowStatesCache);
    indexWorkflowStates(workflowStatesCache);
    return workflowStatesCache;
  } catch (err) {
    console.warn('[support] falha ao carregar estados de workflow:', err);
    return workflowStatesCache && workflowStatesCacheKey === profileKey ? workflowStatesCache : [];
  }
}

function currentTicketStateId(ticket) {
  if (!ticket) return '';
  return ticket.workflowStateId || (ticket.workflowState ? ticket.workflowState.id : '');
}

function populateWorkflowStateOptions(states, currentWorkflowStateId) {
  if (!closeTicketWorkflowStateSelectEl) return;

  var options = ['<option value="">' + escapeHtml(translate('support.closeWithDefaultState')) + '</option>'];
  var finalStates = (states || []).filter(function (s) { return !!s && s.isFinal; });
  var available = finalStates.length ? finalStates : (states || []);

  available.forEach(function (s) {
    var label = s.name || (s.id ? ('Estado ' + s.id.substring(0, 8)) : 'Estado');
    if (s.isFinal) label += ' (Final)';
    if (s.displayOrder || s.displayOrder === 0) label += ' - Ordem ' + s.displayOrder;
    options.push('<option value="' + escapeHtmlAttr(s.id) + '">' + escapeHtml(label) + '</option>');
  });

  closeTicketWorkflowStateSelectEl.innerHTML = options.join('');
  // Sem estados reais (ex.: endpoint ainda indisponivel) desabilita o seletor
  // em vez de oferecer um estado final que o backend ignoraria.
  closeTicketWorkflowStateSelectEl.disabled = available.length === 0;

  if (currentWorkflowStateId && available.some(function (s) { return s.id === currentWorkflowStateId; })) {
    closeTicketWorkflowStateSelectEl.value = currentWorkflowStateId;
  } else {
    closeTicketWorkflowStateSelectEl.value = '';
  }
}

async function loadWorkflowStatesForClose(ticket) {
  if (!closeTicketWorkflowStateSelectEl) return;
  var ticketId = ticket ? ticket.id : '';
  var states = await ensureWorkflowStates(false);
  // O detalhe pode ter mudado enquanto os estados carregavam.
  if (ticketId && currentTicketId !== ticketId) return;
  if (states && states.length) {
    populateWorkflowStateOptions(states, currentTicketStateId(ticket));
    return;
  }
  closeTicketWorkflowStateSelectEl.innerHTML =
    '<option value="">' + escapeHtml(translate('support.closeWithDefaultState')) + '</option>';
  closeTicketWorkflowStateSelectEl.value = '';
  closeTicketWorkflowStateSelectEl.disabled = true;
}

function showTicketFormStatus(msg, isError) {
  if (!ticketFormStatusEl) return;
  ticketFormStatusEl.textContent = msg;
  ticketFormStatusEl.className = 'form-status' + (isError ? ' form-status-error' : ' form-status-ok');
  ticketFormStatusEl.classList.remove('hidden');
}
function hideTicketFormStatus() {
  if (ticketFormStatusEl) ticketFormStatusEl.classList.add('hidden');
}

// ── Widget de estrelas reutilizavel (modal de fechamento + avaliacao) ──────

function attachStarsWidget(containerEl, clearBtnEl) {
  var widget = { value: 0, onChange: null };

  function paint() {
    if (clearBtnEl) clearBtnEl.classList.toggle('hidden', widget.value === 0);
    if (!containerEl) return;
    containerEl.querySelectorAll('.star-btn').forEach(function (s) {
      var v = parseInt(s.getAttribute('data-value'), 10);
      s.classList.toggle('active', v <= widget.value);
      s.setAttribute('aria-pressed', String(v === widget.value));
    });
  }

  widget.set = function (value) {
    var parsed = parseInt(value, 10);
    widget.value = Number.isFinite(parsed) && parsed > 0 ? Math.min(5, parsed) : 0;
    paint();
    if (typeof widget.onChange === 'function') widget.onChange(widget.value);
  };
  widget.reset = function () { widget.set(0); };

  if (containerEl) {
    containerEl.querySelectorAll('.star-btn').forEach(function (btn) {
      btn.addEventListener('click', function () {
        var v = parseInt(btn.getAttribute('data-value'), 10);
        widget.set(v === widget.value ? 0 : v);
      });
    });
  }
  paint();
  return widget;
}

function setStars(value) {
  if (closeTicketStarsWidget) closeTicketStarsWidget.set(value);
}

function resetRating() {
  setStars(0);
}

// ── Inicializacao ──────────────────────────────────────────────────────────

function initSupport() {
  if (!supportFormEl) return;

  // Bind independente do resto do init: se algo abaixo falhar, as listas
  // continuam repassando a roda para a pagina.
  bindSupportScrollChaining();
  // Bloqueio/aviso dirigidos pelo estado real de conexão (mesmo quando a
  // listagem ainda não foi recarregada).
  initSupportConnectivity();

  closeTicketStarsWidget = attachStarsWidget(closeTicketStarsEl, clearRatingBtnEl);
  ratingStarsWidget = attachStarsWidget(ratingStarsEl, clearRatingPanelBtnEl);

  var ticketTitleInputEl = document.getElementById('ticketTitle');
  if (ticketTitleInputEl) {
    ticketTitleInputEl.addEventListener('input', function () {
      scheduleNewTicketKbSuggestions(ticketTitleInputEl.value);
    });
  }

  if (window.wails && typeof window.wails.on === 'function') {
    window.wails.on('support:open_new_ticket', function () {
      var tabBtn = document.getElementById('tabSupport');
      if (tabBtn) tabBtn.click();
      showNewTicketForm();
    });
    window.wails.on('support:open_ticket', async function (payload) {
      var tabBtn = document.getElementById('tabSupport');
      if (tabBtn) tabBtn.click();
      var ticketId = payload && payload.ticketId ? String(payload.ticketId) : '';
      await loadSupportTickets({ keepView: Boolean(ticketId) });
      if (ticketId && typeof openTicketFromCard === 'function') {
        openTicketFromCard(ticketId);
      }
    });
    window.wails.on('support:ticket_updated', function () {
      loadSupportTickets({ keepView: true });
    });
    window.wails.on('portal:auth_changed', function (nextState) {
      var prevUid = portalAuthState && portalAuthState.user ? portalAuthState.user.id : '';
      var nextUid = nextState && nextState.user ? nextState.user.id : '';
      var prevStatus = portalAuthState ? portalAuthState.status : '';
      var nextStatus = nextState ? nextState.status : '';
      renderPortalAuthBar(nextState);
      if (prevUid !== nextUid || prevStatus !== nextStatus) {
        if (typeof closeTicketDetail === 'function' && currentTicketId) {
          closeTicketDetail();
        }
        loadSupportTickets({ keepView: true });
      }
    });
  }
  refreshPortalAuthBar(true);
  bindSupportScreenRecordingEvents();

  supportFormEl.addEventListener('submit', async function (e) {
    e.preventDefault();
    var title = document.getElementById('ticketTitle') ? document.getElementById('ticketTitle').value.trim() : '';
    // Categoria/prioridade (e qualquer campo futuro) vem do schema do
    // servidor para o departamento escolhido. Campo que o servidor nao mandou
    // nao existe no formulario e nao vai no payload.
    var category = readTicketFormSchemaValue('category');
    var priority = parseInt(readTicketFormSchemaValue('priority') || '0', 10);
    var departmentId = document.getElementById('ticketDepartment') ? document.getElementById('ticketDepartment').value : '';
    var description = document.getElementById('ticketDescription') ? document.getElementById('ticketDescription').value.trim() : '';
    var templateId = ticketTemplateSelectEl ? ticketTemplateSelectEl.value : '';
    var template = findTicketTemplate(templateId);

    if (!title || !description) {
      showToast(translate('support.fillTitleDescription'), 'error');
      return;
    }
    // Departamento e obrigatorio: define responsavel (auto-atribuicao) e SLA.
    if (!departmentId) {
      showToast(translate('support.selectDepartment'), 'error');
      return;
    }
    // Defesa em profundidade: o botao fica desabilitado durante a carga, mas
    // enviar antes da resposta do servidor pulava a validacao dos campos
    // obrigatorios do departamento (nenhum campo estava renderizado ainda).
    if (ticketDepartmentFormIsLoading(departmentId)) {
      showToast(translate('support.departmentFormLoading'), 'info');
      return;
    }

    // Limpa marcações anteriores de erro.
    var prevInvalid = document.querySelectorAll('#supportForm .field-invalid');
    Array.prototype.forEach.call(prevInvalid, function (el) { el.classList.remove('field-invalid'); });

    // Obrigatorios: perguntas do modelo + campos personalizados do departamento.
    var templateExtra = collectTicketTemplateExtra(template);
    var departmentExtra = collectDepartmentFieldValues();
    var missingFields = templateExtra.missing
      .concat(departmentExtra.missing)
      .concat(collectTicketFormSchemaMissing());
    if (missingFields.length) {
      var firstEmpty = document.querySelector('#supportForm [required]:invalid, #supportForm input[data-required="true"][value=""], #supportForm select[data-required="true"]');
      if (firstEmpty) {
        firstEmpty.classList.add('field-invalid');
        if (typeof firstEmpty.scrollIntoView === 'function') firstEmpty.scrollIntoView({ block: 'center', behavior: 'smooth' });
        if (typeof firstEmpty.focus === 'function') firstEmpty.focus();
      }
      showToast(translate('support.fieldRequired', { fields: missingFields.join(', ') }), 'error');
      return;
    }

    // Regras dos campos (min/max, validationRegex) no cliente; o servidor
    // continua validando.
    var validationMessages = []
      .concat(numericBoundsFailures(currentDepartmentFields, 'field'))
      .concat(numericBoundsFailures(template ? template.questions : [], 'q'))
      .concat(regexValidationFailures(currentDepartmentFields, 'field'))
      .concat(regexValidationFailures(template ? template.questions : [], 'q'));
    if (validationMessages.length) {
      showToast(validationMessages.join(' '), 'error');
      return;
    }

    var btn = document.getElementById('submitTicketBtn');
    if (btn) { btn.disabled = true; btn.textContent = translate('support.sending'); }
    showTicketFormStatus(translate('support.submittingTicket'), false);

    try {
      var attachDiagEl = document.getElementById('attachDiagnosticCheckbox');
      var api = appApi();
      if (attachDiagEl && attachDiagEl.checked && api && typeof api.GetMachineDiagnosticSnapshot === 'function') {
        try {
          var diagMarkdown = await api.GetMachineDiagnosticSnapshot();
          if (diagMarkdown && String(diagMarkdown).trim()) {
            description = description + '\n\n---\n' + String(diagMarkdown).trim();
          }
        } catch (diagErr) {
          // Falha no snapshot nao deve impedir a abertura do chamado
        }
      }
      var payload = { title: title, description: description, departmentId: departmentId };
      if (category) payload.category = category;
      if (Number.isFinite(priority) && priority > 0) payload.priority = priority;
      if (Object.keys(departmentExtra.values).length) payload.customFieldValues = departmentExtra.values;
      if (templateId) {
        payload.templateId = templateId;
        if (Object.keys(templateExtra.templateAnswers).length) payload.templateAnswers = templateExtra.templateAnswers;
      }
      var createdTicket = await api.CreateSupportTicket(payload);
      // Anexos escolhidos na abertura sobem AGORA, para o chamado que acabou de
      // ser criado (a API de anexos exige um ticketId existente).
      if (newTicketAttachments.length && createdTicket && createdTicket.id) {
        await uploadNewTicketAttachments(createdTicket.id);
      }
      newTicketAttachments = [];
      renderNewTicketAttachments();
      showToast(translate('support.ticketCreatedSuccess'), 'success');
      supportFormEl.reset();
      clearTicketOpenFields();
      hideTicketFormStatus();
      showSupportList();
      loadSupportTickets();
    } catch (err) {
      if (portalAuthErrorIsRequired(err)) {
        await refreshPortalAuthBar(true);
        showTicketFormStatus('Entre com sua conta corporativa antes de abrir um chamado.', true);
        showToast('Autenticação corporativa obrigatória.', 'error');
      } else if (portalAuthErrorIsCrossTenant(err)) {
        showTicketFormStatus('A conta autenticada não pertence a este cliente.', true);
        showToast('Conta de organização incompatível (cross-tenant).', 'error');
      } else {
        showTicketFormStatus(translate('support.ticketCreateError', { error: String(err) }), true);
        showToast(translate('support.ticketCreateError', { error: String(err) }), 'error');
      }
    } finally {
      if (btn) btn.textContent = translate('action.sendTicket');
      // O botao volta ao estado calculado (online E departamento escolhido).
      updateTicketOpenFieldsVisibility();
    }
  });

  if (ticketTemplateSelectEl) {
    ticketTemplateSelectEl.addEventListener('change', function () {
      applyTicketTemplate(ticketTemplateSelectEl.value);
    });
  }
  var ticketDepartmentSelect = document.getElementById('ticketDepartment');
  if (ticketDepartmentSelect) {
    // Departamento primeiro: ao trocar, reseta o modelo e recarrega os campos
    // personalizados e os modelos permitidos para o novo departamento.
    ticketDepartmentSelect.addEventListener('change', function () {
      // Trocar o departamento invalida tudo que era dele: modelo, campos
      // personalizados e o schema (campos/opcoes) fornecido pelo servidor.
      clearTicketOpenFields();
      updateTicketOpenFieldsVisibility();
      renderTicketTemplateOptions();
      loadTicketDepartmentFormSchema(ticketDepartmentSelect.value);
      loadDepartmentFields(ticketDepartmentSelect.value);
    });
  }

  if (refreshTicketsBtnEl) {
    refreshTicketsBtnEl.addEventListener('click', function () { loadSupportTickets(); });
  }
  if (newTicketBtnEl) {
    newTicketBtnEl.addEventListener('click', function () { showNewTicketForm(); });
  }
  if (backFromNewBtnEl) {
    backFromNewBtnEl.addEventListener('click', function () { showSupportList(); });
  }
  if (backToListBtnEl) {
    backToListBtnEl.addEventListener('click', function () { closeTicketDetail(); });
  }
  if (submitCommentBtnEl) {
    submitCommentBtnEl.addEventListener('click', submitTicketComment);
  }
  if (commentInputEl) {
    // Ctrl+Enter envia o comentario (Enter livre para quebras de linha)
    commentInputEl.addEventListener('keydown', function (e) {
      if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
        e.preventDefault();
        submitTicketComment();
      }
    });
    // Print colado (Ctrl+V) da ferramenta de captura vira anexo do chamado.
    commentInputEl.addEventListener('paste', function (e) {
      var files = e.clipboardData && e.clipboardData.files;
      if (files && files.length) {
        e.preventDefault();
        handleCommentFiles(files);
      }
    });
  }
  if (commentAttachBtnEl && commentFileInputEl) {
    commentAttachBtnEl.addEventListener('click', function () { commentFileInputEl.click(); });
    commentFileInputEl.addEventListener('change', function () {
      handleCommentFiles(commentFileInputEl.files);
      commentFileInputEl.value = '';
    });
  }
  if (commentScreenshotBtnEl) {
    commentScreenshotBtnEl.addEventListener('click', requestCommentScreenshot);
  }
  var commentRecordBtnEl = document.getElementById('commentRecordBtn');
  if (commentRecordBtnEl) {
    commentRecordBtnEl.addEventListener('click', function () {
      requestSupportScreenRecording('comment');
    });
  }
  // Abertura de chamado: mesmos recursos de anexo/print do comentario.
  if (newTicketAttachBtnEl && newTicketFileInputEl) {
    newTicketAttachBtnEl.addEventListener('click', function () { newTicketFileInputEl.click(); });
    newTicketFileInputEl.addEventListener('change', function () {
      handleNewTicketFiles(newTicketFileInputEl.files);
      newTicketFileInputEl.value = '';
    });
  }
  if (newTicketScreenshotBtnEl) {
    newTicketScreenshotBtnEl.addEventListener('click', requestNewTicketScreenshot);
  }
  var newTicketRecordBtnEl = document.getElementById('newTicketRecordBtn');
  if (newTicketRecordBtnEl) {
    newTicketRecordBtnEl.addEventListener('click', function () {
      requestSupportScreenRecording('new-ticket');
    });
  }
  var ticketDescriptionPasteEl = document.getElementById('ticketDescription');
  if (ticketDescriptionPasteEl) {
    ticketDescriptionPasteEl.addEventListener('paste', function (e) {
      var files = e.clipboardData && e.clipboardData.files;
      if (files && files.length) {
        e.preventDefault();
        handleNewTicketFiles(files);
      }
    });
  }
  if (ticketSearchInputEl) {
    ticketSearchInputEl.addEventListener('input', debounce(function () {
      ticketFilters.query = ticketSearchInputEl.value;
      updateTicketFiltersToggle();
      renderSupportTicketList(supportTicketsAll);
    }, 200));
  }
  if (ticketStatusFilterEl) {
    ticketStatusFilterEl.addEventListener('change', function () {
      ticketFilters.status = ticketStatusFilterEl.value || '__default';
      updateTicketFiltersToggle();
      renderSupportTicketList(supportTicketsAll);
    });
  }
  if (ticketPriorityFilterEl) {
    ticketPriorityFilterEl.addEventListener('change', function () {
      ticketFilters.priority = ticketPriorityFilterEl.value || 'all';
      updateTicketFiltersToggle();
      renderSupportTicketList(supportTicketsAll);
    });
  }
  if (clearTicketFiltersBtnEl) {
    clearTicketFiltersBtnEl.addEventListener('click', clearTicketFilters);
  }
  if (toggleTicketFiltersBtnEl) {
    toggleTicketFiltersBtnEl.addEventListener('click', toggleTicketFiltersPanel);
  }
  updateTicketFiltersToggle();

  if (reopenTicketBtnEl) {
    reopenTicketBtnEl.addEventListener('click', reopenTicket);
  }
  if (submitRatingBtnEl) {
    submitRatingBtnEl.addEventListener('click', submitTicketRating);
  }
  if (clearRatingPanelBtnEl) {
    clearRatingPanelBtnEl.addEventListener('click', function () {
      if (ratingStarsWidget) ratingStarsWidget.reset();
    });
  }

  if (closeTicketBtnEl) {
    closeTicketBtnEl.addEventListener('click', async function () {
      if (!currentTicketId) return;

      var rating = closeTicketStarsWidget && closeTicketStarsWidget.value > 0 ? closeTicketStarsWidget.value : null;
      var comment = closeTicketCommentEl ? closeTicketCommentEl.value.trim() : '';
      var workflowStateId = closeTicketWorkflowStateSelectEl ? closeTicketWorkflowStateSelectEl.value.trim() : '';

      closeTicketBtnEl.disabled = true;
      closeTicketBtnEl.textContent = translate('support.closing');

      try {
        var payload = {};
        if (comment) payload.comment = comment;
        if (workflowStateId) payload.workflowStateId = workflowStateId;
        if (rating !== null) payload.rating = rating;
        var ticket = await appApi().CloseSupportTicket(currentTicketId, payload);
        showToast(translate('support.ticketClosedSuccess'), 'success');
        if (ticket && ticket.id) {
          currentTicket = ticket;
          renderTicketDetail(ticket);
        }
        hideCloseTicketModal();
        resetRating();
        if (closeTicketCommentEl) closeTicketCommentEl.value = '';
        if (closeTicketWorkflowStateSelectEl) closeTicketWorkflowStateSelectEl.value = '';
        // Mantem o detalhe aberto: se o chamado ficou sem nota, o painel de
        // avaliacao aparece imediatamente.
        await loadSupportTickets({ keepView: true });
      } catch (err) {
        showToast(translate('support.ticketCloseError', { error: String(err) }), 'error');
      } finally {
        closeTicketBtnEl.disabled = false;
        closeTicketBtnEl.textContent = translate('action.closeTicket');
      }
    });
  }

  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    if (closeTicketModalEl && !closeTicketModalEl.classList.contains('hidden')) {
      hideCloseTicketModal();
    }
    var attModal = document.getElementById('ticketAttachmentsModal');
    if (attModal && !attModal.classList.contains('hidden') && typeof hideTicketAttachmentsModal === 'function') {
      hideTicketAttachmentsModal();
    }
  });

  function bindSupportDropzone(containerEl, onDropFiles) {
    if (!containerEl) return;
    ['dragenter', 'dragover', 'dragleave', 'drop'].forEach(function (evName) {
      containerEl.addEventListener(evName, function (event) {
        event.preventDefault();
        event.stopPropagation();
        if (evName === 'dragenter' || evName === 'dragover') {
          containerEl.classList.add('is-dragover');
        } else {
          containerEl.classList.remove('is-dragover');
        }
        if (evName === 'drop' && event.dataTransfer && event.dataTransfer.files && event.dataTransfer.files.length) {
          onDropFiles(event.dataTransfer.files);
        }
      });
    });
  }
  bindSupportDropzone(document.getElementById('supportNewTicketView'), handleNewTicketFiles);
  bindSupportDropzone(commentComposeEl, handleCommentFiles);

  if (openCloseTicketBtnEl) {
    openCloseTicketBtnEl.addEventListener('click', function () {
      if (!currentTicketId) return;
      showCloseTicketModal();
    });
  }

  if (closeTicketModalCancelBtnEl) {
    closeTicketModalCancelBtnEl.addEventListener('click', function () {
      hideCloseTicketModal();
    });
  }

  if (closeTicketModalCancelBottomBtnEl) {
    closeTicketModalCancelBottomBtnEl.addEventListener('click', function () {
      hideCloseTicketModal();
    });
  }

  if (closeTicketModalEl) {
    closeTicketModalEl.addEventListener('click', function (e) {
      if (e.target === closeTicketModalEl) {
        hideCloseTicketModal();
      }
    });
  }

  // Anexos do chamado: botao no topo abre o modal; clique no fundo/fechar sai.
  if (ticketAttachmentsBtnEl) {
    ticketAttachmentsBtnEl.addEventListener('click', function () {
      if (!currentTicketId || !currentTicketAttachments.length) return;
      showTicketAttachmentsModal();
    });
  }
  if (ticketAttachmentsModalCloseBtnEl) {
    ticketAttachmentsModalCloseBtnEl.addEventListener('click', hideTicketAttachmentsModal);
  }
  if (ticketAttachmentsModalEl) {
    ticketAttachmentsModalEl.addEventListener('click', function (e) {
      if (e.target === ticketAttachmentsModalEl) {
        hideTicketAttachmentsModal();
      }
    });
  }
  bindTicketAttachmentsModalActions();
}

// ── Listagem ───────────────────────────────────────────────────────────────

async function loadSupportTickets(opts) {
  if (!supportTicketsListEl) return;
  var options = opts || {};
  if (!options.keepView) showSupportList();

  supportTicketsListEl.innerHTML =
    '<div class="sc-skeleton-list" aria-label="' + escapeHtml(translate('common.loading')) + '">' +
    '<div class="support-skeleton"></div><div class="support-skeleton"></div><div class="support-skeleton"></div></div>';
  if (ticketsResultCountEl) ticketsResultCountEl.textContent = '';

  var staleBanner = document.getElementById('supportStaleBanner');

  try {
    var api = appApi();
    var tickets;
    // Binding com status: permite avisar que a lista veio do cache offline.
    if (typeof api.GetSupportTicketsWithStatus === 'function') {
      var result = await api.GetSupportTicketsWithStatus();
      // Tolera tanto o envelope {tickets,stale} quanto um array cru (binário
      // antigo/build sem bindings regenerados).
      tickets = result && Array.isArray(result.tickets)
        ? result.tickets
        : (Array.isArray(result) ? result : []);
      renderSupportCacheState(result);
    } else {
      tickets = await api.GetSupportTickets();
      renderSupportCacheState(null);
    }
    supportTicketsAll = Array.isArray(tickets) ? tickets : [];
    supportTicketsLoadFailed = false;
    var states = [];
    try { states = await ensureWorkflowStates(false); } catch (e) { states = []; }
    renderTicketFilterControls(states);
    renderSupportTicketList(supportTicketsAll);
    updateSupportTabBadge(supportTicketsAll);
  } catch (err) {
    supportTicketsAll = [];
    supportTicketsById = {};
    supportTicketsLoadFailed = true;
    // Sem lista nem cache não há como saber o estado: assume somente consulta.
    supportOfflineReadOnly = true;
    applySupportOfflineMode();
    if (staleBanner) staleBanner.classList.add('hidden');
    // Agente provisionado aguardando liberação do servidor: mostra a
    // explicação (e não o erro cru "RuntimeError: ipc request support:tickets
    // falhou: HTTP 403 Forbidden: ..."), recarregando sozinho na liberação.
    if (isServerAuthorizationPending() || serverAuthLooksLikePendingError(err)) {
      if (serverAuthLooksLikePendingError(err)) refreshServerAuthorizationState();
      renderServerAuthWaitingState(supportTicketsListEl, {
        detail: translate('serverAuth.pending.tickets'),
        retryId: 'supportServerAuthRetryBtn',
        onRetry: function () { loadSupportTickets({ keepView: true }); },
      });
      return;
    }
    if (portalAuthErrorIsRequired(err)) {
      await refreshPortalAuthBar(true);
      var pol = portalAuthPolicy(portalAuthState);
      var providers = Array.isArray(pol.providers) ? pol.providers : [];
      supportTicketsListEl.innerHTML =
        '<div class="portal-auth-gate">' +
          '<div class="portal-auth-gate-title">Autenticação corporativa necessária</div>' +
          '<div class="portal-auth-gate-desc">Entre com sua conta corporativa para carregar seus chamados neste equipamento.</div>' +
          '<div class="portal-auth-actions">' +
            '<button id="supportInlinePortalSignInBtn" class="btn primary" type="button">' +
              escapeHtml(providers.length ? 'Entrar com conta corporativa' : 'Autenticar automaticamente') +
            '</button>' +
          '</div>' +
        '</div>';
      var inlineBtn = document.getElementById('supportInlinePortalSignInBtn');
      if (inlineBtn) {
        inlineBtn.addEventListener('click', function () {
          if (providers.length) handleStartPortalLogin();
          else handleTryTransparentPortalLogin();
        });
      }
      return;
    }
    if (portalAuthErrorIsCrossTenant(err)) {
      await refreshPortalAuthBar(false);
      supportTicketsListEl.innerHTML =
        '<div class="portal-auth-gate">' +
          '<div class="portal-auth-gate-title">Conta corporativa incompatível</div>' +
          '<div class="portal-auth-gate-desc">A conta conectada não pertence ao cliente deste computador. Clique em Trocar usuário acima para autenticar outra conta.</div>' +
        '</div>';
      return;
    }
    supportTicketsListEl.innerHTML = '<div class="meta">' + escapeHtml(translate('support.ticketListLoadError', { error: String(err) })) + '</div>';
  }
}

// Liberação concedida: recarrega a lista sozinho, sem o usuário trocar de aba.
if (typeof onServerAuthorizationChange === 'function') {
  onServerAuthorizationChange(function (mode) {
    if (mode === 'normal' && supportTicketsLoadFailed) {
      loadSupportTickets({ keepView: true });
    }
  });
}

function renderSupportTicketList(tickets) {
  if (!supportTicketsListEl) return;
  if (supportTicketsLoadFailed) return;

  var visible = sortTickets(filterTickets(tickets));
  var searchTerms = ticketSearchTerms();
  if (ticketsResultCountEl) {
    ticketsResultCountEl.textContent = visible.length
      ? translate('support.resultsCount', { count: visible.length })
      : '';
  }

  if (!visible.length) {
    supportTicketsById = {};
    var emptyKey = (tickets && tickets.length) ? 'support.noTicketsFiltered' : 'support.noTicketsPrompt';
    supportTicketsListEl.innerHTML = '<div class="meta">' + escapeHtml(translate(emptyKey)) + '</div>';
    return;
  }

  // Cache local por id: apenas o que pode gerar acao. Fechado+avaliado e
  // buscado ao vivo quando um filtro explicito o exibe.
  var cache = {};
  supportTicketsListEl.innerHTML = visible.map(function (t) {
    if (!(isTicketClosed(t) && isTicketRated(t))) {
      cache[t.id] = t;
    }
    var status = ticketStatusInfo(t);
    var priLabel = ticketPriorityLabel(t.priority);
    var priClass = ticketPriorityClass(t.priority);
    var cat = t.category || '';
    var date = formatDate(t.createdAt, '');
    var lastActivity = ticketLastActivityText(t);
    var ratingText = renderStars(t.rating);
    var awaitingBadge = isTicketAwaitingRating(t)
      ? '<span class="ticket-awaiting-rating-badge">' + escapeHtml(translate('support.awaitingRatingBadge')) + '</span>'
      : '';
    var snippet = '';
    if (searchTerms.length) {
      var visibleText = foldSearchTextPreserveLength((t.title || '') + ' ' + (t.category || '') + ' ' + String(t.id || ''));
      var descriptionText = foldSearchTextPreserveLength(t.description || '');
      var matchedOnlyInDescription = searchTerms.some(function (term) {
        return descriptionText.indexOf(term) >= 0 && visibleText.indexOf(term) < 0;
      });
      if (matchedOnlyInDescription) snippet = descriptionSnippet(t.description, searchTerms);
    }
    return '<button class="support-ticket-card" data-id="' + escapeHtml(t.id) + '">' +
      '<div class="ticket-subject">' + highlightSearchTerms(t.title || translate('support.untitledTicket'), searchTerms) + '</div>' +
      '<div class="ticket-header">' +
        '<span class="ticket-id-badge">#' + escapeHtml(String(t.id).substring(0, 8)) + '</span>' +
        '<span class="ticket-status-badge"' + safeStatusBadgeStyle(status.color) + '>' + escapeHtml(status.name) + '</span>' +
        '<span class="ticket-priority-badge ' + priClass + '">' + escapeHtml(priLabel) + '</span>' +
        ticketOriginBadgeHtml(t) +
        awaitingBadge +
      '</div>' +
      '<div class="ticket-meta">' +
        (cat ? '<span>' + highlightSearchTerms(cat, searchTerms) + '</span>' : '') +
        (date ? '<span>' + escapeHtml(translate('support.openedAtShort', { date: date })) + '</span>' : '') +
        (lastActivity ? '<span>' + escapeHtml(lastActivity) + '</span>' : '') +
        (ratingText ? '<span>' + escapeHtml(ratingText) + '</span>' : '') +
      '</div>' +
      (snippet ? '<div class="ticket-snippet">' + highlightSearchTerms(snippet, searchTerms) + '</div>' : '') +
    '</button>';
  }).join('');
  supportTicketsById = cache;

  supportTicketsListEl.querySelectorAll('.support-ticket-card').forEach(function (card) {
    card.addEventListener('click', function () {
      openTicketFromCard(card.getAttribute('data-id'));
    });
  });
}

async function openTicketFromCard(ticketId) {
  try {
    if (!ticketId) throw new Error('ticketId vazio');
    var ticket = supportTicketsById[ticketId];
    if (!ticket) {
      // Fora do cache local (ex.: fechado+avaliado visto por filtro explicito).
      ticket = await appApi().GetSupportTicketDetails(ticketId);
    }
    if (!ticket) throw new Error('ticket não encontrado');
    showTicketDetail(ticket);
  } catch (e) {
    console.error('support: falha ao abrir ticket do card:', e);
    if (typeof showFeedback === 'function') {
      showFeedback(translate('support.ticketLoadError', { error: String(e) }), true);
    }
  }
}

// ── Detalhe ────────────────────────────────────────────────────────────────

function showTicketDetail(t) {
  if (!t) return;
  var switchingTicket = currentTicketId !== t.id;
  currentTicketId = t.id;
  currentTicket = t;
  showSupportDetail();

  if (switchingTicket) {
    // Troca de chamado: limpa a avaliacao e anexos em rascunho do detalhe anterior.
    if (ratingStarsWidget) ratingStarsWidget.reset();
    if (ratingFeedbackEl) ratingFeedbackEl.value = '';
    commentAttachments = [];
    renderCommentAttachments();
    commentThumbCache = {};
    commentThumbOrder = [];
    setTicketAttachments([]);
    hideTicketAttachmentsModal();
  }

  renderTicketDetail(t);
  loadWorkflowStatesForClose(t);
  loadTicketComments(t.id);
  loadTicketFields(t.id);
  ensureWorkflowStates(false).then(function () {
    if (currentTicketId === t.id && currentTicket) renderTicketDetail(currentTicket);
  }).catch(function () { /* mantem o render atual */ });

  appApi().GetSupportTicketDetails(t.id)
    .then(function (fresh) {
      if (!fresh || currentTicketId !== t.id) return;
      currentTicket = fresh;
      renderTicketDetail(fresh);
      loadWorkflowStatesForClose(fresh);
    })
    .catch(function () { /* mantem dados ja exibidos */ });
}

function renderTicketDetail(t) {
  if (!t) return;
  var status = ticketStatusInfo(t);
  var priLabel = ticketPriorityLabel(t.priority);
  var priClass = ticketPriorityClass(t.priority);
  var date = formatDate(t.createdAt, '');
  var cat = t.category || '';
  var ratedAt = formatDate(t.ratedAt, '');
  var ratedBy = t.ratedBy || '';
  var closed = isTicketClosed(t);
  var rating = getTicketRating(t);
  var lastActivity = ticketLastActivityText(t);

  if (ticketDetailIdEl) ticketDetailIdEl.textContent = '#' + String(t.id || '').substring(0, 8);
  if (ticketDetailStatusEl) {
    ticketDetailStatusEl.textContent = status.name;
    // B14: cor do servidor validada antes de aplicar no style.
    var _statusColor = safeCssColor(status.color);
    if (_statusColor) {
      ticketDetailStatusEl.style.background = 'color-mix(in srgb, ' + _statusColor + ' 14%, transparent)';
      ticketDetailStatusEl.style.color = _statusColor;
    }
  }
  if (ticketDetailPriorityEl) {
    ticketDetailPriorityEl.textContent = priLabel;
    ticketDetailPriorityEl.className = 'ticket-priority-badge ' + priClass;
  }
  if (ticketDetailTitleEl) ticketDetailTitleEl.textContent = t.title || translate('support.untitledTicket');
  if (ticketDetailMetaEl) {
    ticketDetailMetaEl.innerHTML =
      (cat ? '<span>' + escapeHtml(cat) + '</span>' : '') +
      (t.originKind ? '<span>' + ticketOriginBadgeHtml(t) + '</span>' : '') +
      (t.templateName ? '<span>' + escapeHtml(translate('support.templateLabel', { name: t.templateName })) + '</span>' : '') +
      (date ? '<span>' + escapeHtml(translate('support.ticketOpenedAt', { date: date })) + '</span>' : '') +
      (lastActivity ? '<span>' + escapeHtml(lastActivity) + '</span>' : '') +
      (rating > 0 ? '<span>' + escapeHtml(translate('support.ratingDisplay', { rating: renderStars(rating) })) + '</span>' : '') +
      (ratedAt ? '<span>' + escapeHtml(translate('support.ratedAt', { date: ratedAt })) + '</span>' : '') +
      (ratedBy ? '<span>' + escapeHtml(translate('support.ratedBy', { name: ratedBy })) + '</span>' : '');
  }
  if (ticketDetailDescEl) renderTextWithLinks(ticketDetailDescEl, t.description || '');

  // Fechado: sem botao de fechar e sem compositor de comentario; oferece
  // reabertura e a avaliacao (CSAT) quando ainda nao avaliado.
  if (openCloseTicketBtnEl) openCloseTicketBtnEl.classList.toggle('hidden', closed);
  if (commentComposeEl) commentComposeEl.classList.toggle('hidden', closed);
  if (ticketClosedNoticeEl) ticketClosedNoticeEl.classList.toggle('hidden', !closed);
  if (closed && ticketClosedNoticeTextEl) {
    ticketClosedNoticeTextEl.textContent = t.closedAt
      ? translate('support.closedNotice', { date: formatDate(t.closedAt, '') })
      : translate('support.closedNoticeNoDate');
  }

  var showRatingPanel = closed && rating === 0;
  if (ticketRatingPanelEl) ticketRatingPanelEl.classList.toggle('hidden', !showRatingPanel);
  if (showRatingPanel && ratingStarsWidget) ratingStarsWidget.reset();
  if (ticketRatingSummaryEl) ticketRatingSummaryEl.classList.toggle('hidden', rating === 0);
  if (rating > 0 && ticketRatingSummaryBodyEl) {
    var parts = ['<div class="rating-summary-stars">' + escapeHtml(renderStars(rating)) + '</div>'];
    if (t.ratingFeedback) parts.push('<div class="rating-summary-feedback">' + escapeHtml(t.ratingFeedback) + '</div>');
    if (ratedAt) parts.push('<div class="meta">' + escapeHtml(translate('support.ratedAt', { date: ratedAt })) + '</div>');
    if (ratedBy) parts.push('<div class="meta">' + escapeHtml(translate('support.ratedBy', { name: ratedBy })) + '</div>');
    ticketRatingSummaryBodyEl.innerHTML = parts.join('');
  }
}

function closeTicketDetail() {
  currentTicketId = '';
  currentTicket = null;
  setTicketAttachments([]);
  hideTicketAttachmentsModal();
  showSupportList();
  hideCloseTicketModal();
  resetRating();
  if (ratingStarsWidget) ratingStarsWidget.reset();
  if (ratingFeedbackEl) ratingFeedbackEl.value = '';
  if (closeTicketWorkflowStateSelectEl) closeTicketWorkflowStateSelectEl.value = '';
  if (closeTicketCommentEl) closeTicketCommentEl.value = '';
}

// ── Acoes do detalhe ───────────────────────────────────────────────────────

// Rebusca o detalhe exibido. Usado quando o servidor rejeita uma acao porque o
// chamado mudou de estado fora da UI (ex.: tecnico encerrou enquanto o
// compositor estava aberto).
async function refreshCurrentTicketDetail() {
  if (!currentTicketId) return;
  try {
    var fresh = await appApi().GetSupportTicketDetails(currentTicketId);
    if (fresh && currentTicketId === fresh.id) {
      currentTicket = fresh;
      renderTicketDetail(fresh);
    }
  } catch (e) {
    // mantem os dados ja exibidos
  }
}

// ── Anexos do comentario ─────────────────────────────────────────────────
//
// O agent precisa anexar arquivos/prints AO COMENTAR um chamado. O anexo e do
// CHAMADO (EntityType "Ticket") e sobe pelo fluxo pre-assinado do backend via
// os bindings UploadTicketAttachment/DownloadTicketAttachment.

var commentAttachments = [];
// Abertura de chamado: o ticket ainda NAO existe, entao os anexos ficam em fila
// (base64) e sobem para o chamado recem-criado no submit.
var newTicketAttachments = [];
// Origem do proximo print capturado pelo overlay: comentario ou abertura.
var screenshotTarget = 'comment';
// Chamado em que o print foi pedido. A captura e assincrona (a janela do
// overlay pode demorar segundos): guardar o destino permite descartar o print
// com aviso quando o usuario troca de chamado/tela antes de ele chegar, em vez
// de anexar o conteudo no lugar errado.
var screenshotTargetTicketId = '';

// screenshotTargetStillValid confere se o contexto que pediu a captura ainda e
// o que esta na tela. Sem contexto gravado (build antigo/fluxo sem chamado) a
// entrega segue como antes.
function screenshotTargetStillValid(target, ticketId) {
  if (target === 'newTicket') {
    // A view do formulario vem de app-core-globals.js: sem ela (build/ordem
    // diferente) o comportamento antigo e mantido.
    if (typeof supportNewTicketViewEl === 'undefined' || !supportNewTicketViewEl) return true;
    return !supportNewTicketViewEl.classList.contains('hidden');
  }
  if (!ticketId) return true;
  return !!currentTicketId && currentTicketId === ticketId;
}

// Tipo de imagem (a miniatura so faz sentido para image/*).
function isImageAttachment(contentType) {
  return String(contentType || '').toLowerCase().indexOf('image/') === 0;
}

// Data URL da miniatura de um anexo que ja esta em base64 na fila local.
function attachmentDataUrl(contentType, base64Data) {
  if (!base64Data) return '';
  return 'data:' + (contentType || 'image/png') + ';base64,' + base64Data;
}

// Extrai apenas o payload base64 de uma data URL ("data:<mime>;base64,<dados>").
function dataUrlToBase64(dataUrl) {
  var raw = String(dataUrl || '');
  var comma = raw.indexOf(',');
  return comma >= 0 ? raw.slice(comma + 1) : raw;
}

// Icone de arquivo (PDF, zip...) quando nao ha miniatura de imagem.
var ATTACHMENT_FILE_ICON_SVG = '<svg viewBox="0 -960 960 960" width="22" height="22" fill="none" aria-hidden="true" focusable="false"><path d="M240-80q-33 0-56.5-23.5T160-160v-640q0-33 23.5-56.5T240-880h287q16 0 30.5 6t25.5 17l194 194q11 11 17 25.5t6 30.5v447q0 33-23.5 56.5T720-80H240Zm280-560v-160H240v640h480v-440H560q-17 0-28.5-11.5T520-640ZM240-800v200-200 640-640Z" fill="currentColor" /></svg>';
var ATTACHMENT_SETTINGS_TTL_MS = 60 * 1000;
var commentAttachmentSettings = null;
var commentAttachmentSettingsFetchedAt = 0;

async function ensureCommentAttachmentSettings() {
  if (commentAttachmentSettings && (Date.now() - commentAttachmentSettingsFetchedAt) < ATTACHMENT_SETTINGS_TTL_MS) {
    return commentAttachmentSettings;
  }
  try {
    var raw = await appApi().TicketCommentAttachmentSettings();
    var parsed = raw;
    if (typeof raw === 'string') {
      try { parsed = JSON.parse(raw); } catch (_) { parsed = null; }
    }
    commentAttachmentSettings = parsed && typeof parsed === 'object' ? parsed : null;
    if (commentAttachmentSettings) commentAttachmentSettingsFetchedAt = Date.now();
  } catch (err) {
    // Sem policy do servidor: cai no padrao local (o backend revalida sempre).
    commentAttachmentSettings = null;
    commentAttachmentSettingsFetchedAt = 0;
  }
  return commentAttachmentSettings;
}

function commentAttachmentLimitBytes() {
  var max = commentAttachmentSettings && Number(commentAttachmentSettings.maxFileSizeBytes);
  return max > 0 ? max : 100 * 1024 * 1024;
}

function commentAttachmentAllowed(contentType) {
  var wanted = String(contentType || 'application/octet-stream').split(';')[0].trim().toLowerCase();
  if (commentAttachmentSettings && commentAttachmentSettings.filterMode === 'denylist') {
    var blocked = commentAttachmentSettings.blockedContentTypes || [];
    for (var j = 0; j < blocked.length; j++) {
      if (String(blocked[j]).split(';')[0].trim().toLowerCase() === wanted) return false;
    }
    return true;
  }
  var list = (commentAttachmentSettings && commentAttachmentSettings.allowedContentTypes) || [];
  if (!list.length) return true;
  for (var i = 0; i < list.length; i++) {
    if (String(list[i]).split(';')[0].trim().toLowerCase() === wanted) return true;
  }
  return false;
}

function commentAttachmentSizeLabel(bytes) {
  var value = Number(bytes) || 0;
  if (value >= 1048576) return (value / 1048576).toFixed(1) + ' MB';
  if (value >= 1024) return (value / 1024).toFixed(1) + ' KB';
  return value + ' B';
}

// Enfileira o arquivo/print/gravação para o COMENTARIO (nao sobe nada ainda).
function queueCommentAttachment(fileName, contentType, base64Data, sizeBytes, extra) {
  var approx = Number(sizeBytes) || Math.floor(String(base64Data || '').length * 3 / 4);
  var limit = commentAttachmentLimitBytes();

  if (!commentAttachmentAllowed(contentType)) {
    showToast(translate('support.commentAttachmentTypeBlocked', { name: fileName }), 'error');
    return false;
  }
  if (approx > limit) {
    // Aviso com o limite: o arquivo NAO vai automaticamente para o repositorio
    // (o painel de anexos do chamado tem fluxo e limites proprios).
    showToast(translate('support.commentAttachmentTooLarge', {
      name: fileName,
      size: commentAttachmentSizeLabel(approx),
      limit: commentAttachmentSizeLabel(limit),
    }), 'error');
    showToast(translate('support.commentAttachmentUseRepository'), 'error');
    return false;
  }

  commentAttachments.push({
    fileName: fileName,
    contentType: contentType,
    base64: base64Data || '',
    recordingId: extra && extra.recordingId ? extra.recordingId : '',
    thumbnailBase64: extra && extra.thumbnailBase64 ? extra.thumbnailBase64 : '',
    sizeBytes: approx,
    uploading: false,
    attachmentId: null,
    failed: false,
    error: null,
  });
  renderCommentAttachments();
  return true;
}

// Sobe UM anexo enfileirado para o comentario recem-criado.
async function uploadCommentAttachment(ticketId, commentId, entry) {
  entry.uploading = true;
  renderCommentAttachments();
  try {
    if (entry.recordingId && typeof appApi().UploadTicketCommentAttachmentFromRecording === 'function') {
      entry.attachmentId = await appApi().UploadTicketCommentAttachmentFromRecording(
        ticketId, commentId, entry.recordingId);
    } else {
      entry.attachmentId = await appApi().UploadTicketCommentAttachment(
        ticketId, commentId, entry.fileName,
        entry.contentType || 'application/octet-stream', entry.base64);
    }
    entry.uploading = false;
    renderCommentAttachments();
  } catch (err) {
    entry.uploading = false;
    entry.failed = true;
    entry.error = String(err);
    renderCommentAttachments();
    showToast(translate('support.attachmentError', { name: entry.fileName, error: String(err) }), 'error');
  }
}

async function handleCommentFiles(files) {
  var fileList = Array.prototype.slice.call(files || []);
  if (!fileList.length) return;
  // Aguarda a policy antes de validar: sem isso o PRIMEIRO arquivo era checado
  // com o padrão local (10 MB) mesmo se o servidor tivesse um limite menor.
  await ensureCommentAttachmentSettings();
  fileList.forEach(function (file) {
    if (!file) return;
    var reader = new FileReader();
    reader.onload = function () {
      queueCommentAttachment(file.name || 'anexo', file.type, dataUrlToBase64(reader.result), file.size);
    };
    reader.onerror = function () {
      showToast(translate('support.attachmentReadError', { name: file.name }), 'error');
    };
    reader.readAsDataURL(file);
  });
}

// Recebe o print anotado do overlay assistido (mesma janela) e entrega para a
// fila do contexto que pediu a captura (comentario ou abertura de chamado).
window.dsvTicketCommentScreenshot = function (dataUrl) {
  var raw = String(dataUrl || '');
  if (!raw) return;
  var contentType = 'image/png';
  var match = /^data:([^;]+)/.exec(raw);
  if (match) contentType = match[1];
  var extension = contentType.indexOf('webp') >= 0 ? 'webp' : (contentType.indexOf('jpeg') >= 0 ? 'jpg' : 'png');
  var name = 'print-' + new Date().toISOString().replace(/[:.]/g, '-') + '.' + extension;
  var target = screenshotTarget === 'newTicket' ? 'newTicket' : 'comment';
  var targetTicketId = screenshotTargetTicketId;
  // Consome o destino: cada captura define o seu.
  screenshotTarget = 'comment';
  screenshotTargetTicketId = '';
  // A captura leva alguns segundos (congelar + selecionar + anotar): se nesse
  // meio-tempo o usuario trocou de chamado ou saiu do formulario de abertura,
  // o print NAO pode cair na fila do outro contexto (antes ele era anexado ao
  // chamado errado, ou ficava invisivel numa tela que nao estava aberta).
  if (!screenshotTargetStillValid(target, targetTicketId)) {
    showToast(translate('support.attachmentScreenshotWrongTarget'), 'error');
    return;
  }

  // Print do overlay vira File e entra no MESMO fluxo dos arquivos escolhidos
  // no input (validação de tipo/tamanho, prévia e upload presigned). Sem o
  // helper (build antigo), cai no enfileiramento direto em base64.
  var file = typeof screenshotDataUrlToFile === 'function'
    ? screenshotDataUrlToFile(raw, name)
    : null;
  if (file) {
    if (target === 'newTicket') {
      handleNewTicketFiles([file]);
    } else {
      void handleCommentFiles([file]);
    }
    return;
  }
  var base64 = dataUrlToBase64(raw);
  if (target === 'newTicket') {
    // A policy pode não ter sido buscada ainda (print antes de qualquer arquivo
    // escolhido no formulário): espera antes de validar tipo/tamanho.
    void ensureTicketAttachmentSettings().then(function () {
      queueNewTicketAttachment(name, contentType, base64, base64ApproxBytes(base64));
    });
  } else {
    void ensureCommentAttachmentSettings();
    queueCommentAttachment(name, contentType, base64, Math.floor(base64.length * 3 / 4));
  }
};

// ── Anexos na ABERTURA do chamado (fila local ate o ticket existir) ────────

// buildPendingAttachmentTile monta o tile de um anexo PENDENTE no composer
// (ainda nao enviado ao servidor), com o mesmo visual do composer do chat:
// miniatura para imagens, quadro com o nome para os demais arquivos e o botao
// "x" para remover. onRemove e chamado no clique para tirar o item da fila.
function buildPendingAttachmentTile(item, onRemove) {
  var tile = document.createElement('div');
  tile.className = 'chat-attachment';

  var base64 = item.base64Data || item.base64 || '';
  var thumbB64 = item.thumbnailBase64 || '';
  var name = item.fileName || 'anexo';
  var isImage = String(item.contentType || '').toLowerCase().indexOf('image/') === 0;
  var isVideo = String(item.contentType || '').toLowerCase().indexOf('video/') === 0;
  if (isImage && base64) {
    var thumb = document.createElement('img');
    thumb.src = 'data:' + item.contentType + ';base64,' + base64;
    thumb.alt = name;
    thumb.title = name;
    tile.appendChild(thumb);
  } else if (isVideo && thumbB64) {
    var vthumb = document.createElement('img');
    vthumb.src = 'data:image/jpeg;base64,' + thumbB64;
    vthumb.alt = name;
    vthumb.title = name;
    tile.appendChild(vthumb);
  } else if (isVideo && base64) {
    var vid = document.createElement('video');
    vid.src = 'data:' + item.contentType + ';base64,' + base64;
    vid.muted = true;
    vid.playsInline = true;
    vid.preload = 'metadata';
    vid.title = name;
    vid.style.width = '42px';
    vid.style.height = '42px';
    vid.style.objectFit = 'cover';
    vid.style.borderRadius = '6px';
    tile.appendChild(vid);
  } else {
    var file = document.createElement('span');
    file.className = 'chat-attachment-file';
    file.textContent = name;
    file.title = name;
    tile.appendChild(file);
  }

  var meta = document.createElement('span');
  meta.className = 'chat-attachment-meta';
  var bytes = Number(item.sizeBytes) > 0 ? Number(item.sizeBytes) : base64ApproxBytes(base64);
  meta.textContent = bytes > 0 ? name + ' (' + commentAttachmentSizeLabel(bytes) + ')' : name;
  tile.appendChild(meta);

  var remove = document.createElement('button');
  remove.type = 'button';
  remove.className = 'chat-attachment-remove';
  remove.title = translate('chat.screenshotRemove');
  remove.setAttribute('aria-label', translate('chat.screenshotRemove'));
  remove.textContent = '\u00d7';
  remove.addEventListener('click', function () {
    if (typeof onRemove === 'function') onRemove();
  });
  tile.appendChild(remove);

  return tile;
}

function renderNewTicketAttachments() {
  if (!newTicketAttachmentsEl) return;
  newTicketAttachmentsEl.innerHTML = '';
  if (!newTicketAttachments.length) {
    newTicketAttachmentsEl.classList.add('hidden');
    return;
  }
  newTicketAttachmentsEl.classList.remove('hidden');
  newTicketAttachments.forEach(function (item) {
    // Mesmo visual (e miniatura) do composer de comentario/chat com a IA.
    newTicketAttachmentsEl.appendChild(buildPendingAttachmentTile(item, function () {
      if (item.recordingId && typeof appApi().DiscardScreenRecordingFile === 'function') {
        appApi().DiscardScreenRecordingFile(item.recordingId).catch(function () {});
      }
      newTicketAttachments = newTicketAttachments.filter(function (entry) { return entry !== item; });
      renderNewTicketAttachments();
    }));
  });
}

// ── Anexos do COMENTARIO (fila do compositor do chamado) ──────────────────
//
// A fila commentAttachments e renderizada no container #commentAttachments
// (dentro de #commentCompose, em supportView.html) com o MESMO visual do
// composer do chat IA / abertura de chamado: buildPendingAttachmentTile monta
// o tile (miniatura da imagem ou quadro com o nome) e o "x" remove o item.
//
// Os estados vem de uploadCommentAttachment: entry.uploading enquanto o
// binding UploadTicketCommentAttachment esta em voo, entry.failed + entry.error
// quando ele falha e attachmentId preenchido quando o anexo ja subiu. Sem o
// translate() dos rotulos o usuario nao distingue "enviando" de "enviado".
function renderCommentAttachments() {
  // Container ausente (build antigo, view nao montada, outro template): a fila
  // continua valida em memoria, mas nao ha onde desenhar. No-op silencioso —
  // antes a chamada estourava ReferenceError e derrubava a abertura do chamado.
  var container = typeof commentAttachmentsEl !== 'undefined' ? commentAttachmentsEl : null;
  if (!container) return;

  // Sempre limpa: e o unico ponto de sincronizacao da UI com a fila (a lista
  // tambem e esvaziada na troca de chamado, em renderTicketDetail).
  container.innerHTML = '';
  if (!commentAttachments.length) {
    container.classList.add('hidden');
    return;
  }
  container.classList.remove('hidden');

  commentAttachments.forEach(function (item) {
    var tile = buildPendingAttachmentTile(item, function () {
      // Remover so vale para o que ainda nao subiu: um anexo ja enviado
      // pertence ao comentario no servidor.
      if (item.attachmentId) return;
      if (item.recordingId && typeof appApi().DiscardScreenRecordingFile === 'function') {
        appApi().DiscardScreenRecordingFile(item.recordingId).catch(function () {});
      }
      commentAttachments = commentAttachments.filter(function (entry) { return entry !== item; });
      renderCommentAttachments();
    });

    // Estado do envio: erro tem prioridade sobre "enviando" (uma falha nao
    // deixa o item preso no estado anterior).
    if (item.failed) {
      tile.classList.add('chat-attachment--error');
      var error = tile.querySelector('.chat-attachment-meta');
      if (error) {
        error.textContent = translate('support.attachmentError', {
          name: item.fileName || 'anexo',
          error: String(item.error || ''),
        });
      }
      tile.title = String(item.error || '');
      if (item.commentId) {
        var retryBtn = document.createElement('button');
        retryBtn.type = 'button';
        retryBtn.className = 'btn btn-xs btn-secondary';
        retryBtn.textContent = 'Tentar novamente';
        retryBtn.style.marginLeft = '6px';
        retryBtn.addEventListener('click', async function (e) {
          e.preventDefault();
          e.stopPropagation();
          item.failed = false;
          item.error = null;
          renderCommentAttachments();
          await uploadCommentAttachment(currentTicketId, item.commentId, item);
          commentAttachments = commentAttachments.filter(function (entry) { return entry.failed; });
          renderCommentAttachments();
          if (!item.failed) {
            showToast(translate('support.commentSent'), 'success');
            await loadTicketComments(currentTicketId);
          }
        });
        tile.appendChild(retryBtn);
      }
    } else if (item.uploading) {
      tile.classList.add('chat-attachment--uploading');
      var sending = tile.querySelector('.chat-attachment-meta');
      if (sending) {
        sending.textContent = (item.fileName || 'anexo') + ' · ' + translate('support.attachmentSending');
      }
      tile.setAttribute('aria-busy', 'true');
    } else if (item.attachmentId) {
      tile.classList.add('chat-attachment--sent');
      var sent = tile.querySelector('.chat-attachment-meta');
      if (sent) {
        sent.textContent = translate('support.attachmentSent', { name: item.fileName || 'anexo' });
      }
    }

    container.appendChild(tile);
  });
}

// commentAttachmentsUploading responde se AINDA ha upload em voo na fila do
// comentario. O submit usa isso para nao enviar o comentario pela metade: sem a
// funcao o "if" da linha do submitTicketComment estourava ReferenceError.
function commentAttachmentsUploading() {
  for (var i = 0; i < commentAttachments.length; i += 1) {
    if (commentAttachments[i] && commentAttachments[i].uploading) return true;
  }
  return false;
}

// Policy do REPOSITÓRIO do chamado (TicketAttachmentSettings: tipos + tamanho).
// A abertura de chamado usa os MESMOS limites do painel de anexos; antes ela
// enfileirava qualquer arquivo e a recusa só aparecia no upload — depois de o
// chamado já ter sido criado, com o anexo perdido e sem explicação.
var ticketAttachmentSettings = null;
var ticketAttachmentSettingsLoaded = false;
var ticketAttachmentSettingsFetchedAt = 0;
// Promise em voo: dois anexos escolhidos em sequência compartilham UMA busca em
// vez de o segundo passar sem policy (e sem validação).
var ticketAttachmentSettingsPending = null;

// ensureTicketAttachmentSettings busca a policy com TTL curto (60s). Sem ela
// (binding ausente, servidor sem policy, erro de rede) NÃO bloqueia nada: o
// backend revalida no upload e o padrão local só serve para dar uma mensagem melhor.
function ensureTicketAttachmentSettings() {
  if (ticketAttachmentSettingsLoaded && (Date.now() - ticketAttachmentSettingsFetchedAt) < ATTACHMENT_SETTINGS_TTL_MS) {
    return Promise.resolve(ticketAttachmentSettings);
  }
  if (ticketAttachmentSettingsPending) return ticketAttachmentSettingsPending;
  ticketAttachmentSettingsPending = loadTicketAttachmentSettings().then(function (settings) {
    ticketAttachmentSettings = settings;
    ticketAttachmentSettingsLoaded = true;
    ticketAttachmentSettingsFetchedAt = Date.now();
    ticketAttachmentSettingsPending = null;
    return settings;
  });
  return ticketAttachmentSettingsPending;
}

async function loadTicketAttachmentSettings() {
  try {
    var api = typeof appApi === 'function' ? appApi() : null;
    if (!api || typeof api.TicketAttachmentSettings !== 'function') {
      // Build sem o binding: avisa (i18n) e NÃO bloqueia — o servidor valida.
      showToast(translate('support.newTicketAttachmentSettingsUnavailable'), 'error');
      return null;
    }
    var raw = await api.TicketAttachmentSettings();
    var parsed = raw;
    if (typeof raw === 'string') {
      try { parsed = JSON.parse(raw); } catch (_) { parsed = null; }
    }
    return parsed && typeof parsed === 'object' ? parsed : null;
  } catch (err) {
    // Sem policy do servidor: avisa (i18n) e cai no comportamento anterior —
    // enfileira normalmente, porque quem decide de verdade é o upload.
    showToast(translate('support.newTicketAttachmentSettingsUnavailable'), 'error');
    return null;
  }
}

// Limite dos anexos criados NA ABERTURA do chamado pelo agent.
//
// Diferente do console (aba Anexos, que usa PUT direto no storage e suporta o
// limite grande de maxLargeFileSizeBytes, padrão 2 GB), este fluxo transporta o
// arquivo INTEIRO em base64 pelo binding do Wails (FileReader -> data URL ->
// UploadTicketAttachment). Aceitar 2 GB aqui estouraria a memória do webview e
// o limite de mensagem do IPC. Por isso usa o limite de CONVERSA
// (maxFileSizeBytes, 10 MB padrão); arquivos grandes devem ser anexados pela
// aba Anexos do console, que faz upload direto/resumível.
// O backend continua sendo a autoridade sobre o limite efetivo.
function ticketAttachmentLimitBytes() {
  var max = ticketAttachmentSettings && Number(ticketAttachmentSettings.maxFileSizeBytes);
  return max > 0 ? max : 100 * 1024 * 1024;
}

function ticketAttachmentAllowed(contentType) {
  var wanted = String(contentType || 'application/octet-stream').split(';')[0].trim().toLowerCase();
  if (ticketAttachmentSettings && ticketAttachmentSettings.filterMode === 'denylist') {
    var blocked = ticketAttachmentSettings.blockedContentTypes || [];
    for (var j = 0; j < blocked.length; j += 1) {
      if (String(blocked[j]).split(';')[0].trim().toLowerCase() === wanted) return false;
    }
    return true;
  }
  var list = (ticketAttachmentSettings && ticketAttachmentSettings.allowedContentTypes) || [];
  // Settings indisponíveis => lista vazia => não bloqueia.
  if (!list.length) return true;
  for (var i = 0; i < list.length; i += 1) {
    if (String(list[i]).split(';')[0].trim().toLowerCase() === wanted) return true;
  }
  return false;
}

// Aproximação do tamanho a partir do base64 (3/4 do comprimento).
function base64ApproxBytes(base64Data) {
  return Math.floor(String(base64Data || '').length * 3 / 4);
}

// Enfileira o anexo da ABERTURA do chamado validando tipo/tamanho como o
// comentário faz. Devolve true quando entrou na fila.
function queueNewTicketAttachment(fileName, contentType, base64Data, sizeBytes, extra) {
  var approx = Number(sizeBytes) > 0 ? Number(sizeBytes) : base64ApproxBytes(base64Data);
  var limit = ticketAttachmentLimitBytes();

  if (!ticketAttachmentAllowed(contentType)) {
    showToast(translate('support.newTicketAttachmentTypeBlocked', {
      name: fileName,
      type: contentType || 'application/octet-stream',
    }), 'error');
    return false;
  }
  if (ticketAttachmentSettings && approx > limit) {
    showToast(translate('support.newTicketAttachmentTooLarge', {
      name: fileName,
      size: commentAttachmentSizeLabel(approx),
      limit: commentAttachmentSizeLabel(limit),
    }), 'error');
    return false;
  }

  newTicketAttachments.push({
    fileName: fileName,
    contentType: contentType || 'application/octet-stream',
    base64Data: base64Data || '',
    recordingId: extra && extra.recordingId ? extra.recordingId : '',
    thumbnailBase64: extra && extra.thumbnailBase64 ? extra.thumbnailBase64 : '',
    sizeBytes: approx,
    failed: false,
    error: null,
  });
  renderNewTicketAttachments();
  return true;
}

async function handleNewTicketFiles(files) {
  // Copia a lista ANTES do await: o chamador limpa o input (value = '') logo
  // depois desta chamada e o FileList é "vivo" — iterar depois do await perdia
  // os arquivos recém-escolhidos.
  var list = Array.prototype.slice.call(files || []);
  // Aguarda a policy antes de validar: sem isso o PRIMEIRO arquivo era checado
  // com o padrão local mesmo se o servidor tivesse um limite/tipo diferente
  // (mesmo motivo do "await" em handleCommentFiles).
  await ensureTicketAttachmentSettings();
  list.forEach(function (file) {
    if (!file) return;
    var reader = new FileReader();
    reader.onload = function () {
      queueNewTicketAttachment(file.name || 'anexo', file.type, dataUrlToBase64(reader.result), file.size);
    };
    reader.onerror = function () {
      showToast(translate('support.attachmentReadError', { name: file.name }), 'error');
    };
    reader.readAsDataURL(file);
  });
}

// Sobe a fila para o chamado recem-criado. Falha em um anexo nao impede o
// chamado (que ja existe) — o usuario ve o aviso e pode anexar depois.
async function uploadNewTicketAttachments(ticketId) {
  var failures = 0;
  var pending = newTicketAttachments.slice();
  for (var i = 0; i < pending.length; i += 1) {
    var item = pending[i];
    try {
      if (item.recordingId && typeof appApi().UploadTicketAttachmentFromRecording === 'function') {
        await appApi().UploadTicketAttachmentFromRecording(ticketId, item.recordingId);
      } else {
        await appApi().UploadTicketAttachment(
          ticketId, item.fileName, item.contentType, item.base64Data);
      }
    } catch (err) {
      failures += 1;
      showToast(translate('support.attachmentError', { name: item.fileName, error: String(err) }), 'error');
    }
  }
  newTicketAttachments = [];
  renderNewTicketAttachments();
  if (failures === 0 && pending.length > 0) {
    showToast(translate('support.attachmentsSent', { count: pending.length }), 'success');
  }
}

function requestNewTicketScreenshot() {
  screenshotTarget = 'newTicket';
  screenshotTargetTicketId = '';
  if (typeof openScreenshotCapture !== 'function') {
    screenshotTarget = 'comment';
    showToast(translate('support.attachmentScreenshotUnavailable'), 'error');
    return;
  }
  openScreenshotCapture({ ticketComment: true });
}

function requestCommentScreenshot() {
  screenshotTarget = 'comment';
  screenshotTargetTicketId = currentTicketId || '';
  if (typeof openScreenshotCapture !== 'function') {
    screenshotTargetTicketId = '';
    showToast(translate('support.attachmentScreenshotUnavailable'), 'error');
    return;
  }
  openScreenshotCapture({ ticketComment: true });
}

function requestSupportScreenRecording(destination) {
  var api = appApi();
  if (!api || typeof api.StartScreenRecording !== 'function') {
    showToast('Gravação de tela indisponível nesta versão.', 'error');
    return;
  }
  api.StartScreenRecording(destination, 0).catch(function (err) {
    var msg = err && err.message ? err.message : String(err || 'Falha ao iniciar gravação.');
    showToast(msg, 'error');
  });
}

var supportScreenRecordingEventsBound = false;

function bindSupportScreenRecordingEvents() {
  if (supportScreenRecordingEventsBound) return;
  if (!window.wails || typeof window.wails.on !== 'function') return;
  supportScreenRecordingEventsBound = true;
  window.wails.on('recording:completed', async function (data) {
    if (!data || (!data.recordingId && !data.dataBase64)) return;
    if (data.destination !== 'new-ticket' && data.destination !== 'comment') return;
    var fileName = data.fileName || ('gravacao-' + Date.now() + '.mp4');
    var mimeType = data.mimeType || 'video/mp4';
    var extra = {
      recordingId: data.recordingId || '',
      thumbnailBase64: data.thumbnailBase64 || '',
    };
    var added = false;
    if (data.destination === 'new-ticket') {
      await ensureTicketAttachmentSettings();
      added = queueNewTicketAttachment(fileName, mimeType, data.dataBase64 || '', data.sizeBytes, extra);
    } else if (data.destination === 'comment') {
      await ensureCommentAttachmentSettings();
      added = queueCommentAttachment(fileName, mimeType, data.dataBase64 || '', data.sizeBytes, extra);
    }
    if (!added && data.recordingId && typeof appApi().DiscardScreenRecordingFile === 'function') {
      appApi().DiscardScreenRecordingFile(data.recordingId).catch(function () {});
    }
    if (added) {
      var suffix = data.stoppedByLimit
        ? (data.limitReason === 'size' ? ' (limite de tamanho atingido)' : ' (limite de tempo atingido)')
        : '';
      showToast('Gravação anexada: ' + fileName + suffix, 'success');
    }
  });
  window.wails.on('recording:error', function (data) {
    if (!data || (data.destination !== 'new-ticket' && data.destination !== 'comment')) return;
    showToast(data.error || 'Erro ao gravar a tela.', 'error');
  });
}

async function submitTicketComment() {
  if (!currentTicketId || !commentInputEl || !submitCommentBtnEl) return;
  if (isTicketClosed(currentTicket)) {
    showToast(translate('support.commentsBlocked'), 'error');
    return;
  }
  var content = commentInputEl.value.trim();
  var queuedAttachments = commentAttachments.filter(function (item) { return !item.failed && !item.attachmentId; });
  if (!content && queuedAttachments.length === 0) { showToast(translate('support.enterComment'), 'error'); return; }
  if (commentAttachmentsUploading()) {
    showToast(translate('support.attachmentUploading'), 'error');
    return;
  }
  var payloadContent = content || 'Anexo enviado';
  submitCommentBtnEl.disabled = true;
  try {
    // O comentario nasce ANTES dos anexos: o anexo de conversa e filho do
    // comentario (EntityType "TicketComment"), entao precisamos do id.
    var created = await appApi().AddTicketCommentWithOptions(currentTicketId, payloadContent);
    var commentId = created && created.id;
    commentInputEl.value = '';
    if (queuedAttachments.length) {
      if (commentId) {
        for (var i = 0; i < queuedAttachments.length; i++) {
          queuedAttachments[i].commentId = commentId;
          await uploadCommentAttachment(currentTicketId, commentId, queuedAttachments[i]);
        }
      } else {
        showToast(translate('support.commentAttachmentNoId'), 'error');
        queuedAttachments.forEach(function (item) {
          item.failed = true;
          item.error = 'comentario sem id';
        });
      }
    }
    // Mantem apenas os que falharam para o usuario poder tentar de novo.
    commentAttachments = commentAttachments.filter(function (item) { return item.failed; });
    renderCommentAttachments();
    showToast(translate('support.commentSent'), 'success');
    await loadTicketComments(currentTicketId);
  } catch (err) {
    showToast(translate('support.commentSendError', { error: String(err) }), 'error');
    // O estado local pode estar defasado (chamado encerrado no servidor):
    // sincroniza para esconder o compositor e oferecer a reabertura.
    await refreshCurrentTicketDetail();
  } finally {
    submitCommentBtnEl.disabled = false;
  }
}

async function reopenTicket() {
  if (!currentTicketId || !reopenTicketBtnEl) return;
  var confirmed = typeof showConfirmModal === 'function'
    ? await showConfirmModal({
        title: translate('support.reopenTicket'),
        message: translate('support.reopenConfirm'),
        confirmLabel: translate('support.reopenTicket'),
      })
    : window.confirm(translate('support.reopenConfirm'));
  if (!confirmed) return;

  var previousText = reopenTicketBtnEl.textContent;
  reopenTicketBtnEl.disabled = true;
  reopenTicketBtnEl.textContent = translate('support.reopening');
  try {
    var ticket = await appApi().ReopenSupportTicket(currentTicketId);
    showToast(translate('support.reopenSuccess'), 'success');
    if (ticket && ticket.id) {
      currentTicket = ticket;
      renderTicketDetail(ticket);
    }
    await loadTicketComments(currentTicketId);
    await loadSupportTickets({ keepView: true });
    if (currentTicketId) renderTicketDetail(currentTicket);
  } catch (err) {
    showToast(translate('support.reopenError', { error: String(err) }), 'error');
  } finally {
    reopenTicketBtnEl.disabled = false;
    reopenTicketBtnEl.textContent = previousText || translate('support.reopenTicket');
  }
}

async function submitTicketRating() {
  if (!currentTicketId || !submitRatingBtnEl) return;
  var rating = ratingStarsWidget ? ratingStarsWidget.value : 0;
  if (rating < 1) {
    showToast(translate('support.selectRating'), 'error');
    return;
  }
  var feedback = ratingFeedbackEl ? ratingFeedbackEl.value.trim() : '';

  submitRatingBtnEl.disabled = true;
  submitRatingBtnEl.textContent = translate('support.ratingSending');
  try {
    var ticket = await appApi().RateSupportTicket(currentTicketId, rating, feedback);
    showToast(translate('support.ratingSuccess'), 'success');
    if (ticket && ticket.id) {
      currentTicket = ticket;
      renderTicketDetail(ticket);
    }
    if (ratingFeedbackEl) ratingFeedbackEl.value = '';
    // O chamado avaliado sai da listagem padrao; recarrega sem trocar de tela.
    await loadSupportTickets({ keepView: true });
  } catch (err) {
    showToast(translate('support.ratingError', { error: String(err) }), 'error');
    await refreshCurrentTicketDetail();
  } finally {
    submitRatingBtnEl.disabled = false;
    submitRatingBtnEl.textContent = translate('support.submitRating');
  }
}

// ── Campos personalizados do chamado (somente leitura) ────────────────────

function formatFieldValue(rawJson) {
  if (rawJson === null || rawJson === undefined || rawJson === '') return '';
  var value = rawJson;
  try {
    value = JSON.parse(rawJson);
  } catch (e) {
    // mantem o valor cru quando nao for JSON valido
  }
  if (value === null || value === undefined) return '';
  if (typeof value === 'boolean') return value ? translate('support.yes') : translate('support.no');
  if (Array.isArray(value)) return value.map(function (v) { return String(v); }).join(', ');
  return String(value);
}

function ticketDataRow(label, value) {
  var text = (value === null || value === undefined || value === '') ? '—' : String(value);
  return '<div class="ticket-field-row">' +
    '<span class="ticket-field-label">' + escapeHtml(label || '') + '</span>' +
    '<span class="ticket-field-value">' + escapeHtml(text) + '</span>' +
  '</div>';
}

async function loadTicketFields(ticketId) {
  if (!ticketCustomFieldsEl) return;
  ticketCustomFieldsEl.classList.add('hidden');
  ticketCustomFieldsEl.innerHTML = '';
  if (!ticketId) return;
  try {
    var api = appApi();
    // Uma falha (ex.: /answers indisponivel) nao pode esconder a outra secao.
    var fieldsPromise = typeof api.GetTicketFields === 'function'
      ? api.GetTicketFields(ticketId).catch(function () { return []; })
      : Promise.resolve([]);
    var answersPromise = typeof api.GetTicketAnswers === 'function'
      ? api.GetTicketAnswers(ticketId).catch(function () { return []; })
      : Promise.resolve([]);
    var results = await Promise.all([fieldsPromise, answersPromise]);
    if (currentTicketId !== ticketId) return;

    var fields = Array.isArray(results[0]) ? results[0] : [];
    var answers = Array.isArray(results[1]) ? results[1] : [];
    if (!fields.length && !answers.length) return;

    var parts = ['<h4>' + escapeHtml(translate('support.ticketFields')) + '</h4>'];
    if (fields.length) {
      parts.push('<div class="ticket-fields-group-title">' + escapeHtml(translate('support.templateFields')) + '</div>');
      parts.push(fields.map(function (f) {
        return ticketDataRow(f.label || f.name, formatFieldValue(f.valueJson));
      }).join(''));
    }
    if (answers.length) {
      parts.push('<div class="ticket-fields-group-title">' + escapeHtml(translate('support.ticketAnswers')) + '</div>');
      parts.push(answers.map(function (a) {
        return ticketDataRow(a.questionLabel || a.questionKey, a.valueText);
      }).join(''));
    }
    ticketCustomFieldsEl.innerHTML = parts.join('');
    ticketCustomFieldsEl.classList.remove('hidden');
  } catch (err) {
    console.warn('[support] falha ao carregar dados do chamado:', err);
  }
}

// ── Conversa do chamado (layout estilo chat) ───────────────────────────────
// Comentarios criados pelo usuario local/agent ficam a direita; os do suporte
// remoto (tecnico/portal) a esquerda — mesma linguagem visual do chat do app.

function isOwnTicketComment(comment) {
  return String((comment && comment.author) || '').trim().toLowerCase() === 'agent';
}

function formatChatDay(value) {
  var d = value instanceof Date ? value : new Date(value);
  if (isNaN(d.getTime())) return '';
  try {
    return d.toLocaleDateString(getAppLocaleTag(getAppLocale()));
  } catch (e) {
    return d.toLocaleDateString();
  }
}

function formatChatTime(value) {
  var d = value instanceof Date ? value : new Date(value);
  if (isNaN(d.getTime())) return '';
  try {
    return d.toLocaleTimeString(getAppLocaleTag(getAppLocale()), { hour: '2-digit', minute: '2-digit' });
  } catch (e) {
    return d.toLocaleTimeString();
  }
}

// Data + hora no proprio balao (o separador de dia centralizado foi removido:
// a data agora fica ao lado do nome de quem enviou, junto da hora).
function formatChatDayTime(value) {
  var day = formatChatDay(value);
  var time = formatChatTime(value);
  if (day && time) return day + ' ' + time;
  return day || time;
}

// Anexo de COMENTARIO na conversa. Imagem vira MINIATURA clicavel (abre no
// lightbox, igual ao anexo do chat com a IA); o nome continua baixando o
// arquivo pelo servico. Antes o anexo era so um chip de texto com o nome.
function isVideoAttachment(contentType, fileName) {
  var ct = String(contentType || '').toLowerCase();
  if (ct === 'video/mp4' || ct === 'video/webm') return true;
  var lower = String(fileName || '').toLowerCase();
  return lower.endsWith('.mp4') || lower.endsWith('.webm');
}

function ticketCommentAttachmentHtml(comment, a) {
  var fileName = escapeHtml(a.fileName || 'anexo');
  var attrs = ' data-comment-id="' + escapeHtml(comment.id) + '"' +
    ' data-attachment-id="' + escapeHtml(a.id) + '"' +
    ' data-file-name="' + fileName + '"' +
    ' data-content-type="' + escapeHtml(a.contentType || '') + '"';
  var nameButton = '<button type="button" class="ticket-msg-attachment-name-btn"' +
    ' data-action="download" title="' + fileName + '">' +
    '<span class="ticket-msg-attachment-name">' + fileName + '</span>' +
    '</button>';
  if (isVideoAttachment(a.contentType, a.fileName)) {
    var playBtn = '<button type="button" class="btn subtle btn-xs" data-action="play-video" title="Assistir vídeo">▶</button>';
    return '<div class="ticket-msg-attachment ticket-msg-attachment--video"' + attrs + '>' + playBtn + nameButton + '</div>';
  }
  if (!isImageAttachment(a.contentType)) {
    return '<div class="ticket-msg-attachment"' + attrs + '>' + nameButton + '</div>';
  }
  return '<div class="ticket-msg-attachment ticket-msg-attachment--image"' + attrs + '>' +
    '<button type="button" class="ticket-msg-attachment-thumb-btn" data-action="preview"' +
    ' title="' + escapeHtml(translate('support.viewImage')) + '">' +
    '<img class="ticket-msg-attachment-thumb" alt="' + fileName + '" hidden />' +
    '</button>' +
    nameButton +
    '</div>';
}

function ticketCommentAttachmentsHtml(comment, attachments) {
  if (!attachments || !attachments.length) return '';
  return '<div class="ticket-msg-attachments">' +
    attachments.map(function (a) { return ticketCommentAttachmentHtml(comment, a); }).join('') +
    '</div>';
}

// Cache das miniaturas ja baixadas (chave = id do anexo) para nao repetir o
// download a cada re-render da conversa. Teto de 24 (mesmo limite do chat):
// cada miniatura pode chegar a 10 MB em base64, sem teto a memoria crescia
// sem limite em chamados com muitos prints.
var commentThumbCache = {};
var commentThumbOrder = [];
var COMMENT_THUMB_LIMIT = 24;

function rememberCommentThumbnail(attachmentId, dataUrl) {
  commentThumbCache[attachmentId] = dataUrl;
  commentThumbOrder.push(attachmentId);
  while (commentThumbOrder.length > COMMENT_THUMB_LIMIT) {
    var oldest = commentThumbOrder.shift();
    if (oldest !== attachmentId) { delete commentThumbCache[oldest]; }
  }
}

// Re-ancora no fim da conversa quando a miniatura termina de carregar e o
// usuario ainda estava no fim (senao o print novo ficava abaixo do quadro,
// porque a altura da lista muda DEPOIS do scroll inicial).
function pinCommentsToBottomIfNear() {
  if (!commentsListEl) return;
  var distance = commentsListEl.scrollHeight - commentsListEl.scrollTop - commentsListEl.clientHeight;
  if (distance <= 64) { commentsListEl.scrollTop = commentsListEl.scrollHeight; }
}

function loadCommentThumbnail(ticketId, commentId, attachmentId, contentType) {
  if (commentThumbCache[attachmentId]) {
    return Promise.resolve(commentThumbCache[attachmentId]);
  }
  var request;
  try {
    request = appApi().DownloadTicketCommentAttachment(ticketId, commentId, attachmentId);
  } catch (err) {
    // appApi() lanca quando o binding do Wails nao esta disponivel. Sem isto o
    // throw SINCRONO escapava do hydrate e derrubava a conversa inteira.
    return Promise.reject(err);
  }
  return Promise.resolve(request).then(function (payload) {
    var dataUrl = attachmentDataUrl(
      (payload && payload.contentType) || contentType,
      payload && payload.base64);
    if (dataUrl) rememberCommentThumbnail(attachmentId, dataUrl);
    return dataUrl;
  });
}

// Preenche as miniaturas dos anexos de imagem ja renderizados nos balões.
// Falha e silenciosa: sem miniatura, o nome continua baixando o arquivo.
function hydrateCommentAttachmentThumbnails(ticketId) {
  if (!commentsListEl) return;
  var tiles = commentsListEl.querySelectorAll('.ticket-msg-attachment--image');
  Array.prototype.forEach.call(tiles, function (tile) {
    try {
      var img = tile.querySelector('.ticket-msg-attachment-thumb');
      if (!img || img.getAttribute('src')) return;
      var commentId = tile.getAttribute('data-comment-id');
      var attachmentId = tile.getAttribute('data-attachment-id');
      if (!commentId || !attachmentId) return;
      loadCommentThumbnail(ticketId, commentId, attachmentId, tile.getAttribute('data-content-type'))
        .then(function (dataUrl) {
          if (!dataUrl || !img.isConnected) return;
          img.addEventListener('load', pinCommentsToBottomIfNear);
          img.src = dataUrl;
          img.removeAttribute('hidden');
          var btn = tile.querySelector('.ticket-msg-attachment-thumb-btn');
          if (btn) btn.classList.add('ticket-msg-attachment-thumb-btn--ready');
        })
        .catch(function () {
          // Sem miniatura (offline/erro): vira chip de nome, sem caixa vazia.
          var btn = tile.querySelector('.ticket-msg-attachment-thumb-btn');
          if (btn) btn.remove();
          tile.classList.remove('ticket-msg-attachment--image');
        });
    } catch (err) {
      // Um tile problemático nao pode impedir a hidratacao dos demais.
    }
  });
}

function ticketCommentHtml(c) {
  var own = isOwnTicketComment(c);
  var author = own ? translate('support.you') : (c.author || translate('support.supportTeam'));
  var when = formatChatDayTime(c.createdAt);
  // Comentario excluido no console continua LEGIVEL: apenas marcado.
  var deleted = !!(c && c.deletedAt);
  var attachments = (c && c.attachments) || [];
  var attachmentsHtml = ticketCommentAttachmentsHtml(c, attachments);
  return '<div class="ticket-msg ' + (own ? 'own' : 'other') + (deleted ? ' deleted' : '') + '">' +
    '<div class="ticket-bubble">' +
      (deleted ? '<em>' + escapeHtml(c.content) + '</em>' : escapeHtml(c.content)) +
      attachmentsHtml +
    '</div>' +
    '<div class="ticket-msg-meta">' +
      '<span class="ticket-msg-author">' + escapeHtml(author) + '</span>' +
      (when ? '<span class="ticket-msg-time">' + escapeHtml(when) + '</span>' : '') +
      (deleted ? '<span class="ticket-msg-deleted">' + escapeHtml(translate('support.commentDeleted')) + '</span>' : '') +
    '</div>' +
  '</div>';
}

// ── Anexos do CHAMADO (modal no topo do detalhe) ─────────────────────────
//
// Antes a lista de anexos do repositório era jogada no RODAPÉ da linha do tempo
// dos comentários. Agora vive em um modal aberto pelo botão "Anexos" no topo do
// detalhe e cobre os DOIS níveis (repositório + conversa). O download continua
// sendo feito pelo serviço (grava em disco e devolve o caminho).

// Anexos do chamado atual (repositório + conversa), preenchidos por
// loadTicketComments. Ficam em memória até trocar de chamado.
var currentTicketAttachments = [];

function ticketAttachmentOriginLabel(item) {
  return item && item.origin === 'comment'
    ? translate('support.attachmentsOriginComment')
    : translate('support.attachmentsOriginRepository');
}

function ticketAttachmentsModalHtml(items) {
  if (!items || !items.length) {
    return '<div class="meta ticket-attachments-empty">' +
      escapeHtml(translate('support.attachmentsEmpty')) + '</div>';
  }
  var rows = items.map(function (a) {
    var isComment = a.origin === 'comment';
    var meta = [ticketAttachmentOriginLabel(a), commentAttachmentSizeLabel(a.sizeBytes)];
    if (isComment && a.commentAuthor) meta.push(a.commentAuthor);
    return '<div class="ticket-attachment-row ticket-attachment-row--' + (isComment ? 'comment' : 'repository') + '"' +
      ' data-attachment-id="' + escapeHtml(a.id) + '"' +
      ' data-comment-id="' + escapeHtml(a.commentId || '') + '"' +
      ' data-origin="' + (isComment ? 'comment' : 'repository') + '"' +
      ' data-file-name="' + escapeHtml(a.fileName) + '">' +
      '<div class="ticket-attachment-info">' +
        '<span class="ticket-attachment-row-name" title="' + escapeHtml(a.fileName) + '">' +
          escapeHtml(a.fileName) + '</span>' +
        '<span class="ticket-attachment-row-meta">' + escapeHtml(meta.join(' \u00b7 ')) + '</span>' +
      '</div>' +
      '<div class="ticket-attachment-row-actions">' +
        '<button type="button" class="btn subtle btn-sm" data-action="save">' +
          escapeHtml(translate('support.saveAttachment')) + '</button>' +
        '<button type="button" class="btn subtle btn-sm" data-action="save-as">' +
          escapeHtml(translate('support.saveAs')) + '</button>' +
      '</div>' +
    '</div>';
  }).join('');
  return '<div class="ticket-attachment-rows">' + rows + '</div>';
}

function renderTicketAttachmentsModal() {
  if (!ticketAttachmentsModalListEl) return;
  ticketAttachmentsModalListEl.innerHTML = ticketAttachmentsModalHtml(currentTicketAttachments);
}

// Atualiza o contador do botão do topo (some quando não há anexo).
function updateTicketAttachmentsButton() {
  var count = (currentTicketAttachments || []).length;
  if (ticketAttachmentsCountEl) {
    ticketAttachmentsCountEl.textContent = String(count);
    ticketAttachmentsCountEl.classList.toggle('hidden', count === 0);
  }
  if (ticketAttachmentsBtnEl) {
    ticketAttachmentsBtnEl.disabled = count === 0;
  }
}

function setTicketAttachments(items) {
  currentTicketAttachments = (items || []).filter(function (a) { return !!a; });
  updateTicketAttachmentsButton();
  if (ticketAttachmentsModalEl && !ticketAttachmentsModalEl.classList.contains('hidden')) {
    renderTicketAttachmentsModal();
  }
}

function showTicketAttachmentsModal() {
  if (!currentTicketId) return;
  renderTicketAttachmentsModal();
  if (ticketAttachmentsModalEl) ticketAttachmentsModalEl.classList.remove('hidden');
}

function hideTicketAttachmentsModal() {
  if (ticketAttachmentsModalEl) ticketAttachmentsModalEl.classList.add('hidden');
}

document.addEventListener('keydown', function (e) {
  if (e.key !== 'Escape') return;
  if (ticketAttachmentsModalEl && !ticketAttachmentsModalEl.classList.contains('hidden')) {
    hideTicketAttachmentsModal();
  } else if (closeTicketModalEl && !closeTicketModalEl.classList.contains('hidden')) {
    hideCloseTicketModal();
  }
});

function ticketAttachmentItemFromRow(row) {
  return {
    id: row.getAttribute('data-attachment-id') || '',
    commentId: row.getAttribute('data-comment-id') || '',
    origin: row.getAttribute('data-origin') || 'repository',
    fileName: row.getAttribute('data-file-name') || 'anexo'
  };
}

// Baixa o anexo pelo serviço. destPath vazio = pasta padrão (Downloads do
// usuário, resolvida no backend); com destPath = caminho do "Salvar como".
function saveTicketAttachmentItem(item, destPath) {
  var api = appApi();
  var ticketId = currentTicketId;
  if (!ticketId || !item || !item.id) return Promise.reject(new Error('anexo invalido'));
  if (item.origin === 'comment') {
    if (!item.commentId) return Promise.reject(new Error('comentario do anexo ausente'));
    if (destPath) {
      return api.SaveTicketCommentAttachmentAs(ticketId, item.commentId, item.id, item.fileName, destPath);
    }
    return api.SaveTicketCommentAttachment(ticketId, item.commentId, item.id, item.fileName);
  }
  if (destPath) {
    return api.SaveTicketAttachmentAs(ticketId, item.id, item.fileName, destPath);
  }
  return api.SaveTicketAttachment(ticketId, item.id, item.fileName);
}

// askPath = true abre o diálogo nativo "Salvar como"; false salva na pasta padrão.
function saveTicketAttachment(item, askPath, button) {
  if (button) button.disabled = true;
  var start = Promise.resolve({ destPath: '', asked: false });
  if (askPath) {
    start = Promise.resolve().then(function () {
      var api = appApi();
      if (typeof api.ChooseTicketAttachmentSavePath !== 'function') {
        // Build antigo sem o binding do diálogo: não trava o download, cai para
        // a pasta padrão.
        return { destPath: '', asked: false };
      }
      return api.ChooseTicketAttachmentSavePath(item.fileName, translate('support.saveAsDialogTitle'))
        .then(function (destPath) { return { destPath: destPath || '', asked: true }; });
    });
  }
  return start.then(function (choice) {
    // Usuário cancelou o diálogo: não baixa nem avisa.
    if (choice.asked && !choice.destPath) return null;
    return saveTicketAttachmentItem(item, choice.destPath);
  }).then(function (path) {
    if (path === null) return;
    showToast(translate('support.attachmentSaved', { path: path || '' }), 'success');
  }).catch(function (err) {
    showToast(translate('support.attachmentError', { name: item.fileName, error: String(err) }), 'error');
  }).then(function () {
    if (button) button.disabled = false;
  });
}

// Delegação de evento no container do modal (os itens são re-renderizados).
function bindTicketAttachmentsModalActions() {
  if (!ticketAttachmentsModalListEl) return;
  ticketAttachmentsModalListEl.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('button[data-action]') : null;
    if (!btn) return;
    var row = btn.closest ? btn.closest('.ticket-attachment-row') : null;
    if (!row) return;
    saveTicketAttachment(ticketAttachmentItemFromRow(row), btn.getAttribute('data-action') === 'save-as', btn);
  });
}

// Baixa o anexo do comentario pelo servico (grava em disco e devolve o
// caminho) — o webview nao monta mais data URL com o arquivo inteiro.
function saveCommentAttachment(tile) {
  var ticketId = currentTicketId;
  var commentId = tile.getAttribute('data-comment-id');
  var attachmentId = tile.getAttribute('data-attachment-id');
  var fileName = tile.getAttribute('data-file-name') || 'anexo';
  if (!ticketId || !commentId || !attachmentId) return;
  appApi().SaveTicketCommentAttachment(ticketId, commentId, attachmentId, fileName)
    .then(function (path) {
      showToast(translate('support.attachmentSaved', { path: path || '' }), 'success');
    })
    .catch(function (err) {
      showToast(translate('support.attachmentError', { name: fileName, error: String(err) }), 'error');
    });
}

function openSupportVideoModal(tile) {
  var ticketId = currentTicketId;
  var commentId = tile.getAttribute('data-comment-id');
  var attachmentId = tile.getAttribute('data-attachment-id');
  var fileName = tile.getAttribute('data-file-name') || 'gravacao.mp4';
  var contentType = tile.getAttribute('data-content-type') || 'video/mp4';
  if (!ticketId || !commentId || !attachmentId) return;

  showToast('Carregando vídeo...', 'info');
  appApi().DownloadTicketCommentAttachment(ticketId, commentId, attachmentId)
    .then(function (payload) {
      if (!payload || !payload.base64) {
        throw new Error('vídeo vazio');
      }
      var mime = payload.contentType || contentType || 'video/mp4';
      var binStr = atob(payload.base64);
      var bytes = new Uint8Array(binStr.length);
      for (var i = 0; i < binStr.length; i += 1) {
        bytes[i] = binStr.charCodeAt(i);
      }
      var blob = new Blob([bytes], { type: mime });
      var url = URL.createObjectURL(blob);

      var overlay = document.createElement('div');
      overlay.style.cssText = 'position:fixed;inset:0;z-index:9999;background:rgba(0,0,0,0.78);display:flex;align-items:center;justify-content:center;padding:20px;';
      var box = document.createElement('div');
      box.style.cssText = 'background:var(--surface,#161b22);border:1px solid var(--border,#30363d);border-radius:12px;max-width:92vw;max-height:90vh;display:flex;flex-direction:column;overflow:hidden;box-shadow:0 20px 50px rgba(0,0,0,0.5);';
      var header = document.createElement('div');
      header.style.cssText = 'display:flex;align-items:center;justify-content:space-between;gap:12px;padding:10px 14px;border-bottom:1px solid var(--border,#30363d);';
      var titleEl = document.createElement('span');
      titleEl.textContent = fileName;
      titleEl.style.cssText = 'font-size:13px;font-weight:600;color:var(--text,#f0f6fc);';
      var closeBtn = document.createElement('button');
      closeBtn.type = 'button';
      closeBtn.textContent = '×';
      closeBtn.className = 'btn subtle btn-sm';
      closeBtn.style.fontSize = '18px';
      header.appendChild(titleEl);
      header.appendChild(closeBtn);

      var video = document.createElement('video');
      video.src = url;
      video.controls = true;
      video.autoplay = true;
      video.playsInline = true;
      video.style.cssText = 'max-width:88vw;max-height:78vh;background:#000;display:block;';

      box.appendChild(header);
      box.appendChild(video);
      overlay.appendChild(box);
      document.body.appendChild(overlay);

      function cleanup() {
        try { video.pause(); } catch (_) {}
        URL.revokeObjectURL(url);
        if (overlay.parentNode) overlay.parentNode.removeChild(overlay);
        document.removeEventListener('keydown', onEsc);
      }
      function onEsc(ev) {
        if (ev.key === 'Escape') cleanup();
      }
      closeBtn.addEventListener('click', cleanup);
      overlay.addEventListener('click', function (ev) {
        if (ev.target === overlay) cleanup();
      });
      document.addEventListener('keydown', onEsc);
    })
    .catch(function (err) {
      showToast(translate('support.attachmentError', { name: fileName, error: String(err) }), 'error');
    });
}

// Liga os anexos de comentario renderizados: a MINIATURA de imagem abre no
// lightbox (mesmo gesto do chat), vídeo abre player modal e o nome baixa em disco.
function bindCommentAttachmentDownloads() {
  if (!commentsListEl) return;
  var tiles = commentsListEl.querySelectorAll('.ticket-msg-attachment');
  Array.prototype.forEach.call(tiles, function (tile) {
    var playVideo = tile.querySelector('[data-action="play-video"]');
    if (playVideo) {
      playVideo.addEventListener('click', function () { openSupportVideoModal(tile); });
    }
    var preview = tile.querySelector('[data-action="preview"]');
    if (preview) {
      preview.addEventListener('click', function () {
        var img = tile.querySelector('.ticket-msg-attachment-thumb');
        var src = img && img.getAttribute('src');
        if (src && typeof screenshotOpenLightbox === 'function') {
          screenshotOpenLightbox(src, tile.getAttribute('data-file-name') || '');
          return;
        }
        saveCommentAttachment(tile);
      });
    }
    var download = tile.querySelector('[data-action="download"]');
    if (download) {
      download.addEventListener('click', function () { saveCommentAttachment(tile); });
    }
  });
}

async function loadTicketComments(ticketId) {
  if (!commentsListEl) return;
  // Policy do nivel conversa (limite/tipos) para validar o anexo antes da fila.
  void ensureCommentAttachmentSettings();
  commentsListEl.innerHTML =
    '<div class="sc-skeleton-list" aria-label="' + escapeHtml(translate('support.loadingComments')) + '">' +
    '<div class="support-skeleton"></div><div class="support-skeleton"></div></div>';
  try {
    var comments = await appApi().GetTicketComments(ticketId);
    // Ignora resposta tardia de um chamado que nao esta mais aberto (troca rapida).
    if (currentTicketId !== ticketId) return;

    // Anexos do chamado (repositorio + conversa) alimentam o modal do botao no
    // TOPO do detalhe. Antes o repositorio era despejado no rodape da conversa.
    var allAttachments = [];
    try {
      allAttachments = (await appApi().GetTicketAttachments(ticketId)) || [];
    } catch (attachErr) {
      allAttachments = [];
    }
    if (currentTicketId !== ticketId) return;

    // Cada balao carrega a propria data/hora no meta (autor + data + hora);
    // nao ha mais separador de dia centralizado entre as mensagens.
    var html = '';
    (comments || []).forEach(function (c) {
      html += ticketCommentHtml(c);
    });
    if (!comments || !comments.length) {
      html += '<div class="meta">' + escapeHtml(translate('support.noComments')) + '</div>';
    }
    commentsListEl.innerHTML = html;
    // Anexos do chamado vivem no modal do topo (só atualiza o DOM, sem re-render
    // da conversa).
    setTicketAttachments(allAttachments);
    bindCommentAttachmentDownloads();
    // Miniaturas das imagens da conversa (download autenticado, assincrono).
    hydrateCommentAttachmentThumbnails(ticketId);
    // Rola para o comentario mais recente
    commentsListEl.scrollTop = commentsListEl.scrollHeight;
  } catch (err) {
    if (currentTicketId !== ticketId) return;
    // Sem snapshot local, falha de rede vira mensagem amigável em vez do erro cru.
    var commentMsg = /conectar|deadline|timeout|connection|network|inacess/i.test(String(err))
      ? translate('support.commentsOffline')
      : translate('support.commentLoadError', { error: String(err) });
    commentsListEl.innerHTML = '<div class="meta">' + escapeHtml(commentMsg) + '</div>';
  }
}

// ── Rolagem: repasse da roda do mouse para a pagina ───────────────────────
// Listas com rolagem propria (.comments-list e .support-tickets-list) tem
// max-height. Ao chegar ao fim (topo/base) o WebView2 nao repassa a roda do
// mouse para a pagina, deixando a janela "travada". Repassamos o delta
// manualmente para o ancestral rolavel mais proximo — inclusive quando a lista
// nem tem overflow. Nao usamos overscroll-behavior: contain de proposito: se
// este JS nao rodar, o encadeamento nativo continua sendo a rede de seguranca.

// Elementos ja instrumentados (WeakSet: os elementos vem do DOM).
var scrollChainingBound = new WeakSet();

// Valor original de scroll-behavior por elemento, enquanto uma rajada de roda
// estiver em andamento. Uma variavel local por evento NAO serve: dois eventos
// no mesmo frame fariam o segundo capturar "auto" (ja aplicado pelo primeiro) e
// restaurar "auto" no fim, desligando o smooth da pagina permanentemente.
var smoothScrollSuspensions = new WeakMap();

// deltaMode: 0 = pixels, 1 = linhas, 2 = paginas.
function normalizeWheelDelta(event) {
  if (!event) return 0;
  if (event.deltaMode === 1) return event.deltaY * 16;
  if (event.deltaMode === 2) return event.deltaY * 100;
  return event.deltaY;
}

function requestFrame(callback) {
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
    window.requestAnimationFrame(callback);
    return;
  }
  setTimeout(callback, 0);
}

function suspendSmoothScroll(node) {
  if (!smoothScrollSuspensions.has(node)) {
    smoothScrollSuspensions.set(node, node.style.scrollBehavior);
  }
  node.style.scrollBehavior = 'auto';
}

function restoreSmoothScroll(node) {
  if (!smoothScrollSuspensions.has(node)) return;
  node.style.scrollBehavior = smoothScrollSuspensions.get(node);
  smoothScrollSuspensions.delete(node);
}

function scrollNearestScrollableAncestor(el, deltaY) {
  var node = el ? el.parentElement : null;
  while (node) {
    var style = window.getComputedStyle(node);
    var overflowY = style.overflowY;
    if ((overflowY === 'auto' || overflowY === 'scroll') && node.scrollHeight > node.clientHeight) {
      var before = node.scrollTop;
      // Durante a rajada de roda o scroll-behavior: smooth reinicia a animacao
      // a cada evento e a rolagem parece travada; rola instantaneo e restaura.
      suspendSmoothScroll(node);
      node.scrollTop = before + deltaY;
      var moved = node.scrollTop !== before;
      var target = node;
      requestFrame(function () { restoreSmoothScroll(target); });
      if (moved) return true;
    }
    node = node.parentElement;
  }
  return false;
}

// A lista ainda consegue rolar na direcao do delta?
function canScrollInside(el, deltaY) {
  if (el.scrollHeight <= el.clientHeight) return false;
  var atTop = el.scrollTop <= 0;
  var atBottom = el.scrollTop + el.clientHeight >= el.scrollHeight - 1;
  return deltaY < 0 ? !atTop : !atBottom;
}

// Repassa a roda para a pagina. Retorna true quando interceptou o evento.
function forwardWheelToPage(el, event) {
  // Eventos nao-cancelaveis (fling do trackpad) nao aceitam preventDefault;
  // nesse caso deixamos o encadeamento nativo cuidar da rolagem.
  if (!el || !event || event.cancelable === false) return false;
  var delta = normalizeWheelDelta(event);
  if (!delta) return false;
  if (canScrollInside(el, delta)) return false; // rola dentro da lista
  event.preventDefault();
  scrollNearestScrollableAncestor(el, delta);
  return true;
}

function bindScrollChaining(el) {
  if (!el || scrollChainingBound.has(el)) return;
  scrollChainingBound.add(el);
  el.addEventListener('wheel', function (event) {
    forwardWheelToPage(el, event);
  }, { passive: false });
}

// Historico do chamado e lista de chamados: mesma estrutura (scroller aninhado
// dentro do .page-content) e mesmo sintoma.
function bindSupportScrollChaining() {
  bindScrollChaining(commentsListEl);
  bindScrollChaining(supportTicketsListEl);
}

function sanitizeSupportBrandEmail(raw) {
  var email = String(raw || '').trim();
  if (!email || email.length > 254) return '';
  if (!/^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/.test(email)) return '';
  return email;
}

function sanitizeSupportBrandWebsite(raw) {
  var trimmed = String(raw || '').trim();
  if (!trimmed || trimmed.length > 512) return '';
  for (var i = 0; i < trimmed.length; i += 1) {
    if (trimmed.charCodeAt(i) < 32) return '';
  }
  try {
    var parsed = new URL(trimmed);
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
      return '';
    }
    return parsed.href;
  } catch (_) {
    return '';
  }
}

function updateSupportBranding(branding) {
  var card = document.getElementById('supportBrandCard');
  if (!card) return;
  var data = branding && typeof branding === 'object' ? branding : {};
  var company = String(data.companyName || '').trim();
  var email = sanitizeSupportBrandEmail(data.supportEmail);
  var website = sanitizeSupportBrandWebsite(data.companyWebsite);

  var companyEl = document.getElementById('supportBrandCompany');
  var emailEl = document.getElementById('supportBrandEmail');
  var websiteEl = document.getElementById('supportBrandWebsite');

  if (companyEl) {
    companyEl.textContent = company;
    companyEl.classList.toggle('hidden', !company);
  }
  if (emailEl) {
    if (email) {
      emailEl.textContent = email;
      emailEl.href = 'mailto:' + encodeURI(email);
      emailEl.classList.remove('hidden');
    } else {
      emailEl.textContent = '';
      emailEl.setAttribute('href', '#');
      emailEl.classList.add('hidden');
    }
  }
  if (websiteEl) {
    if (website) {
      websiteEl.textContent = website.replace(/^https?:\/\//i, '').replace(/\/$/, '');
      websiteEl.href = website;
      websiteEl.onclick = function (ev) {
        if (window.wails && typeof window.wails.openURL === 'function') {
          ev.preventDefault();
          window.wails.openURL(website);
        }
      };
      websiteEl.classList.remove('hidden');
    } else {
      websiteEl.textContent = '';
      websiteEl.setAttribute('href', '#');
      websiteEl.onclick = null;
      websiteEl.classList.add('hidden');
    }
  }

  var hasAny = Boolean(company || email || website);
  card.classList.toggle('hidden', !hasAny);
}

if (typeof window !== 'undefined' && window.__discoveryAgentBranding) {
  updateSupportBranding(window.__discoveryAgentBranding);
}
