"use strict";

const VALID_ACTIONS = new Set(['install', 'uninstall', 'upgrade']);

const state = {
  allPackages: [],
  filtered: [],
  selectedCategory: '',
  categoryNames: [],
  categoryCounts: {},
  packageActions: {},
};

const catalogPageSize = 48;
let catalogPage = 1;

const cardsEl = document.getElementById('cards');
const searchEl = document.getElementById('searchInput');
const infoEl = document.getElementById('catalogInfo');
const pageTitleEl = document.getElementById('pageTitle');
const feedbackEl = document.getElementById('feedback');
const installedOutputEl = document.getElementById('installedOutput');
const reloadBtn = document.getElementById('reloadBtn');
const homeBtn = document.getElementById('homeBtn');
const upgradeAllBtn = document.getElementById('upgradeAllBtn');
const installedBtn = document.getElementById('installedBtn');
const tabStatusBtn = document.getElementById('tabStatus');
const tabStoreBtn = document.getElementById('tabStore');
const tabUpdatesBtn = document.getElementById('tabUpdates');
const tabFilesBtn = document.getElementById('tabFiles');
const tabInventoryBtn = document.getElementById('tabInventory');
const tabLogsBtn = document.getElementById('tabLogs');
const statusViewEl = document.getElementById('statusView');
const storeViewEl = document.getElementById('storeView');
const updatesViewEl = document.getElementById('updatesView');
const filesViewEl = document.getElementById('filesView');
const inventoryViewEl = document.getElementById('inventoryView');
const logsViewEl = document.getElementById('logsView');
const refreshInventoryBtn = document.getElementById('refreshInventoryBtn');
const inventoryInfoEl = document.getElementById('inventoryInfo');
const inventoryProgressEl = document.getElementById('inventoryProgress');
const inventoryInitialLoadingEl = document.getElementById('inventoryInitialLoading');
const inventoryInitialLoadingTextEl = document.getElementById('inventoryInitialLoadingText');
const inventoryContentEl = document.getElementById('inventoryContent');
const osqueryStatusEl = document.getElementById('osqueryStatus');
const exportStatusEl = document.getElementById('exportStatus');
const installOsqueryBtn = document.getElementById('installOsqueryBtn');
const exportInventoryBtn = document.getElementById('exportInventoryBtn');
const exportInventoryPdfBtn = document.getElementById('exportInventoryPdfBtn');
const redactToggleEl = document.getElementById('redactToggle');
const hardwareOutputEl = document.getElementById('hardwareOutput');
const osOutputEl = document.getElementById('osOutput');
const loggedUsersOutputEl = document.getElementById('loggedUsersOutput');
const volumeOutputEl = document.getElementById('volumeOutput');
const physicalDiskOutputEl = document.getElementById('physicalDiskOutput');
const networkOutputEl = document.getElementById('networkOutput');
const printerOutputEl = document.getElementById('printerOutput');
const memoryOutputEl = document.getElementById('memoryOutput');
const monitorOutputEl = document.getElementById('monitorOutput');
const gpuOutputEl = document.getElementById('gpuOutput');
const batteryOutputEl = document.getElementById('batteryOutput');
const bitlockerOutputEl = document.getElementById('bitlockerOutput');
const cpuInfoOutputEl = document.getElementById('cpuInfoOutput');
const startupTableBodyEl = document.getElementById('startupTableBody');
const startupSearchInputEl = document.getElementById('startupSearchInput');
const startupCountEl = document.getElementById('startupCount');
const refreshStartupBtn = document.getElementById('refreshStartupBtn');
const startupPrevBtn = document.getElementById('startupPrevBtn');
const startupNextBtn = document.getElementById('startupNextBtn');
const startupPageInfoEl = document.getElementById('startupPageInfo');
const autoexecOutputEl = document.getElementById('autoexecOutput');
const softwareSearchInputEl = document.getElementById('softwareSearchInput');
const softwareTableBodyEl = document.getElementById('softwareTableBody');
const softwareCountEl = document.getElementById('softwareCount');
const chatViewEl = document.getElementById('chatView');
const tabChatBtn = document.getElementById('tabChat');
const supportViewEl = document.getElementById('supportView');
const tabSupportBtn = document.getElementById('tabSupport');
const knowledgeViewEl = document.getElementById('knowledgeView');
const tabKnowledgeBtn = document.getElementById('tabKnowledge');
const supportChatViewEl = document.getElementById('supportChatView');
const tabSupportChatBtn = document.getElementById('tabSupportChat');
const automationViewEl = document.getElementById('automationView');
const tabAutomationBtn = document.getElementById('tabAutomation');
const supportFormEl = document.getElementById('supportForm');
const supportTicketsListEl = document.getElementById('supportTicketsList');
// Support - extended refs
const supportStatusBarEl = document.getElementById('supportStatusBar');
const refreshTicketsBtnEl = document.getElementById('refreshTicketsBtn');
const newTicketBtnEl = document.getElementById('newTicketBtn');
const backToListBtnEl = document.getElementById('backToListBtn');
const backFromNewBtnEl = document.getElementById('backFromNewBtn');
const supportListViewEl = document.getElementById('supportListView');
const supportDetailViewEl = document.getElementById('supportDetailView');
const supportNewTicketViewEl = document.getElementById('supportNewTicketView');
const supportTicketDetailEl = document.getElementById('supportTicketDetail');
const ticketDetailIdEl = document.getElementById('ticketDetailId');
const ticketDetailStatusEl = document.getElementById('ticketDetailStatus');
const ticketDetailPriorityEl = document.getElementById('ticketDetailPriority');
const ticketDetailTitleEl = document.getElementById('ticketDetailTitle');
const ticketDetailMetaEl = document.getElementById('ticketDetailMeta');
const ticketDetailDescEl = document.getElementById('ticketDetailDesc');
const ticketCustomFieldsEl = document.getElementById('ticketCustomFields');
const ticketClosePanelEl = document.getElementById('ticketClosePanel');
const closeTicketStarsEl = document.getElementById('closeTicketStars');
const clearRatingBtnEl = document.getElementById('clearRatingBtn');
const closeTicketWorkflowStateSelectEl = document.getElementById('closeTicketWorkflowStateSelect');
const closeTicketCommentEl = document.getElementById('closeTicketComment');
const closeTicketBtnEl = document.getElementById('closeTicketBtn');
const openCloseTicketBtnEl = document.getElementById('openCloseTicketBtn');
const closeTicketModalEl = document.getElementById('closeTicketModal');
const closeTicketModalCancelBtnEl = document.getElementById('closeTicketModalCancelBtn');
const closeTicketModalCancelBottomBtnEl = document.getElementById('closeTicketModalCancelBottomBtn');
// Anexos do chamado: botao no topo do detalhe + modal (repositorio + conversa).
const ticketAttachmentsBtnEl = document.getElementById('ticketAttachmentsBtn');
const ticketAttachmentsCountEl = document.getElementById('ticketAttachmentsCount');
const ticketAttachmentsModalEl = document.getElementById('ticketAttachmentsModal');
const ticketAttachmentsModalCloseBtnEl = document.getElementById('ticketAttachmentsModalCloseBtn');
const ticketAttachmentsModalListEl = document.getElementById('ticketAttachmentsModalList');
const commentsListEl = document.getElementById('commentsList');
const commentInputEl = document.getElementById('commentInput');
const submitCommentBtnEl = document.getElementById('submitCommentBtn');
const commentAttachBtnEl = document.getElementById('commentAttachBtn');
const commentScreenshotBtnEl = document.getElementById('commentScreenshotBtn');
const commentFileInputEl = document.getElementById('commentFileInput');
const commentAttachmentsEl = document.getElementById('commentAttachments');
const newTicketAttachBtnEl = document.getElementById('newTicketAttachBtn');
const newTicketScreenshotBtnEl = document.getElementById('newTicketScreenshotBtn');
const newTicketFileInputEl = document.getElementById('newTicketFileInput');
const newTicketAttachmentsEl = document.getElementById('newTicketAttachments');
const ticketFormStatusEl = document.getElementById('ticketFormStatus');
// Suporte: busca/filtros, reabertura e avaliacao pos-fechamento
const ticketSearchInputEl = document.getElementById('ticketSearchInput');
const ticketStatusFilterEl = document.getElementById('ticketStatusFilter');
const ticketPriorityFilterEl = document.getElementById('ticketPriorityFilter');
const clearTicketFiltersBtnEl = document.getElementById('clearTicketFiltersBtn');
const ticketsResultCountEl = document.getElementById('ticketsResultCount');
const toggleTicketFiltersBtnEl = document.getElementById('toggleTicketFiltersBtn');
const ticketFiltersPanelEl = document.getElementById('ticketFiltersPanel');
const ticketTemplateSelectEl = document.getElementById('ticketTemplate');
const ticketTemplateExtraEl = document.getElementById('ticketTemplateExtra');
const ticketDepartmentFieldsEl = document.getElementById('ticketDepartmentFields');
const ticketClosedNoticeEl = document.getElementById('ticketClosedNotice');
const ticketClosedNoticeTextEl = document.getElementById('ticketClosedNoticeText');
const reopenTicketBtnEl = document.getElementById('reopenTicketBtn');
const commentComposeEl = document.getElementById('commentCompose');
const ticketRatingPanelEl = document.getElementById('ticketRatingPanel');
const ratingStarsEl = document.getElementById('ratingStars');
const ratingFeedbackEl = document.getElementById('ratingFeedback');
const submitRatingBtnEl = document.getElementById('submitRatingBtn');
const clearRatingPanelBtnEl = document.getElementById('clearRatingPanelBtn');
const ticketRatingSummaryEl = document.getElementById('ticketRatingSummary');
const ticketRatingSummaryBodyEl = document.getElementById('ticketRatingSummaryBody');
const kbSearchInputEl = document.getElementById('kbSearchInput');
const kbRefreshBtn = document.getElementById('kbRefreshBtn');
const kbStatusBarEl = document.getElementById('kbStatusBar');
const kbListViewEl = document.getElementById('kbListView');
const kbDetailViewEl = document.getElementById('kbDetailView');
const kbBackBtn = document.getElementById('kbBackBtn');
const kbArticlesListEl = document.getElementById('kbArticlesList');
const kbArticleDetailEl = document.getElementById('kbArticleDetail');
const kbDetailTitleEl = document.getElementById('kbDetailTitle');
const kbDetailMetaEl = document.getElementById('kbDetailMeta');
const kbDetailContentEl = document.getElementById('kbDetailContent');
const kbPagesNavEl = document.getElementById('kbPagesNav');
const chatMessagesEl = document.getElementById('chatMessages');
const chatInputEl = document.getElementById('chatInput');
const chatSendBtn = document.getElementById('chatSendBtn');
const chatStopBtn = document.getElementById('chatStopBtn');
const chatConfigBtn = document.getElementById('chatConfigBtn');
const chatToolsBtn = document.getElementById('chatToolsBtn');
const chatLogsBtn = document.getElementById('chatLogsBtn');
const chatClearBtn = document.getElementById('chatClearBtn');
const chatMemoriesBtn = document.getElementById('chatMemoriesBtn');
const chatMemoriesModal = document.getElementById('chatMemoriesModal');
const chatMemoriesList = document.getElementById('chatMemoriesList');
const chatMemoriesRefreshBtn = document.getElementById('chatMemoriesRefreshBtn');
const chatMemoriesCloseBtn = document.getElementById('chatMemoriesCloseBtn');
const chatConfigPanel = document.getElementById('chatConfigPanel');
const chatToolsPanel = document.getElementById('chatToolsPanel');
const chatToolsList = document.getElementById('chatToolsList');
const chatTestConfigBtn = document.getElementById('chatTestConfigBtn');
const chatSaveConfigBtn = document.getElementById('chatSaveConfigBtn');
const chatEndpointEl = document.getElementById('chatEndpoint');
const chatApiKeyEl = document.getElementById('chatApiKey');
const chatModelEl = document.getElementById('chatModel');
const chatMaxTokensEl = document.getElementById('chatMaxTokens');
const chatSystemPromptEl = document.getElementById('chatSystemPrompt');
const chatNotifyPreviewEl = document.getElementById('chatNotifyPreview');
const chatLogsModal = document.getElementById('chatLogsModal');
const chatLogsOutput = document.getElementById('chatLogsOutput');
const chatLogsCloseBtn = document.getElementById('chatLogsCloseBtn');
const chatLogsRefreshBtn = document.getElementById('chatLogsRefreshBtn');
const softwarePrevBtn = document.getElementById('softwarePrevBtn');
const softwareNextBtn = document.getElementById('softwareNextBtn');
const softwarePageInfoEl = document.getElementById('softwarePageInfo');
const refreshSoftwareBtn = document.getElementById('refreshSoftwareBtn');
const connectionsTabListening = document.getElementById('connectionsTabListening');
const connectionsTabOpen = document.getElementById('connectionsTabOpen');
const refreshConnectionsBtn = document.getElementById('refreshConnectionsBtn');
const refreshListeningPortsBtn = document.getElementById('refreshListeningPortsBtn');
const connectionsRefreshStatusEl = document.getElementById('connectionsRefreshStatus');
const connectionsSearchInputEl = document.getElementById('connectionsSearchInput');
const connectionsPrevBtn = document.getElementById('connectionsPrevBtn');
const connectionsNextBtn = document.getElementById('connectionsNextBtn');
const connectionsPageInfoEl = document.getElementById('connectionsPageInfo');
const connectionsCountEl = document.getElementById('connectionsCount');
const listeningPortsTableBodyEl = document.getElementById('listeningPortsTableBody');
const openSocketsTableBodyEl = document.getElementById('openSocketsTableBody');
const listeningPortsTableEl = document.getElementById('listeningPortsTable');
const openSocketsTableEl = document.getElementById('openSocketsTable');
const catalogPrevBtn = document.getElementById('catalogPrevBtn');
const catalogNextBtn = document.getElementById('catalogNextBtn');
const catalogPageInfoEl = document.getElementById('catalogPageInfo');
const catalogPaginationEl = document.getElementById('catalogPagination');
const sidebarEl = document.getElementById('sidebar');
const sidebarToggleBtn = document.getElementById('sidebarToggle');
const categorySearchEl = document.getElementById('categorySearch');
const categoryListEl = document.getElementById('categoryList');
const toastContainerEl = document.getElementById('toastContainer');
const themeToggleBtn = document.getElementById('themeToggle');
const checkUpdatesBtn = document.getElementById('checkUpdatesBtn');
const upgradeSelectedBtn = document.getElementById('upgradeSelectedBtn');
const updatesTableBodyEl = document.getElementById('updatesTableBody');
const updatesInfoEl = document.getElementById('updatesInfo');
const updatesProgressEl = document.getElementById('updatesProgress');
const updatesUpgradeStatusEl = document.getElementById('updatesUpgradeStatus');
const updateSelectAllEl = document.getElementById('updateSelectAll');
const logsOutputEl = document.getElementById('logsOutput');
const logsOriginFilterEl = document.getElementById('logsOriginFilter');
const refreshLogsBtn = document.getElementById('refreshLogsBtn');
const clearLogsBtn = document.getElementById('clearLogsBtn');
const copyLogsBtn = document.getElementById('copyLogsBtn');
const exportLogsBtn = document.getElementById('exportLogsBtn');
const logsLineCountEl = document.getElementById('logsLineCount');
const logsSearchInputEl = document.getElementById('logsSearchInput');
const tabDebugBtn = document.getElementById('tabDebug');
// Aba dedicada de Sensores: só-de-debug, como P2P/Zero-Touch. Fica ao lado de
// tabDebug porque nasceu do painel que hoje vive dentro daquela aba.
const tabSensorsBtn = document.getElementById('tabSensors');
const tabPSADTBtn = document.getElementById('tabPSADT');
const tabP2PBtn = document.getElementById('tabP2P');
const tabZeroTouchConfigBtn = document.getElementById('tabZeroTouchConfig');
const debugViewEl = document.getElementById('debugView');
const sensorViewEl = document.getElementById('sensorView');
const psadtViewEl = document.getElementById('psadtView');
const p2pViewEl = document.getElementById('p2pView');
const zeroTouchConfigViewEl = document.getElementById('zeroTouchConfigView');
const apiSchemeEl = document.getElementById('apiScheme');
const apiServerEl = document.getElementById('apiServer');
const natsServerEl = document.getElementById('natsServer');
const debugAuthTokenEl = document.getElementById('debugAuthToken');
const debugAgentIDEl = document.getElementById('debugAgentID');
const automationP2PWingetInstallEnabledEl = document.getElementById('automationP2PWingetInstallEnabled');
const natsWsServerEl = document.getElementById('natsWsServer');
const natsServerHostEl = document.getElementById('natsServerHost');
const natsUseWssExternalEl = document.getElementById('natsUseWssExternal');
const allowInsecureTlsEl = document.getElementById('allowInsecureTls');
const enforceTlsHashValidationEl = document.getElementById('enforceTlsHashValidation');
const handshakeEnabledEl = document.getElementById('handshakeEnabled');
const apiTlsCertHashEl = document.getElementById('apiTlsCertHash');
const natsTlsCertHashEl = document.getElementById('natsTlsCertHash');
const debugSaveBtn = document.getElementById('debugSaveBtn');
const debugTestBtn = document.getElementById('debugTestBtn');
const debugStatusEl = document.getElementById('debugStatus');
const debugResponseWrapEl = document.getElementById('debugResponseWrap');
const debugResponseLabelEl = document.getElementById('debugResponseLabel');
const debugResponseEl = document.getElementById('debugResponse');
// -------- Sensores (monitoramento) — seção da view de Debug --------
const sensorDebugRefreshBtn = document.getElementById('sensorDebugRefreshBtn');
const sensorDebugRunAllBtn = document.getElementById('sensorDebugRunAllBtn');
const sensorDebugResyncBtn = document.getElementById('sensorDebugResyncBtn');
const sensorDebugAutoEl = document.getElementById('sensorDebugAutoEl');
const sensorDebugStatus = document.getElementById('sensorDebugStatus');
const sensorDebugEngine = document.getElementById('sensorDebugEngine');
const sensorDebugTableWrap = document.getElementById('sensorDebugTableWrap');
const sensorDebugTable = document.getElementById('sensorDebugTable');
const sensorDebugTableBody = document.getElementById('sensorDebugTableBody');
const sensorDebugEmpty = document.getElementById('sensorDebugEmpty');
const sensorDebugHistoryWrap = document.getElementById('sensorDebugHistoryWrap');
const agentStatusDotEl = document.getElementById('agentStatusDot');
const agentStatusLabelEl = document.getElementById('agentStatusLabel');
const agentStatusDetailEl = document.getElementById('agentStatusDetail');
const agentStatusRefreshBtn = document.getElementById('agentStatusRefreshBtn');
const automationRefreshBtn = document.getElementById('automationRefreshBtn');
const automationIncludeScriptContentEl = document.getElementById('automationIncludeScriptContent');
const automationStatusEl = document.getElementById('automationStatus');
const automationSummaryEl = document.getElementById('automationSummary');
const automationNotesEl = document.getElementById('automationNotes');
const automationTasksEl = document.getElementById('automationTasks');
const automationTaskCountEl = document.getElementById('automationTaskCount');
const automationPendingCallbacksEl = document.getElementById('automationPendingCallbacks');
const automationExecutionsEl = document.getElementById('automationExecutions');
const automationExecutionCountEl = document.getElementById('automationExecutionCount');
const debugBindAllInterfacesEl = document.getElementById('debugBindAllInterfaces');
const debugBindStatusEl = document.getElementById('debugBindStatus');
const debugBindAllInterfacesHintEl = document.getElementById('debugBindAllInterfacesHint');
const hardwareTpmEkEl = document.getElementById('hardwareTpmEk');
const hardwareTpmEkStatusEl = document.getElementById('hardwareTpmEkStatus');
const hardwareSmbiosUuidEl = document.getElementById('hardwareSmbiosUuid');
const hardwareSmbiosUuidStatusEl = document.getElementById('hardwareSmbiosUuidStatus');
const hardwareRefreshBtn = document.getElementById('hardwareRefreshBtn');

