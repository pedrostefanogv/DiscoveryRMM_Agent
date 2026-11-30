"use strict";

(function () {
  var allFiles = [];
  var loadedOnce = false;
  var downloadingIds = {};
  var progressStates = {};

  var scopeMeta = {
    0: { label: "Global", cls: "file-scope-global" },
    1: { label: "Cliente", cls: "file-scope-client" },
    2: { label: "Site", cls: "file-scope-site" },
    "0": { label: "Global", cls: "file-scope-global" },
    "1": { label: "Cliente", cls: "file-scope-client" },
    "2": { label: "Site", cls: "file-scope-site" },
    "Global": { label: "Global", cls: "file-scope-global" },
    "Client": { label: "Cliente", cls: "file-scope-client" },
    "Site": { label: "Site", cls: "file-scope-site" }
  };

  function formatFileSize(bytes) {
    if (!bytes || bytes <= 0) return "0 B";
    var units = ["B", "KB", "MB", "GB"];
    var v = bytes;
    var i = 0;
    while (v >= 1024 && i < units.length - 1) {
      v /= 1024;
      i++;
    }
    return v.toFixed(i === 0 ? 0 : 1) + " " + units[i];
  }

  function fileTypeIconSvg(fileName) {
    var ext = "";
    if (fileName && fileName.lastIndexOf(".") !== -1) {
      ext = fileName.slice(fileName.lastIndexOf(".") + 1).toLowerCase();
    }
    if (ext === "exe" || ext === "msi" || ext === "msix") {
      return '<svg viewBox="0 -960 960 960" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M440-183v-274L200-596v274l240 139Zm80 0 240-139v-274L520-457v274Zm-40-343 237-137-237-137-237 137 237 137ZM160-252q-19-11-29.5-29T120-321v-318q0-22 10.5-40t29.5-29l280-161q19-11 40-11t40 11l280 161q19 11 29.5 29t10.5 40v318q0 22-10.5 40T800-252L520-91q-19 11-40 11t-40-11L160-252Z"/></svg>';
    }
    if (ext === "zip" || ext === "7z" || ext === "rar" || ext === "tar" || ext === "gz") {
      return '<svg viewBox="0 -960 960 960" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h240l80 80h320q33 0 56.5 23.5T880-640v400q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H447l-80-80H160v480Zm280-120h80v-80h-80v80Zm0-120h80v-80h-80v80Zm0-120h80v-80h-80v80Z"/></svg>';
    }
    if (ext === "ps1" || ext === "bat" || ext === "cmd" || ext === "sh") {
      return '<svg viewBox="0 -960 960 960" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h640q33 0 56.5 23.5T880-720v480q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H160v400Zm140-40-56-56 103-104-104-104 57-56 160 160-160 160Zm180 0v-80h240v80H480Z"/></svg>';
    }
    return '<svg viewBox="0 -960 960 960" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M240-80q-33 0-56.5-23.5T160-160v-640q0-33 23.5-56.5T240-880h320l240 240v480q0 33-23.5 56.5T720-80H240Zm280-520v-200H240v640h480v-440H520Z"/></svg>';
  }

  // ---------------------------------------------------------------------------
  // Busca: normalizacao, tokenizacao e correspondencia (funcoes puras)
  // ---------------------------------------------------------------------------

  // Normaliza para comparacao: minusculas, sem acentos e sem espacos nas pontas.
  function normalizeText(value) {
    var s = value === null || value === undefined ? "" : String(value);
    s = s.toLowerCase();
    if (typeof s.normalize === "function") {
      try {
        s = s.normalize("NFD");
      } catch (e) { /* ambiente sem NFD: segue sem remover acentos */ }
      // U+0300..U+036F = bloco Combining Diacritical Marks (equivale a \p{Diacritic}).
      s = s.replace(/[\u0300-\u036f]/g, "");
    }
    return s.replace(/^\s+|\s+$/g, "");
  }

  // Quebra a query em termos por espaco em branco, descartando tokens vazios.
  function tokenize(query) {
    if (query === null || query === undefined) return [];
    var parts = String(query).split(/\s+/);
    var out = [];
    for (var i = 0; i < parts.length; i++) {
      var t = normalizeText(parts[i]);
      if (t) out.push(t);
    }
    return out;
  }

  // Tamanho minimo do termo para valer a pena tentar subsequencia. Com 1-2 letras
  // a substring contigua ja resolve; abaixo disso a subsequencia so gera ruido.
  var SUBSEQ_MIN_LEN = 3;
  // Dispersao maxima: distancia entre o primeiro e o ultimo caractere casado.
  // Uma abreviacao real fica concentrada ("thdr" -> "Thunderbird", span 9),
  // enquanto lixo espalhado pelo haystack estoura esse limite.
  var SUBSEQ_MAX_SPAN_FACTOR = 3;

  // Quebra um texto normalizado em tokens (palavras). A subsequencia so vale
  // DENTRO DE UM MESMO TOKEN: o caso legitimo e abreviar um nome ("thdr" ->
  // "Thunderbird"), nao atravessar o haystack inteiro pegando letras soltas.
  function normalizeTokens(text) {
    var h = normalizeText(text);
    if (!h) return [];
    var parts = h.split(/[^a-z0-9]+/);
    var out = [];
    for (var i = 0; i < parts.length; i++) {
      if (parts[i]) out.push(parts[i]);
    }
    return out;
  }

  // Ordem do texto procurado nao importa: os caracteres do termo aparecem na
  // mesma sequencia, mas nao necessariamente contiguos ("thdr" -> "Thunderbird"),
  // desde que caibam num UNICO token e sem dispersao excessiva.
  function subsequenceMatch(text, term) {
    var n = normalizeText(term);
    if (!n || n.length < SUBSEQ_MIN_LEN) return false;
    if (n.length > text.length) { /* segue: text pode ser o haystack inteiro */ }
    var tokens = normalizeTokens(text);
    var maxSpan = n.length * SUBSEQ_MAX_SPAN_FACTOR;
    for (var t = 0; t < tokens.length; t++) {
      var tok = tokens[t];
      if (tok.length < n.length) continue;
      var i = 0;
      var start = -1;
      var end = -1;
      for (var j = 0; j < tok.length && i < n.length; j++) {
        if (tok.charAt(j) === n.charAt(i)) {
          if (start === -1) start = j;
          end = j;
          i++;
        }
      }
      if (i !== n.length) continue;
      if (end - start + 1 <= maxSpan) return true;
    }
    return false;
  }

  // Verdadeiro quando TODOS os termos casam no texto, em qualquer ordem.
  // Cada termo tenta primeiro a correspondencia contigua (substring) e cai
  // para a busca por subsequencia quando ela falha.
  function termMatchesText(text, term) {
    var h = normalizeText(text);
    var n = normalizeText(term);
    if (!n) return true;
    if (h.indexOf(n) !== -1) return true;
    return subsequenceMatch(h, n);
  }

  function matchTerms(text, terms) {
    if (!terms || !terms.length) return true;
    for (var i = 0; i < terms.length; i++) {
      if (!termMatchesText(text, terms[i])) return false;
    }
    return true;
  }

  // Haystack de um arquivo: name + fileName + description + category + folderPath.
  function buildSearchHaystack(f) {
    if (!f) return "";
    return [f.name || "", f.fileName || "", f.description || "", f.category || "", f.folderPath || ""].join(" ");
  }

  // Mapa indice->char do texto normalizado para o texto ORIGINAL. Normalizar com
  // NFD+remocao de diacriticos preserva o numero de code units, entao as posicoes
  // do texto normalizado valem para o original.
  function normalizeWithMap(value) {
    var raw = value === null || value === undefined ? "" : String(value);
    var map = [];
    var norm = "";
    for (var i = 0; i < raw.length; i++) {
      var ch = raw.charAt(i);
      var piece = ch;
      if (typeof piece.normalize === "function") {
        try {
          piece = piece.normalize("NFD");
        } catch (e) { /* ambiente sem NFD */ }
        piece = piece.replace(/[\u0300-\u036f]/g, "");
      }
      piece = piece.toLowerCase();
      for (var k = 0; k < piece.length; k++) {
        map.push(i);
        norm += piece.charAt(k);
      }
    }
    return { norm: norm, map: map };
  }

  // Candidatos de intervalo [start,end) no texto normalizado: ocorrencias
  // contiguas do termo ou, na falta delas, a subsequencia mais compacta.
  function searchCandidateRanges(norm, term) {
    var ranges = [];
    var from = norm.indexOf(term);
    while (from !== -1) {
      ranges.push([from, from + term.length]);
      from = norm.indexOf(term, from + 1);
    }
    if (ranges.length || !term) return ranges;

    // Fallback: percorre o texto guardando a posicao escolhida para cada
    // caractere do termo; assim temos inicio e fim reais do trecho, sem
    // depender de uma segunda busca pelo texto montado.
    var start = -1;
    var end = -1;
    var i = 0;
    for (var j = 0; j < norm.length && i < term.length; j++) {
      if (norm.charAt(j) === term.charAt(i)) {
        if (start === -1) start = j;
        end = j + 1;
        i++;
      }
    }
    if (i !== term.length || start === -1) return ranges;
    ranges.push([start, end]);
    return ranges;
  }

  function mergeRanges(ranges) {
    if (!ranges || !ranges.length) return [];
    var sorted = ranges.slice().sort(function (a, b) { return a[0] - b[0] || a[1] - b[1]; });
    var out = [[sorted[0][0], sorted[0][1]]];
    for (var i = 1; i < sorted.length; i++) {
      var last = out[out.length - 1];
      if (sorted[i][0] <= last[1]) {
        if (sorted[i][1] > last[1]) last[1] = sorted[i][1];
      } else {
        out.push([sorted[i][0], sorted[i][1]]);
      }
    }
    return out;
  }

  // Intervalos [start,end) NAO SOBREPOSTOS, mesclados, sobre o texto ORIGINAL.
  function highlightRanges(text, terms) {
    var raw = text === null || text === undefined ? "" : String(text);
    if (!raw || !terms || !terms.length) return [];
    var nm = normalizeWithMap(raw);
    var ranges = [];
    for (var i = 0; i < terms.length; i++) {
      var term = normalizeText(terms[i]);
      if (!term) continue;
      var found = searchCandidateRanges(nm.norm, term);
      for (var r = 0; r < found.length; r++) {
        var s = found[r][0];
        var e = found[r][1];
        if (s >= nm.map.length) continue;
        var last = Math.min(e, nm.map.length) - 1;
        ranges.push([nm.map[s], nm.map[last] + 1]);
      }
    }
    return mergeRanges(ranges);
  }

  // Sempre escapa o texto original (a query do usuario nunca entra crua no DOM).
  function highlightHtml(text, terms) {
    var raw = text === null || text === undefined ? "" : String(text);
    if (!raw) return "";
    var ranges = highlightRanges(raw, terms);
    if (!ranges.length) return escapeHtml(raw);
    var html = "";
    var pos = 0;
    for (var i = 0; i < ranges.length; i++) {
      var s = ranges[i][0];
      var e = ranges[i][1];
      if (s > pos) html += escapeHtml(raw.slice(pos, s));
      html += '<mark class="files-hl">' + escapeHtml(raw.slice(s, e)) + "</mark>";
      pos = e;
    }
    if (pos < raw.length) html += escapeHtml(raw.slice(pos));
    return html;
  }

  // ---------------------------------------------------------------------------
  // Pastas: derivadas de allFiles[].folderPath ("", "/", "/A", "/A/B")
  // ---------------------------------------------------------------------------

  var currentFolder = "";
  var folderIndex = null;

  function normalizeFolderPath(value) {
    var p = (value === null || value === undefined ? "" : String(value)).replace(/\\/g, "/").replace(/^\s+|\s+$/g, "");
    if (!p || p === "/") return "";
    if (p.charAt(0) !== "/") p = "/" + p;
    p = p.replace(/\/{2,}/g, "/");
    p = p.replace(/\/+$/, "");
    return p;
  }

  function folderSegments(path) {
    var p = normalizeFolderPath(path);
    if (!p) return [];
    return p.slice(1).split("/");
  }

  function folderParent(path) {
    var segs = folderSegments(path);
    if (!segs.length) return "";
    segs.pop();
    return segs.length ? "/" + segs.join("/") : "";
  }

  function folderLabel(path) {
    var segs = folderSegments(path);
    return segs.length ? segs[segs.length - 1] : "";
  }

  // Verdadeiro quando "path" e a pasta ou uma subpasta dela.
  function isInFolder(fileFolder, path) {
    var ff = normalizeFolderPath(fileFolder);
    var p = normalizeFolderPath(path);
    if (!p) return true;
    if (ff === p) return true;
    return ff.indexOf(p + "/") === 0;
  }

  // Arvore de pastas (Map nativo): filhos diretos + contagem recursiva de arquivos.
  function buildFolderTree() {
    var root = { path: "", name: "", folders: [], files: [], count: 0 };
    var index = {};
    index[""] = root;

    function ensure(path) {
      var p = normalizeFolderPath(path);
      if (index[p]) return index[p];
      var node = { path: p, name: folderLabel(p), folders: [], files: [], count: 0 };
      index[p] = node;
      var parent = ensure(folderParent(p));
      parent.folders.push(node);
      return node;
    }

    for (var i = 0; i < allFiles.length; i++) {
      var f = allFiles[i];
      var fp = (f && f.folderPath !== null && f.folderPath !== undefined && String(f.folderPath).replace(/^\s+|\s+$/g, "") !== "")
        ? normalizeFolderPath(f.folderPath)
        : "";
      var node = ensure(fp);
      node.files.push(f);
      var walk = node;
      while (walk) {
        walk.count++;
        if (!walk.path) break;
        walk = index[folderParent(walk.path)];
      }
    }

    var byName = function (a, b) { return String(a.name).localeCompare(String(b.name)); };
    root.folders.sort(byName);
    for (var key in index) {
      if (Object.prototype.hasOwnProperty.call(index, key) && index[key].folders.length > 1) {
        index[key].folders.sort(byName);
      }
    }
    return root;
  }

  // Busca um no de pasta pelo caminho (a raiz e o proprio node pai).
  function findFolderNode(root, path) {
    var segs = folderSegments(path);
    var node = root;
    for (var i = 0; i < segs.length; i++) {
      if (!node) return null;
      var next = null;
      for (var j = 0; j < node.folders.length; j++) {
        if (node.folders[j].name === segs[i]) {
          next = node.folders[j];
          break;
        }
      }
      node = next;
    }
    return node || null;
  }

  // Todos os arquivos de uma pasta, incluindo os das subpastas (mesma semantica
  // recursiva de node.count, usada em .file-folder-count).
  function collectFolderFiles(node) {
    var out = [];
    if (!node) return out;
    var stack = [node];
    while (stack.length) {
      var cur = stack.pop();
      for (var i = 0; i < cur.files.length; i++) out.push(cur.files[i]);
      for (var j = 0; j < cur.folders.length; j++) stack.push(cur.folders[j]);
    }
    return out;
  }

  // Conteudo do <nav id="filesBreadcrumb">. O CSS estiliza nav.files-breadcrumb
  // como flex container: "Início" e os segmentos intermediarios sao <button
  // class="files-crumb" data-folder-nav>; o ULTIMO segmento (pasta atual) e um
  // <span class="files-crumb" aria-current="page"> sem data-folder-nav (o CSS o
  // marca com pointer-events: none). O nav fica vazio na raiz.
  function breadcrumbHtml(path) {
    var segs = folderSegments(path);
    if (!segs.length) return "";
    var parts = [];
    parts.push('<span class="files-crumb-sep" aria-hidden="true">/</span>');
    for (var i = 0; i < segs.length; i++) {
      if (i > 0) parts.push('<span class="files-crumb-sep" aria-hidden="true">/</span>');
      if (i === segs.length - 1) {
        parts.push('<span class="files-crumb" aria-current="page">' + escapeHtml(segs[i]) + "</span>");
      } else {
        var target = "/" + segs.slice(0, i + 1).join("/");
        parts.push('<button type="button" class="files-crumb" data-folder-nav="' + escapeHtmlAttr(target) + '">' + escapeHtml(segs[i]) + "</button>");
      }
    }
    return (
      '<button type="button" class="files-crumb" data-folder-nav="">Início</button>' +
      parts.join("")
    );
  }

  function folderIconSvg() {
    return '<svg viewBox="0 -960 960 960" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h240l80 80h320q33 0 56.5 23.5T880-640v400q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H447l-80-80H160v480Z"/></svg>';
  }

  // Marcação esperada pelo CSS: li.file-folder-row > .file-folder-icon /
  // .file-folder-name / .file-folder-count. O data-folder-nav e o role/tabindex
  // sustentam o clique e o teclado delegados em #filesListContainer.
  function folderRowHtml(node) {
    var countLabel = node.count === 1 ? "1 arquivo" : node.count + " arquivos";
    return (
      '<li class="file-folder-row" data-folder-nav="' + escapeHtmlAttr(node.path) + '" role="button" tabindex="0" aria-label="Abrir pasta ' + escapeHtmlAttr(node.name) + ' (' + escapeHtmlAttr(countLabel) + ')">' +
        '<span class="file-folder-icon">' + folderIconSvg() + "</span>" +
        '<span class="file-folder-name">' + escapeHtml(node.name) + "</span>" +
        '<span class="file-folder-count">' + escapeHtml(countLabel) + "</span>" +
      "</li>"
    );
  }

  function buildProgressMarkup(f) {
    var st = progressStates[f.id];
    if (!st) return "";
    var labelName = escapeHtmlAttr(f.name || f.fileName || "arquivo");
    if (st.kind === "loading") {
      var barAttrs = st.determinate
        ? ' value="' + Number(st.percentage || 0) + '" max="100"'
        : "";
      return (
        '<progress class="file-progress-bar"' + barAttrs +
        ' aria-label="Progresso do download de ' + labelName + '"></progress>' +
        '<div class="file-progress-text">' + escapeHtml(st.text || "Preparando download...") + "</div>"
      );
    }
    if (st.kind === "done") {
      return (
        '<div class="file-progress-text">' +
          '<span class="file-progress-success">' +
            (st.verified ? "✓ Concluído e verificado (SHA-256)" : "✓ Download concluído") +
          "</span>" +
          '<span class="mono">' + escapeHtml(st.savedPath || "") + "</span>" +
          '<button type="button" class="btn subtle btn-sm" data-open-folder="' + escapeHtmlAttr(st.savedPath || "") + '">Abrir pasta</button>' +
        "</div>"
      );
    }
    if (st.kind === "error") {
      return '<div class="file-progress-text file-progress-error">' + escapeHtml(st.text || "Falha no download") + "</div>";
    }
    return "";
  }

  // O pill so fica oculto ANTES do primeiro carregamento (loadedOnce=false).
  // Depois disso ele sempre aparece: "N" quando o numero visivel e o total
  // (sem filtro) e "visiveis / total" quando ha busca ou filtro de escopo.
  function updateCountPill(visibleCount, totalCount) {
    var pill = document.getElementById("filesCountPill");
    if (!pill) return;
    if (!loadedOnce) {
      pill.classList.add("hidden");
      return;
    }
    pill.textContent = visibleCount === totalCount
      ? String(totalCount)
      : visibleCount + " / " + totalCount;
    pill.classList.remove("hidden");
  }

  // Preenche o <nav id="filesBreadcrumb"> ja existente no HTML (nunca cria
  // outro elemento). Sem trilha (raiz ou busca global achata tudo) o nav fica
  // vazio e com a classe "hidden" — em base.css ela e display:none !important.
  function renderBreadcrumb(path) {
    var nav = document.getElementById("filesBreadcrumb");
    if (!nav) return;
    var html = breadcrumbHtml(path);
    nav.innerHTML = html;
    if (html) {
      nav.classList.remove("hidden");
    } else {
      nav.classList.add("hidden");
    }
  }

  function renderLoadingSkeleton() {
    renderBreadcrumb("");
    var container = document.getElementById("filesListContainer");
    if (!container) return;
    container.innerHTML =
      '<li class="files-skeleton-card" aria-hidden="true"></li>' +
      '<li class="files-skeleton-card" aria-hidden="true"></li>' +
      '<li class="files-skeleton-card" aria-hidden="true"></li>';
  }

  function showErrorBanner(msg) {
    var errEl = document.getElementById("filesErrorBanner");
    if (!errEl) return;
    if (!msg) {
      errEl.classList.add("hidden");
      errEl.innerHTML = "";
      return;
    }
    errEl.innerHTML =
      "<span>" + escapeHtml(msg) + "</span>" +
      '<button type="button" class="btn subtle btn-sm" id="filesRetryBtn">Tentar novamente</button>';
    errEl.classList.remove("hidden");
    var retryBtn = document.getElementById("filesRetryBtn");
    if (retryBtn) {
      retryBtn.addEventListener("click", function () { loadAgentFiles(true); });
    }
  }

  function renderFiles() {
    var container = document.getElementById("filesListContainer");
    if (!container) return;

    var searchEl = document.getElementById("filesSearchInput");
    var scopeEl = document.getElementById("filesScopeFilter");
    var sortEl = document.getElementById("filesSortSelect");

    var terms = tokenize(searchEl ? searchEl.value : "");
    var scopeVal = scopeEl ? scopeEl.value : "";
    var sortVal = sortEl ? sortEl.value : "name_asc";
    var termKey = terms.join(" ");

    // Busca com termo ativo = resultados achatados de TODAS as pastas (global).
    var globalSearch = terms.length > 0;
    if (!folderIndex) folderIndex = buildFolderTree();
    var baseFolder = currentFolder;
    var baseNode = currentFolder ? findFolderNode(folderIndex, currentFolder) : folderIndex;
    if (!baseNode) {
      // Path inexistente: cai para a raiz E zera o estado, para que currentFolder
      // nunca fique com um valor que a tela nao representa (deep-link/historico).
      currentFolder = "";
      baseFolder = "";
      baseNode = folderIndex;
    }

    var filtered = [];
    if (globalSearch) {
      for (var gi = 0; gi < allFiles.length; gi++) {
        var gf = allFiles[gi];
        if (scopeVal !== "" && String(gf.scope) !== scopeVal) continue;
        var gHay = buildSearchHaystack(gf);
        if (!matchTerms(gHay, terms)) continue;
        filtered.push({
          file: gf,
          srcFolder: normalizeFolderPath(gf.folderPath),
          terms: terms,
          isGlobal: true
        });
      }
    } else if (scopeVal !== "") {
      // Filtro de escopo sem busca: na raiz os arquivos vivem dentro das pastas,
      // entao varrer so os arquivos DIRETOS devolveria 0 e a tela diria "0 / 2"
      // mesmo havendo arquivos do escopo pedido. O escopo e um filtro GLOBAL,
      // logo ele acha em todas as pastas (mesma semantica da busca).
      var scopeFiles = collectFolderFiles(baseNode);
      for (var si = 0; si < scopeFiles.length; si++) {
        var sf = scopeFiles[si];
        if (String(sf.scope) !== scopeVal) continue;
        filtered.push({
          file: sf,
          srcFolder: normalizeFolderPath(sf.folderPath),
          terms: [],
          isGlobal: true
        });
      }
    } else {
      for (var li = 0; li < baseNode.files.length; li++) {
        var lf = baseNode.files[li];
        filtered.push({ file: lf, srcFolder: baseFolder, terms: [], isGlobal: false });
      }
    }

    var viewKey = [baseFolder, scopeVal, sortVal, termKey].join("\u0000");
    for (var ri = 0; ri < filtered.length; ri++) {
      var hit = filtered[ri];
      hit.folderLabel = hit.srcFolder ? hit.srcFolder : "Início";
      if (!hit.file.__hit || hit.file.__hit.viewKey !== viewKey) {
        hit.file.__hit = { viewKey: viewKey, terms: terms, isGlobal: hit.isGlobal, folderLabel: hit.folderLabel };
      }
    }

    filtered.sort(function (a, b) {
      var fa = a.file;
      var fb = b.file;
      if (globalSearch) {
        var byFolder = a.srcFolder.localeCompare(b.srcFolder);
        if (byFolder !== 0) return byFolder;
      }
      if (sortVal === "size_desc") return (fb.sizeBytes || 0) - (fa.sizeBytes || 0);
      if (sortVal === "size_asc") return (fa.sizeBytes || 0) - (fb.sizeBytes || 0);
      return String(fa.name || fa.fileName || "").localeCompare(String(fb.name || fb.fileName || ""));
    });

    // Contagem do pill COERENTE com .file-folder-count (que e recursivo): a raiz
    // representa o catalogo inteiro, entao o visivel e o proprio total e o pill
    // mostra o total ("2" em vez de "0 / 2"). Dentro de uma pasta, o visivel e o
    // total recursivo daquela pasta (casando com a contagem da linha de pasta) e,
    // se houver filtro de escopo, mostramos "filtrados / total". Com busca ativa
    // mantemos "achados / total".
    var scopedTotal = 0;
    if (!globalSearch && scopeVal !== "") {
      var nodeFiles = collectFolderFiles(baseNode);
      for (var ci = 0; ci < nodeFiles.length; ci++) {
        if (String(nodeFiles[ci].scope) === scopeVal) scopedTotal++;
      }
    }
    // Sem filtro, "visiveis" e o numero que a tela representa:
    //  - na raiz, as PASTAS sao exibidas como linhas em vez dos arquivos, entao
    //    nao ha arquivos diretos, mas a tela representa o CATALOGO INTEIRO — o
    //    visivel e o total e o pill mostra "2" em vez do enganoso "0 / 2";
    //  - dentro de uma pasta, a tela mostra as SUBPASTAS + os arquivos diretos e
    //    a linha da pasta exibe node.count (recursivo); o visivel segue a mesma
    //    semantica para nao contradizer a linha ("2 arquivos" vs pill "1").
    // Com filtro de escopo o universo e o total recursivo e o visivel e o que
    // sobrou do filtro, logo o par vira "filtrados / total".
    var folderTotal = baseFolder ? baseNode.count : allFiles.length;
    var pillLimit = globalSearch ? allFiles.length : folderTotal;
    var pillVisible = (globalSearch || scopeVal !== "") ? filtered.length : folderTotal;
    updateCountPill(pillVisible, pillLimit);

    // O breadcrumb vive no nav#filesBreadcrumb (fora da lista). Em busca ativa
    // os resultados sao achatados de todas as pastas, entao nao ha trilha.
    renderBreadcrumb((globalSearch || scopeVal !== "") ? "" : baseFolder);
    // Subpastas da pasta atual (so existem quando nao ha busca ativa).
    var visibleFolders = (globalSearch || scopeVal !== "") ? [] : baseNode.folders;

    // O estado vazio so vale quando nao ha NADA para mostrar. Uma pasta sem
    // arquivos diretos, mas com subpastas, ainda e uma tela navegavel.
    var guard = false;
    var guardMsg = "";
    if (!allFiles.length) {
      guard = true;
      guardMsg = "Nenhum arquivo disponível para este equipamento.";
    } else if (!filtered.length && !visibleFolders.length) {
      guard = true;
      guardMsg = globalSearch
        ? "Nenhum arquivo corresponde à busca."
        : "Nenhum arquivo nesta pasta.";
    }
    if (guard) {
      var hasActiveFilter = !!(globalSearch || scopeVal !== "");
      // Com catalogo GENUINAMENTE vazio nao ha o que limpar nem para onde ir:
      // "Ir para o inicio" nao produziria efeito visivel (ja estamos na raiz).
      // Nesse caso fica so a mensagem; o botao de limpar continua quando ha
      // busca/escopo ativo.
      var emptyAction = "";
      if (hasActiveFilter) {
        emptyAction = '<button type="button" class="btn subtle btn-sm" id="filesClearFiltersBtn">Limpar filtros</button>';
      } else if (allFiles.length) {
        emptyAction = '<button type="button" class="btn subtle btn-sm" id="filesGoHomeBtn">Ir para o início</button>';
      }
      container.innerHTML =
        '<li class="files-empty-state">' +
          '<svg viewBox="0 -960 960 960" width="28" height="28" fill="currentColor" aria-hidden="true" focusable="false"><path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h240l80 80h320q33 0 56.5 23.5T880-640v400q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H447l-80-80H160v480Z"/></svg>' +
          "<div>" + escapeHtml(guardMsg) + "</div>" +
          emptyAction +
        "</li>";
      var clearBtn = document.getElementById("filesClearFiltersBtn");
      if (clearBtn) {
        clearBtn.addEventListener("click", function () {
          // Nao existe mais select de pasta (filesFolderFilter saiu do HTML):
          // limpar filtros = sem busca, sem escopo e de volta para a raiz.
          if (searchEl) searchEl.value = "";
          if (scopeEl) scopeEl.value = "";
          currentFolder = "";
          renderFiles();
        });
      }
      var homeBtn = document.getElementById("filesGoHomeBtn");
      if (homeBtn) {
        homeBtn.addEventListener("click", function () {
          currentFolder = "";
          renderFiles();
        });
      }
      return;
    }

    var markup = "";
    if (visibleFolders.length) {
      markup += visibleFolders.map(folderRowHtml).join("");
    }
    markup += filtered
      .map(function (row) {
        var f = row.file;
        var hit = f.__hit || null;
        var terms = hit ? hit.terms : [];
        var meta = scopeMeta[f.scope] || scopeMeta[0];
        var displayName = f.name || f.fileName || "Arquivo";
        var isBusy = !!downloadingIds[f.id];
        var disAttr = isBusy ? " disabled" : "";
        return (
          '<li class="file-card" data-file-id="' + escapeHtmlAttr(f.id) + '">' +
            '<div class="file-card-main">' +
              '<div class="file-card-icon">' + fileTypeIconSvg(f.fileName) + "</div>" +
              '<div class="file-card-body">' +
                '<div class="file-card-title-row">' +
                  '<strong class="file-card-title">' + highlightHtml(displayName, terms) + "</strong>" +
                  '<span class="file-scope-badge ' + meta.cls + '">' + escapeHtml(meta.label) + "</span>" +
                  (hit && hit.isGlobal ? '<span class="badge badge-muted" title="Pasta de origem">' + escapeHtml(hit.folderLabel) + "</span>" : "") +
                  (f.category ? '<span class="badge badge-muted">' + escapeHtml(f.category) + "</span>" : "") +
                "</div>" +
                '<div class="file-card-meta">' +
                  '<span class="file-card-filename">' + highlightHtml(f.fileName, terms) + "</span>" +
                  '<span aria-hidden="true">•</span>' +
                  "<span>" + formatFileSize(f.sizeBytes) + "</span>" +
                  (f.sha256
                    ? '<button type="button" class="file-hash-btn" data-copy-sha="' + escapeHtmlAttr(f.sha256) + '" aria-label="Copiar SHA-256 de ' + escapeHtmlAttr(displayName) + '">SHA-256: ' + escapeHtml(f.sha256.slice(0, 10)) + "…</button>"
                    : "") +
                "</div>" +
                (f.description ? '<div class="file-card-desc">' + highlightHtml(f.description, terms) + "</div>" : "") +
                '<div class="file-card-progress" id="fileProgress-' + escapeHtmlAttr(f.id) + '">' + buildProgressMarkup(f) + "</div>" +
              "</div>" +
            "</div>" +
            '<div class="file-card-actions">' +
              '<button type="button" class="btn primary btn-sm" data-file-dl="' + escapeHtmlAttr(f.id) + '" data-file-name="' + escapeHtmlAttr(f.fileName) + '" aria-label="Baixar ' + escapeHtmlAttr(displayName) + '"' + disAttr + ">Baixar</button>" +
              '<button type="button" class="btn subtle btn-sm" data-file-saveas="' + escapeHtmlAttr(f.id) + '" data-file-name="' + escapeHtmlAttr(f.fileName) + '" aria-label="Salvar ' + escapeHtmlAttr(displayName) + ' como"' + disAttr + ">Salvar como</button>" +
            "</div>" +
          "</li>"
        );
      })
      .join("");

    container.innerHTML = markup;
  }

  function updateProgressDom(fileID) {
    var prog = document.getElementById("fileProgress-" + fileID);
    if (!prog) return;
    var fileObj = null;
    for (var i = 0; i < allFiles.length; i++) {
      if (allFiles[i].id === fileID) {
        fileObj = allFiles[i];
        break;
      }
    }
    prog.innerHTML = buildProgressMarkup(fileObj || { id: fileID, name: fileID });
  }

  function navigateToFolder(path) {
    currentFolder = normalizeFolderPath(path);
    renderFiles();
    var scroller = document.getElementById("filesView");
    if (scroller && typeof scroller.scrollIntoView === "function") {
      scroller.scrollIntoView({ block: "nearest" });
    }
  }

  async function loadAgentFiles(force) {
    if (loadedOnce && !force) return;
    var banner = document.getElementById("filesStatusBanner");
    showErrorBanner("");
    if (banner) banner.textContent = "Carregando arquivos...";
    if (!loadedOnce) renderLoadingSkeleton();

    try {
      var api = typeof appApi === "function" ? appApi() : null;
      if (!api || typeof api.ListAgentFiles !== "function") {
        throw new Error("Binding nativo de arquivos indisponível. Atualize os bindings ou reinicie o aplicativo.");
      }
      var list = await api.ListAgentFiles();
      allFiles = Array.isArray(list) ? list : [];
      loadedOnce = true;
      folderIndex = buildFolderTree();
      if (currentFolder && !findFolderNode(folderIndex, currentFolder)) currentFolder = "";
      if (banner) {
        banner.textContent = allFiles.length === 1
          ? "1 arquivo disponível."
          : allFiles.length + " arquivos disponíveis.";
      }
      renderFiles();
    } catch (err) {
      var msg = err && err.message ? err.message : String(err);
      if (banner) banner.textContent = "";
      showErrorBanner("Erro ao carregar arquivos: " + msg);
      if (!loadedOnce) {
        var container = document.getElementById("filesListContainer");
        if (container) container.innerHTML = "";
      }
    }
  }

  function setFileButtonsDisabled(fileID, disabled) {
    var container = document.getElementById("filesListContainer");
    if (!container) return;
    var btns = container.querySelectorAll("button");
    for (var i = 0; i < btns.length; i++) {
      var b = btns[i];
      if (b.dataset.fileDl === fileID || b.dataset.fileSaveas === fileID) {
        b.disabled = disabled;
      }
    }
  }

  async function triggerDownload(fileID, fileName, chooseLocation) {
    if (downloadingIds[fileID]) return;
    downloadingIds[fileID] = true;
    setFileButtonsDisabled(fileID, true);
    progressStates[fileID] = { kind: "loading", determinate: false, text: "Preparando download..." };
    updateProgressDom(fileID);

    var statusBanner = document.getElementById("filesStatusBanner");
    try {
      var api = typeof appApi === "function" ? appApi() : null;
      if (!api || typeof api.DownloadAgentFile !== "function") {
        throw new Error("Binding de download indisponível.");
      }
      var res = await api.DownloadAgentFile(fileID, fileName, !!chooseLocation);
      progressStates[fileID] = {
        kind: "done",
        savedPath: res && res.savedPath ? res.savedPath : "",
        verified: !!(res && res.verified)
      };
      updateProgressDom(fileID);
      if (statusBanner) {
        statusBanner.textContent = "Download concluído: " + fileName;
      }
      if (typeof showToast === "function") {
        showToast("Download concluído: " + fileName, "success");
      }
    } catch (err) {
      var errMsg = err && err.message ? err.message : String(err);
      if (errMsg.toLowerCase().indexOf("cancelado") !== -1) {
        delete progressStates[fileID];
      } else {
        progressStates[fileID] = { kind: "error", text: "Falha: " + errMsg };
        if (statusBanner) {
          statusBanner.textContent = "Erro no download de " + fileName + ": " + errMsg;
        }
      }
      updateProgressDom(fileID);
    } finally {
      delete downloadingIds[fileID];
      setFileButtonsDisabled(fileID, false);
    }
  }

  function handleProgressEvent(d) {
    if (!d || !d.fileId || d.done) return;
    var pct = typeof d.percentage === "number" ? d.percentage : 0;
    var totalStr = d.total > 0 ? " / " + formatFileSize(d.total) : "";
    progressStates[d.fileId] = {
      kind: "loading",
      determinate: d.total > 0,
      percentage: pct,
      text: "Baixando: " + pct + "% (" + formatFileSize(d.written) + totalStr + ")"
    };
    updateProgressDom(d.fileId);
  }

  window.loadAgentFiles = loadAgentFiles;

  document.addEventListener("DOMContentLoaded", function () {
    var refreshBtn = document.getElementById("filesRefreshBtn");
    var searchEl = document.getElementById("filesSearchInput");
    var scopeEl = document.getElementById("filesScopeFilter");
    var sortEl = document.getElementById("filesSortSelect");
    var container = document.getElementById("filesListContainer");

    if (refreshBtn) refreshBtn.addEventListener("click", function () { loadAgentFiles(true); });
    if (searchEl) searchEl.addEventListener("input", renderFiles);
    if (scopeEl) scopeEl.addEventListener("change", renderFiles);
    if (sortEl) sortEl.addEventListener("change", renderFiles);

    // O breadcrumb vive em <nav id="filesBreadcrumb">, IRMAO da <ul> da lista,
    // entao a delegacao precisa ser registrada nos DOIS elementos — senao clicar
    // em "Início"/nos segmentos nao faz nada e o usuario fica preso na pasta.
    // Os botoes de arquivo (Baixar/Salvar como/SHA/Abrir pasta) seguem apenas no
    // container: o breadcrumb so contem itens de pasta.
    var breadcrumbEl = document.getElementById("filesBreadcrumb");
    var handleFolderNavClick = function (ev) {
      if (!ev.target || !ev.target.closest) return;
      var navEl = ev.target.closest("[data-folder-nav]");
      if (!navEl) return;
      navigateToFolder(navEl.getAttribute("data-folder-nav") || "");
    };
    if (breadcrumbEl) breadcrumbEl.addEventListener("click", handleFolderNavClick);

    if (container) {
      container.addEventListener("click", function (ev) {
        if (!ev.target || !ev.target.closest) return;
        var navEl = ev.target.closest("[data-folder-nav]");
        if (navEl) {
          navigateToFolder(navEl.getAttribute("data-folder-nav") || "");
          return;
        }
        var btn = ev.target.closest("button");
        if (!btn) return;
        if (btn.dataset.fileDl) {
          triggerDownload(btn.dataset.fileDl, btn.dataset.fileName || "arquivo", false);
        } else if (btn.dataset.fileSaveas) {
          triggerDownload(btn.dataset.fileSaveas, btn.dataset.fileName || "arquivo", true);
        } else if (btn.dataset.openFolder) {
          var api = typeof appApi === "function" ? appApi() : null;
          if (api && typeof api.OpenDownloadedFileFolder === "function") {
            api.OpenDownloadedFileFolder(btn.dataset.openFolder);
          }
        } else if (btn.dataset.copySha) {
          var sha = btn.dataset.copySha;
          if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
            navigator.clipboard.writeText(sha).then(function () {
              if (typeof showToast === "function") showToast("SHA-256 copiado.", "info");
            }).catch(function () {});
          }
        }
      });
    }

    if (window.wails && typeof window.wails.on === "function") {
      window.wails.on("files:download-progress", handleProgressEvent);
    } else if (window.wails && window.wails.Events && typeof window.wails.Events.On === "function") {
      window.wails.Events.On("files:download-progress", function (ev) {
        handleProgressEvent(ev && ev.data ? ev.data : ev);
      });
    }
  });

  // Acessibilidade: linhas de pasta tambem abrem com Enter/Espaco.
  document.addEventListener("DOMContentLoaded", function () {
    var handleFolderNavKey = function (ev) {
      if (!ev || (ev.key !== "Enter" && ev.key !== " ")) return;
      var el = ev.target && ev.target.closest ? ev.target.closest("[data-folder-nav]") : null;
      if (!el) return;
      ev.preventDefault();
      navigateToFolder(el.getAttribute("data-folder-nav") || "");
    };
    // Mesma delegacao nos dois elementos (linhas de pasta na lista e crumbs no nav).
    var container = document.getElementById("filesListContainer");
    var breadcrumbEl = document.getElementById("filesBreadcrumb");
    if (container) container.addEventListener("keydown", handleFolderNavKey);
    if (breadcrumbEl) breadcrumbEl.addEventListener("keydown", handleFolderNavKey);
  });

  // Funcoes puras expostas para teste automatizado (sem side effects de DOM).
  window.__filesSearchInternals = {
    normalizeText: normalizeText,
    tokenize: tokenize,
    subsequenceMatch: subsequenceMatch,
    termMatchesText: termMatchesText,
    matchTerms: matchTerms,
    buildSearchHaystack: buildSearchHaystack,
    highlightRanges: highlightRanges,
    highlightHtml: highlightHtml,
    buildFolderTree: buildFolderTree,
    findFolderNode: findFolderNode,
    normalizeFolderPath: normalizeFolderPath,
    getCurrentFolder: function () { return currentFolder; },
    getFolderIndex: function () { return folderIndex; },
    setFiles: function (list) { allFiles = Array.isArray(list) ? list : []; folderIndex = buildFolderTree(); currentFolder = ""; },
    // Simula um carregamento completo (usado pelos testes do pill/contadores).
    loadIntoUi: function (list) { allFiles = Array.isArray(list) ? list : []; loadedOnce = true; folderIndex = buildFolderTree(); currentFolder = ""; renderFiles(); },
    renderFiles: renderFiles
  };
})();