import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import vm from "node:vm";

const HERE = fileURLToPath(new URL(".", import.meta.url));
const SRC_DIR = join(HERE, "..", "..", "..");
const APP_STORE_UPDATES_JS = join(SRC_DIR, "frontend", "js", "app-store-updates.js");
const APP_INIT_JS = join(SRC_DIR, "frontend", "js", "app-init.js");
const APP_UTILS_JS = join(SRC_DIR, "frontend", "js", "app-utils.js");

const TEMPLATES = {
  "common.loading": "Carregando...",
  "common.unknown": "Desconhecido",
  "updates.availableCount": "{count} atualização(ões) disponível(is)",
  "updates.foundCount": "{count} atualização(ões) encontrada(s)",
  "updates.nonePending": "Nenhuma atualização pendente",
  "updates.checkError": "Erro ao verificar atualizações",
  "updates.upgrade": "Atualizar",
  "updates.upgradingSingle": "Atualizando {name}...",
  "updates.upgradingBatch": "Atualizando {current} de {total}: {name}",
  "updates.upgradingAction": "Atualizando...",
  "updates.queuedAction": "Aguardando...",
  "updates.retry": "Tentar novamente",
  "updates.rowFailed": "Falha: {error}",
  "updates.runSuccessSummary": "Atualização concluída: {succeeded} de {total} pacote(s).",
  "updates.runPartialSummary": "Atualização terminou com falhas: {succeeded} de {total} concluído(s), {failed} com falha(s).",
};

function translate(key, replacements = {}) {
  const template = TEMPLATES[key];
  if (template === undefined) return key;
  return template.replace(/\{([a-zA-Z0-9_]+)\}/g, (_match, token) => (
    replacements[token] === undefined || replacements[token] === null ? "" : String(replacements[token])
  ));
}

function escapeHtml(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#039;");
}

function escapeHtmlAttr(value) {
  return escapeHtml(value).replaceAll("`", "&#96;");
}

function decodeHtml(value) {
  return String(value)
    .replaceAll("&#96;", "`")
    .replaceAll("&#039;", "'")
    .replaceAll("&quot;", '"')
    .replaceAll("&gt;", ">")
    .replaceAll("&lt;", "<")
    .replaceAll("&amp;", "&");
}

function parseAttributes(raw) {
  const attrs = {};
  for (const match of String(raw).matchAll(/([^\s=]+)(?:="([^"]*)")?/g)) {
    attrs[match[1]] = match[2] === undefined ? "" : decodeHtml(match[2]);
  }
  return attrs;
}

function makeClassList(initial = []) {
  const classes = new Set(initial);
  return {
    add: (...names) => names.forEach((name) => classes.add(name)),
    remove: (...names) => names.forEach((name) => classes.delete(name)),
    contains: (name) => classes.has(name),
    toggle: (name, force) => {
      if (force === undefined) {
        if (classes.has(name)) { classes.delete(name); return false; }
        classes.add(name); return true;
      }
      if (force) classes.add(name); else classes.delete(name);
      return !!force;
    },
  };
}

function parseTableControls(html) {
  const checkboxes = [];
  const buttons = [];
  for (const match of html.matchAll(/<input\b([^>]*)>/g)) {
    const attrs = parseAttributes(match[1]);
    if (!(attrs.class || "").split(/\s+/).includes("update-check")) continue;
    checkboxes.push({
      dataset: { id: attrs["data-id"] || "" },
      disabled: Object.hasOwn(attrs, "disabled"),
      checked: Object.hasOwn(attrs, "checked"),
      _inTbody: true,
    });
  }
  for (const match of html.matchAll(/<button\b([^>]*)>([\s\S]*?)<\/button>/g)) {
    const attrs = parseAttributes(match[1]);
    if (!(attrs.class || "").split(/\s+/).includes("update-action-btn")) continue;
    const button = {
      dataset: { id: attrs["data-id"] || "" },
      disabled: Object.hasOwn(attrs, "disabled"),
      _text: decodeHtml(match[2].replace(/<[^>]*>/g, "")).trim(),
      _inTbody: true,
      _focused: false,
      focus() { button._focused = true; },
    };
    button.closest = (selector) => (selector === "tr[data-update-key]"
      ? { dataset: { updateKey: button.dataset.id } }
      : null);
    buttons.push(button);
  }
  return { checkboxes, buttons };
}