let agentStatusPollId = null;

const DEFAULT_NOTIFICATION_THEME = {
  surface: 'var(--surface)',
  text: 'var(--text)',
  accent: 'var(--accent)',
  success: 'var(--success)',
  warning: 'var(--warning-strong)',
  danger: 'var(--danger)',
};

const notificationUXState = {
  refs: null,
  modalTimerId: null,
  modalDeadlineAt: 0,
  rebootTimerId: null,
  rebootDeadlineAt: 0,
  activeProgressGroup: '',
  progressByGroup: {},
  // Grupos de progresso dispensados manualmente (botão fechar do cartão).
  // Enquanto o grupo estiver aqui, o cartão NÃO é reexibido — evita o cartão
  // "fantasma" que voltava a cada evento install_* após o usuário fechar.
  dismissedProgressGroups: {},
};

// Intervalo do polling de reavaliação do estado de provisionamento. A
// constante NÃO existia (usada sem declaração) — o setInterval lançava
// ReferenceError silenciado pelos .catch() e o polling NUNCA iniciava: a
// overlay de "aguardando provisionamento/aprovação" só saía com clique em
// "Verificar novamente" ou reinício do app, mesmo depois de o agente receber
// a configuração/aprovação do servidor.
const PROVISIONING_CHECK_INTERVAL_MS = 10000;

