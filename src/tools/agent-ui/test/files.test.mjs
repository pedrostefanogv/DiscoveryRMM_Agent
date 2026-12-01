import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import vm from "node:vm";

const HERE = fileURLToPath(new URL(".", import.meta.url));
const SRC_DIR = join(HERE, "..", "..", "..");
const APP_FILES_JS = join(SRC_DIR, "frontend", "js", "app-files.js");

function createStubEnv() {
  const elements = new Map();

  function makeClassList(el) {
    const set = new Set();
    return {
      add: (...cls) => cls.forEach((c) => set.add(c)),
      remove: (...cls) => cls.forEach((c) => set.delete(c)),
      contains: (c) => set.has(c),
      toggle: (c, force) => {
        if (force === undefined) {
          if (set.has(c)) { set.delete(c); return false; }
          set.add(c); return true;
        }
        if (force) { set.add(c); return true; }
        set.delete(c); return false;
      },
      _set: set,
    };
  }

  function makeElement(id, tagName = "DIV") {
    const listeners = new Map();
    const el = {
      id,
      tagName,
      value: "",
      textContent: "",
      innerHTML: "",
      disabled: false,
      checked: false,
      dataset: {},
      classList: null,
      parentNode: null,
      scrollIntoView: () => {},
      focus: () => { el._focused = true; },
      querySelector: () => null,
      querySelectorAll: () => [],
      addEventListener: (ev, fn) => {
        if (!listeners.has(ev)) listeners.set(ev, []);
        listeners.get(ev).push(fn);
      },
      dispatch: (ev, eventObj = {}) => {
        const list = listeners.get(ev) || [];
        for (const fn of list) fn(eventObj);
      },
      _listeners: listeners,
    };
    el.classList = makeClassList(el);
    elements.set(id, el);
    return el;
  }

  const filesView = makeElement("filesView", "SECTION");
  const filesRefreshBtn = makeElement("filesRefreshBtn", "BUTTON");
  const filesSearchInput = makeElement("filesSearchInput", "INPUT");
  const filesSearchClear = makeElement("filesSearchClear", "BUTTON");
  filesSearchClear.classList.add("hidden");
  const filesScopeFilter = makeElement("filesScopeFilter", "SELECT");
  const filesSortSelect = makeElement("filesSortSelect", "INPUT");
  filesSortSelect.value = "name_asc";
  const filesViewMode = makeElement("filesViewMode", "INPUT");
  filesViewMode.value = "list";
  const filesStatusBanner = makeElement("filesStatusBanner", "DIV");
  const filesErrorBanner = makeElement("filesErrorBanner", "DIV");
  const filesBreadcrumb = makeElement("filesBreadcrumb", "NAV");
  filesBreadcrumb.classList.add("hidden");
  const filesCountPill = makeElement("filesCountPill", "SPAN");
  const filesListContainer = makeElement("filesListContainer", "UL");

  const radios = {
    filesSortSelect: [
      { name: "filesSortSelect", value: "name_asc", checked: true, parentNode: { addEventListener: (ev, fn) => radios._sortListeners.push(fn) } },
      { name: "filesSortSelect", value: "size_desc", checked: false },
      { name: "filesSortSelect", value: "size_asc", checked: false },
    ],
    filesViewMode: [
      { name: "filesViewMode", value: "list", checked: true, parentNode: { addEventListener: () => {} } },
      { name: "filesViewMode", value: "grid", checked: false },
    ],
    _sortListeners: [],
  };
  radios.filesSortSelect[1].parentNode = radios.filesSortSelect[0].parentNode;
  radios.filesSortSelect[2].parentNode = radios.filesSortSelect[0].parentNode;
  radios.filesViewMode[1].parentNode = radios.filesViewMode[0].parentNode;

  const documentStub = {
    readyState: "complete",
    getElementById: (id) => elements.get(id) || null,
    querySelector: (sel) => {
      let m = sel.match(/^input\[name="([^"]+)"\]:checked$/);
      if (m && radios[m[1]]) return radios[m[1]].find((r) => r.checked) || null;
      m = sel.match(/^input\[name="([^"]+)"\]\[value="([^"]+)"\]$/);
      if (m && radios[m[1]]) return radios[m[1]].find((r) => r.value === m[2]) || null;
      m = sel.match(/^input\[name="([^"]+)"\]$/);
      if (m && radios[m[1]]) return radios[m[1]][0] || null;
      return null;
    },
    addEventListener: () => {},
  };

  const escapeHtml = (s) =>
    String(s ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");

  const storage = new Map();
  const windowStub = {
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
    },
  };

  const context = {
    window: windowStub,
    document: documentStub,
    localStorage: windowStub.localStorage,
    escapeHtml,
    escapeHtmlAttr: escapeHtml,
    setTimeout,
    clearTimeout,
    Promise,
  };
  windowStub.window = windowStub;

  vm.createContext(context);
  vm.runInContext(readFileSync(APP_FILES_JS, "utf8"), context);

  return {
    internals: windowStub.__filesSearchInternals,
    windowStub,
    elements: {
      filesView,
      filesRefreshBtn,
      filesSearchInput,
      filesSearchClear,
      filesScopeFilter,
      filesSortSelect,
      filesViewMode,
      filesStatusBanner,
      filesErrorBanner,
      filesBreadcrumb,
      filesCountPill,
      filesListContainer,
    },
    radios,
  };
}

