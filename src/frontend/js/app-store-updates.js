"use strict";

var storeCatalogDirty = false;
var storeCatalogLoadSeq = 0;
var storeCheckingFeedbackPending = false;
var lastStoreUpdateToastAt = 0;
var storeQuickFilter = 'all';
var runningStoreActions = Object.create(null);
var storeModalPackageId = '';
var storeModalPreviousFocus = null;

function handleStoreTabActivated() {
  if (!storeCatalogDirty) return;
  storeCatalogDirty = false;
  // Aguardando liberação do servidor: mostra a espera em vez de disparar uma
  // chamada que sabidamente responde 403 (e o catálogo recarrega sozinho
  // quando a liberação chegar — ver registerStoreServerAuthListener).
  if (typeof isServerAuthorizationPending === 'function' && isServerAuthorizationPending()) {
    storeCatalogDirty = true;
    showServerAuthPendingStore();
    return;
  }
  loadCatalog();
}

function onStoreCatalogUpdated(data) {
  storeCatalogDirty = true;
  var silent = !!(data && data.silent);

  if (activeTab === 'store' && !window.__discoveryUISuspended && !document.hidden) {
    storeCatalogDirty = false;
    loadCatalog(false, { silent: silent });
    if (!silent) {
      showToast(translate('store.synced', { variant: data && data.variant ? ' (' + data.variant + ')' : '' }), 'info');
      lastStoreUpdateToastAt = Date.now();
    }
    return;
  }

  if (silent) {
    return;
  }

  // Throttle: evita toast repetido em menos de 5 minutos
  var now = Date.now();
  if (now - lastStoreUpdateToastAt < 5 * 60 * 1000) {
    return;
  }

  showToast(translate('store.newDataSync'), 'info');
  lastStoreUpdateToastAt = now;
}

(function registerStoreSyncEvents() {
  function doRegister() {
    if (window.wails && typeof window.wails.on === 'function') {
      window.wails.on('store:catalog-updated', onStoreCatalogUpdated);
      // Config de debug atualizada (salva na página de Debug ou aplicada pelo
      // serviço via IPC): a loja pode voltar a funcionar — marca o catálogo
      // como dirty para recarregar ao ativar a aba (e imediatamente se já
      // estiver nela). Corrige o erro "configuração de servidor API
      // incompleta" persistir até fechar e abrir o agent/ui.
      window.wails.on('debug:config_updated', function () {
        storeCatalogDirty = true;
        if (typeof setActiveTab === 'function' && activeTab === 'store' && !window.__discoveryUISuspended && !document.hidden) {
          loadCatalog();
        }
      });
      // Entrega tardia do updates:scan (revisão 4 — bug B8): quando o scan
      // winget/choco no serviço passa do timeout do RPC (10s), o resultado
      // chega por este evento em vez da resposta do GetPendingUpdates.
      window.wails.on('updates:list', function (data) {
        try {
          // A marca é o INÍCIO do scan no serviço, não a chegada do evento.
          // Assim a entrega tardia de um scan que estourou o timeout continua
          // válida, mas um scan iniciado antes da última atualização/verificação
          // não sobrescreve a lista nem ressuscita pacote já concluído.
          if (isUpdateRunActive()) return;
          var scanStartedAt = Number(data && data.scanStartedAt);
          var hasScanStart = Number.isFinite(scanStartedAt) && scanStartedAt > 0;
          if (hasScanStart) {
            if (scanStartedAt < updatesListNotBefore) return;
          } else if (ignoreUpdateListEventsUntilManualCheck) {
            return;
          }
          if (!data || !Array.isArray(data.updates)) return;
          var items = data.updates;
          if (hasScanStart) {
            updatesListNotBefore = Math.max(updatesListNotBefore, scanStartedAt + 1);
          }
          if (isCheckingPendingUpdates) currentCheckAcceptedViaEvent = true;
          pendingUpdates = items;
          pruneUpdateSelection();
          pruneUpdateFailures();
          renderUpdatesTable();
          if (items.length > 0) {
            showToast(translate('updates.foundCount', { count: items.length }), 'success');
          } else {
            showToast(translate('updates.nonePending'), 'info');
          }
        } catch (e) { /* best-effort: entrega tardia não deve quebrar a página */ }
      });
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', doRegister);
  } else {
    setTimeout(doRegister, 200);
  }
})();

// ---------------------------------------------------------------------------
// Strip basic Markdown syntax for clean card descriptions
// ---------------------------------------------------------------------------
function stripMarkdown(text) {
  if (!text) return '';
  return String(text)
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/\*\*(.+?)\*\*/g, '$1')
    .replace(/__([^_]+)__/g, '$1')
    .replace(/\*([^*]+)\*/g, '$1')
    .replace(/_([^_]+)_/g, '$1')
    .replace(/!\[([^\]]*)\]\([^)]+\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^[-*+]\s+/gm, '')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
}

function getStoreSearchTerms() {
  var query = searchEl ? String(searchEl.value || '') : '';
  if (!query.trim()) return [];

  var parts = query
    .toLowerCase()
    .split(/\s+/)
    .map(function (part) { return part.trim(); })
    .filter(Boolean);

  var unique = [];
  var seen = Object.create(null);
  parts.forEach(function (part) {
    if (seen[part]) return;
    seen[part] = true;
    unique.push(part);
  });

  return unique;
}