function makeElement(id, tagName = "DIV") {
  let html = "";
  let checkboxes = [];
  let buttons = [];
  const attrs = {};
  const el = {
    id,
    tagName,
    dataset: {},
    disabled: false,
    checked: false,
    indeterminate: false,
    textContent: "",
    _focused: false,
    classList: makeClassList(id === "updatesProgress" || id === "updatesUpgradeStatus" ? ["hidden"] : []),
    setAttribute(name, value) { attrs[name] = String(value); },
    getAttribute(name) { return attrs[name]; },
    addEventListener() {},
    focus() { el._focused = true; },
    contains(node) { return !!(node && node._inTbody); },
  };
  Object.defineProperty(el, "innerHTML", {
    get: () => html,
    set: (value) => {
      html = String(value);
      const controls = parseTableControls(html);
      checkboxes = controls.checkboxes;
      buttons = controls.buttons;
    },
  });
  el._checkboxes = () => checkboxes;
  el._buttons = () => buttons;
  return el;
}

function cloneItems(items) {
  return items.map((item) => ({ ...item }));
}

function createApi(initialItems) {
  const api = {
    nextPending: cloneItems(initialItems),
    upgradeCalls: [],
    getPendingCalls: 0,
    Upgrade(target) {
      let resolve;
      let reject;
      const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
      const call = { target, resolve, reject, promise };
      api.upgradeCalls.push(call);
      return promise;
    },
    async GetPendingUpdates() {
      api.getPendingCalls += 1;
      return cloneItems(api.nextPending);
    },
  };
  return api;
}

const flush = () => new Promise((resolve) => setImmediate(resolve));

function createHarness(initialItems) {
  const api = createApi(initialItems);
  const events = {};
  const toasts = [];
  const feedback = [];
  const ids = [
    "updatesTableBodyEl",
    "updatesUpgradeStatusEl",
    "updatesInfoEl",
    "updatesProgressEl",
    "checkUpdatesBtn",
    "upgradeSelectedBtn",
    "updateSelectAllEl",
  ];
  const elements = Object.fromEntries(ids.map((id) => [id, makeElement(id)]));
  const document = {
    readyState: "complete",
    activeElement: null,
    addEventListener() {},
    getElementById() { return null; },
    querySelectorAll(selector) {
      if (selector === ".update-check") return elements.updatesTableBodyEl._checkboxes();
      if (selector === ".update-action-btn") return elements.updatesTableBodyEl._buttons();
      return [];
    },
  };
  const window = { wails: { on(event, handler) { events[event] = handler; } } };
  const sandbox = {
    window,
    document,
    setTimeout(callback) { callback(); return 1; },
    clearTimeout() {},
    translate,
    escapeHtml,
    escapeHtmlAttr,
    showToast(message, type) { toasts.push({ message, type }); },
    showFeedback(message, error) { feedback.push({ message, error }); },
    appApi: () => api,
    pendingUpdates: cloneItems(initialItems),
    ...elements,
  };
  const context = vm.createContext(sandbox);
  vm.runInContext(readFileSync(APP_STORE_UPDATES_JS, "utf8"), context, { filename: APP_STORE_UPDATES_JS });
  context.renderUpdatesTable();
  return { context, api, elements, events, toasts, feedback, document };
}

const ITEMS = [
  { id: "DartSDK", name: "Dart SDK", currentVersion: "3.9.0", availableVersion: "3.14.4", source: "chocolatey" },
  { id: "7zip", name: "7-Zip", currentVersion: "24.0", availableVersion: "25.0", source: "winget" },
  { id: "Git", name: "Git", currentVersion: "2.45", availableVersion: "2.50", source: "winget" },
];
const TARGETS = ITEMS.map((item) => (item.source === "chocolatey" ? "chocolatey::" : "winget::") + item.id);
const pendingIds = (context) => context.pendingUpdates.map((item) => item.id);