const provisioningOverlayState = {
  refs: null,
  pollId: null,
  // true quando a overlay estava VISÍVEL na sincronização anterior — usado
  // para detectar a transição bloqueado→normal e avisar o usuário com um
  // toast ("configuração recebida") em vez de a tela sumir em silêncio.
  wasVisible: false,
  // listeners de evento/visibilidade registrados uma única vez
  listenersBound: false,
};

let inventorySoftware = [];
let inventorySoftwareFiltered = [];
let softwareSortKey = 'name';
let softwareSortDirection = 'asc';
let softwarePage = 1;
const softwarePageSize = 30;
let inventoryStartupItems = [];
let inventoryStartupItemsFiltered = [];
let startupSortKey = 'name';
let startupSortDirection = 'asc';
let startupPage = 1;
const startupPageSize = 25;
let connectionsData = { listening: [], open: [] };
let connectionsFiltered = [];
let connectionsType = 'listening';
let connectionsSortKey = 'processName';
let connectionsSortDirection = 'asc';
let connectionsPage = 1;
const connectionsPageSize = 50;
let connectionsRefreshInFlight = false;
let inventoryLoadedOnce = false;
let pendingUpdates = [];
let logsAutoRefreshId = null;
let logsLastLines = [];
let knowledgeArticles = [];
let selectedKnowledgeArticleID = '';
let activeTab = 'status';
let runtimeFlags = {
  debugMode: false,
};

function isAppWindowVisible() {
  return typeof document === 'undefined' || !document.hidden;
}

function setUISuspended(suspended) {
  window.__discoveryUISuspended = !!suspended;
  document.dispatchEvent(new CustomEvent(suspended ? 'ui:suspend' : 'ui:resume'));
}

function isDebugRuntimeMode() {
  return !!runtimeFlags.debugMode;
}

function isRuntimeTabAllowed(tab) {
  if (isDebugRuntimeMode()) {
    return true;
  }
  // In normal mode we hide tabs/views that are only relevant for debugging.
  return tab !== 'logs' && tab !== 'debug' && tab !== 'sensors' && tab !== 'psadt' && tab !== 'automation' && tab !== 'p2p' && tab !== 'inventory' && tab !== 'zeroTouchConfig';
}

function applyRuntimeTabVisibility() {
  var hiddenInNormal = !isDebugRuntimeMode();

  if (tabInventoryBtn) tabInventoryBtn.classList.toggle('hidden', hiddenInNormal);
  if (tabLogsBtn) tabLogsBtn.classList.toggle('hidden', hiddenInNormal);
  if (tabDebugBtn) tabDebugBtn.classList.toggle('hidden', hiddenInNormal);
  // Aba de sensores: mesmo gate dos demais itens só-de-debug.
  if (tabSensorsBtn) tabSensorsBtn.classList.toggle('hidden', hiddenInNormal);
  if (tabPSADTBtn) tabPSADTBtn.classList.toggle('hidden', hiddenInNormal);
  if (tabAutomationBtn) tabAutomationBtn.classList.toggle('hidden', hiddenInNormal);
  if (chatMemoriesBtn) chatMemoriesBtn.classList.toggle('hidden', hiddenInNormal);
  // Botão "Ver Ferramentas" do chat: diagnóstico, apenas em modo debug.
  if (chatToolsBtn) chatToolsBtn.classList.toggle('hidden', hiddenInNormal);
  const openP2PDebugStatusBtnEl = document.getElementById('openP2PDebugStatusBtn');
  if (openP2PDebugStatusBtnEl) openP2PDebugStatusBtnEl.classList.toggle('hidden', hiddenInNormal);
  if (tabP2PBtn) tabP2PBtn.classList.toggle('hidden', hiddenInNormal);
  if (tabZeroTouchConfigBtn) tabZeroTouchConfigBtn.classList.toggle('hidden', hiddenInNormal);

  if (hiddenInNormal) {
    if (inventoryViewEl) inventoryViewEl.classList.add('hidden');
    if (logsViewEl) logsViewEl.classList.add('hidden');
    if (debugViewEl) debugViewEl.classList.add('hidden');
    if (sensorViewEl) sensorViewEl.classList.add('hidden');
    if (psadtViewEl) psadtViewEl.classList.add('hidden');
    if (automationViewEl) automationViewEl.classList.add('hidden');
    if (p2pViewEl) p2pViewEl.classList.add('hidden');
    if (zeroTouchConfigViewEl) zeroTouchConfigViewEl.classList.add('hidden');
  }

  if (!isRuntimeTabAllowed(activeTab)) {
    setActiveTab('store');
  }

  // Reaplica o gate por feature flags do agent. Ele é a última palavra no modo
  // normal (reexibe/esconde conforme a configuração efetiva) e é IGNORADO no
  // modo debug: abrir o agent em debug mostra todas as entradas do menu, mesmo
  // as features que o servidor desabilitou (P2P, Zero-Touch, Loja, Chat, ...).
  if (typeof applyAgentFeatureVisibility === 'function') {
    applyAgentFeatureVisibility();
  }

  // Se a aba ativa foi bloqueada por feature flag do servidor, volta para Status.
  if (typeof ensureActiveTabVisible === 'function') {
    ensureActiveTabVisible();
  }
}