test("highlightHtml does not match subsequence across separate words", () => {
  const { internals } = createStubEnv();
  const out = internals.highlightHtml("Para uso do financeiro", ["pdf"]);
  assert.equal(out.includes("<mark"), false);
  assert.equal(out, "Para uso do financeiro");
});

test("subsequenceMatch still matches abbreviations within a single token", () => {
  const { internals } = createStubEnv();
  assert.equal(internals.subsequenceMatch("Thunderbird Setup", "thdr"), true);
  const hl = internals.highlightHtml("Thunderbird Setup", ["thdr"]);
  assert.ok(hl.includes('<mark class="files-hl">'));
});

test("scope filter inside subfolder keeps breadcrumb visible", () => {
  const { internals, elements } = createStubEnv();
  internals.loadIntoUi([
    { id: "1", name: "Manual", fileName: "manual.pdf", sizeBytes: 100, scope: 0, folderPath: "/Docs/Manuais" },
    { id: "2", name: "Guia", fileName: "guia.pdf", sizeBytes: 200, scope: 1, folderPath: "/Docs/Manuais" },
  ]);

  // Navega para /Docs/Manuais via click simulado no container
  elements.filesListContainer.dispatch("click", {
    target: { closest: (sel) => (sel === "[data-folder-nav]" ? { getAttribute: () => "/Docs/Manuais" } : null) },
  });
  assert.equal(internals.getCurrentFolder(), "/Docs/Manuais");
  assert.equal(elements.filesBreadcrumb.classList.contains("hidden"), false);

  // Aplica filtro de escopo "1"
  elements.filesScopeFilter.value = "1";
  elements.filesScopeFilter.dispatch("change");
  assert.equal(elements.filesBreadcrumb.classList.contains("hidden"), false);
  assert.ok(elements.filesBreadcrumb.innerHTML.includes("Manuais"));
  assert.ok(elements.filesListContainer.innerHTML.includes("Guia"));
  assert.equal(elements.filesListContainer.innerHTML.includes("Manual"), false);
});

test("renderFiles deduplicates fileName when identical to displayName", () => {
  const { internals, elements } = createStubEnv();
  internals.loadIntoUi([
    { id: "1", name: "setup.exe", fileName: "setup.exe", sizeBytes: 1024, scope: 0 },
    { id: "2", name: "Instalador App", fileName: "app-v2.exe", sizeBytes: 2048, scope: 0 },
  ]);

  const html = elements.filesListContainer.innerHTML;
  // Item 1 tem name == fileName: nao deve renderizar .file-card-filename
  const card1 = html.split('data-file-id="2"')[0];
  assert.equal(card1.includes("file-card-filename"), false);
  // Item 2 tem name != fileName: deve renderizar .file-card-filename
  const card2 = html.split('data-file-id="2"')[1];
  assert.ok(card2.includes("file-card-filename"));
  assert.ok(card2.includes("app-v2.exe"));
});