test("lote selecionado mostra o atual, remove só após o sucesso e segue em série", async () => {
  const h = createHarness(ITEMS);
  h.context.setUpdatesSelection(TARGETS[0], true);
  h.context.setUpdatesSelection(TARGETS[2], true);
  assert.equal(h.elements.upgradeSelectedBtn.disabled, false);
  assert.equal(h.elements.updateSelectAllEl.indeterminate, true);

  const completion = h.context.upgradeSelected();
  assert.deepEqual(h.api.upgradeCalls.map((call) => call.target), [TARGETS[0]]);
  assert.deepEqual(pendingIds(h.context), ["DartSDK", "7zip", "Git"]);
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualizando 1 de 2: Dart SDK");
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("hidden"), false);
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("is-running"), true);
  assert.equal(h.elements.updatesTableBodyEl.getAttribute("aria-busy"), "true");
  assert.equal(h.elements.checkUpdatesBtn.disabled, true);
  assert.equal(h.elements.upgradeSelectedBtn.disabled, true);
  assert.equal(h.elements.updateSelectAllEl.disabled, true);
  assert.equal(h.elements.updatesTableBodyEl._checkboxes().every((cb) => cb.disabled), true);
  assert.equal(h.elements.updatesTableBodyEl._buttons().every((button) => button.disabled), true);
  assert.equal(h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[0])._text, "Atualizando...");
  assert.equal(h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[2])._text, "Aguardando...");
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /class="update-row is-updating" data-update-key="chocolatey::DartSDK"/);

  h.api.upgradeCalls[0].resolve("ok");
  await flush();
  assert.deepEqual(pendingIds(h.context), ["7zip", "Git"]);
  assert.equal(h.elements.updatesInfoEl.textContent, "2 atualização(ões) disponível(is)");
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualizando 2 de 2: Git");
  assert.deepEqual(h.api.upgradeCalls.map((call) => call.target), [TARGETS[0], TARGETS[2]]);
  assert.doesNotMatch(h.elements.updatesTableBodyEl.innerHTML, /Dart SDK/);
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /class="update-row is-updating" data-update-key="winget::Git"/);

  h.api.upgradeCalls[1].resolve("ok");
  const summary = await completion;
  assert.deepEqual(pendingIds(h.context), ["7zip"]);
  assert.equal(summary.succeeded, 2);
  assert.equal(summary.failed, 0);
  assert.equal(h.elements.updatesInfoEl.textContent, "1 atualização(ões) disponível(is)");
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualização concluída: 2 de 2 pacote(s).");
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("is-running"), false);
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("is-warning"), false);
  assert.equal(h.elements.updatesTableBodyEl.getAttribute("aria-busy"), "false");
  assert.equal(h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[1]).disabled, false);
  assert.equal(h.elements.checkUpdatesBtn.disabled, false);
  assert.equal(h.elements.upgradeSelectedBtn.disabled, true);
  assert.equal(h.api.getPendingCalls, 0, "o lote não pode depender de uma nova varredura");
  assert.equal(h.toasts.length, 1);
  assert.equal(h.toasts[0].type, "success");
});

test("selecionar todos atualiza tudo, esvazia a tabela e só a verificação manual relista", async () => {
  const h = createHarness(ITEMS.slice(0, 2));
  h.context.setAllUpdatesSelected(true);
  assert.equal(h.elements.updateSelectAllEl.checked, true);
  assert.equal(h.elements.upgradeSelectedBtn.disabled, false);
  const completion = h.context.upgradeSelected();
  h.api.upgradeCalls[0].resolve("ok");
  await flush();
  h.api.upgradeCalls[1].resolve("ok");
  await completion;

  assert.deepEqual(pendingIds(h.context), []);
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /Nenhuma atualização pendente/);
  assert.equal(h.elements.updatesInfoEl.textContent, "0 atualização(ões) disponível(is)");
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualização concluída: 2 de 2 pacote(s).");
  assert.equal(h.elements.upgradeSelectedBtn.disabled, true);
  assert.equal(h.elements.updateSelectAllEl.disabled, true);
  assert.equal(h.elements.updateSelectAllEl.checked, false);
  assert.equal(h.api.getPendingCalls, 0);

  await h.context.checkPendingUpdates();
  assert.equal(h.api.getPendingCalls, 1);
  assert.deepEqual(pendingIds(h.context), ["DartSDK", "7zip"]);
  assert.equal(h.elements.updatesInfoEl.textContent, "2 atualização(ões) disponível(is)");
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("hidden"), true);
  assert.equal(h.elements.checkUpdatesBtn.disabled, false);
  assert.equal(h.elements.upgradeSelectedBtn.disabled, true);
});