function setRuntimeFlags(flags) {
  runtimeFlags = {
    debugMode: !!(flags && flags.debugMode),
  };
  applyRuntimeTabVisibility();
}

function appApi() {
  if (!window.go || !window.go.app || !window.go.app.App) {
    throw new Error('API do Wails indisponível. Rode pelo wails dev/build.');
  }
  return window.go.app.App;
}

function showFeedback(message, isError) {
  if (feedbackEl) {
    feedbackEl.textContent = message;
    var rootStyles = getComputedStyle(document.documentElement);
    feedbackEl.style.color = isError ? rootStyles.getPropertyValue('--danger').trim() : rootStyles.getPropertyValue('--muted').trim();
  }
  showToast(message, isError ? 'error' : 'info');
}

var MAX_VISIBLE_TOASTS = 5;

function removeToastNode(toast) {
  if (!toast || !toast.parentNode) return;
  toast.classList.add('removing');
  toast.addEventListener('animationend', function () { toast.remove(); }, { once: true });
  setTimeout(function () { if (toast.parentNode) toast.remove(); }, 400);
}

function showToast(message, type) {
  if (!toastContainerEl) return;
  var kind = type || 'info';
  // Limitar toasts simultâneos: remover o mais antigo se exceder o limite
  var existingToasts = toastContainerEl.querySelectorAll('.toast:not(.removing)');
  if (existingToasts.length >= MAX_VISIBLE_TOASTS) {
    removeToastNode(existingToasts[0]);
  }
  var toast = document.createElement('div');
  toast.className = 'toast ' + kind;
  toast.setAttribute('role', (kind === 'error' || kind === 'warning') ? 'alert' : 'status');
  toast.textContent = message;
  toastContainerEl.appendChild(toast);
  setTimeout(function () { removeToastNode(toast); }, 3500);
}

function showConfirmModal(opts) {
  var o = opts || {};
  return new Promise(function (resolve) {
    var overlay = document.createElement('div');
    overlay.className = 'modal-overlay';
    overlay.setAttribute('role', 'dialog');
    overlay.setAttribute('aria-modal', 'true');
    overlay.style.cssText = 'position:fixed;inset:0;z-index:9600;background:rgba(0,0,0,0.45);display:flex;align-items:center;justify-content:center;padding:16px;';

    var card = document.createElement('div');
    card.className = 'card';
    card.style.cssText = 'max-width:420px;width:100%;padding:20px;display:flex;flex-direction:column;gap:12px;';

    var titleEl = document.createElement('h3');
    titleEl.style.margin = '0';
    titleEl.textContent = o.title || 'Confirmação';

    var msgEl = document.createElement('p');
    msgEl.className = 'meta';
    msgEl.style.margin = '0';
    msgEl.textContent = o.message || '';

    var actions = document.createElement('div');
    actions.style.cssText = 'display:flex;justify-content:flex-end;gap:8px;margin-top:4px;';

    var cancelBtn = document.createElement('button');
    cancelBtn.type = 'button';
    cancelBtn.className = 'btn subtle';
    cancelBtn.textContent = o.cancelLabel || 'Cancelar';

    var okBtn = document.createElement('button');
    okBtn.type = 'button';
    okBtn.className = o.danger ? 'btn danger' : 'btn primary';
    okBtn.textContent = o.confirmLabel || 'Confirmar';

    var prevFocus = document.activeElement;
    function cleanup(result) {
      document.removeEventListener('keydown', onKey, true);
      if (overlay.parentNode) overlay.remove();
      if (prevFocus && typeof prevFocus.focus === 'function') {
        try { prevFocus.focus(); } catch (_) {}
      }
      resolve(result);
    }
    function onKey(e) {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopImmediatePropagation();
        cleanup(false);
      }
    }

    cancelBtn.addEventListener('click', function () { cleanup(false); });
    okBtn.addEventListener('click', function () { cleanup(true); });
    overlay.addEventListener('click', function (e) {
      if (e.target === overlay) cleanup(false);
    });
    document.addEventListener('keydown', onKey, true);

    actions.appendChild(cancelBtn);
    actions.appendChild(okBtn);
    card.appendChild(titleEl);
    card.appendChild(msgEl);
    card.appendChild(actions);
    overlay.appendChild(card);
    document.body.appendChild(overlay);
    cancelBtn.focus();
  });
}

function computeProvisioningState(debugCfg) {
  var cfg = debugCfg || {};
  var scheme = String(cfg.apiScheme || cfg.scheme || '').trim().toLowerCase();
  var server = String(cfg.apiServer || cfg.server || '').trim();
  var authToken = String(cfg.authToken || '').trim();
  var hasToken = Boolean(cfg.hasAuthToken) || authToken !== '';
  var agentId = String(cfg.agentId || '').trim();
  var missing = [];

  if (!scheme || !server) missing.push('URL do servidor');
  if (!agentId) missing.push('Agent ID');
  if (!hasToken) missing.push('Chave/token de comunicacao');

  return {
    isProvisioned: missing.length === 0,
    scheme: scheme,
    server: server,
    agentId: agentId,
    tokenPresent: hasToken,
    missing: missing,
  };
}

function resolveProvisioningOverlayMode(status, onboardingStatus) {
  // Fonte primária: o modo calculado no GO (GetOnboardingStatus) — ele lê o
  // config de produção DIRETO DO DISCO (loadInstallerConfig) e a flag de
  // aprovação zero-touch do processo que roda o core. Em modo companion o
  // GetDebugConfig da UI serve a cópia EM MEMÓRIA carregada no boot, que fica
  // STALE depois de o serviço receber/aplicar a configuração — confiar nele
  // mantinha a overlay presa ("só some ao fechar e abrir"). O fallback antigo
  // (computeProvisioningState) fica apenas para chamadas sem onboardingStatus.
  if (onboardingStatus && typeof onboardingStatus.mode === 'string' && onboardingStatus.mode) {
    var goMode = onboardingStatus.mode.trim().toLowerCase();
    if (goMode === 'awaiting-approval' || goMode === 'awaiting-auto-provisioning' || goMode === 'normal') {
      return goMode;
    }
  }

  if (!status || !status.isProvisioned) {
    return 'awaiting-auto-provisioning';
  }

  var onboardingMode = String(onboardingStatus && onboardingStatus.mode || '').trim().toLowerCase();
  if (onboardingMode === 'awaiting-approval') {
    return 'awaiting-approval';
  }

  return 'normal';
}

function provisioningCopyKeysForMode(mode) {
  if (mode === 'awaiting-approval') {
    return {
      title: 'provisioning.approval.title',
      message: 'provisioning.approval.message',
      footnote: 'provisioning.approval.footnote',
    };
  }

  return {
    title: 'provisioning.title',
    message: 'provisioning.message',
    footnote: 'provisioning.footnote',
  };
}

function ensureProvisioningOverlay() {
  if (provisioningOverlayState.refs) return provisioningOverlayState.refs;

  var overlay = document.createElement('div');
  overlay.id = 'provisioningOverlay';
  overlay.className = 'provisioning-overlay hidden';
  overlay.setAttribute('aria-hidden', 'true');
  overlay.innerHTML = '' +
    '<section class="provisioning-panel" role="status" aria-live="polite" aria-label="Provisionamento do agente">' +
      '<div class="provisioning-badge">Discovery Agent</div>' +
      '<div class="provisioning-hero">' +
        '<div class="provisioning-icon" aria-hidden="true">' +
          '<svg viewBox="0 0 64 64" fill="none" xmlns="http://www.w3.org/2000/svg">' +
            '<circle cx="32" cy="32" r="10" stroke="currentColor" stroke-width="4"/>' +
            '<path d="M32 8V16M32 48V56M8 32H16M48 32H56M15.5 15.5L21.2 21.2M42.8 42.8L48.5 48.5M48.5 15.5L42.8 21.2M21.2 42.8L15.5 48.5" stroke="currentColor" stroke-width="4" stroke-linecap="round"/>' +
          '</svg>' +
        '</div>' +
        '<div class="provisioning-copy">' +
          '<h2 id="provisioningTitle">' + translate('provisioning.title') + '</h2>' +
          '<p id="provisioningMessage">' + translate('provisioning.message') + '</p>' +
        '</div>' +
      '</div>' +
      '<div class="provisioning-footnote" id="provisioningFootnote">' + translate('provisioning.footnote') + '</div>' +
      '<div class="provisioning-actions">' +
        '<button type="button" class="btn primary" id="provisioningRefreshBtn">' + translate('provisioning.refresh') + '</button>' +
      '</div>' +
    '</section>';
  document.body.appendChild(overlay);

  var refs = {
    overlay: overlay,
    title: document.getElementById('provisioningTitle'),
    message: document.getElementById('provisioningMessage'),
    footnote: document.getElementById('provisioningFootnote'),
    refreshBtn: document.getElementById('provisioningRefreshBtn'),
  };

  refs.refreshBtn.addEventListener('click', function () {
    syncProvisioningOverlayFromRuntime();
  });

  bindProvisioningRuntimeListeners();
  provisioningOverlayState.refs = refs;
  return refs;
}