function prepareCatalogPackages(packages) {
  var list = Array.isArray(packages) ? packages : [];
  for (var i = 0; i < list.length; i++) {
    var pkg = list[i];
    if (!pkg) continue;
    pkg._searchText = [
      pkg.name,
      pkg.id,
      pkg.publisher,
      pkg.category,
      pkg.installationType,
      stripMarkdown(pkg.description),
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase();
  }
  return list;
}

function packageMatchesSearchTerms(pkg, terms) {
  if (!terms || !terms.length) return true;

  var searchable = (pkg && pkg._searchText) || [
    pkg && pkg.name,
    pkg && pkg.id,
    pkg && pkg.publisher,
    pkg && pkg.category,
    pkg && pkg.installationType,
    stripMarkdown(pkg && pkg.description),
  ]
    .filter(Boolean)
    .join(' ')
    .toLowerCase();

  return terms.every(function (term) {
    return searchable.includes(term);
  });
}

function highlightStoreText(value, terms) {
  var text = String(value || '');
  if (!terms || !terms.length || !text) {
    return escapeHtml(text);
  }

  var lower = text.toLowerCase();
  var ranges = [];

  terms.forEach(function (term) {
    if (!term) return;
    var fromIndex = 0;
    while (fromIndex < lower.length) {
      var foundAt = lower.indexOf(term, fromIndex);
      if (foundAt === -1) break;
      ranges.push({ start: foundAt, end: foundAt + term.length });
      fromIndex = foundAt + Math.max(1, term.length);
    }
  });

  if (!ranges.length) {
    return escapeHtml(text);
  }

  ranges.sort(function (a, b) {
    if (a.start !== b.start) return a.start - b.start;
    return b.end - a.end;
  });

  var merged = [];
  ranges.forEach(function (range) {
    if (!merged.length) {
      merged.push({ start: range.start, end: range.end });
      return;
    }
    var last = merged[merged.length - 1];
    if (range.start <= last.end) {
      last.end = Math.max(last.end, range.end);
      return;
    }
    merged.push({ start: range.start, end: range.end });
  });

  var html = '';
  var cursor = 0;
  merged.forEach(function (range) {
    if (cursor < range.start) {
      html += escapeHtml(text.slice(cursor, range.start));
    }
    html += '<mark class="store-hit">' + escapeHtml(text.slice(range.start, range.end)) + '</mark>';
    cursor = range.end;
  });

  if (cursor < text.length) {
    html += escapeHtml(text.slice(cursor));
  }

  return html;
}

// ---------------------------------------------------------------------------
// Origem do app (Winget | Chocolatey | Custom) — badge nos cards e no modal
// ---------------------------------------------------------------------------

var STORE_ORIGIN_ICONS = {
    winget: '<svg viewBox="0 -960 960 960" width="11" height="11" fill="none" aria-hidden="true" focusable="false"><path d="M440-183v-274L200-596v274l240 139Zm80 0 240-139v-274L520-457v274Zm-80 92L160-252q-19-11-29.5-29T120-321v-318q0-22 10.5-40t29.5-29l280-161q19-11 40-11t40 11l280 161q19 11 29.5 29t10.5 40v318q0 22-10.5 40T800-252L520-91q-19 11-40 11t-40-11Zm200-528 77-44-237-137-78 45 238 136Zm-160 93 78-45-237-137-78 45 237 137Z" fill="currentColor" /></svg>',
    chocolatey: '<svg viewBox="0 -960 960 960" width="11" height="11" fill="none" aria-hidden="true" focusable="false"><path d="m620-275 198-198q11-11 28-11t28 11q11 11 11 28t-11 28L648-191q-12 12-28 12t-28-12L478-305q-11-11-11-28t11-28q11-11 28-11t28 11l86 86ZM200-120q-33 0-56.5-23.5T120-200v-560q0-33 23.5-56.5T200-840h167q11-35 43-57.5t70-22.5q40 0 71.5 22.5T594-840h166q33 0 56.5 23.5T840-760v160q0 17-11.5 28.5T800-560q-17 0-28.5-11.5T760-600v-160h-80v80q0 17-11.5 28.5T640-640H320q-17 0-28.5-11.5T280-680v-80h-80v560h200q17 0 28.5 11.5T440-160q0 17-11.5 28.5T400-120H200Zm280-640q17 0 28.5-11.5T520-800q0-17-11.5-28.5T480-840q-17 0-28.5 11.5T440-800q0 17 11.5 28.5T480-760Z" fill="currentColor" /></svg>',
    custom: '<svg viewBox="0 -960 960 960" width="11" height="11" fill="none" aria-hidden="true" focusable="false"><path d="M360-360q-100 0-170-70t-70-170q0-20 3-40t11-38q5-10 12.5-15t16.5-7q9-2 18.5.5T199-689l105 105 72-72-105-105q-8-8-10.5-17.5T260-797q2-9 7-16.5t15-12.5q18-8 38-11t40-3q100 0 170 70t70 170q0 23-4 43.5T584-516l202 200q29 29 29 71t-29 71q-29 29-71 29t-71-30L444-376q-20 8-40.5 12t-43.5 4Zm0-80q26 0 52-8t47-25l243 243q5 5 13.5 4.5T729-231q5-5 5-13.5t-5-13.5L486-500q18-20 26-46.5t8-53.5q0-60-38.5-104.5T386-758l74 74q12 12 12 28t-12 28L332-500q-12 12-28 12t-28-12l-74-74q9 57 53.5 95.5T360-440Zm109-51Z" fill="currentColor" /></svg>'
  };

function storeOriginKey(pkg) {
  var raw = String((pkg && pkg.installationType) || '').trim().toLowerCase();
  if (raw === 'winget') return 'winget';
  if (raw === 'chocolatey' || raw === 'choco') return 'chocolatey';
  if (raw === 'custom') return 'custom';
  // Fallback legado: catálogos antigos usavam category=installationType.
  var category = String((pkg && pkg.category) || '').trim().toLowerCase();
  if (category === 'winget') return 'winget';
  if (category === 'chocolatey' || category === 'choco') return 'chocolatey';
  if (category === 'custom') return 'custom';
  return '';
}

function storeOriginBadgeHtml(pkg) {
  var key = storeOriginKey(pkg);
  if (!key) return '';
  return '<span class="store-origin-badge store-origin-' + key + '" data-origin="' + key + '" title="' +
    escapeHtmlAttr(translate('store.originTooltip.' + key)) + '">' +
    STORE_ORIGIN_ICONS[key] +
    escapeHtml(translate('store.origin.' + key)) +
    '</span>';
}

// ---------------------------------------------------------------------------
// Catalog card rendering with pagination
// ---------------------------------------------------------------------------
function renderCards() {
  if (!state.filtered.length) {
    cardsEl.classList.remove('cards-compact');
    cardsEl.innerHTML = '<div class="card"><h3>' + escapeHtml(translate('store.noPackagesFound')) + '</h3><p class="meta">' + escapeHtml(translate('store.adjustSearchFilter')) + '</p></div>';
    updateCatalogPagination();
    return;
  }

  var pg = getPaginationState(state.filtered, catalogPage, catalogPageSize);
  catalogPage = pg.validPage;

  var start = pg.start;
  var end = start + catalogPageSize;
  var pageItems = state.filtered.slice(start, end);
  var searchTerms = getStoreSearchTerms();

  // Keep card widths balanced when only a few results are shown.
  cardsEl.classList.toggle('cards-compact', pageItems.length > 0 && pageItems.length <= 3);

  cardsEl.innerHTML = pageItems.map(function (pkg) {
    var description = stripMarkdown(pkg.description || translate('store.noDescription'));
    var shortDescription = description.slice(0, 280);
    var publisher = String(pkg.publisher || translate('common.unknown'));
    var version = String(pkg.version || translate('common.notAvailable'));
    var packageID = String(pkg.id || '');
    var packageLabel = translate('store.packageId', { id: pkg.id });
    var nameLabel = pkg.name || pkg.id;
    var publisherVersionLabel = publisher + ' | ' + version;
    var iconImgHtml = '';
    if (pkg.icon) {
      iconImgHtml = '<img src="' + escapeHtmlAttr(pkg.icon) + '" alt="' + escapeHtmlAttr(pkg.name || pkg.id) + '" class="app-icon" loading="lazy" decoding="async" onerror="this.style.display=\'none\'" />';
    }

    var action = getContextAction(pkg.id, pkg);
    var isRunning = !!runningStoreActions[String(pkg.id || '').toLowerCase()];
    var actionClass = action.action === 'uninstall' ? 'btn danger' : action.action === 'installed' ? 'btn subtle' : 'btn primary';
    // Botões só com ícone: o rótulo vira title/aria-label (acessibilidade).
    var actionButton = '<button class="' + actionClass + '" data-action="' + escapeHtmlAttr(action.action) + '" data-id="' + escapeHtmlAttr(pkg.id) + '" title="' + escapeHtmlAttr(action.label) + '" aria-label="' + escapeHtmlAttr(action.label) + '"' + (action.action === 'installed' || isRunning ? ' disabled' : '') + '>' + storeActionIcon(action.action) + '</button>';
    // App instalado com update pendente: além de "Atualizar", oferece "Remover".
    if (action.action === 'upgrade') {
      var removeLabel = translate('action.remove');
      actionButton += '<button class="btn danger" data-action="uninstall" data-id="' + escapeHtmlAttr(pkg.id) + '" title="' + escapeHtmlAttr(removeLabel) + '" aria-label="' + escapeHtmlAttr(removeLabel) + '"' + (isRunning ? ' disabled' : '') + '>' + storeActionIcon('uninstall') + '</button>';
    }
    var originBadge = storeOriginBadgeHtml(pkg);
    var installedBadge = storeInstalledBadgeHtml(pkg);

    return '<article class="card store-card" data-detail-id="' + escapeHtmlAttr(packageID) + '">' +
      '<div class="store-card-top">' +
        '<div class="app-icon-container store-card-icon-slot">' + iconImgHtml + '</div>' +
        '<div class="store-card-top-right">' +
          originBadge +
        '</div>' +
      '</div>' +
      '<h3>' + highlightStoreText(nameLabel, searchTerms) + '</h3>' +
      '<div class="meta">' + highlightStoreText(publisherVersionLabel, searchTerms) + '</div>' +
      '<p class="desc">' + highlightStoreText(shortDescription, searchTerms) + '</p>' +
      '<div class="card-actions">' +
        '<span class="card-info">' + escapeHtml(packageID) + ' &middot; v' + escapeHtml(version) + '</span>' +
        installedBadge +
        actionButton +
      '</div>' +
    '</article>';
  }).join('');

  updateCatalogPagination();
}

function updateCatalogPagination() {
  var pg = getPaginationState(state.filtered, catalogPage, catalogPageSize);
  var singlePage = pg.totalPages <= 1;

  // Esconde todo o footer de paginação quando ha apenas uma pagina:
  // nao faz sentido mostrar botões Anterior/Proxima sem outra pagina.
  if (catalogPaginationEl) catalogPaginationEl.classList.toggle('hidden', singlePage);

  if (!singlePage) {
    if (catalogPageInfoEl) catalogPageInfoEl.textContent = translate('pagination.page', { page: catalogPage, total: pg.totalPages });
    if (catalogPrevBtn) catalogPrevBtn.disabled = catalogPage <= 1;
    if (catalogNextBtn) catalogNextBtn.disabled = catalogPage >= pg.totalPages;
  }

  updateHomeBtn();
}

function packageMatchesQuickFilter(pkg, filterKey) {
  if (!filterKey || filterKey === 'all') return true;
  if (filterKey === 'installed') {
    var act = getContextAction(pkg && pkg.id, pkg);
    return packageIsInstalled(pkg) || act.action === 'uninstall' || act.action === 'upgrade' || act.action === 'installed';
  }
  if (filterKey === 'updates') {
    return getContextAction(pkg && pkg.id, pkg).action === 'upgrade';
  }
  return storeOriginKey(pkg) === filterKey;
}

function renderStoreFilterBar() {
  var bar = document.getElementById('storeFilterBar');
  if (!bar) return;
  if (bar.dataset.bound !== '1') {
    bar.dataset.bound = '1';
    bar.addEventListener('click', function (e) {
      var btn = e.target.closest('.store-filter-chip');
      if (!btn) return;
      storeQuickFilter = btn.getAttribute('data-store-filter') || 'all';
      renderStoreFilterBar();
      applyFilter();
    });
  }
  var all = state.allPackages || [];
  if (!all.length) {
    bar.classList.add('hidden');
    bar.innerHTML = '';
    return;
  }

  var counts = {
    all: all.length,
    installed: 0,
    updates: 0,
    winget: 0,
    chocolatey: 0,
    custom: 0,
  };
  for (var i = 0; i < all.length; i++) {
    var p = all[i];
    if (packageMatchesQuickFilter(p, 'installed')) counts.installed++;
    if (packageMatchesQuickFilter(p, 'updates')) counts.updates++;
    var origin = storeOriginKey(p);
    if (origin && counts[origin] !== undefined) counts[origin]++;
  }

  if (storeQuickFilter !== 'all' && !counts[storeQuickFilter]) {
    storeQuickFilter = 'all';
  }

  var defs = [
    { key: 'all', label: 'Todos', count: counts.all },
    { key: 'installed', label: 'Instalados', count: counts.installed },
    { key: 'updates', label: 'Com atualização', count: counts.updates },
    { key: 'winget', label: 'Winget', count: counts.winget },
    { key: 'chocolatey', label: 'Chocolatey', count: counts.chocolatey },
    { key: 'custom', label: 'Personalizados', count: counts.custom },
  ];

  var html = [];
  for (var j = 0; j < defs.length; j++) {
    var d = defs[j];
    if (d.key !== 'all' && d.count === 0) continue;
    var active = storeQuickFilter === d.key;
    html.push(
      '<button type="button" class="store-filter-chip' + (active ? ' active' : '') + '" data-store-filter="' + d.key + '">' +
        escapeHtml(d.label) + ' <span class="store-filter-count">(' + d.count + ')</span>' +
      '</button>'
    );
  }
  bar.innerHTML = html.join('');
  bar.classList.remove('hidden');
}

function updateStoreCatalogInfo() {
  if (!infoEl) return;
  var total = (state.allPackages || []).length;
  var shown = (state.filtered || []).length;
  var hasSearch = searchEl ? searchEl.value.trim().length > 0 : false;
  if (hasSearch || storeQuickFilter !== 'all') {
    infoEl.textContent = shown + ' de ' + total + ' apps';
  } else {
    infoEl.textContent = translate('store.appsAllowed', { count: total });
  }
}

function renderStoreStaleBanner(catalog) {
  var banner = document.getElementById('storeStaleBanner');
  if (!banner) return;
  if (!(catalog && catalog.stale)) {
    banner.classList.add('hidden');
    banner.textContent = '';
    return;
  }
  var msg = 'Modo offline: exibindo catálogo em cache local.';
  if (catalog.fetchedAt) {
    var when = String(catalog.fetchedAt);
    if (typeof formatDate === 'function') {
      try { when = formatDate(catalog.fetchedAt, '') || when; } catch (_) {}
    }
    if (when) msg += ' Atualizado em ' + when + '.';
  }
  banner.textContent = msg;
  banner.classList.remove('hidden');
}

function applyFilter(opts) {
  var terms = getStoreSearchTerms();
  if (!(opts && opts.preservePage)) {
    catalogPage = 1;
  }

  state.filtered = state.allPackages.filter(function (pkg) {
    return packageMatchesQuickFilter(pkg, storeQuickFilter) && packageMatchesSearchTerms(pkg, terms);
  });
  updateHomeBtn();
  updateStoreCatalogInfo();
  renderCards();
}

function updateHomeBtn() {
  if (!homeBtn) return;
  var hasSearch = searchEl ? searchEl.value.trim().length > 0 : false;
  homeBtn.disabled = catalogPage <= 1 && !hasSearch && storeQuickFilter === 'all';
}

function goHome() {
  if (searchEl) searchEl.value = '';
  storeQuickFilter = 'all';
  catalogPage = 1;
  renderStoreFilterBar();
  applyFilter();
}

// loadCatalog(forceRefresh, opts) carrega o catálogo da loja. Com
// forceRefresh=true (botão "atualizar") faz um fetch novo no servidor. Sem o
// parâmetro, usa o cache local primeiro (stale-while-revalidate) e renderiza os
// cards imediatamente, atualizando ações/instalados em background.
async function loadCatalog(forceRefresh, opts) {
  var silent = !!(opts && opts.silent);
  var seq = ++storeCatalogLoadSeq;
  var hasExistingPackages = Array.isArray(state.allPackages) && state.allPackages.length > 0;
  var showLoadingState = !silent || !hasExistingPackages;
  if (showLoadingState && reloadBtn) reloadBtn.classList.add('loading');
  try {
    if (showLoadingState) {
      showFeedback(translate(forceRefresh ? 'store.catalogRefreshing' : 'store.catalogLoading'));
    }
    var api = appApi();
    var catalog = forceRefresh && typeof api.RefreshCatalog === 'function'
      ? await api.RefreshCatalog()
      : await api.GetCatalog();
    if (seq !== storeCatalogLoadSeq) return;
    renderStoreStaleBanner(catalog);
    state.allPackages = prepareCatalogPackages(catalog.packages || []);
    renderStoreFilterBar();
    applyFilter({ preservePage: silent });
    if (!silent) {
      storeCheckingFeedbackPending = true;
      showFeedback(translate('store.checkingInstalled'));
    }
    loadPackageActions(api).then(function () {
      if (seq !== storeCatalogLoadSeq) return;
      renderStoreFilterBar();
      applyFilter({ preservePage: true });
      if (storeModalPackageId) {
        var updatedPkg = (state.allPackages || []).find(function (p) {
          return String(p.id || '').toLowerCase() === storeModalPackageId.toLowerCase();
        });
        if (updatedPkg) openAppDetailModal(updatedPkg);
      }
      if (!silent || storeCheckingFeedbackPending) {
        storeCheckingFeedbackPending = false;
        showFeedback(translate('store.catalogLoaded'));
      }
    });
  } catch (error) {
    if (!silent) {
      storeCheckingFeedbackPending = false;
    }
    // Falha ao carregar: marca dirty para que reativar a aba da loja tente de
    // novo (antes o erro ficava travado na tela até fechar e abrir o agente).
    storeCatalogDirty = true;
    if (silent && hasExistingPackages) {
      return;
    }
    renderStoreStaleBanner(null);
    // Agente provisionado aguardando liberação do servidor: NÃO é falha da
    // loja. Troca o erro cru ("RuntimeError: app-store (Winget) retornou HTTP
    // 403 Forbidden: {"error":"Agent registration is pending (zero-touch)."}")
    // pela explicação de que falta liberação — e recarrega sozinho quando ela
    // chegar.
    if (isServerAuthorizationPending() || serverAuthLooksLikePendingError(error)) {
      if (serverAuthLooksLikePendingError(error)) refreshServerAuthorizationState();
      showServerAuthPendingStore();
      return;
    }
    showFeedback(String(error), true);
    infoEl.textContent = translate('store.catalogLoadFailure');
    if (cardsEl) {
      cardsEl.innerHTML =
        '<div class="card">' +
          '<h3>' + escapeHtml(translate('store.catalogLoadFailure')) + '</h3>' +
          '<p class="meta">' + escapeHtml(String(error)) + '</p>' +
          '<button type="button" class="btn primary" id="storeRetryBtn">Tentar novamente</button>' +
        '</div>';
      var retryBtn = document.getElementById('storeRetryBtn');
      if (retryBtn) {
        retryBtn.addEventListener('click', function () { loadCatalog(true); });
      }
    }
  } finally {
    if (reloadBtn) reloadBtn.classList.remove('loading');
  }
}

// showServerAuthPendingStore desenha o estado de espera na Loja (sem erro
// técnico) e agenda a recarga automática quando a liberação chegar.
function showServerAuthPendingStore() {
  showFeedback(serverAuthWaitingTitle());
  if (infoEl) infoEl.textContent = translate('serverAuth.pending.store');
  // O container REAL do catálogo é #cards (storeView.html). Antes esta função
  // procurava dois ids que NÃO existem no partial e o estado de espera
  // simplesmente não era renderizado (falha silenciosa: o usuário via só o
  // toast, com a área do catálogo vazia). Ver
  // TestFrontend_StoreWaitingStateTargetsRealContainer.
  var grid = document.getElementById('cards');
  if (grid) {
    renderServerAuthWaitingState(grid, {
      detail: translate('serverAuth.pending.store'),
      retryId: 'storeServerAuthRetryBtn',
      onRetry: function () { loadCatalog(true); },
    });
    return;
  }
  // Defensivo: se o partial ainda não montou, tenta novamente quando montar.
  setTimeout(function () {
    var late = document.getElementById('cards');
    if (late && isServerAuthorizationPending()) showServerAuthPendingStore();
  }, 1000);
}

// Enquanto o agente aguarda liberação, ao ativar a aba Loja mostramos o estado
// de espera em vez de disparar uma chamada que sabidamente retorna 403.
(function registerStoreServerAuthListener() {
  if (typeof onServerAuthorizationChange !== 'function') return;
  onServerAuthorizationChange(function (mode) {
    if (mode === 'awaiting-approval') {
      storeCatalogDirty = true;
      // Só desenha se a Loja já estiver montada no DOM: este listener é
      // registrado no load do script, ANTES do partial existir. Quem cobre a
      // janela do boot é handleStoreTabActivated/handleStoreServerAuthOnActivate.
      if (document.getElementById('cards')) showServerAuthPendingStore();
      return;
    }
    if (mode === 'normal') {
      // Liberação chegou: o catálogo volta sozinho, sem o usuário reabrir a
      // aba nem clicar em "atualizar".
      storeCatalogDirty = false;
      loadCatalog();
    }
  });
})();

async function loadPackageActions(api) {
  if (!state.packageActions || typeof state.packageActions !== 'object') {
    state.packageActions = {};
  }
  try {
    var actions = await (api || appApi()).GetPackageActionsJSON();
    if (actions && typeof actions === 'object') {
      state.packageActions = actions;
    }
  } catch (_) {
    // best effort only
  }
}

// storeActionIcon devolve o SVG (16px) da ação do card. Os botões da Loja são
// somente ícone — o texto saiu para dar lugar ao rótulo acessível (title/aria).
function storeActionIcon(action) {
  if (action === 'installed') return '<svg viewBox="0 -960 960 960" width="16" height="16" fill="none" aria-hidden="true" focusable="false"><path d="M480-80q-83 0-156-31.5T197-197q-54-54-85.5-127T80-480q0-83 31.5-156T197-763q54-54 127-85.5T480-880q83 0 156 31.5T763-763q54 54 85.5 127T880-480q0 83-31.5 156T763-197q-54 54-127 85.5T480-80Zm-32-206 260-260-57-57-203 203-94-94-57 57 151 151Z" fill="currentColor" /></svg>';
  if (action === 'upgrade') return '<svg viewBox="0 -960 960 960" width="16" height="16" fill="none" aria-hidden="true" focusable="false"><path d="M440-488v128q0 17 11.5 28.5T480-320q17 0 28.5-11.5T520-360v-128l36 36q11 11 28 11t28-11q11-11 11-28t-11-28L508-612q-12-12-28-12t-28 12L348-508q-11 11-11 28t11 28q11 11 28 11t28-11l36-36Zm40 408q-83 0-156-31.5T197-197q-54-54-85.5-127T80-480q0-83 31.5-156T197-763q54-54 127-85.5T480-880q83 0 156 31.5T763-763q54 54 85.5 127T880-480q0 83-31.5 156T763-197q-54 54-127 85.5T480-80Zm0-80q134 0 227-93t93-227q0-134-93-227t-227-93q-134 0-227 93t-93 227q0 134 93 227t227 93Zm0-320Z" fill="currentColor" /></svg>';
  if (action === 'uninstall') return '<svg viewBox="0 -960 960 960" width="16" height="16" fill="none" aria-hidden="true" focusable="false"><path d="M280-120q-33 0-56.5-23.5T200-200v-520q-17 0-28.5-11.5T160-760q0-17 11.5-28.5T200-800h160q0-17 11.5-28.5T400-840h160q17 0 28.5 11.5T600-800h160q17 0 28.5 11.5T800-760q0 17-11.5 28.5T760-720v520q0 33-23.5 56.5T680-120H280Zm400-600H280v520h400v-520ZM400-280q17 0 28.5-11.5T440-320v-280q0-17-11.5-28.5T400-640q-17 0-28.5 11.5T360-600v280q0 17 11.5 28.5T400-280Zm160 0q17 0 28.5-11.5T600-320v-280q0-17-11.5-28.5T560-640q-17 0-28.5 11.5T520-600v280q0 17 11.5 28.5T560-280ZM280-720v520-520Z" fill="currentColor" /></svg>';
  // install
  return '<svg viewBox="0 -960 960 960" width="16" height="16" fill="none" aria-hidden="true" focusable="false"><path d="M480-337q-8 0-15-2.5t-13-8.5L308-492q-12-12-11.5-28t11.5-28q12-12 28.5-12.5T365-549l75 75v-286q0-17 11.5-28.5T480-800q17 0 28.5 11.5T520-760v286l75-75q12-12 28.5-11.5T652-548q11 12 11.5 28T652-492L508-348q-6 6-13 8.5t-15 2.5ZM240-160q-33 0-56.5-23.5T160-240v-80q0-17 11.5-28.5T200-360q17 0 28.5 11.5T240-320v80h480v-80q0-17 11.5-28.5T760-360q17 0 28.5 11.5T800-320v80q0 33-23.5 56.5T720-160H240Z" fill="currentColor" /></svg>';
}

// ---------------------------------------------------------------------------
// Estado "já instalado" de pacotes custom (detecção configurada no servidor)
// ---------------------------------------------------------------------------

// packageIsInstalled: o catálogo traz `installed` (runtime) para itens custom
// cuja detecção por inventário encontrou o app neste computador.
function packageIsInstalled(pkg) {
  return !!(pkg && pkg.installed);
}

// storeInstalledBadgeHtml mostra o badge "Já instalado" nos cards e no modal.
function storeInstalledBadgeHtml(pkg) {
  if (!packageIsInstalled(pkg)) return '';
  var label = translate('store.installedBadge');
  return '<span class="store-installed-badge" data-installed="true" title="' +
    escapeHtmlAttr(translate('store.installedBadgeTooltip')) + '">' +
    escapeHtml(label) +
    '</span>';
}

// storeInstallActionLabel troca o rótulo do botão para "Reinstalar" quando o
// app já está instalado. A ação continua sendo `install` — reinstalar é decisão
// do usuário, nada é pulado automaticamente.
function storeInstallActionLabel(pkg) {
  return packageIsInstalled(pkg) ? translate('action.reinstall') : translate('action.install');
}

// hasCustomUninstall: o pacote custom tem comando de remoção configurado no
// servidor? É o único sinal de que "Remover" pode ser oferecido — o backend do
// agent (inventory.Uninstall) já executa esse comando para InstallationType
// Custom; sem esse campo na UI o card ficava travado em "Já instalado".
function hasCustomUninstall(pkg) {
  return !!(pkg && String(pkg.uninstallCommand || '').trim());
}

function getContextAction(packageId, pkg) {
  var key = String(packageId || '').toLowerCase();
  var action = state.packageActions[key];
  // upgrade tem precedência sobre uninstall no mapa do agente (updates
  // pendentes sobrescrevem a ação de um app instalado). Quando há update,
  // o card mostra "Atualizar" em vez de "Remover".
  if (action === 'upgrade') return { action: 'upgrade', label: translate('action.update') };
  if (action === 'uninstall') return { action: 'uninstall', label: translate('action.remove') };
  // App custom já instalado (detecção do servidor) COM comando de remoção no
  // servidor: oferece "Remover" (antes só o winget/choco apareciam no mapa de
  // ações, então o custom ficava preso em "Já instalado").
  if (packageIsInstalled(pkg) && hasCustomUninstall(pkg)) {
    return { action: 'uninstall', label: translate('action.remove') };
  }
  // App custom já instalado e SEM comando de desinstalação: não mostra
  // "Instalar/Reinstalar" de novo — mostra "Já instalado" (botão desabilitado).
  if (packageIsInstalled(pkg)) return { action: 'installed', label: translate('store.installedAction') };
  return { action: 'install', label: storeInstallActionLabel(pkg) };
}

async function runAction(action, id, displayID) {
  if (!id) return;
  if (!VALID_ACTIONS.has(action)) return;
  var actionKey = String(id).toLowerCase();
  if (runningStoreActions[actionKey]) return;
  runningStoreActions[actionKey] = true;
  renderCards();
  var modalActionBtn = document.getElementById('appDetailActionBtn');
  if (modalActionBtn && String(modalActionBtn.dataset.id || '').toLowerCase() === actionKey) {
    modalActionBtn.disabled = true;
  }
  try {
    var itemLabel = displayID || id;
    var silentAction = action === 'install';
    if (!silentAction) showFeedback(action + ' ' + itemLabel + '...');
    var output = '';

    if (action === 'install') output = await appApi().Install(id);
    else if (action === 'uninstall') output = await appApi().Uninstall(id);
    else if (action === 'upgrade') output = await appApi().Upgrade(id);

    if (!silentAction) showFeedback(action + ' concluído para ' + itemLabel);
    if (installedOutputEl) {
      installedOutputEl.textContent = output || translate('common.noOutput');
    }

    try {
      var api = appApi();
      await loadPackageActions(api);
      // Atualiza também o estado `installed` de pacotes Custom (vem de GetCatalog).
      if (typeof api.GetCatalog === 'function') {
        var refreshed = await api.GetCatalog();
        if (refreshed && Array.isArray(refreshed.packages)) {
          state.allPackages = prepareCatalogPackages(refreshed.packages);
        }
      }
      renderStoreFilterBar();
      applyFilter();
      if (storeModalPackageId && storeModalPackageId.toLowerCase() === actionKey) {
        var updatedPkg = (state.allPackages || []).find(function (p) {
          return String(p.id || '').toLowerCase() === actionKey;
        });
        if (updatedPkg) openAppDetailModal(updatedPkg);
      }
    } catch (_) {
      // best effort: falha ao atualizar o contexto não invalida a ação.
    }
  } catch (error) {
    var errorText = String(error);
    if (installedOutputEl) {
      installedOutputEl.textContent = errorText;
    }
    // Para install via serviço (IPC store:install), o backend já emite a
    // notificação amigável (install_failed) via showToast. Exibir showFeedback
    // aqui geraria um segundo toast vermelho com o erro técnico cru.
    var alreadyNotifiedByService = silentAction && errorText.indexOf('ipc request store:install falhou:') !== -1;
    if (alreadyNotifiedByService) {
      if (feedbackEl) {
        feedbackEl.textContent = errorText;
        var rootStyles = getComputedStyle(document.documentElement);
        feedbackEl.style.color = rootStyles.getPropertyValue('--danger').trim();
      }
    } else {
      showFeedback(errorText, true);
    }
  } finally {
    delete runningStoreActions[actionKey];
    renderCards();
    var btnAfter = document.getElementById('appDetailActionBtn');
    if (btnAfter && String(btnAfter.dataset.id || '').toLowerCase() === actionKey) {
      btnAfter.disabled = btnAfter.dataset.action === 'installed';
    }
  }
}

async function runUpgradeAll() {
  if (updatesBusy()) return;
  isUpgradingAll = true;
  updateUpdateControls();
  try {
    showFeedback('Atualizando todos os apps...');
    var output = await appApi().UpgradeAll();
    showFeedback('Atualização geral concluída.');
    if (installedOutputEl) {
      installedOutputEl.textContent = output || translate('common.noOutput');
    }
    try {
      var api = appApi();
      await loadPackageActions(api);
      if (typeof api.GetCatalog === 'function') {
        var refreshed = await api.GetCatalog();
        if (refreshed && Array.isArray(refreshed.packages)) {
          state.allPackages = prepareCatalogPackages(refreshed.packages);
        }
      }
      renderStoreFilterBar();
      applyFilter();
    } catch (_) {
      // best effort
    }
  } catch (error) {
    showFeedback(String(error), true);
  } finally {
    isUpgradingAll = false;
    updateUpdateControls();
  }
  if (typeof checkPendingUpdates === 'function' && typeof updatesProgressEl !== 'undefined' && updatesProgressEl) {
    try { await checkPendingUpdates(); } catch (_) {}
  }
}

async function listInstalled() {
  try {
    showFeedback('Consultando apps instalados...');
    var output = await appApi().ListInstalled();
    if (installedOutputEl) {
      installedOutputEl.textContent = output || translate('common.noOutput');
    }
    showFeedback('Lista de instalados atualizada.');
  } catch (error) {
    showFeedback(String(error), true);
  }
}

// ---------------------------------------------------------------------------
// Updates tab
// ---------------------------------------------------------------------------

var selectedUpdateKeys = Object.create(null);
var updateFailures = Object.create(null);
var activeUpdateRun = null;
var lastUpdateSummary = null;
var isCheckingPendingUpdates = false;
var isUpgradingAll = false;
var ignoreUpdateListEventsUntilManualCheck = false; // compatibilidade com evento sem scanStartedAt
var updatesListNotBefore = 0;
var currentCheckAcceptedViaEvent = false;
var pendingUpdateFocusKey = null;

function updatesListNowMs() {
  return Date.now();
}

function rememberUpdateFocusBeforeRender() {
  var active = document.activeElement;
  if (!active || !updatesTableBodyEl.contains || !updatesTableBodyEl.contains(active)) return;
  var row = active.closest ? active.closest('tr[data-update-key]') : null;
  if (row && row.dataset && row.dataset.updateKey) pendingUpdateFocusKey = row.dataset.updateKey;
}

function restoreUpdateFocusAfterRender() {
  if (!pendingUpdateFocusKey || updatesBusy()) return;
  var key = pendingUpdateFocusKey;
  pendingUpdateFocusKey = null;
  var buttons = Array.prototype.slice.call(document.querySelectorAll('.update-action-btn'));
  var target = buttons.filter(function (button) {
    return !button.disabled && button.dataset.id === key;
  })[0];
  if (!target) target = buttons.filter(function (button) { return !button.disabled; })[0];
  if (!target) target = checkUpdatesBtn;
  if (target && !target.disabled && typeof target.focus === 'function') {
    try { target.focus(); } catch (_) { /* foco é best-effort */ }
  }
}

function getUpdateDisplayName(item) {
  return String((item && (item.name || item.id)) || '').trim() || translate('common.unknown');
}

function getSelectedPendingUpdates() {
  return (Array.isArray(pendingUpdates) ? pendingUpdates : []).filter(function (item) {
    return !!selectedUpdateKeys[buildUpdateUpgradeTarget(item)];
  });
}

function pruneUpdateSelection() {
  var present = Object.create(null);
  (Array.isArray(pendingUpdates) ? pendingUpdates : []).forEach(function (item) {
    present[buildUpdateUpgradeTarget(item)] = true;
  });
  Object.keys(selectedUpdateKeys).forEach(function (key) {
    if (!present[key]) delete selectedUpdateKeys[key];
  });
}

function pruneUpdateFailures() {
  var present = Object.create(null);
  (Array.isArray(pendingUpdates) ? pendingUpdates : []).forEach(function (item) {
    present[buildUpdateUpgradeTarget(item)] = true;
  });
  Object.keys(updateFailures).forEach(function (key) {
    if (!present[key]) delete updateFailures[key];
  });
}

function isUpdateRunActive() {
  return !!activeUpdateRun;
}

function updatesBusy() {
  return isUpdateRunActive() || isCheckingPendingUpdates || isUpgradingAll;
}

async function checkPendingUpdates() {
  if (updatesBusy()) return;
  isCheckingPendingUpdates = true;
  currentCheckAcceptedViaEvent = false;
  ignoreUpdateListEventsUntilManualCheck = false;
  // Um scan iniciado antes desta verificação é fotografia antiga. Se o RPC
  // expirar, o evento deste scan (iniciado depois) ainda será aceito.
  updatesListNotBefore = Math.max(updatesListNotBefore, updatesListNowMs());
  lastUpdateSummary = null;
  updatesProgressEl.classList.remove('hidden');
  updatesInfoEl.textContent = translate('common.loading');
  renderUpdateRunStatus();
  updateUpdateControls();
  try {
    var items = (await appApi().GetPendingUpdates()) || [];
    var responseReceivedAt = updatesListNowMs();
    // A partir daqui o evento do próprio scan (que começou antes da resposta)
    // é duplicado; uma verificação futura terá início maior que este corte.
    updatesListNotBefore = Math.max(updatesListNotBefore, responseReceivedAt + 1);
    if (!currentCheckAcceptedViaEvent) {
      pendingUpdates = Array.isArray(items) ? items : [];
      updateFailures = Object.create(null);
      pruneUpdateSelection();
      renderUpdatesTable();
      if (pendingUpdates.length > 0) {
        showToast(translate('updates.foundCount', { count: pendingUpdates.length }), 'success');
      } else {
        showToast(translate('updates.nonePending'), 'info');
      }
    }
  } catch (error) {
    // Se o evento válido deste scan já chegou antes de o RPC expirar, ele é
    // a entrega bem-sucedida: não transformar a tela em erro.
    if (!currentCheckAcceptedViaEvent) {
      showFeedback(String(error), true);
      updatesInfoEl.textContent = translate('updates.checkError');
    }
  } finally {
    isCheckingPendingUpdates = false;
    updatesProgressEl.classList.add('hidden');
    updateUpdateControls();
  }
}

function normalizeUpdateSource(source) {
  var normalized = String(source || '').trim().toLowerCase();
  if (normalized === 'choco' || normalized === 'chocolatey') return 'chocolatey';
  if (normalized === 'winget') return 'winget';
  return normalized || 'winget';
}

function buildUpdateUpgradeTarget(item) {
  var id = String(item && item.id ? item.id : '').trim();
  if (!id) return '';
  return normalizeUpdateSource(item && item.source) + '::' + id;
}

function removePendingUpdateByKey(key) {
  for (var i = 0; i < pendingUpdates.length; i++) {
    if (buildUpdateUpgradeTarget(pendingUpdates[i]) === key) {
      pendingUpdates.splice(i, 1);
      return true;
    }
  }
  return false;
}

function formatUpdateError(error) {
  var message = error && error.message ? error.message : error;
  return String(message == null ? '' : message).trim() || translate('common.unknown');
}

function getUpdateRunSummaryText(summary) {
  if (!summary) return '';
  var replacements = {
    succeeded: summary.succeeded,
    failed: summary.failed,
    total: summary.total
  };
  return translate(summary.failed > 0 ? 'updates.runPartialSummary' : 'updates.runSuccessSummary', replacements);
}

function renderUpdateRunStatus() {
  if (!updatesUpgradeStatusEl) return;
  var text = '';
  var isWarning = false;
  var isRunning = false;
  if (activeUpdateRun && activeUpdateRun.queue[activeUpdateRun.index]) {
    isRunning = true;
    var current = activeUpdateRun.queue[activeUpdateRun.index];
    if (activeUpdateRun.mode === 'batch') {
      text = translate('updates.upgradingBatch', {
        current: activeUpdateRun.index + 1,
        total: activeUpdateRun.total,
        name: current.name
      });
    } else {
      text = translate('updates.upgradingSingle', { name: current.name });
    }
  } else if (lastUpdateSummary) {
    text = getUpdateRunSummaryText(lastUpdateSummary);
    isWarning = lastUpdateSummary.failed > 0;
  }
  updatesUpgradeStatusEl.textContent = text;
  updatesUpgradeStatusEl.classList.toggle('hidden', !text);
  updatesUpgradeStatusEl.classList.toggle('is-running', isRunning);
  updatesUpgradeStatusEl.classList.toggle('is-warning', isWarning);
}

function updateUpdateControls() {
  var busy = updatesBusy();
  var checkboxes = Array.prototype.slice.call(document.querySelectorAll('.update-check'));
  var selectedCount = 0;
  checkboxes.forEach(function (cb) {
    cb.disabled = busy;
    cb.checked = !!selectedUpdateKeys[cb.dataset.id];
    if (cb.checked) selectedCount++;
  });
  var actionButtons = document.querySelectorAll('.update-action-btn');
  Array.prototype.forEach.call(actionButtons, function (button) {
    button.disabled = busy;
  });
  if (updateSelectAllEl) {
    updateSelectAllEl.disabled = busy || checkboxes.length === 0;
    updateSelectAllEl.checked = checkboxes.length > 0 && selectedCount === checkboxes.length;
    updateSelectAllEl.indeterminate = selectedCount > 0 && selectedCount < checkboxes.length;
  }
  if (checkUpdatesBtn) checkUpdatesBtn.disabled = busy;
  if (upgradeSelectedBtn) upgradeSelectedBtn.disabled = busy || selectedCount === 0;
}

function updateUpgradeSelectedState() {
  updateUpdateControls();
}

function setUpdatesSelection(key, selected) {
  if (!key) return;
  if (!updatesBusy()) {
    if (selected) selectedUpdateKeys[key] = true;
    else delete selectedUpdateKeys[key];
  }
  updateUpdateControls();
}

function setAllUpdatesSelected(selected) {
  if (updatesBusy()) return;
  (Array.isArray(pendingUpdates) ? pendingUpdates : []).forEach(function (item) {
    var key = buildUpdateUpgradeTarget(item);
    if (!key) return;
    if (selected) selectedUpdateKeys[key] = true;
    else delete selectedUpdateKeys[key];
  });
  updateUpdateControls();
}

function renderUpdatesTable() {
  var busy = updatesBusy();
  rememberUpdateFocusBeforeRender();
  updatesTableBodyEl.setAttribute('aria-busy', busy ? 'true' : 'false');
  if (updatesInfoEl) {
    updatesInfoEl.textContent = translate('updates.availableCount', { count: pendingUpdates.length });
  }
  if (!pendingUpdates.length) {
    updatesTableBodyEl.innerHTML = '<tr><td colspan="6" class="meta">' + escapeHtml(translate('updates.nonePending')) + '</td></tr>';
    updateUpdateControls();
    renderUpdateRunStatus();
    restoreUpdateFocusAfterRender();
    return;
  }
  updatesTableBodyEl.innerHTML = pendingUpdates.map(function (u) {
    var target = buildUpdateUpgradeTarget(u);
    var source = normalizeUpdateSource(u.source);
    var rowState = '';
    if (activeUpdateRun && activeUpdateRun.queue[activeUpdateRun.index] &&
        activeUpdateRun.queue[activeUpdateRun.index].key === target) {
      rowState = 'is-updating';
    } else if (activeUpdateRun && activeUpdateRun.queue.slice(activeUpdateRun.index + 1).some(function (entry) {
      return entry.key === target;
    })) {
      rowState = 'is-queued';
    }
    var failure = updateFailures[target];
    var showFailure = !!failure && !rowState;
    var rowClass = 'update-row' + (rowState ? ' ' + rowState : '') + (showFailure ? ' is-failed' : '');
    var actionLabel = translate('updates.upgrade');
    if (rowState === 'is-updating') actionLabel = translate('updates.upgradingAction');
    else if (rowState === 'is-queued') actionLabel = translate('updates.queuedAction');
    else if (failure) actionLabel = translate('updates.retry');
    var actionIcon = rowState === 'is-updating' ? '<span class="update-row-spinner" aria-hidden="true"></span>' : '';
    var errorHtml = showFailure
      ? '<div class="update-row-error" role="alert">' + escapeHtml(translate('updates.rowFailed', { error: failure })) + '</div>'
      : '';
    return '<tr class="' + rowClass + '" data-update-key="' + escapeHtmlAttr(target) + '">' +
      '<td class="update-check-col"><input type="checkbox" class="update-check" data-id="' + escapeHtmlAttr(target) + '"' + (selectedUpdateKeys[target] ? ' checked' : '') + (busy ? ' disabled' : '') + ' /></td>' +
      '<td class="update-name-cell"><div class="update-name">' + escapeHtml(u.name || '-') + '</div>' + errorHtml + '</td>' +
      '<td>' + escapeHtml(u.currentVersion || '-') + '</td>' +
      '<td>' + escapeHtml(u.availableVersion || '-') + '</td>' +
      '<td>' + escapeHtml(source) + '</td>' +
      '<td><button class="btn primary update-action-btn" data-action="upgrade" data-id="' + escapeHtmlAttr(target) + '"' + (busy ? ' disabled' : '') + '>' + actionIcon + '<span>' + escapeHtml(actionLabel) + '</span></button></td>' +
    '</tr>';
  }).join('');
  updateUpdateControls();
  renderUpdateRunStatus();
  restoreUpdateFocusAfterRender();
}

async function executeUpdateRun(items, mode) {
  if (updatesBusy()) return null;
  var queue = (items || []).map(function (item) {
    return {
      key: buildUpdateUpgradeTarget(item),
      target: buildUpdateUpgradeTarget(item),
      name: getUpdateDisplayName(item)
    };
  }).filter(function (entry) { return !!entry.key; });
  if (!queue.length) return null;

  // Fotografias de scans iniciados antes ou durante o lote não podem
  // devolver à tabela um pacote que este lote acabou de concluir.
  ignoreUpdateListEventsUntilManualCheck = true;
  updatesListNotBefore = Math.max(updatesListNotBefore, updatesListNowMs() + 1);
  lastUpdateSummary = null;
  var run = { mode: mode || 'batch', queue: queue, index: 0, total: queue.length, succeeded: 0, failed: 0 };
  activeUpdateRun = run;
  renderUpdatesTable();
  try {
    for (run.index = 0; run.index < run.queue.length; run.index++) {
      var entry = run.queue[run.index];
      delete updateFailures[entry.key];
      renderUpdatesTable();
      try {
        await appApi().Upgrade(entry.target);
        removePendingUpdateByKey(entry.key);
        delete selectedUpdateKeys[entry.key];
        delete updateFailures[entry.key];
        run.succeeded++;
      } catch (error) {
        updateFailures[entry.key] = formatUpdateError(error);
        run.failed++;
      }
      renderUpdatesTable();
    }
  } finally {
    activeUpdateRun = null;
    // Cobre também um scan iniciado por outra via enquanto este lote rodava.
    updatesListNotBefore = Math.max(updatesListNotBefore, updatesListNowMs() + 1);
    lastUpdateSummary = {
      mode: run.mode,
      total: run.total,
      succeeded: run.succeeded,
      failed: run.failed
    };
    renderUpdatesTable();
  }
  var summary = lastUpdateSummary;
  var summaryText = getUpdateRunSummaryText(summary);
  var toastType = summary.failed === 0 ? 'success' : (summary.succeeded === 0 ? 'error' : 'warning');
  showToast(summaryText, toastType);
  return summary;
}

function upgradeSelected() {
  return executeUpdateRun(getSelectedPendingUpdates(), 'batch');
}

function upgradeUpdateItem(target) {
  if (updatesBusy()) return Promise.resolve(null);
  var found = (Array.isArray(pendingUpdates) ? pendingUpdates : []).filter(function (item) {
    return buildUpdateUpgradeTarget(item) === target;
  });
  if (!found.length) return Promise.resolve(null);
  return executeUpdateRun([found[0]], 'single');
}

// ---------------------------------------------------------------------------
// App detail modal
// ---------------------------------------------------------------------------

var _appDetailModal = null;
function getAppDetailModal() {
  if (!_appDetailModal) _appDetailModal = document.getElementById('appDetailModal');
  return _appDetailModal;
}

function openAppDetailModal(pkg) {
  var modal = getAppDetailModal();
  if (!modal) return;

  var titleEl = document.getElementById('appDetailModalTitle');
  var metaEl  = document.getElementById('appDetailMeta');
  var iconEl  = document.getElementById('appDetailIcon');
  var descEl  = document.getElementById('appDetailDescription');
  var actionBtn = document.getElementById('appDetailActionBtn');

  if (titleEl) titleEl.textContent = pkg.name || pkg.id;
  var detailInstalledBadgeEl = document.getElementById('appDetailInstalledBadge');
  if (detailInstalledBadgeEl) detailInstalledBadgeEl.innerHTML = storeInstalledBadgeHtml(pkg);
  var originBadgeEl = document.getElementById('appDetailOriginBadge');
  if (originBadgeEl) originBadgeEl.innerHTML = storeOriginBadgeHtml(pkg);
  if (metaEl) metaEl.textContent = translate('store.appMeta', { publisher: (pkg.publisher || translate('common.unknown')), version: (pkg.version || translate('common.notAvailable')), id: pkg.id });
  if (iconEl) iconEl.innerHTML = pkg.icon
    ? '<img src="' + escapeHtmlAttr(pkg.icon) + '" alt="" class="app-icon" style="width:64px;height:64px;" onerror="this.style.display=\'none\'" />'
    : '';
  if (descEl) descEl.innerHTML = typeof renderMarkdown === 'function'
    ? renderMarkdown(pkg.description || translate('store.noDescription'))
    : escapeHtml(pkg.description || translate('store.noDescription'));

  if (actionBtn) {
    var action = getContextAction(pkg.id, pkg);
    var isRunning = !!runningStoreActions[String(pkg.id || '').toLowerCase()];
    actionBtn.textContent = action.label;
    actionBtn.className = action.action === 'uninstall' ? 'btn danger' : action.action === 'installed' ? 'btn subtle' : 'btn primary';
    actionBtn.dataset.action = action.action;
    actionBtn.dataset.id = pkg.id;
    actionBtn.disabled = action.action === 'installed' || isRunning;
    actionBtn.title = action.action === 'installed' ? translate('store.installedActionTitle') : '';
  }

  var wasHidden = modal.classList.contains('hidden');
  storeModalPackageId = String(pkg.id || '');
  if (wasHidden) {
    storeModalPreviousFocus = document.activeElement;
  }
  modal.classList.remove('hidden');
  modal.setAttribute('aria-hidden', 'false');
  if (wasHidden) {
    var closeBtn = document.getElementById('appDetailCloseBtn');
    if (closeBtn && typeof closeBtn.focus === 'function') {
      try { closeBtn.focus(); } catch (_) {}
    }
  }
}

function closeAppDetailModal() {
  var modal = getAppDetailModal();
  if (!modal) return;
  modal.classList.add('hidden');
  modal.setAttribute('aria-hidden', 'true');
  storeModalPackageId = '';
  if (storeModalPreviousFocus && typeof storeModalPreviousFocus.focus === 'function') {
    try { storeModalPreviousFocus.focus({ preventScroll: true }); } catch (_) {}
  }
  storeModalPreviousFocus = null;
}

document.addEventListener('keydown', function (e) {
  var modal = getAppDetailModal();
  if (!modal || modal.classList.contains('hidden')) return;
  if (e.key === 'Escape') {
    closeAppDetailModal();
    return;
  }
  if (e.key === 'Tab') {
    var focusables = Array.prototype.filter.call(
      modal.querySelectorAll('button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])'),
      function (el) { return !el.disabled && el.offsetParent !== null; }
    );
    if (!focusables.length) return;
    var first = focusables[0];
    var last = focusables[focusables.length - 1];
    if (e.shiftKey && document.activeElement === first) {
      last.focus();
      e.preventDefault();
    } else if (!e.shiftKey && document.activeElement === last) {
      first.focus();
      e.preventDefault();
    }
  }
});