test("falha mantém a linha com erro escapado, não interrompe o lote e permite nova tentativa", async () => {
  const h = createHarness(ITEMS);
  h.context.setAllUpdatesSelected(true);
  const completion = h.context.upgradeSelected();
  h.api.upgradeCalls[0].resolve("ok");
  await flush();
  h.api.upgradeCalls[1].reject(new Error("<b>falhou</b>"));
  await flush();
  assert.deepEqual(pendingIds(h.context), ["7zip", "Git"]);
  assert.equal(h.api.upgradeCalls.length, 3);
  assert.equal(h.api.upgradeCalls[2].target, TARGETS[2]);
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualizando 3 de 3: Git");
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /class="update-row is-failed" data-update-key="winget::7zip"/);
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /Falha: &lt;b&gt;falhou&lt;\/b&gt;/);
  assert.equal(h.elements.updatesTableBodyEl.innerHTML.includes("<b>falhou</b>"), false);
  const failedButton = h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[1]);
  assert.equal(failedButton._text, "Tentar novamente");
  assert.equal(failedButton.disabled, true);

  h.api.upgradeCalls[2].resolve("ok");
  const summary = await completion;
  assert.deepEqual(pendingIds(h.context), ["7zip"]);
  assert.equal(summary.succeeded, 2);
  assert.equal(summary.failed, 1);
  assert.equal(h.elements.updatesInfoEl.textContent, "1 atualização(ões) disponível(is)");
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualização terminou com falhas: 2 de 3 concluído(s), 1 com falha(s).");
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("is-warning"), true);
  assert.equal(h.toasts.at(-1).type, "warning");
  assert.equal(h.elements.upgradeSelectedBtn.disabled, false, "a falha continua selecionada para nova tentativa");
  const retryButton = h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[1]);
  assert.equal(retryButton.disabled, false);
  assert.equal(retryButton._text, "Tentar novamente");

  const retry = h.context.upgradeSelected();
  assert.equal(h.api.upgradeCalls.length, 4);
  assert.equal(h.api.upgradeCalls[3].target, TARGETS[1]);
  assert.doesNotMatch(h.elements.updatesTableBodyEl.innerHTML, /is-failed/);
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualizando 1 de 1: 7-Zip");
  h.api.upgradeCalls[3].resolve("ok");
  const retrySummary = await retry;
  assert.deepEqual(pendingIds(h.context), []);
  assert.equal(retrySummary.succeeded, 1);
  assert.equal(retrySummary.failed, 0);
  assert.equal(h.elements.updatesUpgradeStatusEl.classList.contains("is-warning"), false);
  assert.equal(h.toasts.at(-1).type, "success");
  assert.equal(h.api.getPendingCalls, 0);
});

test("ação individual usa o mesmo fluxo, bloqueia concorrência e preserva outra seleção", async () => {
  const h = createHarness(ITEMS.slice(0, 2));
  h.context.setUpdatesSelection(TARGETS[1], true);
  const completion = h.context.upgradeUpdateItem(TARGETS[0]);
  assert.equal(h.api.upgradeCalls.length, 1);
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualizando Dart SDK...");
  assert.equal(h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[0])._text, "Atualizando...");
  assert.equal(await h.context.upgradeUpdateItem(TARGETS[1]), null);
  assert.equal(await h.context.upgradeSelected(), null);
  assert.equal(h.api.upgradeCalls.length, 1);

  h.api.upgradeCalls[0].resolve("ok");
  const summary = await completion;
  assert.equal(summary.succeeded, 1);
  assert.deepEqual(pendingIds(h.context), ["7zip"]);
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualização concluída: 1 de 1 pacote(s).");
  assert.equal(h.elements.upgradeSelectedBtn.disabled, false, "a seleção do outro pacote não foi perdida");
  assert.equal(h.elements.updatesTableBodyEl._checkboxes()[0].checked, true);

  const failedSingle = h.context.upgradeUpdateItem(TARGETS[1]);
  h.api.upgradeCalls[1].reject(new Error("instalador retornou erro"));
  const failedSummary = await failedSingle;
  assert.equal(failedSummary.failed, 1);
  assert.deepEqual(pendingIds(h.context), ["7zip"]);
  assert.equal(h.elements.updatesUpgradeStatusEl.textContent, "Atualização terminou com falhas: 0 de 1 concluído(s), 1 com falha(s).");
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /Falha: instalador retornou erro/);
});