// Liga os gatilhos INSTANTÂNEOS de reavaliação da overlay (uma única vez):
//   - evento 'agent:onboarding' do backend (emissão nova em sync.go): dispara
//     quando a config do servidor chega/aplica ou quando a aprovação zero-touch
//     muda de estado — derruba a overlay NA HORA, sem esperar o próximo tick.
//     No modo companion o evento vem do serviço via IPC (broadcast → UI →
//     wails.on), o mesmo caminho de 'agent:connectivity'.
//   - visibilitychange: o polling pula os ticks com a janela oculta
//     (close-to-tray); ao reabrir, sincroniza imediatamente em vez de esperar
//     até PROVISIONING_CHECK_INTERVAL_MS.
//   - 'service:ipc_state' conectado (companion): o IPC pode ter ficado fora
//     quando o evento de onboarding foi emitido — reavalia ao reconectar.
function bindProvisioningRuntimeListeners() {
  if (provisioningOverlayState.listenersBound) return;
  provisioningOverlayState.listenersBound = true;

  var on = null;
  if (window.wails && typeof window.wails.on === 'function') {
    on = window.wails.on.bind(window.wails);
  } else if (window.runtime && typeof window.runtime.EventsOn === 'function') {
    on = window.runtime.EventsOn.bind(window.runtime);
  }
  if (on) {
    try { on('agent:onboarding', function () { syncProvisioningOverlayFromRuntime(); }); } catch (_) {}
    try { on('service:ipc_state', function (data) {
      if (data && data.connected) syncProvisioningOverlayFromRuntime();
    }); } catch (_) { /* não crítico */ }
  }

  document.addEventListener('visibilitychange', function () {
    if (!document.hidden) syncProvisioningOverlayFromRuntime();
  });
}

function stopProvisioningOverlayPolling() {
  if (!provisioningOverlayState.pollId) return;
  clearInterval(provisioningOverlayState.pollId);
  provisioningOverlayState.pollId = null;
}

function startProvisioningOverlayPolling() {
  if (provisioningOverlayState.pollId) return;
  provisioningOverlayState.pollId = setInterval(function () {
    if (document.hidden) return;
    syncProvisioningOverlayFromRuntime();
  }, PROVISIONING_CHECK_INTERVAL_MS);
}

function syncProvisioningOverlayFromConfig(debugCfg, onboardingStatus) {
  var refs = ensureProvisioningOverlay();
  var status = computeProvisioningState(debugCfg);
  var mode = resolveProvisioningOverlayMode(status, onboardingStatus);
  // Publica para as telas de conteúdo (Loja/Suporte/Base de Conhecimento) o
  // modo QUE ESTA FUNÇÃO VAI EXIBIR — elas mostram a tela de espera em vez do
  // 403 cru do servidor enquanto o agente aguarda liberação
  // (server-authorization.js).
  //
  // Publicar o mode resolvido (e não o onboardingStatus cru) é essencial
  // quando o GetOnboardingStatus FALHA: aí o modo vem do fallback local
  // (computeProvisioningState) e, sem esta publicação, o overlay mostraria a
  // espera enquanto as telas seguiam com o estado antigo — exatamente o
  // caminho de erro que este trabalho elimina.
  if (typeof publishServerAuthorizationMode === 'function') {
    publishServerAuthorizationMode(mode, onboardingStatus);
  }
  var copyKeys = provisioningCopyKeysForMode(mode);
  var suppressOverlay = isDebugRuntimeMode();

  if (mode === 'normal' || suppressOverlay) {
    // Transição bloqueado→normal (config/aprovação chegou enquanto a overlay
    // estava visível): esconde E avisa — sem isso o usuário não sabe se foi
    // liberado ou se a tela simplesmente fechou.
    var wasVisible = !refs.overlay.classList.contains('hidden');
    refs.overlay.classList.add('hidden');
    refs.overlay.setAttribute('aria-hidden', 'true');
    refs.footnote.textContent = translate('provisioning.completed');
    stopProvisioningOverlayPolling();
    if (provisioningOverlayState.wasVisible && !suppressOverlay && mode === 'normal') {
      showToast(translate('provisioning.approved.toast'), 'info');
    }
    provisioningOverlayState.wasVisible = false;
  } else {
    provisioningOverlayState.wasVisible = true;
    refs.title.textContent = translate(copyKeys.title);
    // Modo "aguardando liberação": a mensagem padrão não distingue "sem
    // credenciais" de "credenciais ok, servidor não liberou" — o texto do
    // server-authorization.js explica a diferença (e o que fazer).
    refs.message.textContent = (mode === 'awaiting-approval' && typeof serverAuthWaitingMessage === 'function')
      ? serverAuthWaitingMessage()
      : translate(copyKeys.message);
    refs.overlay.classList.remove('hidden');
    refs.overlay.setAttribute('aria-hidden', 'false');
    refs.footnote.textContent = translate(copyKeys.footnote);
    startProvisioningOverlayPolling();
  }

  status.mode = mode;
  return status;
}

function syncProvisioningOverlayFromRuntime() {
  try {
    return appApi().GetDebugConfig().then(function (cfg) {
      return appApi().GetOnboardingStatus().then(function (onboardingStatus) {
        return syncProvisioningOverlayFromConfig(cfg, onboardingStatus);
      }).catch(function () {
        return syncProvisioningOverlayFromConfig(cfg, null);
      });
    }).catch(function () {
      return null;
    });
  } catch (_) {
    return Promise.resolve(null);
  }
}

