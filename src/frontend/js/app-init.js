"use strict";

function initColorModeSync() {
  syncColorMode();
  if (typeof MutationObserver !== "undefined") {
    var observer = new MutationObserver(function (mutations) {
      for (var i = 0; i < mutations.length; i += 1) {
        if (mutations[i].attributeName === "data-theme") {
          syncColorMode();
          if (window.__discoveryAgentBranding) {
            applyAgentBranding(window.__discoveryAgentBranding);
          }
          break;
        }
      }
    });
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme"],
    });
  }
}

function normalizeStrictBrandHex(raw) {
  var s = String(raw || "").trim();
  if (/^#[0-9a-fA-F]{6}$/.test(s)) return s.toLowerCase();
  if (/^#[0-9a-fA-F]{3}$/.test(s)) {
    return (
      "#" +
      s.charAt(1) +
      s.charAt(1) +
      s.charAt(2) +
      s.charAt(2) +
      s.charAt(3) +
      s.charAt(3)
    ).toLowerCase();
  }
  return "";
}

function hexRelativeLuminance(hex) {
  var r = parseInt(hex.slice(1, 3), 16) / 255;
  var g = parseInt(hex.slice(3, 5), 16) / 255;
  var b = parseInt(hex.slice(5, 7), 16) / 255;
  var lin = function (c) {
    return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

function computeBrandOnAccent(hex) {
  return hexRelativeLuminance(hex) > 0.35 ? "#111827" : "#ffffff";
}

function adjustBrandAccentForTheme(hex, isDark) {
  if (!hex) return "";
  var lum = hexRelativeLuminance(hex);
  var r = parseInt(hex.slice(1, 3), 16);
  var g = parseInt(hex.slice(3, 5), 16);
  var b = parseInt(hex.slice(5, 7), 16);
  // Nudge extreme dark colors in dark theme and extreme bright colors in light theme
  if (isDark && lum < 0.08) {
    r = Math.round(r + (255 - r) * 0.35);
    g = Math.round(g + (255 - g) * 0.35);
    b = Math.round(b + (255 - b) * 0.35);
  } else if (!isDark && lum > 0.82) {
    r = Math.round(r * 0.65);
    g = Math.round(g * 0.65);
    b = Math.round(b * 0.65);
  } else {
    return hex;
  }
  var toHex = function (n) {
    var h = Math.max(0, Math.min(255, n)).toString(16);
    return h.length === 1 ? "0" + h : h;
  };
  return "#" + toHex(r) + toHex(g) + toHex(b);
}

function sanitizeBrandDataUrl(raw) {
  var s = String(raw || "").trim();
  if (/^data:image\/(png|jpeg|webp);base64,[A-Za-z0-9+/=]+$/i.test(s)) {
    return s;
  }
  return "";
}

function pickThemeLogoDataUrl(branding) {
  if (!branding || typeof branding !== "object") return "";
  var isDark = document.documentElement.getAttribute("data-theme") === "dark";
  var darkUrl = sanitizeBrandDataUrl(branding.logoDarkDataUrl);
  var lightUrl = sanitizeBrandDataUrl(branding.logoLightDataUrl);
  var legacyUrl = sanitizeBrandDataUrl(branding.logoDataUrl);
  return isDark
    ? darkUrl || legacyUrl || lightUrl
    : lightUrl || legacyUrl || darkUrl;
}

function applyAgentBranding(payload) {
  var data = payload && typeof payload === "object" ? payload : {};
  window.__discoveryAgentBranding = data;

  var appName = String(data.applicationName || "").trim() || "Discovery";
  var isDark = document.documentElement.getAttribute("data-theme") === "dark";
  var primary = adjustBrandAccentForTheme(
    normalizeStrictBrandHex(data.primaryColor),
    isDark,
  );
  var secondary = adjustBrandAccentForTheme(
    normalizeStrictBrandHex(data.secondaryColor),
    isDark,
  );

  var root = document.documentElement;
  if (primary) {
    root.style.setProperty("--accent", primary);
    root.style.setProperty("--on-accent", computeBrandOnAccent(primary));
  } else {
    root.style.removeProperty("--accent");
    root.style.removeProperty("--on-accent");
  }
  if (secondary) {
    root.style.setProperty("--accent-2", secondary);
  } else {
    root.style.removeProperty("--accent-2");
  }

  var sidebarHex = isDark ? normalizeStrictBrandHex(data.sidebarColor) : "";
  if (sidebarHex) {
    root.style.setProperty("--sidebar-bg", sidebarHex);
  } else {
    root.style.removeProperty("--sidebar-bg");
  }

  var activeAccent = isDark ? (secondary || primary) : primary;
  if (activeAccent) {
    root.style.setProperty(
      "--sidebar-active",
      "color-mix(in srgb, " + activeAccent + " " + (isDark ? "14%" : "11%") + ", transparent)",
    );
  } else {
    root.style.removeProperty("--sidebar-active");
  }

  document.title = appName;
  var titleEl = document.getElementById("sidebarBrandTitle");
  if (titleEl) {
    titleEl.textContent = appName;
  }

  var logoEl = document.getElementById("sidebarBrandLogo");
  if (logoEl) {
    var safeLogo = pickThemeLogoDataUrl(data);
    if (safeLogo) {
      logoEl.src = safeLogo;
      logoEl.alt = appName;
      logoEl.classList.remove("hidden");
    } else {
      logoEl.removeAttribute("src");
      logoEl.alt = "";
      logoEl.classList.add("hidden");
    }
  }

  if (typeof updateSupportBranding === "function") {
    updateSupportBranding(data);
  }
}

async function loadAgentBranding() {
  var api = window.go && window.go.app && window.go.app.App;
  if (!api || typeof api.GetAgentBranding !== "function") {
    return;
  }
  try {
    var branding = await api.GetAgentBranding();
    if (branding) {
      applyAgentBranding(branding);
    }
  } catch (_) {
    // fallback default styles remain intact
  }
}

function initAppBindings() {
  cardsEl.addEventListener("click", function (event) {
    var target = event.target;
    if (!(target instanceof Element)) return;

    var clickedButton = target.closest("button");
    if (clickedButton instanceof HTMLButtonElement) {
      // Detail modal button
      if (clickedButton.dataset.detailId) {
        var detailPkg = (state.allPackages || []).find(function (p) {
          return p.id === clickedButton.dataset.detailId;
        });
        if (detailPkg && typeof openAppDetailModal === "function")
          openAppDetailModal(detailPkg);
        return;
      }

      var action = clickedButton.dataset.action;
      var id = clickedButton.dataset.id;
      if (!action || !id) return;

      runAction(action, id);
      return;
    }

    var cardEl = target.closest("article.store-card[data-detail-id]");
    if (!cardEl) return;

    var cardPkg = (state.allPackages || []).find(function (p) {
      return p.id === cardEl.dataset.detailId;
    });
    if (cardPkg && typeof openAppDetailModal === "function") {
      openAppDetailModal(cardPkg);
    }
  });

  // App detail modal close handlers
  (function wireAppDetailModal() {
    var closeBtn = document.getElementById("appDetailCloseBtn");
    var actionBtn = document.getElementById("appDetailActionBtn");
    var modal = document.getElementById("appDetailModal");

    if (closeBtn)
      closeBtn.addEventListener("click", function () {
        if (typeof closeAppDetailModal === "function") closeAppDetailModal();
      });
    if (modal)
      modal.addEventListener("click", function (e) {
        if (e.target === modal && typeof closeAppDetailModal === "function")
          closeAppDetailModal();
      });
    if (actionBtn)
      actionBtn.addEventListener("click", function () {
        var act = actionBtn.dataset.action;
        var id = actionBtn.dataset.id;
        if (act && id) runAction(act, id);
        if (typeof closeAppDetailModal === "function") closeAppDetailModal();
      });
  })();

  if (searchEl) {
    searchEl.addEventListener("input", debounce(applyFilter, 300));
  }
  if (reloadBtn) {
    // Passa true explicitamente: sem isso o Event do clique viraria o argumento
    // forceRefresh (truthy) do loadCatalog, forçando fetch sempre.
    reloadBtn.addEventListener("click", function () { loadCatalog(true); });
  }
  if (homeBtn) {
    homeBtn.addEventListener("click", function () {
      goHome();
    });
  }
  if (upgradeAllBtn) {
    upgradeAllBtn.addEventListener("click", runUpgradeAll);
  }
  if (installedBtn) {
    installedBtn.addEventListener("click", listInstalled);
  }
  if (tabStatusBtn) {
    tabStatusBtn.addEventListener("click", function () {
      setActiveTab("status");
      loadStatusOverview();
    });
  }
  if (tabStoreBtn) {
    tabStoreBtn.addEventListener("click", function () {
      setActiveTab("store");
      if (typeof handleStoreTabActivated === "function") {
        handleStoreTabActivated();
      }
    });
  }
  if (tabUpdatesBtn) {
    tabUpdatesBtn.addEventListener("click", function () {
      setActiveTab("updates");
    });
  }
  if (tabFilesBtn) {
    tabFilesBtn.addEventListener("click", function () {
      setActiveTab("files");
      if (typeof window.loadAgentFiles === "function") {
        window.loadAgentFiles(false);
      }
    });
  }
  if (tabInventoryBtn) {
    tabInventoryBtn.addEventListener("click", function () {
      setActiveTab("inventory");
      if (!inventoryLoadedOnce) {
        loadInventory();
      }
    });
  }
  if (tabLogsBtn) {
    tabLogsBtn.addEventListener("click", function () {
      setActiveTab("logs");
    });
  }

  if (tabChatBtn) {
    tabChatBtn.addEventListener("click", function () {
      setActiveTab("chat");
      loadChatConfig();
    });
  }

  if (tabSupportBtn) {
    tabSupportBtn.addEventListener("click", function () {
      setActiveTab("support");
      loadSupportTickets();
    });
  }

  if (tabKnowledgeBtn) {
    tabKnowledgeBtn.addEventListener("click", function () {
      setActiveTab("knowledge");
      loadKnowledgeBase();
    });
  }

  if (tabSupportChatBtn) {
    tabSupportChatBtn.addEventListener("click", function () {
      // showSupportChatTab (app-support-chat.js) troca a aba, limpa o destaque
      // de "mensagem não vista" e posiciona o cursor no composer. O handler
      // antigo chamava setActiveTab direto e um helper inexistente
      // (clearSupportChatAttention) — o foco ficava fora do campo.
      if (typeof window.__discoveryShowSupportChat === "function") {
        window.__discoveryShowSupportChat();
      } else {
        setActiveTab("supportChat");
      }
    });
  }

  if (tabAutomationBtn) {
    tabAutomationBtn.addEventListener("click", function () {
      setActiveTab("automation");
      loadAutomationState();
    });
  }

  if (tabDebugBtn) {
    tabDebugBtn.addEventListener("click", function () {
      setActiveTab("debug");
      loadDebugConfig();
      // O painel de sensores NÃO vive mais nesta aba: ele tem página dedicada
      // (aba "Sensores"), que é a única dona dos ids sensorDebug*. Carregar
      // aqui criaria um segundo conjunto de ids no DOM.
    });
  }

  // Aba dedicada de Sensores (só-de-debug) — ÚNICA dona do painel de sensores
  // desde que ele saiu da aba Debug. Ativa a aba, carrega o snapshot e liga o
  // poll (que só roda de fato se o checkbox de auto-atualização estiver
  // marcado).
  if (tabSensorsBtn) {
    tabSensorsBtn.addEventListener("click", function () {
      setActiveTab("sensors");
      if (typeof loadSensorDebugSnapshot === "function") {
        loadSensorDebugSnapshot();
      }
      if (typeof startSensorDebugPoll === "function") {
        startSensorDebugPoll();
      }
    });
  }

  if (tabPSADTBtn) {
    tabPSADTBtn.addEventListener("click", function () {
      setActiveTab("psadt");
      if (typeof loadPSADTDebugState === "function") {
        loadPSADTDebugState();
      }
    });
  }

  if (tabP2PBtn) {
    tabP2PBtn.addEventListener("click", function () {
      setActiveTab("p2p");
      if (typeof loadP2PView === "function") {
        loadP2PView();
      }
    });
  }

  if (tabZeroTouchConfigBtn) {
    tabZeroTouchConfigBtn.addEventListener("click", function () {
      setActiveTab("zeroTouchConfig");
      if (typeof refreshZeroTouchConfig === "function") {
        refreshZeroTouchConfig();
      }
    });
  }

  if (categorySearchEl) {
    categorySearchEl.addEventListener(
      "input",
      debounce(function () {
        renderCategoryList(categorySearchEl.value);
      }, 200),
    );
  }

  if (categoryListEl) {
    categoryListEl.addEventListener("click", function (e) {
      var li = e.target.closest("li");
      if (!li || li.dataset.cat === undefined) return;
      state.selectedCategory = li.dataset.cat;
      renderCategoryList(categorySearchEl ? categorySearchEl.value : "");
      applyFilter();
    });
  }

  if (themeToggleBtn) {
    themeToggleBtn.addEventListener("click", toggleTheme);
  }

  if (checkUpdatesBtn) {
    checkUpdatesBtn.addEventListener("click", checkPendingUpdates);
  }
  if (upgradeSelectedBtn) {
    upgradeSelectedBtn.addEventListener("click", upgradeSelected);
  }

  if (updateSelectAllEl) {
    updateSelectAllEl.addEventListener("change", function () {
      var cbs = document.querySelectorAll(".update-check");
      cbs.forEach(function (cb) {
        cb.checked = updateSelectAllEl.checked;
      });
      updateUpgradeSelectedState();
    });
  }

  if (updatesTableBodyEl) {
    updatesTableBodyEl.addEventListener("change", function (e) {
      if (e.target.classList.contains("update-check")) {
        updateUpgradeSelectedState();
        var all = document.querySelectorAll(".update-check");
        var checked = document.querySelectorAll(".update-check:checked");
        if (updateSelectAllEl) {
          updateSelectAllEl.checked =
            all.length > 0 && all.length === checked.length;
        }
      }
    });

    updatesTableBodyEl.addEventListener("click", function (e) {
      var btn = e.target;
      if (
        btn instanceof HTMLButtonElement &&
        btn.dataset.action === "upgrade" &&
        btn.dataset.id
      ) {
        runAction(
          "upgrade",
          btn.dataset.id,
          btn.dataset.packageLabel || btn.dataset.id,
        );
      }
    });
  }

  if (refreshLogsBtn) {
    refreshLogsBtn.addEventListener("click", loadLogs);
  }
  if (logsOriginFilterEl) {
    logsOriginFilterEl.addEventListener("change", renderLogsOutput);
  }
  if (logsSearchInputEl) {
    logsSearchInputEl.addEventListener("input", renderLogsOutput);
  }
  if (clearLogsBtn) {
    clearLogsBtn.addEventListener("click", clearLogs);
  }
  if (copyLogsBtn) {
    copyLogsBtn.addEventListener("click", copyLogs);
  }
  if (exportLogsBtn) {
    exportLogsBtn.addEventListener("click", exportLogs);
  }

  // Auto-scroll toggle: pausa scroll quando usuario faz scroll manual
  if (logsOutputEl) {
    logsOutputEl.addEventListener("scroll", function () {
      var atBottom =
        logsOutputEl.scrollHeight -
          logsOutputEl.scrollTop -
          logsOutputEl.clientHeight <
        40;
      logsOutputEl.dataset.pinned = atBottom ? "true" : "false";
    });
  }

  if (sidebarToggleBtn && sidebarEl) {
    var sidebarHoverTimer = null;
    var sidebarHoverActive = false;

    function expandSidebarTemporarily() {
      if (!sidebarEl.classList.contains("collapsed")) return;
      sidebarHoverActive = true;
      sidebarEl.classList.remove("collapsed");
      if (typeof syncWindowChromeSidebarWidth === "function") {
        syncWindowChromeSidebarWidth();
      }
    }

    function collapseSidebarTemporarily() {
      if (!sidebarHoverActive) return;
      sidebarHoverActive = false;
      sidebarEl.classList.add("collapsed");
      if (typeof syncWindowChromeSidebarWidth === "function") {
        syncWindowChromeSidebarWidth();
      }
    }

    sidebarToggleBtn.addEventListener("click", function () {
      if (sidebarHoverActive) {
        // Clicou enquanto expandido por hover -> torna permanente
        sidebarHoverActive = false;
        sidebarEl.classList.remove("collapsed");
      } else {
        sidebarEl.classList.toggle("collapsed");
      }
      if (typeof syncWindowChromeSidebarWidth === "function") {
        syncWindowChromeSidebarWidth();
      }
    });

    sidebarEl.addEventListener("mouseenter", function () {
      if (sidebarEl.classList.contains("collapsed")) {
        clearTimeout(sidebarHoverTimer);
        sidebarHoverTimer = setTimeout(expandSidebarTemporarily, 250);
      }
    });

    sidebarEl.addEventListener("mouseleave", function () {
      clearTimeout(sidebarHoverTimer);
      collapseSidebarTemporarily();
    });
  }

  if (refreshInventoryBtn) {
    refreshInventoryBtn.addEventListener("click", function () {
      loadInventory(true);
    });
  }
  if (installOsqueryBtn) {
    installOsqueryBtn.addEventListener("click", installOsquery);
  }
  if (exportInventoryBtn) {
    exportInventoryBtn.addEventListener("click", exportInventory);
  }
  if (exportInventoryPdfBtn) {
    exportInventoryPdfBtn.addEventListener("click", exportInventoryPdf);
  }

  if (softwareSearchInputEl) {
    softwareSearchInputEl.addEventListener(
      "input",
      debounce(applySoftwareFilter, 300),
    );
  }
  if (softwarePrevBtn) {
    softwarePrevBtn.addEventListener("click", function () {
      softwarePage -= 1;
      renderSoftwareTable();
    });
  }
  if (softwareNextBtn) {
    softwareNextBtn.addEventListener("click", function () {
      softwarePage += 1;
      renderSoftwareTable();
    });
  }
  if (refreshSoftwareBtn) {
    refreshSoftwareBtn.addEventListener("click", refreshSoftware);
  }

  if (startupSearchInputEl) {
    startupSearchInputEl.addEventListener(
      "input",
      debounce(applyStartupFilter, 300),
    );
  }
  if (startupPrevBtn) {
    startupPrevBtn.addEventListener("click", function () {
      startupPage -= 1;
      renderStartupTable();
    });
  }
  if (startupNextBtn) {
    startupNextBtn.addEventListener("click", function () {
      startupPage += 1;
      renderStartupTable();
    });
  }
  if (refreshStartupBtn) {
    refreshStartupBtn.addEventListener("click", refreshStartupItems);
  }

  // Network Connections listeners
  if (connectionsSearchInputEl) {
    connectionsSearchInputEl.addEventListener(
      "input",
      debounce(applyConnectionsFilter, 300),
    );
  }
  if (connectionsTabListening) {
    connectionsTabListening.addEventListener("click", function () {
      switchConnectionsTab("listening");
    });
  }
  if (connectionsTabOpen) {
    connectionsTabOpen.addEventListener("click", function () {
      switchConnectionsTab("open");
    });
  }
  if (refreshConnectionsBtn) {
    refreshConnectionsBtn.addEventListener("click", refreshNetworkConnections);
  }
  if (refreshListeningPortsBtn) {
    refreshListeningPortsBtn.addEventListener("click", refreshListeningPorts);
  }
  if (connectionsPrevBtn) {
    connectionsPrevBtn.addEventListener("click", function () {
      connectionsPage -= 1;
      renderConnectionsTable();
    });
  }
  if (connectionsNextBtn) {
    connectionsNextBtn.addEventListener("click", function () {
      connectionsPage += 1;
      renderConnectionsTable();
    });
  }

  // Connections table header sort listeners
  if (listeningPortsTableEl) {
    var listeningHeaders =
      listeningPortsTableEl.querySelectorAll("th.sortable");
    listeningHeaders.forEach(function (th) {
      th.addEventListener("click", function () {
        toggleConnectionsSort(this.dataset.sortKey);
      });
    });
  }
  if (openSocketsTableEl) {
    var openHeaders = openSocketsTableEl.querySelectorAll("th.sortable");
    openHeaders.forEach(function (th) {
      th.addEventListener("click", function () {
        toggleConnectionsSort(this.dataset.sortKey);
      });
    });
  }

  if (catalogPrevBtn) {
    catalogPrevBtn.addEventListener("click", function () {
      catalogPage -= 1;
      renderCards();
    });
  }

  if (catalogNextBtn) {
    catalogNextBtn.addEventListener("click", function () {
      catalogPage += 1;
      renderCards();
    });
  }

  if (redactToggleEl) {
    redactToggleEl.addEventListener("change", function () {
      try {
        // B15: promise nao aguardada - try/catch sincrono nao captura a
        // rejeicao (virava unhandledrejection). Trata com .catch.
        appApi().SetExportRedaction(redactToggleEl.checked).catch(function (_) {
          // API not ready; ignore.
        });
      } catch (_) {
        // API not ready; ignore.
      }
    });
  }

  var thead = document.querySelector(".software-table thead");
  if (thead) {
    thead.addEventListener("click", function (e) {
      var th = e.target.closest("th.sortable");
      if (th && th.dataset.sortKey) {
        toggleSort(th.dataset.sortKey);
      }
    });
  }

  var startupThead = document.querySelector(".startup-table thead");
  if (startupThead) {
    startupThead.addEventListener("click", function (e) {
      var th = e.target.closest("th.sortable");
      if (th && th.dataset.sortKey) {
        toggleStartupSort(th.dataset.sortKey);
      }
    });
  }
}

// ── Aviso de versão UI × serviço (A.2.2) ────────────────────────────────────
//
// O serviço informa a própria versão no hello_ack do IPC; o binding
// GetIPCServiceInfo devolve o par (versão da UI x versão do serviço) em JSON.
// Um par misto (UI antiga + serviço novo, ou o inverso) é o sintoma clássico de
// atualização pela metade: a UI abre mas RPCs/eventos podem divergir.
//
// Regras de robustez (o aviso NUNCA pode quebrar o boot):
//   - binding ausente (build antiga, debug HTTP ou navegador) -> silêncio;
//   - JSON inesperado/erro do binding -> silêncio (sem toast, sem exceção);
//   - translate/showToast ausentes -> mensagem crua, sem exceção;
//   - um toast por par de versões (reconexões não repetem o aviso).
var serviceVersionNoticeShownFor = "";

function checkServiceVersionMismatch() {
  try {
    var api = window.go && window.go.app && window.go.app.App;
    if (!api || typeof api.GetIPCServiceInfo !== "function") {
      return;
    }
    Promise.resolve(api.GetIPCServiceInfo())
      .then(function (raw) {
        if (!raw) return;
        var info;
        try {
          info = JSON.parse(raw);
        } catch (_) {
          return; // contrato inesperado: não derruba o boot
        }
        if (!info || info.connected !== true || info.mismatch !== true) {
          return;
        }
        var uiVersion = String(info.uiVersion || "").trim();
        var serviceVersion = String(info.serviceVersion || "").trim();
        if (!uiVersion || !serviceVersion) {
          return;
        }
        var noticeKey = uiVersion + "\u0000" + serviceVersion;
        if (noticeKey === serviceVersionNoticeShownFor) {
          return;
        }
        serviceVersionNoticeShownFor = noticeKey;
        var message =
          typeof translate === "function"
            ? translate("app.serviceVersionMismatch", {
                ui: uiVersion,
                service: serviceVersion,
              })
            : "UI " + uiVersion + " · serviço " + serviceVersion;
        if (typeof showToast === "function") {
          showToast(message, "error");
        }
        if (typeof console !== "undefined" && console.warn) {
          console.warn("[ipc] " + message);
        }
      })
      .catch(function (_) {
        // Serviço indisponível no boot: o evento service:ipc_state reavalia.
      });
  } catch (_) {
    // Ambiente sem Wails (debug HTTP/browser): nada a avisar.
  }
}

// initServiceVersionNotice checa no boot e de novo quando o IPC conecta (o
// handshake pode terminar depois do bootstrap, porque o RunConnectLoop roda em
// goroutine).
function initServiceVersionNotice() {
  checkServiceVersionMismatch();
  if (window.wails && typeof window.wails.on === "function") {
    window.wails.on("service:ipc_state", function (payload) {
      if (payload && payload.connected) {
        checkServiceVersionMismatch();
      }
    });
  }
}

async function bootstrapApp() {
  if (typeof initApplicationLocale === "function") {
    await initApplicationLocale();
  }
  initAppBindings();
  updateSortIndicators();
  initTheme();
  if (typeof syncWindowChromeSidebarWidth === "function") {
    syncWindowChromeSidebarWidth();
  }
  setRuntimeFlags({ debugMode: false });
  try {
    var flags = await appApi().GetRuntimeFlags();
    setRuntimeFlags(flags || { debugMode: false });
  } catch (_) {
    setRuntimeFlags({ debugMode: false });
  }

  initServiceVersionNotice();

  if (typeof syncProvisioningOverlayFromRuntime === "function") {
    await syncProvisioningOverlayFromRuntime();
  }

  if (isDebugRuntimeMode()) {
    // Modo debug preserva o comportamento atual: abre logs.
    setActiveTab("logs");
    loadLogs();
  } else {
    // Pinta a tela de status imediatamente (não depende da API de configuração).
    // A aba inicial configurada (agentHomeTab) é aplicada mais abaixo, depois
    // dos módulos inicializados.
    setActiveTab("status");
    loadStatusOverview();
  }

  // Hide tabs based on agent configuration feature flags.
  try {
    window.__discoveryAgentConfig = await appApi().GetAgentConfiguration();
    if (applyAgentFeatureVisibility()) {
      // Ensure the active tab is visible (fallback to status)
      ensureActiveTabVisible();
    }
    applyMaintenanceBannerFromConfig(window.__discoveryAgentConfig);
  } catch (_) {
    // ignore; a tela de status já foi carregada acima
  }

  if (window.wails && typeof window.wails.on === "function") {
    window.wails.on("branding:updated", function (payload) {
      applyAgentBranding(payload);
    });
    window.wails.on("maintenance:changed", function (payload) {
      applyMaintenanceBanner(payload);
    });
  }
  // Dispara o catálogo em paralelo com branding/módulos para que a Loja já
  // esteja pronta (ou quase pronta) na primeira abertura.
  loadCatalog();
  await loadAgentBranding();

  loadSidebarUser();
  initChat();
  initSupport();
  initKnowledge();
  initAutomation();
  initDebug();
  if (typeof initP2PPage === "function") {
    initP2PPage();
  }

  // Aba inicial herdável (agentHomeTab) — depois dos módulos inicializados para
  // que o clique programático tenha as mesmas garantias de um clique do usuário.
  if (!isDebugRuntimeMode()) {
    applyAgentHomeTab();
  }

  if (
    window.wails &&
    typeof window.wails.on === "function" &&
    typeof handleNotificationEvent === "function"
  ) {
    window.wails.on("notification:new", handleNotificationEvent);
  }

  // Convite de chat de suporte: quem abre a janela do chat é o processo de UI.
  // O comando chega no SERVIÇO (sem Wails) e é reemitido por IPC — este handler
  // é o elo que faltava para a janela abrir na hora do convite, sem depender de
  // reiniciar o agent.
  if (window.wails && typeof window.wails.on === "function") {
    window.wails.on("supportchat:invite", function (payload) {
      var data = payload || {};
      var api = window.go && window.go.app && window.go.app.App;
      if (!api || typeof api.SupportChatOpenInviteWindow !== "function") {
        return;
      }
      api
        .SupportChatOpenInviteWindow(
          String(data.sessionId || ""),
          String(data.ticketId || ""),
          String(data.ticketTitle || ""),
          String(data.supportName || ""),
        )
        .catch(function (err) {
          console.error("[supportchat] falha ao abrir a janela do convite:", err);
        });
    });
  }
  if (typeof startUIRuntimeMonitor === "function") {
    startUIRuntimeMonitor("bootstrap");
  }

  // Sinal REAL de prontidão do WebView2 desta janela (principal): o Go usa
  // este sinal para decidir quando é seguro criar a janela do chat de suporte. Criar a
  // janela do chat antes daqui congelava a interface inteira (dois WebView2
  // nascendo na mesma main thread — incidente 20/10 20:37). O bootstrap só
  // roda nesta janela: a janela do chat (chat-window.html) não carrega
  // app-init.js. Idempotente no Go; falha é silenciosa (binding ausente).
  try {
    var readyApi = window.go && window.go.app && window.go.app.App;
    if (readyApi && typeof readyApi.MainWindowContentReady === "function") {
      readyApi.MainWindowContentReady().catch(function () {});
    }
  } catch (_) {
    // binding ainda indisponível: o fallback por carência cobre.
  }
}

// setTabVisibility aplica a visibilidade de uma entrada do menu (e da view
// correspondente) a partir de "deve ficar oculta". A decisão é REVERSÍVEL — e
// não apenas "esconde" — porque o modo debug precisa reexibir abas que o gate
// de feature flags ocultou: quando as runtime flags mudam (setRuntimeFlags), a
// função roda de novo e reaplica o estado correto para o modo atual.
//
// A view NUNCA é reexibida aqui: quem mostra uma view é o setActiveTab (só a
// aba ativa fica visível). Reexibir a view de uma feature desabilitada deixaria
// vários painéis empilhados na tela.
function setTabVisibility(tabBtn, viewEl, shouldHide) {
  if (!tabBtn) return;
  tabBtn.classList.toggle("hidden", !!shouldHide);
  if (shouldHide && viewEl) {
    viewEl.classList.add("hidden");
  }
}

// hideTab só OCULTA (nunca reexibe). Usado nas abas cuja visibilidade base é
// controlada pelo modo de runtime (applyRuntimeTabVisibility): o gate de feature
// flag não pode reexibir em modo normal uma aba que o modo escondeu.
function hideTab(tabBtn, viewEl) {
  if (!tabBtn) return;
  tabBtn.classList.add("hidden");
  if (viewEl) viewEl.classList.add("hidden");
}

// applyAgentFeatureVisibility aplica o gate de feature flags da configuração
// efetiva do agent sobre as entradas do menu.
//
// MODO DEBUG: abrir o agent em modo debug precisa mostrar TODAS as entradas
// disponíveis do menu — inclusive P2P, Zero-Touch e as abas que o servidor
// desabilitou — porque é nelas que se diagnostica a integração. Por isso o gate
// de feature flag é IGNORADO por completo quando isDebugRuntimeMode() é true
// (antes o P2P sumia do menu mesmo em debug: applyAgentFeatureVisibility rodava
// depois do GetAgentConfiguration e voltava a esconder a aba).
//
// Fora do modo debug o gate continua valendo e é reaplicado a cada mudança de
// runtime flags. Devolve true quando havia configuração para aplicar.
function applyAgentFeatureVisibility() {
  var cfg = window.__discoveryAgentConfig;
  if (!cfg) {
    return false;
  }
  // Em modo debug nenhuma aba é ocultada pelo servidor.
  var debugMode = isDebugRuntimeMode();

  setTabVisibility(
    tabStoreBtn,
    storeViewEl,
    !debugMode && cfg.appStoreEnabled === false,
  );
  setTabVisibility(
    tabChatBtn,
    chatViewEl,
    !debugMode && cfg.chatAIEnabled === false,
  );
  setTabVisibility(
    tabSupportBtn,
    supportViewEl,
    !debugMode && cfg.supportEnabled === false,
  );
  setTabVisibility(
    tabKnowledgeBtn,
    knowledgeViewEl,
    !debugMode && cfg.knowledgeBaseEnabled === false,
  );
  // Kill switch da aba "Atualizações": herdável servidor -> cliente -> site
  // (o servidor SEMPRE envia o valor já resolvido; o default TRUE só vale para
  // payload antigo/incompleto, então ausente = aba visível, sem mudança de
  // comportamento). Mesmo formato reversível das demais features: quando as
  // runtime flags mudam, applyAgentFeatureVisibility roda de novo e reexibe a
  // aba caso o gate deixe de valer.
  setTabVisibility(
    tabUpdatesBtn,
    updatesViewEl,
    !debugMode && cfg.updatesTabEnabled === false,
  );
  setTabVisibility(
    tabFilesBtn,
    filesViewEl,
    !debugMode && cfg.filesTabEnabled === false,
  );

  // P2P exige um caminho de descoberta (Descoberta de Rede na LAN ou Bootstrap
  // P2P via Nuvem). Sem nenhum dos dois os agents não se encontram.
  //
  // P2P e Zero-Touch são abas de diagnóstico: a visibilidade BASE é do modo de
  // runtime (applyRuntimeTabVisibility), que as mostra só em debug. Aqui o flag
  // do servidor só pode OCULTAR (nunca reexibir) — usar setTabVisibility aqui
  // reexibiria o P2P em modo normal quando a feature estivesse habilitada,
  // anulando o gate de modo.
  var p2pDependencyMissing =
    cfg.discoveryEnabled === false && cfg.cloudBootstrapEnabled === false;
  if (!debugMode && (cfg.p2pFilesEnabled === false || p2pDependencyMissing)) {
    hideTab(tabP2PBtn, p2pViewEl);
  }

  // Zero-touch depende de estar habilitado no servidor e da Descoberta de Rede
  // ativa para os agents se encontrarem. Em debug aparece sempre.
  var zeroTouchAllowed =
    cfg.zeroTouchEnabled !== false && cfg.discoveryEnabled !== false;
  if (!debugMode && !zeroTouchAllowed) {
    hideTab(tabZeroTouchConfigBtn, zeroTouchConfigViewEl);
  }

  return true;
}

// ---- Aba inicial do agent (agentHomeTab) ----

// AGENT_HOME_TAB_BUTTONS é a lista de CAPACIDADE do painel: apenas as abas que o
// agent consegue abrir no modo normal, com o respectivo botão da sidebar. A lista
// de valores aceitos é do servidor (AgentHomeTabCatalog, publicada na metadata);
// um id que não esteja aqui cai para Status (resolveAgentHomeTab).
var AGENT_HOME_TAB_BUTTONS = {
  status: tabStatusBtn,
  store: tabStoreBtn,
  updates: tabUpdatesBtn,
  files: tabFilesBtn,
  chat: tabChatBtn,
  support: tabSupportBtn,
  knowledge: tabKnowledgeBtn,
};

// ensureActiveTabVisible devolve o agent para Status quando a aba ativa foi
// escondida (feature flag do servidor ou gate de modo de runtime). Devolve o id
// da aba ativa ao final.
function ensureActiveTabVisible() {
  var active = document.querySelector(".sidebar-link.active");
  if (active && active.classList.contains("hidden")) {
    setActiveTab("status");
    if (typeof loadStatusOverview === "function") {
      loadStatusOverview();
    }
    return "status";
  }
  return activeTab;
}

// resolveAgentHomeTab lê window.__discoveryAgentConfig.agentHomeTab e devolve o
// id da aba inicial quando ele é elegível e o botão correspondente existe e não
// está escondido; caso contrário devolve "status".
function resolveAgentHomeTab() {
  var cfg = window.__discoveryAgentConfig;
  var raw = cfg && typeof cfg.agentHomeTab === "string" ? cfg.agentHomeTab : "";
  var tab = raw.trim().toLowerCase();
  if (!Object.prototype.hasOwnProperty.call(AGENT_HOME_TAB_BUTTONS, tab)) {
    return "status";
  }
  var btn = AGENT_HOME_TAB_BUTTONS[tab];
  if (!btn || btn.classList.contains("hidden")) {
    return "status";
  }
  return tab;
}

// applyAgentHomeTab ativa a aba inicial resolvida reaproveitando os handlers de
// clique existentes (que disparam os loaders). Sem botão disponível, cai para
// status.
function applyAgentHomeTab() {
  var tab = resolveAgentHomeTab();
  // Já é a aba ativa (ex.: status pintado no bootstrap): evita recarregar duas
  // vezes a mesma aba.
  if (tab === activeTab) {
    return tab;
  }
  var btn = AGENT_HOME_TAB_BUTTONS[tab];
  if (btn) {
    btn.click();
    return tab;
  }
  setActiveTab("status");
  if (typeof loadStatusOverview === "function") {
    loadStatusOverview();
  }
  return "status";
}

function applyMaintenanceBannerFromConfig(cfg) {
  if (!cfg || typeof cfg !== "object") {
    applyMaintenanceBanner({ enabled: false });
    return;
  }
  var bannerEnabled = cfg.maintenanceBannerEnabled !== false;
  applyMaintenanceBanner({
    enabled: cfg.maintenanceEnabled === true,
    reason: cfg.maintenanceReason || "",
    untilUtc: cfg.maintenanceUntilUtc || "",
    bannerEnabled: bannerEnabled,
    bannerMessage:
      cfg.maintenanceBannerMessage ||
      "Este computador está em manutenção pela equipe de TI.",
  });
}

function applyMaintenanceBanner(state) {
  var id = "discoveryMaintenanceBanner";
  var existing = document.getElementById(id);
  var show =
    state && state.enabled === true && state.bannerEnabled !== false;
  if (!show) {
    if (existing) existing.remove();
    return;
  }

  var msg =
    (state.bannerMessage && String(state.bannerMessage).trim()) ||
    "Este computador está em manutenção pela equipe de TI.";

  var extra = "";
  if (state.untilUtc) {
    try {
      var d = new Date(state.untilUtc);
      if (!isNaN(d.getTime())) {
        extra = " (até " + d.toLocaleString() + ")";
      }
    } catch (_) {}
  }

  var fullText = msg + extra;
  var host =
    document.getElementById("windowChromeMeta") ||
    document.getElementById("windowChrome");
  if (!host) return;

  if (!existing) {
    existing = document.createElement("span");
    existing.id = id;
    existing.className = "window-meta-maintenance";
    existing.setAttribute("role", "status");
    existing.innerHTML =
      '<svg class="window-meta-maintenance-icon" viewBox="0 -960 960 960" fill="currentColor" aria-hidden="true">' +
      '<path d="M756-120 537-339l84-84 219 219-84 84Zm-552 0-84-84 276-276-68-68-28 28-51-51v82l-28 28-121-121 28-28h82l-50-50 142-142q20-20 43-29t47-9q24 0 47 9t43 29l-92 92 50 50-28 28 68 68 90-90q-4-11-6.5-23t-2.5-24q0-59 40.5-99.5T701-841q15 0 28.5 3t27.5 9l-99 99 72 72 99-99q7 14 9.5 27.5T841-701q0 59-40.5 99.5T701-561q-12 0-24-2t-23-7L204-120Z"/>' +
      '</svg>' +
      '<span class="window-meta-maintenance-text"></span>';
    host.appendChild(existing);
  }

  var textEl = existing.querySelector(".window-meta-maintenance-text");
  if (textEl) {
    textEl.textContent = fullText;
  } else {
    existing.textContent = fullText;
  }
  existing.title = fullText;
}

bootstrapApp();