test("evento tardio não sobrescreve o lote nem restaura concluídos; verificação manual libera a lista", async () => {
  const h = createHarness(ITEMS.slice(0, 2));
  assert.equal(typeof h.events["updates:list"], "function");
  h.context.setUpdatesSelection(TARGETS[0], true);
  const completion = h.context.upgradeSelected();
  h.events["updates:list"]({ updates: cloneItems(ITEMS) });
  assert.deepEqual(pendingIds(h.context), ["DartSDK", "7zip"]);
  assert.equal(h.api.upgradeCalls[0].target, TARGETS[0]);
  h.api.upgradeCalls[0].resolve("ok");
  await flush();
  await completion;
  h.events["updates:list"]({ updates: cloneItems(ITEMS) });
  assert.deepEqual(pendingIds(h.context), ["7zip"]);
  assert.deepEqual(pendingIds(h.context), ["7zip"]);

  h.events["updates:list"]({ updates: cloneItems(ITEMS) });
  assert.deepEqual(pendingIds(h.context), ["7zip"], "evento antigo não ressuscita o pacote concluído");
  assert.doesNotMatch(h.elements.updatesTableBodyEl.innerHTML, /Dart SDK/);

  h.api.nextPending = cloneItems(ITEMS.slice(1, 3));
  await h.context.checkPendingUpdates();
  assert.deepEqual(pendingIds(h.context), ["7zip", "Git"]);
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /Git/);
  h.events["updates:list"]({ updates: cloneItems(ITEMS) });
  assert.deepEqual(pendingIds(h.context), ["DartSDK", "7zip", "Git"], "depois da verificação manual uma nova lista do serviço é aceita");
});


test("timeout da verificação não descarta a entrega tardia do mesmo scan", async () => {
  const h = createHarness(ITEMS.slice(0, 1));
  let now = 1000;
  h.context.updatesListNowMs = () => now;
  let rejectScan;
  h.context.appApi = () => ({
    GetPendingUpdates: () => new Promise((_resolve, reject) => { rejectScan = reject; }),
    Upgrade: () => Promise.resolve("ok"),
  });
  const checking = h.context.checkPendingUpdates();
  assert.equal(h.context.updatesBusy(), true);
  now = 1010;
  rejectScan(new Error("timeout do RPC updates:scan"));
  await checking;
  assert.equal(h.feedback.length, 1, "o timeout continua visível até a entrega chegar");
  assert.equal(h.elements.updatesInfoEl.textContent, "Erro ao verificar atualizações");
  assert.equal(h.elements.checkUpdatesBtn.disabled, false);

  now = 1200;
  h.events["updates:list"]({ updates: cloneItems(ITEMS.slice(0, 2)), scanStartedAt: 1050 });
  assert.deepEqual(pendingIds(h.context), ["DartSDK", "7zip"]);
  assert.equal(h.elements.updatesInfoEl.textContent, "2 atualização(ões) disponível(is)");
  assert.equal(h.toasts.at(-1).type, "success");
  assert.equal(h.elements.updatesTableBodyEl._buttons().every((button) => !button.disabled), true);
});

test("evento válido antes de o RPC expirar confirma a lista sem erro tardio", async () => {
  const h = createHarness(ITEMS.slice(0, 1));
  let now = 2000;
  h.context.updatesListNowMs = () => now;
  let rejectScan;
  h.context.appApi = () => ({
    GetPendingUpdates: () => new Promise((_resolve, reject) => { rejectScan = reject; }),
    Upgrade: () => Promise.resolve("ok"),
  });
  const checking = h.context.checkPendingUpdates();
  now = 2050;
  h.events["updates:list"]({ updates: cloneItems(ITEMS.slice(0, 1)), scanStartedAt: 2005 });
  assert.equal(h.context.updatesBusy(), true, "RPC ainda está pendente");
  rejectScan(new Error("timeout do RPC updates:scan"));
  await checking;
  assert.equal(h.feedback.length, 0, "a entrega válida não pode virar tela de erro");
  assert.equal(h.elements.updatesInfoEl.textContent, "1 atualização(ões) disponível(is)");
  assert.equal(h.toasts.filter((toast) => toast.message.includes("encontrada")).length, 1);
  assert.equal(h.context.updatesBusy(), false);
});