function sanitizeThemeColor(input, fallback) {
  var value = String(input || '').trim();
  if (!value) return fallback;
  if (/^#[0-9a-fA-F]{3,8}$/.test(value)) return value;
  if (/^rgb\(/i.test(value) || /^rgba\(/i.test(value) || /^hsl\(/i.test(value) || /^hsla\(/i.test(value)) return value;
  return fallback;
}

function normalizeNotificationModeValue(modeRaw) {
  var value = String(modeRaw || '').toLowerCase();
  if (value === 'silent' || value === 'silencioso') return 'silent';
  if (value === 'require_confirmation' || value === 'confirm') return 'require_confirmation';
  return 'notify_only';
}

function normalizeNotificationSeverityValue(severityRaw) {
  var value = String(severityRaw || '').toLowerCase();
  if (value === 'informativo' || value === 'info' || value === 'baixo' || value === 'low') return 'low';
  if (value === 'alerta' || value === 'warn' || value === 'warning' || value === 'medio' || value === 'médio' || value === 'medium') return 'medium';
  if (value === 'erro' || value === 'error' || value === 'alto' || value === 'high') return 'high';
  if (value === 'critico' || value === 'crítico' || value === 'critical') return 'critical';
  return 'medium';
}

function getDocumentLocale() {
  if (typeof getAppLocale === 'function') {
    return getAppLocale();
  }
  var root = document && document.documentElement;
  var lang = root && root.lang ? String(root.lang).toLowerCase() : 'pt-br';
  return lang || 'pt-br';
}

function buildNotificationMicrocopy(eventType, severity) {
  var locale = getDocumentLocale();
  var isPT = locale.indexOf('pt') === 0;
  var severityLabel = {
    low: isPT ? 'Informacao' : 'Info',
    medium: isPT ? 'Atencao' : 'Attention',
    high: isPT ? 'Erro' : 'Error',
    critical: isPT ? 'Critico' : 'Critical',
  }[severity] || (isPT ? 'Atencao' : 'Attention');

  var eventLabelMap = isPT
    ? {
      install_start: 'Instalação iniciada',
      install_end: 'Instalação concluída',
      install_failed: 'Instalação com falha',
      reboot_required: 'Reinício necessário',
      restart_required: 'Reinício necessário',
    }
    : {
      install_start: 'Installation started',
      install_end: 'Installation completed',
      install_failed: 'Installation failed',
      reboot_required: 'Restart required',
      restart_required: 'Restart required',
    };

  return {
    severityLabel: severityLabel,
    eventLabel: eventLabelMap[eventType] || (isPT ? 'Notificação de instalação' : 'Installation notification'),
    approveLabel: isPT ? 'Aprovar' : 'Approve',
    deferLabel: isPT ? 'Adiar' : 'Defer',
    denyLabel: isPT ? 'Negar' : 'Deny',
    closeLabel: isPT ? 'Fechar' : 'Close',
    detailsLabel: isPT ? 'Ver detalhes' : 'Details',
    restartNowLabel: isPT ? 'Reiniciar agora' : 'Restart now',
    restartLaterLabel: isPT ? 'Reiniciar depois' : 'Restart later',
    rebootHint: isPT ? 'Salve seu trabalho. Reinicie para concluir a instalação.' : 'Save your work. Restart to complete installation.',
  };
}

function resolveNotificationTheme(metadata, severity) {
  var styleOverride = metadata && metadata.styleOverride && typeof metadata.styleOverride === 'object' ? metadata.styleOverride : {};
  var branding = metadata && metadata.branding && typeof metadata.branding === 'object' ? metadata.branding : {};
  var tenantTheme = branding.theme && typeof branding.theme === 'object' ? branding.theme : {};

  var base = {
    surface: sanitizeThemeColor(tenantTheme.surface, DEFAULT_NOTIFICATION_THEME.surface),
    text: sanitizeThemeColor(tenantTheme.text, DEFAULT_NOTIFICATION_THEME.text),
    accent: sanitizeThemeColor(tenantTheme.accent, DEFAULT_NOTIFICATION_THEME.accent),
    success: sanitizeThemeColor(tenantTheme.success, DEFAULT_NOTIFICATION_THEME.success),
    warning: sanitizeThemeColor(tenantTheme.warning, DEFAULT_NOTIFICATION_THEME.warning),
    danger: sanitizeThemeColor(tenantTheme.danger, DEFAULT_NOTIFICATION_THEME.danger),
  };

  if (styleOverride && typeof styleOverride === 'object') {
    base.surface = sanitizeThemeColor(styleOverride.background, base.surface);
    base.text = sanitizeThemeColor(styleOverride.text, base.text);
  }

  if (severity === 'high' || severity === 'critical') {
    base.accent = base.danger;
  } else if (severity === 'medium') {
    base.accent = base.warning;
  } else if (severity === 'low') {
    base.accent = base.success;
  }

  base.companyName = String(branding.companyName || '').trim();
  return base;
}

function ensureNotificationUX() {
  if (notificationUXState.refs) return notificationUXState.refs;

  var hub = document.createElement('div');
  hub.className = 'ntf-hub';
  hub.innerHTML = '' +
    '<div class="ntf-banner-stack" id="ntfBannerStack"></div>' +
    '<div class="ntf-progress-card hidden" id="ntfProgressCard">' +
      '<div class="ntf-progress-head">' +
        '<strong id="ntfProgressTitle">Progresso da instalação</strong>' +
        '<span id="ntfProgressMeta" class="meta"></span>' +
        '<button type="button" class="btn btn-xs" id="ntfProgressClose" title="Dispensar" aria-label="Dispensar progresso da instalação">Fechar</button>' +
      '</div>' +
      '<div class="ntf-progress-bar-wrap"><div id="ntfProgressBar" class="ntf-progress-bar"></div></div>' +
      '<div id="ntfProgressDetail" class="ntf-progress-detail"></div>' +
    '</div>';
  document.body.appendChild(hub);

  var modalOverlay = document.createElement('div');
  modalOverlay.className = 'ntf-modal-overlay hidden';
  modalOverlay.setAttribute('aria-hidden', 'true');
  modalOverlay.id = 'ntfModalOverlay';
  modalOverlay.innerHTML = '' +
    '<div class="ntf-modal-card" role="dialog" aria-modal="true" aria-label="Notificação">' +
      '<div class="ntf-modal-brand" id="ntfModalBrand"></div>' +
      '<h3 id="ntfModalTitle">Notificação</h3>' +
      '<p id="ntfModalMessage"></p>' +
      '<div class="ntf-modal-meta" id="ntfModalMeta"></div>' +
      '<div class="ntf-modal-countdown hidden" id="ntfModalCountdown"></div>' +
      '<div class="ntf-modal-actions" id="ntfModalActions"></div>' +
    '</div>';
  document.body.appendChild(modalOverlay);

  var rebootOverlay = document.createElement('div');
  rebootOverlay.className = 'ntf-modal-overlay hidden';
  rebootOverlay.setAttribute('aria-hidden', 'true');
  rebootOverlay.id = 'ntfRebootOverlay';
  rebootOverlay.innerHTML = '' +
    '<div class="ntf-modal-card ntf-reboot-card" role="dialog" aria-modal="true" aria-label="Reinicio necessario">' +
      '<div class="ntf-reboot-pulse"></div>' +
      '<h3 id="ntfRebootTitle">Reinicio necessario</h3>' +
      '<p id="ntfRebootMessage">Reinicie o computador para concluir a instalacao.</p>' +
      '<div class="ntf-modal-countdown" id="ntfRebootCountdown"></div>' +
      '<div class="ntf-modal-actions">' +
        '<button type="button" class="btn btn-primary" id="ntfRebootNowBtn">Reiniciar agora</button>' +
        '<button type="button" class="btn" id="ntfRebootLaterBtn">Reiniciar depois</button>' +
      '</div>' +
    '</div>';
  document.body.appendChild(rebootOverlay);

  var refs = {
    hub: hub,
    bannerStack: document.getElementById('ntfBannerStack'),
    progressCard: document.getElementById('ntfProgressCard'),
    progressClose: document.getElementById('ntfProgressClose'),
    progressTitle: document.getElementById('ntfProgressTitle'),
    progressMeta: document.getElementById('ntfProgressMeta'),
    progressBar: document.getElementById('ntfProgressBar'),
    progressDetail: document.getElementById('ntfProgressDetail'),
    modalOverlay: modalOverlay,
    modalBrand: document.getElementById('ntfModalBrand'),
    modalTitle: document.getElementById('ntfModalTitle'),
    modalMessage: document.getElementById('ntfModalMessage'),
    modalMeta: document.getElementById('ntfModalMeta'),
    modalActions: document.getElementById('ntfModalActions'),
    modalCountdown: document.getElementById('ntfModalCountdown'),
    rebootOverlay: rebootOverlay,
    rebootTitle: document.getElementById('ntfRebootTitle'),
    rebootMessage: document.getElementById('ntfRebootMessage'),
    rebootCountdown: document.getElementById('ntfRebootCountdown'),
    rebootNowBtn: document.getElementById('ntfRebootNowBtn'),
    rebootLaterBtn: document.getElementById('ntfRebootLaterBtn'),
  };

  refs.modalOverlay.addEventListener('click', function (e) {
    if (e.target === refs.modalOverlay) closeNotificationModal();
  });

  refs.progressClose.addEventListener('click', function () {
    var groupId = notificationUXState.activeProgressGroup;
    if (groupId) notificationUXState.dismissedProgressGroups[groupId] = true;
    refs.progressCard.classList.add('hidden');
  });

  refs.rebootLaterBtn.addEventListener('click', function () {
    closeRebootModal();
  });

  refs.rebootNowBtn.addEventListener('click', function () {
    showToast('Reinicio solicitado. Execute o restart conforme policy do endpoint.', 'warning');
    closeRebootModal();
  });

  notificationUXState.refs = refs;
  return refs;
}

function setThemeVars(targetEl, theme) {
  if (!targetEl || !theme) return;
  targetEl.style.setProperty('--ntf-surface', theme.surface);
  targetEl.style.setProperty('--ntf-text', theme.text);
  targetEl.style.setProperty('--ntf-accent', theme.accent);
}

function closeNotificationModal() {
  var refs = ensureNotificationUX();
  refs.modalOverlay.classList.add('hidden');
  refs.modalOverlay.setAttribute('aria-hidden', 'true');
  if (notificationUXState.modalTimerId) {
    clearInterval(notificationUXState.modalTimerId);
    notificationUXState.modalTimerId = null;
  }
  notificationUXState.modalDeadlineAt = 0;
}

function openNotificationModal(options) {
  var refs = ensureNotificationUX();
  var opt = options || {};
  var theme = opt.theme || DEFAULT_NOTIFICATION_THEME;

  refs.modalTitle.textContent = String(opt.title || 'Notificacao');
  refs.modalMessage.textContent = String(opt.message || '');
  refs.modalMeta.textContent = String(opt.metaText || '');
  refs.modalBrand.textContent = String(opt.brandText || '');
  refs.modalActions.innerHTML = '';
  setThemeVars(refs.modalOverlay, theme);

  var actions = Array.isArray(opt.actions) ? opt.actions : [];
  for (var i = 0; i < actions.length; i += 1) {
    (function (action, idx) {
      var btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'btn' + (idx === 0 ? ' btn-primary' : '');
      btn.textContent = String(action.label || 'OK');
      btn.addEventListener('click', function () {
        if (typeof action.onClick === 'function') action.onClick();
      });
      refs.modalActions.appendChild(btn);
    })(actions[i], i);
  }

  if (opt.timeoutSeconds > 0) {
    refs.modalCountdown.classList.remove('hidden');
    notificationUXState.modalDeadlineAt = Date.now() + (opt.timeoutSeconds * 1000);
    refs.modalCountdown.textContent = 'Expira em ' + String(opt.timeoutSeconds) + 's';
    if (notificationUXState.modalTimerId) {
      clearInterval(notificationUXState.modalTimerId);
      notificationUXState.modalTimerId = null;
    }
    notificationUXState.modalTimerId = setInterval(function () {
      var remaining = Math.max(0, Math.floor((notificationUXState.modalDeadlineAt - Date.now()) / 1000));
      refs.modalCountdown.textContent = 'Expira em ' + String(remaining) + 's';
      if (remaining <= 0) {
        clearInterval(notificationUXState.modalTimerId);
        notificationUXState.modalTimerId = null;
        closeNotificationModal();
      }
    }, 1000);
  } else {
    refs.modalCountdown.classList.add('hidden');
    refs.modalCountdown.textContent = '';
  }

  refs.modalOverlay.classList.remove('hidden');
  refs.modalOverlay.setAttribute('aria-hidden', 'false');
}

function closeRebootModal() {
  var refs = ensureNotificationUX();
  refs.rebootOverlay.classList.add('hidden');
  refs.rebootOverlay.setAttribute('aria-hidden', 'true');
  if (notificationUXState.rebootTimerId) {
    clearInterval(notificationUXState.rebootTimerId);
    notificationUXState.rebootTimerId = null;
  }
  notificationUXState.rebootDeadlineAt = 0;
}

function openRebootModal(options) {
  var refs = ensureNotificationUX();
  var opt = options || {};
  var countdownSeconds = Math.max(0, Number(opt.countdownSeconds || 0));

  refs.rebootTitle.textContent = String(opt.title || 'Reinicio necessario');
  refs.rebootMessage.textContent = String(opt.message || 'Reinicie o computador para concluir a instalacao.');
  setThemeVars(refs.rebootOverlay, opt.theme || DEFAULT_NOTIFICATION_THEME);

  if (countdownSeconds > 0) {
    notificationUXState.rebootDeadlineAt = Date.now() + (countdownSeconds * 1000);
    refs.rebootCountdown.textContent = 'Reinicio recomendado em ' + String(countdownSeconds) + 's';
    if (notificationUXState.rebootTimerId) {
      clearInterval(notificationUXState.rebootTimerId);
      notificationUXState.rebootTimerId = null;
    }
    notificationUXState.rebootTimerId = setInterval(function () {
      var remaining = Math.max(0, Math.floor((notificationUXState.rebootDeadlineAt - Date.now()) / 1000));
      refs.rebootCountdown.textContent = 'Reinicio recomendado em ' + String(remaining) + 's';
      if (remaining <= 0) {
        clearInterval(notificationUXState.rebootTimerId);
        notificationUXState.rebootTimerId = null;
      }
    }, 1000);
  } else {
    refs.rebootCountdown.textContent = '';
  }

  refs.rebootOverlay.classList.remove('hidden');
  refs.rebootOverlay.setAttribute('aria-hidden', 'false');
}

function showNotificationBanner(notification, microcopy, theme) {
  var refs = ensureNotificationUX();
  if (!refs.bannerStack) return;

  var banner = document.createElement('div');
  banner.className = 'ntf-banner';
  setThemeVars(banner, theme);

  var title = document.createElement('strong');
  title.textContent = String(notification.title || microcopy.eventLabel || 'Notificacao');
  banner.appendChild(title);

  var text = document.createElement('span');
  text.className = 'meta';
  text.textContent = String(notification.message || '');
  banner.appendChild(text);

  var closeBtn = document.createElement('button');
  closeBtn.type = 'button';
  closeBtn.className = 'btn btn-xs';
  closeBtn.textContent = microcopy.closeLabel;
  closeBtn.addEventListener('click', function () {
    banner.remove();
  });
  banner.appendChild(closeBtn);

  refs.bannerStack.prepend(banner);
  setTimeout(function () {
    if (banner && banner.parentElement) banner.remove();
  }, 12000);
}

function normalizeNotificationActionType(actionType) {
  var value = String(actionType || '').trim().toLowerCase();
  if (!value) return '';
  if (value === 'approve' || value === 'approved' || value === 'confirm' || value === 'accept') return 'approved';
  if (value === 'defer' || value === 'deferred' || value === 'postpone' || value === 'snooze') return 'deferred';
  if (value === 'deny' || value === 'denied' || value === 'cancel' || value === 'reject') return 'denied';
  if (value === 'open_logs') return 'open_logs';
  if (value === 'open_details') return 'open_details';
  if (value === 'restart_now' || value === 'reboot_now') return 'restart_now';
  return value;
}

function handleNotificationUtilityAction(actionType, notification) {
  if (actionType === 'open_logs') {
    setActiveTab('logs');
    loadLogs();
    return true;
  }
  if (actionType === 'open_details') {
    setActiveTab('automation');
    return true;
  }
  if (actionType === 'restart_now') {
    openRebootModal({
      title: 'Reinicio necessario',
      message: String(notification && notification.message ? notification.message : 'Reinicie o computador para concluir a instalacao.'),
      countdownSeconds: Number(notification && notification.timeoutSeconds ? notification.timeoutSeconds : 0),
      theme: resolveNotificationTheme(notification && notification.metadata ? notification.metadata : {}, 'high'),
    });
    return true;
  }
  return false;
}

function applyProgressFromNotification(notification) {
  var eventType = String(notification.eventType || '').toLowerCase();
  if (eventType.indexOf('install_') !== 0 && eventType !== 'reboot_required' && eventType !== 'restart_required') return;

  var metadata = notification.metadata && typeof notification.metadata === 'object' ? notification.metadata : {};
  var groupId = String(metadata.correlationId || metadata.executionId || 'default').trim();
  if (!groupId) groupId = 'default';

  var group = notificationUXState.progressByGroup[groupId];
  if (!group) {
    // Novo ciclo de instalação (novo correlationId): limpar dispensa anterior
    // para o painel reaparecer, e limpar grupos antigos para não vazar memória.
    delete notificationUXState.dismissedProgressGroups[groupId];
    var groupKeys = Object.keys(notificationUXState.progressByGroup);
    if (groupKeys.length >= 12) {
      groupKeys.sort(function (a, b) {
        return (notificationUXState.progressByGroup[a].updatedAt || 0) - (notificationUXState.progressByGroup[b].updatedAt || 0);
      });
      while (groupKeys.length >= 12) {
        var oldestKey = groupKeys.shift();
        if (oldestKey && oldestKey !== groupId) {
          delete notificationUXState.progressByGroup[oldestKey];
        }
      }
    }
    group = {
      totalTasks: Number(metadata.totalTasks || 0),
      tasks: {},
      title: 'Progresso da instalação',
      updatedAt: Date.now(),
      failed: false,
      phase: 'precheck',
    };
    notificationUXState.progressByGroup[groupId] = group;
  }

  var taskId = String(metadata.taskId || notification.id || ('task-' + Date.now())).trim();
  if (!group.tasks[taskId]) {
    group.tasks[taskId] = {
      id: taskId,
      name: String(metadata.taskName || metadata.packageId || taskId),
      status: 'queued',
    };
  }

  var rawStatus = String(metadata.status || '').toLowerCase();
  var inferredPhase = '';
  if (rawStatus === 'pending' || rawStatus === 'queued' || rawStatus === 'scheduled') inferredPhase = 'precheck';
  if (rawStatus === 'waiting_user' || rawStatus === 'awaiting_confirmation') inferredPhase = 'fechamento_de_apps';
  if (rawStatus === 'running' || rawStatus === 'in_progress') inferredPhase = 'instalacao';
  if (rawStatus === 'completed' || rawStatus === 'done' || rawStatus === 'success') inferredPhase = 'pos_instalacao';
  if (rawStatus === 'failed' || rawStatus === 'error') inferredPhase = 'validacao';

  if (eventType === 'install_start') {
    group.tasks[taskId].status = 'running';
    group.phase = metadata.phase ? String(metadata.phase) : (inferredPhase || 'instalacao');
  } else if (eventType === 'install_end') {
    group.tasks[taskId].status = 'done';
    group.phase = metadata.phase ? String(metadata.phase) : (inferredPhase || 'pos_instalacao');
  } else if (eventType === 'install_failed') {
    group.tasks[taskId].status = 'failed';
    group.failed = true;
    group.phase = metadata.phase ? String(metadata.phase) : (inferredPhase || 'validacao');
  } else if (eventType === 'reboot_required' || eventType === 'restart_required') {
    group.phase = 'reinicio';
  }

  if (Number(metadata.totalTasks || 0) > 0) {
    group.totalTasks = Number(metadata.totalTasks);
  }
  group.updatedAt = Date.now();
  group.title = metadata.batchName ? String(metadata.batchName) : group.title;
  notificationUXState.activeProgressGroup = groupId;

  renderInstallProgressPanel();
}

function renderInstallProgressPanel() {
  var refs = ensureNotificationUX();
  var groupId = notificationUXState.activeProgressGroup;
  if (!groupId || !notificationUXState.progressByGroup[groupId]) {
    refs.progressCard.classList.add('hidden');
    return;
  }

  var group = notificationUXState.progressByGroup[groupId];
  var tasks = Object.keys(group.tasks).map(function (k) { return group.tasks[k]; });
  if (!tasks.length) {
    refs.progressCard.classList.add('hidden');
    return;
  }

  // Grupo dispensado pelo usuário: o cartão fica fechado até chegar um grupo
  // NOVO de instalação (novo correlationId), que reabre o painel.
  if (notificationUXState.dismissedProgressGroups[groupId]) {
    refs.progressCard.classList.add('hidden');
    return;
  }

  var doneCount = tasks.filter(function (t) { return t.status === 'done'; }).length;
  var failCount = tasks.filter(function (t) { return t.status === 'failed'; }).length;
  var runningCount = tasks.filter(function (t) { return t.status === 'running'; }).length;
  var totalCount = group.totalTasks > 0 ? group.totalTasks : tasks.length;
  var settledCount = doneCount + failCount;
  var percentage = Math.round((Math.min(settledCount, totalCount) / Math.max(totalCount, 1)) * 100);

  refs.progressTitle.textContent = String(group.title || 'Progresso da instalacao');
  refs.progressMeta.textContent = settledCount + '/' + totalCount + ' apps';
  refs.progressBar.style.width = String(Math.max(6, percentage)) + '%';
  refs.progressDetail.textContent = 'Fase: ' + String(group.phase || 'instalacao') + ' | Em andamento: ' + String(runningCount) + ' | Falhas: ' + String(failCount);
  refs.progressCard.classList.remove('hidden');

  if (settledCount >= totalCount && runningCount === 0) {
    setTimeout(function () {
      if (notificationUXState.activeProgressGroup === groupId) {
        refs.progressCard.classList.add('hidden');
      }
    }, 6000);
  }
}

function shouldOpenRebootPrompt(notification, metadata) {
  var eventType = String(notification.eventType || '').toLowerCase();
  if (eventType === 'reboot_required' || eventType === 'restart_required') return true;
  var exitCode = Number(metadata && metadata.exitCode);
  if (exitCode === 1641 || exitCode === 3010) return true;
  var message = String(notification.message || '').toLowerCase();
  return message.indexOf('reinici') >= 0 || message.indexOf('reboot') >= 0 || message.indexOf('restart') >= 0;
}

function handleNotificationEvent(payload) {
  var notification = payload || {};
  var id = String(notification.id || '').trim();
  var mode = normalizeNotificationModeValue(notification.mode || 'notify_only');
  var severity = normalizeNotificationSeverityValue(notification.severity || 'medium');
  var title = String(notification.title || 'Notificacao');
  var message = String(notification.message || '');
  var layout = String(notification.layout || 'toast').toLowerCase();
  var metadata = notification.metadata && typeof notification.metadata === 'object' ? notification.metadata : {};
  // Superfície "native": o App já enviou o toast nativo do sistema (mesmo caminho
  // do Chat IA, ex.: task com "Toast nativo do app"). Aqui só atualizamos o
  // progresso — repetir o toast na interface do agent duplicaria o aviso.
  var nativeSurface = String(metadata.notificationSurface || '').toLowerCase() === 'native';
  var eventType = String(notification.eventType || '').toLowerCase();
  var actions = Array.isArray(metadata.actions) ? metadata.actions : [];
  var microcopy = buildNotificationMicrocopy(eventType, severity);
  var theme = resolveNotificationTheme(metadata, severity);
  var brandText = theme.companyName ? (theme.companyName + ' | ' + microcopy.severityLabel) : microcopy.severityLabel;

  notification.timeoutSeconds = Number(notification.timeoutSeconds || 0);

  if (mode === 'silent') {
    return;
  }

  // Toque de chamada de suporte: a UI de chamada (support-call-ui.js) mantém o
  // banner .dcall-ring com Aceitar/Recusar e o controller (acceptCall/
  // declineCall) já entrega o gesto ao getUserMedia. Acordamos essa UI e
  // forçamos SupportCallCurrent AGORA: o poll periódico pode estar parado com
  // a janela minimizada no tray. Se a UI não estiver disponível (script antigo,
  // binding ausente ou wake retornar false/rejeitar), NÃO descartar o aviso:
  // cair no toast genérico antigo abaixo. Só suprimimos o toast quando o wake
  // confirma que tratou o toque.
  if (eventType === 'support_call_ringing') {
    var supportRingingToastShown = false;
    var fallbackSupportRingingToast = function () {
      if (supportRingingToastShown) return;
      supportRingingToastShown = true;
      var heading = String(notification.title || '').trim() || microcopy.eventLabel;
      var kind = severity === 'high' || severity === 'critical' ? 'error' : (severity === 'medium' ? 'warning' : 'info');
      showToast(heading + (message ? ': ' + message : ''), kind);
    };
    var supportCallUi = window.DiscoverySupportCallUi;
    if (supportCallUi && typeof supportCallUi.wakeForIncomingCall === 'function') {
      var supportCallWake;
      try {
        supportCallWake = supportCallUi.wakeForIncomingCall(notification);
      } catch (error) {
        console.error('[support-call] falha ao abrir o toque acionavel:', error);
        fallbackSupportRingingToast();
        return;
      }
      Promise.resolve(supportCallWake).then(function (handled) {
        if (!handled) fallbackSupportRingingToast();
      }, function (error) {
        console.error('[support-call] falha ao abrir o toque acionavel:', error);
        fallbackSupportRingingToast();
      });
      return;
    }
    console.warn('[support-call] UI de chamada indisponivel para abrir o toque acionavel; usando toast de fallback.');
  }

  applyProgressFromNotification(notification);

  var toastType = severity === 'high' || severity === 'critical' ? 'error' : (severity === 'medium' ? 'warning' : 'info');
  // Toast: usar o TÍTULO da notificação quando existir (ex.: "Instalacao
  // iniciada — Tarefa X iniciada. Pacote: …"). Antes concatenava
  // eventLabel + title, duplicando o texto ("Instalação iniciada - Instalacao
  // iniciada: …") e, sem eventType conhecido, exibia o genérico
  // "Notificação de instalação - Notificação".
  var toastHeading = String(notification.title || '').trim() || microcopy.eventLabel;
  // Instalação pela loja: o cartão de progresso no topo já mostra início e
  // conclusão em tempo real. Toast de install_start era o 2º/3º aviso
  // redundante da mesma ação — só falha e conclusão ganham toast.
  var suppressToast = nativeSurface || (eventType === 'install_start');
  if (!suppressToast) {
    showToast(toastHeading + (message ? ': ' + message : ''), toastType);
  }

  if (layout === 'banner' && mode !== 'require_confirmation') {
    showNotificationBanner(notification, microcopy, theme);
  }

  if (shouldOpenRebootPrompt(notification, metadata)) {
    openRebootModal({
      title: title || 'Reinicio necessario',
      message: message || microcopy.rebootHint,
      countdownSeconds: Number(metadata.countdownSeconds || metadata.restartCountdownSeconds || notification.timeoutSeconds || 0),
      theme: theme,
    });
  }

  if (layout === 'modal' && mode !== 'require_confirmation') {
    openNotificationModal({
      title: title,
      message: message,
      metaText: microcopy.eventLabel,
      brandText: brandText,
      timeoutSeconds: notification.timeoutSeconds,
      theme: theme,
      actions: [{
        label: microcopy.closeLabel,
        onClick: function () {
          closeNotificationModal();
        },
      }],
    });
  }

  if (mode !== 'require_confirmation' || !id) {
    return;
  }

  var decisionActions = [];
  if (actions.length > 0) {
    for (var i = 0; i < actions.length; i += 1) {
      (function (action) {
        var actionType = normalizeNotificationActionType(action && action.actionType);
        var label = String(action && action.label ? action.label : microcopy.detailsLabel);
        decisionActions.push({
          label: label,
          onClick: function () {
            if (handleNotificationUtilityAction(actionType, notification)) {
              closeNotificationModal();
              return;
            }
            if (actionType === 'approved' || actionType === 'deferred' || actionType === 'denied') {
              appApi().RespondToNotification(id, actionType).catch(function (error) {
                showToast('Falha ao enviar confirmacao: ' + String(error), 'error');
              });
              closeNotificationModal();
            }
          },
        });
      })(actions[i]);
    }
  }

  if (!decisionActions.length) {
    decisionActions = [
      {
        label: microcopy.approveLabel,
        onClick: function () {
          appApi().RespondToNotification(id, 'approved').catch(function (error) {
            showToast('Falha ao enviar confirmacao: ' + String(error), 'error');
          });
          closeNotificationModal();
        },
      },
      {
        label: microcopy.deferLabel,
        onClick: function () {
          appApi().RespondToNotification(id, 'deferred').catch(function (error) {
            showToast('Falha ao enviar confirmacao: ' + String(error), 'error');
          });
          closeNotificationModal();
        },
      },
      {
        label: microcopy.denyLabel,
        onClick: function () {
          appApi().RespondToNotification(id, 'denied').catch(function (error) {
            showToast('Falha ao enviar confirmacao: ' + String(error), 'error');
          });
          closeNotificationModal();
        },
      },
    ];
  }

  openNotificationModal({
    title: title,
    message: message,
    metaText: microcopy.eventLabel,
    brandText: brandText,
    timeoutSeconds: notification.timeoutSeconds,
    theme: theme,
    actions: decisionActions,
  });
}