test("renderFiles sorts by size globally during search and puts unknown sizes last", () => {
  const { internals, elements, radios } = createStubEnv();
  internals.loadIntoUi([
    { id: "1", name: "Alpha Small", fileName: "alpha-tool.exe", sizeBytes: 100, scope: 0, folderPath: "/Zeta" },
    { id: "2", name: "Beta Large", fileName: "beta-tool.exe", sizeBytes: 5000, scope: 0, folderPath: "/Alpha" },
    { id: "3", name: "Gamma Unknown", fileName: "gamma-tool.exe", sizeBytes: -1, scope: 0, folderPath: "/Beta" },
  ]);

  // Busca global "tool" + ordenacao size_desc
  elements.filesSearchInput.value = "tool";
  radios.filesSortSelect[0].checked = false;
  radios.filesSortSelect[1].checked = true; // size_desc
  radios.filesSortSelect[0].parentNode.addEventListener; // trigger change
  radios._sortListeners[0]({ target: radios.filesSortSelect[1] });

  assert.equal(elements.filesSortSelect.value, "size_desc");
  const html = elements.filesListContainer.innerHTML;
  const idxBeta = html.indexOf("Beta Large");
  const idxAlpha = html.indexOf("Alpha Small");
  const idxGamma = html.indexOf("Gamma Unknown");
  assert.ok(idxBeta >= 0 && idxAlpha > idxBeta && idxGamma > idxAlpha);
});

test("clear search button clears query and restores list", () => {
  const { internals, elements } = createStubEnv();
  internals.loadIntoUi([
    { id: "1", name: "Primeiro", fileName: "primeiro.exe", sizeBytes: 100, scope: 0 },
    { id: "2", name: "Segundo", fileName: "segundo.exe", sizeBytes: 200, scope: 0 },
  ]);

  elements.filesSearchInput.value = "Primeiro";
  elements.filesSearchInput.dispatch("input");
  assert.equal(elements.filesSearchClear.classList.contains("hidden"), false);

  elements.filesSearchClear.dispatch("click");
  assert.equal(elements.filesSearchInput.value, "");
  assert.equal(elements.filesSearchClear.classList.contains("hidden"), true);
  assert.ok(elements.filesListContainer.innerHTML.includes("Segundo"));
});

test("dismiss button removes terminal progress state", () => {
  const { internals, elements } = createStubEnv();
  internals.loadIntoUi([
    { id: "f1", name: "Doc", fileName: "doc.pdf", sizeBytes: 512, scope: 0 },
  ]);

  internals.setProgressStateForTest("f1", { kind: "done", savedPath: "C:\\temp\\doc.pdf", verified: true });
  assert.ok(internals.getProgressStates().f1);

  elements.filesListContainer.dispatch("click", {
    target: {
      closest: (sel) => {
        if (sel === "button") return { dataset: { fileDismiss: "f1" } };
        return null;
      },
    },
  });
  assert.equal(internals.getProgressStates().f1, undefined);
});

test("renderFiles does not overwrite skeleton before first load", () => {
  const { internals, elements } = createStubEnv();
  elements.filesListContainer.innerHTML = '<li class="files-skeleton-card"></li>';
  internals.renderFiles();
  assert.equal(elements.filesListContainer.innerHTML, '<li class="files-skeleton-card"></li>');
});

test("breadcrumb includes Back button pointing to parent folder", () => {
  const { internals, elements } = createStubEnv();
  internals.loadIntoUi([
    { id: "1", name: "Manual", fileName: "manual.pdf", sizeBytes: 100, scope: 0, folderPath: "/Docs/Manuais" },
  ]);

  elements.filesListContainer.dispatch("click", {
    target: { closest: (sel) => (sel === "[data-folder-nav]" ? { getAttribute: () => "/Docs/Manuais" } : null) },
  });
  assert.ok(elements.filesBreadcrumb.innerHTML.includes('class="files-back-btn"'));
  assert.ok(elements.filesBreadcrumb.innerHTML.includes('data-folder-nav="/Docs"'));
});

test("refreshFilesTranslations re-renders dynamic labels when loaded", () => {
  const { internals, elements, windowStub } = createStubEnv();
  internals.loadIntoUi([
    { id: "1", name: "Doc", fileName: "doc.pdf", sizeBytes: 100, scope: 0 },
  ]);
  windowStub.translate = (key) => (key === "files.saveAs" ? "Save as" : key);
  windowStub.refreshFilesTranslations();
  assert.ok(elements.filesListContainer.innerHTML.includes("<span>Save as</span>"));
});