test("scan antigo não sobrescreve atualização nem verificação mais nova", async () => {
  const h = createHarness(ITEMS.slice(0, 2));
  let now = 1000;
  h.context.updatesListNowMs = () => now;
  const completion = h.context.upgradeUpdateItem(TARGETS[0]);
  now = 1010;
  h.api.upgradeCalls[0].resolve("ok");
  await completion;
  assert.deepEqual(pendingIds(h.context), ["7zip"]);

  h.api.nextPending = cloneItems(ITEMS.slice(1, 3));
  now = 1100;
  await h.context.checkPendingUpdates();
  assert.deepEqual(pendingIds(h.context), ["7zip", "Git"]);

  now = 1200;
  // Scan iniciado enquanto o lote rodava, mas entregue só agora: é antigo.
  h.events["updates:list"]({ updates: cloneItems(ITEMS), scanStartedAt: 1005 });
  assert.deepEqual(pendingIds(h.context), ["7zip", "Git"]);
  // Evento do próprio scan cuja resposta já foi aplicada também não duplica.
  h.events["updates:list"]({ updates: cloneItems(ITEMS.slice(1, 3)), scanStartedAt: 1100 });
  assert.deepEqual(pendingIds(h.context), ["7zip", "Git"]);

  // Um scan realmente novo (iniciado depois da resposta) continua sendo aceito.
  h.events["updates:list"]({ updates: [], scanStartedAt: 1300 });
  assert.deepEqual(pendingIds(h.context), []);
  assert.match(h.elements.updatesTableBodyEl.innerHTML, /Nenhuma atualização pendente/);
});

test("evento sem marca de início mantém compatibilidade e timeout não o descarta", async () => {
  const h = createHarness(ITEMS.slice(0, 1));
  let rejectScan;
  h.context.appApi = () => ({
    GetPendingUpdates: () => new Promise((_resolve, reject) => { rejectScan = reject; }),
    Upgrade: () => Promise.resolve("ok"),
  });
  const checking = h.context.checkPendingUpdates();
  rejectScan(new Error("timeout"));
  await checking;
  h.events["updates:list"]({ updates: cloneItems(ITEMS.slice(0, 2)) });
  assert.deepEqual(pendingIds(h.context), ["DartSDK", "7zip"]);
});

test("verificação em andamento bloqueia atualização e só então libera os controles", async () => {
  const h = createHarness(ITEMS.slice(0, 1));
  let resolveScan;
  const scan = new Promise((resolve) => { resolveScan = resolve; });
  const upgradeCalls = [];
  h.context.appApi = () => ({
    GetPendingUpdates: () => scan,
    Upgrade(target) { upgradeCalls.push(target); return Promise.resolve("ok"); },
  });
  const checking = h.context.checkPendingUpdates();
  assert.equal(h.context.updatesBusy(), true);
  assert.equal(h.elements.checkUpdatesBtn.disabled, true);
  assert.equal(await h.context.upgradeUpdateItem(TARGETS[0]), null);
  assert.equal(upgradeCalls.length, 0);
  resolveScan(cloneItems(ITEMS.slice(0, 1)));
  await checking;
  assert.equal(h.context.updatesBusy(), false);
  assert.equal(h.elements.checkUpdatesBtn.disabled, false);
  assert.equal(h.elements.updatesTableBodyEl._buttons()[0].disabled, false);
  assert.equal(h.elements.updatesTableBodyEl._buttons()[0]._text, "Atualizar");
});

test("foco sai da linha removida para a próxima ação disponível", async () => {
  const h = createHarness(ITEMS.slice(0, 2));
  h.context.renderUpdatesTable();
  h.document.activeElement = h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[0]);
  const completion = h.context.upgradeUpdateItem(TARGETS[0]);
  assert.equal(h.elements.updatesTableBodyEl._buttons()[0]._focused, false);
  h.api.upgradeCalls[0].resolve("ok");
  await completion;
  const remainingButton = h.elements.updatesTableBodyEl._buttons().find((button) => button.dataset.id === TARGETS[1]);
  assert.equal(remainingButton._focused, true);
});

test("listeners da tabela usam o executor próprio e há traduções nos dois idiomas", () => {
  const init = readFileSync(APP_INIT_JS, "utf8");
  assert.match(init, /setAllUpdatesSelected\(updateSelectAllEl\.checked\)/);
  assert.match(init, /setUpdatesSelection\(e\.target\.dataset\.id, e\.target\.checked\)/);
  assert.match(init, /upgradeUpdateItem\(btn\.dataset\.id\)/);
  assert.match(init, /e\.target\.closest\('button\.update-action-btn\[data-action="upgrade"\]'\)/, "clique no span interno precisa resolver o botão");
  assert.match(init, /updatesTableBodyEl\.contains\(btn\)/);
  const utils = readFileSync(APP_UTILS_JS, "utf8");
  for (const key of ["upgradingSingle", "upgradingBatch", "upgradingAction", "queuedAction", "retry", "rowFailed", "runSuccessSummary", "runPartialSummary"]) {
    const occurrences = utils.split('"updates.' + key + '"').length - 1;
    assert.equal(occurrences, 2, "tradução pt-BR e en-US para " + key);
  }
});
