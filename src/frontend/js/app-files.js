"use strict";

(function () {
  var allFiles = [];
  var loadedOnce = false;
  var downloadingIds = {};
  var progressStates = {};
  var downloadSpeedTrack = {};
  var loadRequestSeq = 0;
  var searchDebounceTimer = null;

  function tr(key, fallback, replacements) {
    if (typeof window !== "undefined" && typeof window.translate === "function") {
      var out = window.translate(key, replacements);
      if (out && out !== key) return out;
    }
    if (!replacements) return fallback;
    return String(fallback).replace(/\{([a-zA-Z0-9_]+)\}/g, function (_m, tok) {
      return replacements[tok] !== undefined && replacements[tok] !== null ? String(replacements[tok]) : "";
    });
  }

  function getScopeMeta(scope) {
    var key = scope === null || scope === undefined ? "0" : String(scope);
    if (key === "1" || key === "Client") {
      return { label: tr("files.scopeClient", "Cliente"), cls: "file-scope-client" };
    }
    if (key === "2" || key === "Site") {
      return { label: tr("files.scopeSite", "Site"), cls: "file-scope-site" };
    }
    return { label: tr("files.scopeGlobal", "Global"), cls: "file-scope-global" };
  }

  // Tamanho confiavel = numero finito >= 0. null/undefined/""/NaN/negativo = desconhecido.
  // Serve para NAO afirmar "0 B" quando a API simplesmente nao mandou o tamanho
  // (o que pareceria arquivo vazio/corrompido); o "0 B" continua valendo para 0 real.
  function hasKnownSize(bytes) {
    if (bytes === null || bytes === undefined || bytes === "") return false;
    var n = Number(bytes);
    return isFinite(n) && n >= 0;
  }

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

  // ---------------------------------------------------------------------------
  // Icones por TIPO de arquivo
  // Mesmo padrao de app-screenshot.js:95-110 (dicionario { vb, body } + builder).
  // A categoria vem da EXTENSAO do fileName e sai tambem como data-file-kind no
  // .file-card-icon, para o CSS colorir por tipo.
  // ---------------------------------------------------------------------------

  // EXTENSAO (sem ponto, minuscula) -> CATEGORIA.
  var FILE_EXT_KIND = {
    pdf: "pdf",

    doc: "documento", docx: "documento", odt: "documento", rtf: "documento",
    txt: "documento", md: "documento", log: "documento", tex: "documento",

    xls: "planilha", xlsx: "planilha", ods: "planilha", csv: "planilha",
    tsv: "planilha", xlsm: "planilha",

    ppt: "apresentacao", pptx: "apresentacao", odp: "apresentacao",

    png: "imagem", jpg: "imagem", jpeg: "imagem", gif: "imagem", bmp: "imagem",
    webp: "imagem", svg: "imagem", ico: "imagem", tif: "imagem", tiff: "imagem",
    heic: "imagem", avif: "imagem", raw: "imagem",

    mp4: "video", avi: "video", mkv: "video", mov: "video", wmv: "video",
    webm: "video", m4v: "video", mpg: "video", mpeg: "video", flv: "video",

    mp3: "audio", wav: "audio", flac: "audio", ogg: "audio", m4a: "audio",
    aac: "audio", wma: "audio", opus: "audio", mid: "audio", midi: "audio",

    zip: "compactado", "7z": "compactado", rar: "compactado", tar: "compactado",
    gz: "compactado", tgz: "compactado", bz2: "compactado", xz: "compactado",
    iso: "compactado", cab: "compactado", lz: "compactado", zst: "compactado",

    exe: "instalador", msi: "instalador", msix: "instalador", appx: "instalador",
    msixbundle: "instalador", appxbundle: "instalador",

    ps1: "script", psm1: "script", bat: "script", cmd: "script", sh: "script",
    py: "script", js: "script", mjs: "script", cjs: "script", ts: "script",
    json: "script", xml: "script", yml: "script", yaml: "script", sql: "script",
    html: "script", htm: "script", css: "script", vbs: "script", reg: "script",
    c: "script", h: "script", cpp: "script", cs: "script", java: "script",
    go: "script", rb: "script", php: "script", pl: "script", lua: "script",

    ttf: "fonte", otf: "fonte", woff: "fonte", woff2: "fonte", eot: "fonte",

    db: "banco", sqlite: "banco", sqlite3: "banco",
    mdf: "banco", ldf: "banco", bak: "banco",
    accdb: "banco", mdb: "banco",

    sys: "sistema", dll: "sistema", ocx: "sistema", inf: "sistema",
    drv: "sistema", vxd: "sistema", cpl: "sistema"
  };

  // Dicionario de icones por categoria (mesmo formato de SCREENSHOT_ICONS).
  var FILE_ICONS = {
    pdf: { vb: "0 -960 960 960", body: '<path d="M360-320h60v-80h40q25 0 42.5-17.5T520-460v-40q0-25-17.5-42.5T460-560H360v240Zm60-140v-40h40v40h-40Zm140 140h60v-80h40v-60h-40v-40h40v-60h-100v240Zm-360 0h60v-80h40v-60h-40v-40h40v-60H200v240ZM240-80q-33 0-56.5-23.5T160-160v-640q0-33 23.5-56.5T240-880h320l240 240v480q0 33-23.5 56.5T720-80H240Zm280-520v-200H240v640h480v-440H520ZM240-800v200-200 640-640Z" fill="currentColor" />' },
    documento: { vb: "0 -960 960 960", body: '<path d="M240-80q-33 0-56.5-23.5T160-160v-640q0-33 23.5-56.5T240-880h320l240 240v480q0 33-23.5 56.5T720-80H240Zm280-520v-200H240v640h480v-440H520ZM280-240h400v-80H280v80Zm0-160h400v-80H280v80Zm0-160h240v-80H280v80Z" fill="currentColor" />' },
    planilha: { vb: "0 -960 960 960", body: '<path d="M200-120q-33 0-56.5-23.5T120-200v-560q0-33 23.5-56.5T200-840h560q33 0 56.5 23.5T840-760v560q0 33-23.5 56.5T760-120H200Zm0-80h560v-120H640v120h-80v-120H440v120h-80v-120H200v120Zm0-200h160v-120H200v120Zm240 0h80v-120h-80v120Zm160 0h160v-120H600v120ZM200-600h160v-160H200v160Zm240 0h80v-160h-80v160Zm160 0h160v-160H600v160Z" fill="currentColor" />' },
    apresentacao: { vb: "0 -960 960 960", body: '<path d="M200-120q-33 0-56.5-23.5T120-200v-560q0-33 23.5-56.5T200-840h560q33 0 56.5 23.5T840-760v560q0 33-23.5 56.5T760-120H520v40h-80v-40H200Zm0-80h560v-360H200v360Zm120-80h120v-80H320v80Zm0-120h320v-80H320v80Zm0-120h320v-80H320v80Z" fill="currentColor" />' },
    imagem: { vb: "0 -960 960 960", body: '<path d="M200-120q-33 0-56.5-23.5T120-200v-560q0-33 23.5-56.5T200-840h560q33 0 56.5 23.5T840-760v560q0 33-23.5 56.5T760-120H200Zm0-80h560v-560H200v560Zm40-80h480L570-480 450-320l-90-120-120 160Zm120-360q25 0 42.5-17.5T380-620q0-25-17.5-42.5T320-680q-25 0-42.5 17.5T260-620q0 25 17.5 42.5T320-560Z" fill="currentColor" />' },
    video: { vb: "0 -960 960 960", body: '<path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h480q33 0 56.5 23.5T720-720v180l160-160v440L720-420v180q0 33-23.5 56.5T640-160H160Zm0-80h480v-480H160v480Zm200 40 200-120-200-120v240Z" fill="currentColor" />' },
    audio: { vb: "0 -960 960 960", body: '<path d="M400-120q-66 0-113-47t-47-113q0-66 47-113t113-47q23 0 42.5 5.5T480-418v-422h280v160H560v400q0 66-47 113t-113 47Zm0-80q33 0 56.5-23.5T480-280q0-33-23.5-56.5T400-360q-33 0-56.5 23.5T320-280q0 33 23.5 56.5T400-200Z" fill="currentColor" />' },
    compactado: { vb: "0 -960 960 960", body: '<path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h240l80 80h320q33 0 56.5 23.5T880-640v400q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H447l-80-80H160v480Zm280-120h80v-80h-80v80Zm0-120h80v-80h-80v80Zm0-120h80v-80h-80v80Z" fill="currentColor" />' },
    instalador: { vb: "0 -960 960 960", body: '<path d="M440-183v-274L200-596v274l240 139Zm80 0 240-139v-274L520-457v274Zm-40-343 237-137-237-137-237 137 237 137ZM160-252q-19-11-29.5-29T120-321v-318q0-22 10.5-40t29.5-29l280-161q19-11 40-11t40 11l280 161q19 11 29.5 29t10.5 40v318q0 22-10.5 40T800-252L520-91q-19 11-40 11t-40-11L160-252Z" fill="currentColor" />' },
    script: { vb: "0 -960 960 960", body: '<path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h640q33 0 56.5 23.5T880-720v480q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H160v400Zm140-40-56-56 103-104-104-104 57-56 160 160-160 160Zm180 0v-80h240v80H480Z" fill="currentColor" />' },
    fonte: { vb: "0 -960 960 960", body: '<path d="M120-160v-130l277-510h166l277 510v130H680v-130H280v130H120Zm200-210h320L480-730 320-370Z" fill="currentColor" />' },
    banco: { vb: "0 -960 960 960", body: '<path d="M480-800q-121 0-200.5 26T200-720q0 28 79.5 54T480-640q121 0 200.5-26T760-720q0-28-79.5-54T480-800Zm0 200q-121 0-200.5-26T200-680v120q0 28 79.5 54T480-480q121 0 200.5-26T760-560v-120q-79.5 26-200.5 26t-200.5-26T200-680Zm0 200q-121 0-200.5-26T200-480v120q0 28 79.5 54T480-280q121 0 200.5-26T760-360v-120q-79.5 26-200.5 26t-200.5-26T200-480Zm0 200q-121 0-200.5-26T200-280v40q0 28 79.5 54T480-160q121 0 200.5-26T760-240v-40q-79.5 26-200.5 26t-200.5-26T200-280Z" fill="currentColor" />' },
    sistema: { vb: "0 -960 960 960", body: '<path d="m370-80-16-128q-13-5-24.5-12T307-235l-119 50L78-375l103-78q-1-7-1-13.5v-27q0-6.5 1-13.5L78-585l110-190 119 50q11-8 23-15t24-12l16-128h220l16 128q13 5 24.5 12t22.5 15l119-50 110 190-103 78q1 7 1 13.5v27q0 6.5-1 13.5l103 78-110 190-119-50q-11 8-23 15t-24 12L590-80H370Zm110-80h101l15-118q23-6 43-19t37-30l110 46 51-88-97-73q4-14 4-28t-4-28l97-73-51-88-110 46q-17-17-37-30t-43-19l-15-118H480l-15 118q-23 6-43 19t-37 30l-110-46-51 88 97 73q-4 14-4 28t4 28l-97 73 51 88 110-46q17 17 37 30t43 19l15 118Zm50-200q42 0 71-29t29-71q0-42-29-71t-71-29q-42 0-71 29t-29 71q0 42 29 71t71 29Z" fill="currentColor" />' },
    generico: { vb: "0 -960 960 960", body: '<path d="M240-80q-33 0-56.5-23.5T160-160v-640q0-33 23.5-56.5T240-880h320l240 240v480q0 33-23.5 56.5T720-80H240Zm280-520v-200H240v640h480v-440H520Z" fill="currentColor" />' }
  };

  // Ultima extensao do nome (case-insensitive). "foo.tar.gz" -> "gz".
  function fileExtension(fileName) {
    if (!fileName) return "";
    // O fileName vem da API e pode trazer espaco/TAB sobrando no fim ("nome.exe "),
    // que faria a ultima extensao nao ser encontrada e o icone cair no generico.
    var name = String(fileName).replace(/^\s+|\s+$/g, "");
    var slash = Math.max(name.lastIndexOf("/"), name.lastIndexOf("\\"));
    if (slash !== -1) name = name.slice(slash + 1);
    var dot = name.lastIndexOf(".");
    if (dot <= 0 || dot === name.length - 1) return "";
    return name.slice(dot + 1).toLowerCase();
  }

  // Categoria de icone do arquivo. Sempre devolve uma categoria conhecida.
  function fileIconCategory(fileName) {
    var kind = FILE_EXT_KIND[fileExtension(fileName)];
    return kind || "generico";
  }

  function fileIconKinds() {
    var out = [];
    for (var key in FILE_ICONS) {
      if (Object.prototype.hasOwnProperty.call(FILE_ICONS, key)) out.push(key);
    }
    return out;
  }

  // Mesmo contrato do builder de app-screenshot.js: viewBox do dicionario,
  // width/height fixos (o CSS dimensiona) e currentColor nos paths.
  function fileIconSvg(kind, size) {
    var icon = FILE_ICONS[kind] || FILE_ICONS.generico;
    var px = Number(size) || 20;
    return '<svg viewBox="' + icon.vb + '" width="' + px + '" height="' + px + '" fill="none" aria-hidden="true" focusable="false">' + icon.body + "</svg>";
  }

  // Icone inline do botao "Salvar como" (mesmo padrao dos demais SVGs do arquivo).
  function saveAsIconSvg() {
    return '<svg viewBox="0 -960 960 960" width="15" height="15" fill="currentColor" aria-hidden="true" focusable="false"><path d="M480-320 280-520l56-58 104 104v-326h80v326l104-104 56 58-200 200ZM240-160q-33 0-56.5-23.5T160-240v-120h80v120h480v-120h80v120q0 33-23.5 56.5T720-160H240Z"/></svg>';
  }

  // Mantem a assinatura antiga: usada no card e devolve string SVG.
  function fileTypeIconSvg(fileName) {
    return fileIconSvg(fileIconCategory(fileName), 20);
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
  // contiguas do termo ou, na falta delas, a subsequencia dentro de um unico
  // token respeitando SUBSEQ_MIN_LEN e SUBSEQ_MAX_SPAN_FACTOR.
  function searchCandidateRanges(norm, term) {
    var ranges = [];
    var from = norm.indexOf(term);
    while (from !== -1) {
      ranges.push([from, from + term.length]);
      from = norm.indexOf(term, from + 1);
    }
    if (ranges.length || !term || term.length < SUBSEQ_MIN_LEN) return ranges;

    var maxSpan = term.length * SUBSEQ_MAX_SPAN_FACTOR;
    var tokenRe = /[a-z0-9]+/g;
    var match;
    while ((match = tokenRe.exec(norm)) !== null) {
      var tok = match[0];
      if (tok.length < term.length) continue;
      var i = 0;
      var start = -1;
      var end = -1;
      for (var j = 0; j < tok.length && i < term.length; j++) {
        if (tok.charAt(j) === term.charAt(i)) {
          if (start === -1) start = j;
          end = j + 1;
          i++;
        }
      }
      if (i === term.length && start !== -1 && (end - start) <= maxSpan) {
        ranges.push([match.index + start, match.index + end]);
        break;
      }
    }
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

  // Modo de exibicao: "list" (padrao) ou "grid". So muda uma CLASSE no container
  // (#filesListContainer.is-list / .is-grid); o CSS do outro agente cuida do layout
  // e a marcacao dos itens e a MESMA nos dois modos.
  var VIEW_MODE_KEY = "discovery.files.viewMode";
  var SORT_MODE_KEY = "discovery.files.sortMode";
  var viewMode = "list";
  var sortMode = "name_asc";

  function normalizeViewMode(value) {
    return value === "grid" ? "grid" : "list";
  }

  function normalizeSortMode(value) {
    if (value === "size_desc" || value === "size_asc") return value;
    return "name_asc";
  }

  // localStorage pode nao existir (ou lancar em modo restrito): nunca quebrar o render.
  function readStoredViewMode() {
    try {
      if (typeof localStorage === "undefined" || !localStorage) return "";
      var raw = localStorage.getItem(VIEW_MODE_KEY);
      return raw === "grid" || raw === "list" ? raw : "";
    } catch (e) {
      return "";
    }
  }

  function storeViewMode(mode) {
    try {
      if (typeof localStorage === "undefined" || !localStorage) return;
      localStorage.setItem(VIEW_MODE_KEY, mode);
    } catch (e) { /* preferencia nao persistida: segue sem quebrar */ }
  }

  function readStoredSortMode() {
    try {
      if (typeof localStorage === "undefined" || !localStorage) return "";
      var raw = localStorage.getItem(SORT_MODE_KEY);
      return (raw === "name_asc" || raw === "size_desc" || raw === "size_asc") ? raw : "";
    } catch (e) {
      return "";
    }
  }

  function storeSortMode(mode) {
    try {
      if (typeof localStorage === "undefined" || !localStorage) return;
      localStorage.setItem(SORT_MODE_KEY, mode);
    } catch (e) { /* preferencia nao persistida: segue sem quebrar */ }
  }

  // Os controles de modo/ordenacao podem estar em DOIS formatos (o HTML esta sendo
  // migrado): radios agrupados por name OU o <select id="..."> antigo. Estes helpers
  // toleram ambos, para o app funcionar com qualquer um dos HTMLs.
  function readChoiceValue(name, fallback) {
    // 1) grupo de radios (HTML novo).
    var radio = null;
    if (document.querySelector) {
      radio = document.querySelector('input[name="' + name + '"]:checked');
    }
    if (radio && typeof radio.value === "string" && radio.value) return radio.value;
    // 2) <select id="name"> (HTML antigo).
    var el = document.getElementById(name);
    if (el && typeof el.value === "string" && el.value) return el.value;
    return fallback;
  }

  // Marca o radio do grupo E mantem o hidden/select em sincronia, para os dois
  // nunca divergirem (estado duplicado divergente e origem classica de bug).
  function writeChoiceValue(name, value) {
    var radio = null;
    if (document.querySelector) {
      radio = document.querySelector('input[name="' + name + '"][value="' + value + '"]');
    }
    if (radio) radio.checked = true;
    var el = document.getElementById(name);
    if (el) el.value = value;
    return !!radio;
  }

  // Le o modo direto do DOM (usado no boot, antes do primeiro render).
  function readViewModeFromDom() {
    var value = readChoiceValue("filesViewMode", "");
    return value === "grid" ? "grid" : (value === "list" ? "list" : "");
  }

  function setClassFlag(el, name, on) {
    if (!el || !el.classList) return;
    if (typeof el.classList.toggle === "function") {
      el.classList.toggle(name, !!on);
      return;
    }
    // Fallback defensivo para ambientes sem classList.toggle.
    if (on) el.classList.add(name);
    else el.classList.remove(name);
  }

  function applyViewModeClass(container) {
    if (!container || !container.classList) return;
    setClassFlag(container, "is-list", viewMode === "list");
    setClassFlag(container, "is-grid", viewMode === "grid");
  }

  function setViewMode(mode, opts) {
    var next = normalizeViewMode(mode);
    writeChoiceValue("filesViewMode", next);
    if (next === viewMode && !(opts && opts.force)) {
      // Ainda assim garante a classe, caso o container tenha sido recriado.
      applyViewModeClass(document.getElementById("filesListContainer"));
      return;
    }
    viewMode = next;
    storeViewMode(next);
    renderFiles();
  }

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
    var homeLabel = tr("files.home", "Início");
    var parentPath = folderParent(path);
    var backLabel = tr("files.backFolder", "Voltar");
    var backAria = tr("files.backFolderAria", "Voltar para a pasta anterior");
    var backBtn =
      '<button type="button" class="files-back-btn" data-folder-nav="' + escapeHtmlAttr(parentPath) + '" aria-label="' + escapeHtmlAttr(backAria) + '">' +
        '<svg viewBox="0 -960 960 960" width="14" height="14" fill="currentColor" aria-hidden="true" focusable="false"><path d="m313-440 224 224-57 56-320-320 320-320 57 56-224 224h487v80H313Z"/></svg>' +
        "<span>" + escapeHtml(backLabel) + "</span>" +
      "</button>";
    var parts = [];
    parts.push('<span class="files-crumb-sep" aria-hidden="true">/</span>');
    for (var i = 0; i < segs.length; i++) {
      if (i > 0) parts.push('<span class="files-crumb-sep" aria-hidden="true">/</span>');
      if (i === segs.length - 1) {
        parts.push('<span class="files-crumb" aria-current="page" title="' + escapeHtmlAttr(segs[i]) + '">' + escapeHtml(segs[i]) + "</span>");
      } else {
        var target = "/" + segs.slice(0, i + 1).join("/");
        parts.push('<button type="button" class="files-crumb" data-folder-nav="' + escapeHtmlAttr(target) + '" title="' + escapeHtmlAttr(segs[i]) + '">' + escapeHtml(segs[i]) + "</button>");
      }
    }
    return (
      backBtn +
      '<button type="button" class="files-crumb" data-folder-nav="" title="' + escapeHtmlAttr(homeLabel) + '">' + escapeHtml(homeLabel) + "</button>" +
      parts.join("")
    );
  }

  function folderIconSvg() {
    return '<svg viewBox="0 -960 960 960" width="20" height="20" fill="currentColor" aria-hidden="true" focusable="false"><path d="M160-160q-33 0-56.5-23.5T80-240v-480q0-33 23.5-56.5T160-800h240l80 80h320q33 0 56.5 23.5T880-640v400q0 33-23.5 56.5T800-160H160Zm0-80h640v-400H447l-80-80H160v480Z"/></svg>';
  }

  function folderRowHtml(node) {
    var countLabel = node.count === 1
      ? tr("files.folderCountOne", "1 arquivo")
      : tr("files.folderCountMany", "{count} arquivos", { count: node.count });
    var ariaLabel = tr("files.openFolderAria", "Abrir pasta {name} ({countLabel})", {
      name: node.name,
      countLabel: countLabel
    });
    return (
      '<li class="file-folder-row">' +
        '<button type="button" class="file-folder-btn" data-folder-nav="' + escapeHtmlAttr(node.path) + '" aria-label="' + escapeHtmlAttr(ariaLabel) + '">' +
          '<span class="file-folder-icon">' + folderIconSvg() + "</span>" +
          '<span class="file-folder-name" title="' + escapeHtmlAttr(node.name) + '">' + escapeHtml(node.name) + "</span>" +
          '<span class="file-folder-count">' + escapeHtml(countLabel) + "</span>" +
        "</button>" +
      "</li>"
    );
  }

  function buildProgressMarkup(f) {
    var st = progressStates[f.id];
    if (!st) return "";
    var progressAria = tr("files.progressAria", "Progresso do download de {name}", {
      name: f.name || f.fileName || "arquivo"
    });
    if (st.kind === "loading") {
      var barAttrs = st.determinate
        ? ' value="' + Number(st.percentage || 0) + '" max="100"'
        : "";
      var cancelBtn = st.cancelling
        ? ""
        : '<button type="button" class="btn subtle btn-sm file-progress-cancel" data-file-cancel="' + escapeHtmlAttr(f.id) + '">' +
            escapeHtml(tr("files.cancelDownload", "Cancelar")) +
          "</button>";
      return (
        '<progress class="file-progress-bar"' + barAttrs +
        ' aria-label="' + escapeHtmlAttr(progressAria) + '"></progress>' +
        '<div class="file-progress-header">' +
          '<div class="file-progress-text">' + escapeHtml(st.text || tr("files.preparingDownload", "Preparando download...")) + "</div>" +
          cancelBtn +
        "</div>"
      );
    }
    if (st.kind === "done") {
      var fullText = st.verified
        ? tr("files.downloadDoneVerified", "✓ Concluído e verificado (SHA-256)")
        : tr("files.downloadDone", "✓ Download concluído");
      var shortText = tr("files.downloadDoneShort", "✓ Salvo");
      var savedPath = st.savedPath || "";
      return (
        '<div class="file-progress-text">' +
          '<span class="file-progress-success file-progress-done-full">' + escapeHtml(fullText) + "</span>" +
          '<span class="file-progress-success file-progress-done-short" title="' + escapeHtmlAttr(savedPath) + '">' + escapeHtml(shortText) + "</span>" +
          (savedPath ? '<span class="mono file-progress-path" title="' + escapeHtmlAttr(savedPath) + '">' + escapeHtml(savedPath) + "</span>" : "") +
          '<span class="file-progress-actions">' +
            '<button type="button" class="btn subtle btn-sm" data-open-folder="' + escapeHtmlAttr(savedPath) + '">' +
              escapeHtml(tr("files.openFolder", "Abrir pasta")) +
            "</button>" +
            '<button type="button" class="file-progress-dismiss" data-file-dismiss="' + escapeHtmlAttr(f.id) + '" title="' + escapeHtmlAttr(tr("files.dismissStatus", "Dispensar aviso")) + '" aria-label="' + escapeHtmlAttr(tr("files.dismissStatus", "Dispensar aviso")) + '">×</button>' +
          "</span>" +
        "</div>"
      );
    }
    if (st.kind === "error") {
      return (
        '<div class="file-progress-header">' +
          '<div class="file-progress-text file-progress-error">' + escapeHtml(st.text || tr("files.downloadFailed", "Falha no download", { error: "" })) + "</div>" +
          '<button type="button" class="file-progress-dismiss" data-file-dismiss="' + escapeHtmlAttr(f.id) + '" title="' + escapeHtmlAttr(tr("files.dismissStatus", "Dispensar aviso")) + '" aria-label="' + escapeHtmlAttr(tr("files.dismissStatus", "Dispensar aviso")) + '">×</button>' +
        "</div>"
      );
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
      '<button type="button" class="btn subtle btn-sm" id="filesRetryBtn">' + escapeHtml(tr("files.retry", "Tentar novamente")) + "</button>";
    errEl.classList.remove("hidden");
    var retryBtn = document.getElementById("filesRetryBtn");
    if (retryBtn) {
      retryBtn.addEventListener("click", function () { loadAgentFiles(true); });
    }
  }

  function renderFiles() {
    var container = document.getElementById("filesListContainer");
    if (!container) return;

    // O modo vive como CLASSE no container; a marcacao dos itens nao muda.
    applyViewModeClass(container);
    if (!loadedOnce) return;

    var searchEl = document.getElementById("filesSearchInput");
    var scopeEl = document.getElementById("filesScopeFilter");
    var terms = tokenize(searchEl ? searchEl.value : "");
    var scopeVal = scopeEl ? scopeEl.value : "";
    // Tolera radios (HTML novo) e <select id="filesSortSelect"> (HTML antigo).
    var sortVal = readChoiceValue("filesSortSelect", "name_asc");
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
    var homeName = tr("files.home", "Início");
    for (var ri = 0; ri < filtered.length; ri++) {
      var hit = filtered[ri];
      hit.folderLabel = hit.srcFolder ? hit.srcFolder : homeName;
      if (!hit.file.__hit || hit.file.__hit.viewKey !== viewKey) {
        hit.file.__hit = { viewKey: viewKey, terms: terms, isGlobal: hit.isGlobal, folderLabel: hit.folderLabel, srcFolder: hit.srcFolder };
      }
    }

    filtered.sort(function (a, b) {
      var fa = a.file;
      var fb = b.file;
      if (sortVal === "size_desc" || sortVal === "size_asc") {
        var ka = hasKnownSize(fa.sizeBytes);
        var kb = hasKnownSize(fb.sizeBytes);
        if (ka !== kb) return ka ? -1 : 1;
        if (ka && kb) {
          var diff = sortVal === "size_desc"
            ? Number(fb.sizeBytes) - Number(fa.sizeBytes)
            : Number(fa.sizeBytes) - Number(fb.sizeBytes);
          if (diff !== 0) return diff;
        }
      }
      var nameCmp = String(fa.name || fa.fileName || "").localeCompare(String(fb.name || fb.fileName || ""));
      if (nameCmp !== 0) return nameCmp;
      return a.srcFolder.localeCompare(b.srcFolder);
    });

    // Contagem do pill COERENTE com .file-folder-count (que e recursivo): a raiz
    // representa o catalogo inteiro, entao o visivel e o proprio total e o pill
    // mostra o total ("2" em vez de "0 / 2"). Dentro de uma pasta, o visivel e o
    // total recursivo daquela pasta (casando com a contagem da linha de pasta) e,
    // se houver filtro de escopo, mostramos "filtrados / total". Com busca ativa
    // mantemos "achados / total".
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

    // Em busca ativa os resultados sao achatados de todas as pastas, entao o
    // breadcrumb e ocultado; no filtro de escopo dentro de subpasta, mantemos
    // o breadcrumb visivel para o usuario saber onde esta e poder voltar.
    renderBreadcrumb(globalSearch ? "" : baseFolder);
    // Subpastas da pasta atual (so existem quando nao ha busca nem escopo ativo).
    var visibleFolders = (globalSearch || scopeVal !== "") ? [] : baseNode.folders;

    // O estado vazio so vale quando nao ha NADA para mostrar. Uma pasta sem
    // arquivos diretos, mas com subpastas, ainda e uma tela navegavel.
    var guard = false;
    var guardMsg = "";
    if (!allFiles.length) {
      guard = true;
      guardMsg = tr("files.emptyAll", "Nenhum arquivo disponível para este equipamento.");
    } else if (!filtered.length && !visibleFolders.length) {
      guard = true;
      guardMsg = globalSearch
        ? tr("files.emptySearch", "Nenhum arquivo corresponde à busca.")
        : tr("files.emptyFolder", "Nenhum arquivo nesta pasta.");
    }
    if (guard) {
      var hasActiveFilter = !!(globalSearch || scopeVal !== "");
      var emptyAction = "";
      if (hasActiveFilter) {
        emptyAction = '<button type="button" class="btn subtle btn-sm" id="filesClearFiltersBtn">' + escapeHtml(tr("files.clearFilters", "Limpar filtros")) + "</button>";
      } else if (allFiles.length) {
        emptyAction = '<button type="button" class="btn subtle btn-sm" id="filesGoHomeBtn">' + escapeHtml(tr("files.goHome", "Ir para o início")) + "</button>";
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
          if (searchDebounceTimer) {
            clearTimeout(searchDebounceTimer);
            searchDebounceTimer = null;
          }
          if (searchEl) searchEl.value = "";
          syncSearchClearButton();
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
        var meta = getScopeMeta(f.scope);
        var displayName = f.name || f.fileName || "Arquivo";
        var showFileName = !!(f.fileName && normalizeText(f.fileName) !== normalizeText(displayName));
        var showSize = hasKnownSize(f.sizeBytes);
        var isBusy = !!downloadingIds[f.id];
        var disAttr = isBusy ? " disabled" : "";
        var actionContent = isBusy
          ? '<span class="file-btn-spinner" aria-hidden="true"></span><span>' + escapeHtml(tr("files.downloadingBtn", "Baixando...")) + "</span>"
          : saveAsIconSvg() + "<span>" + escapeHtml(tr("files.saveAs", "Salvar como")) + "</span>";
        var originBtnHtml = "";
        if (hit && hit.isGlobal) {
          var jumpTarget = hit.srcFolder || "";
          var jumpAria = tr("files.goToFolderAria", "Abrir pasta {folder}", { folder: hit.folderLabel });
          originBtnHtml =
            '<button type="button" class="badge badge-muted file-origin-folder-btn" data-jump-folder="' + escapeHtmlAttr(jumpTarget) + '" title="' + escapeHtmlAttr(tr("files.originFolderTitle", "Pasta de origem")) + '" aria-label="' + escapeHtmlAttr(jumpAria) + '">' +
              escapeHtml(hit.folderLabel) +
            "</button>";
        }
        return (
          '<li class="file-card" data-file-id="' + escapeHtmlAttr(f.id) + '">' +
            '<div class="file-card-main">' +
              '<div class="file-card-icon" data-file-kind="' + escapeHtmlAttr(fileIconCategory(f.fileName)) + '">' + fileTypeIconSvg(f.fileName) + "</div>" +
              '<div class="file-card-body">' +
                '<div class="file-card-heading">' +
                  '<div class="file-card-title-row">' +
                    '<strong class="file-card-title" title="' + escapeHtmlAttr(displayName) + '">' + highlightHtml(displayName, terms) + "</strong>" +
                  "</div>" +
                  '<div class="file-card-badges">' +
                    '<span class="file-scope-badge ' + meta.cls + '">' + escapeHtml(meta.label) + "</span>" +
                    originBtnHtml +
                    (f.category ? '<span class="badge badge-muted">' + escapeHtml(f.category) + "</span>" : "") +
                  "</div>" +
                "</div>" +
                ((showFileName || showSize)
                  ? '<div class="file-card-meta">' +
                      (showFileName ? '<span class="file-card-filename">' + highlightHtml(f.fileName, terms) + "</span>" : "") +
                      ((showFileName && showSize) ? '<span aria-hidden="true">•</span>' : "") +
                      (showSize ? "<span>" + escapeHtml(formatFileSize(f.sizeBytes)) + "</span>" : "") +
                    "</div>"
                  : "") +
                (f.description ? '<div class="file-card-desc" title="' + escapeHtmlAttr(f.description) + '">' + highlightHtml(f.description, terms) + "</div>" : "") +
                '<div class="file-card-progress" id="fileProgress-' + escapeHtmlAttr(f.id) + '">' + buildProgressMarkup(f) + "</div>" +
              "</div>" +
            "</div>" +
            '<div class="file-card-actions">' +
              '<button type="button" class="btn primary btn-sm file-saveas-btn" data-file-saveas="' + escapeHtmlAttr(f.id) + '" data-file-name="' + escapeHtmlAttr(f.fileName) + '" aria-label="' + escapeHtmlAttr(tr("files.saveAsAria", "Salvar {name} como", { name: displayName })) + '"' + disAttr + ">" +
                actionContent +
              "</button>" +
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

  // Poda conservadora: apos um refresh, estados TERMINAIS ("done") de ids que nao
  // existem mais na lista nova viram orfaos e ficariam para sempre no objeto.
  // Nao removemos "loading" (download pode estar em andamento) nem "error"
  // (a mensagem de falha ainda e util) e NUNCA tocamos em downloadingIds, que
  // controla a concorrencia de downloads ativos.
  function pruneProgressStates() {
    var alive = {};
    for (var i = 0; i < allFiles.length; i++) {
      if (allFiles[i] && allFiles[i].id !== undefined) alive[allFiles[i].id] = true;
    }
    for (var id in progressStates) {
      if (!Object.prototype.hasOwnProperty.call(progressStates, id)) continue;
      var st = progressStates[id];
      if (alive[id]) continue;
      if (st && st.kind === "done") delete progressStates[id];
    }
  }

  function syncSearchClearButton() {
    var searchEl = document.getElementById("filesSearchInput");
    var clearBtn = document.getElementById("filesSearchClear");
    if (!clearBtn) return;
    setClassFlag(clearBtn, "hidden", !(searchEl && searchEl.value));
  }

  function navigateToFolder(path, opts) {
    currentFolder = normalizeFolderPath(path);
    renderFiles();
    if (opts && opts.restoreFocus) {
      var container = document.getElementById("filesListContainer");
      var focusTarget = container && container.querySelector ? container.querySelector("button:not(:disabled)") : null;
      if (!focusTarget) {
        var bc = document.getElementById("filesBreadcrumb");
        focusTarget = bc && bc.querySelector ? bc.querySelector("button:not(:disabled)") : null;
      }
      if (focusTarget && typeof focusTarget.focus === "function") {
        focusTarget.focus();
      }
    }
    var scroller = document.getElementById("filesView");
    if (scroller && typeof scroller.scrollIntoView === "function") {
      scroller.scrollIntoView({ block: "nearest" });
    }
  }

  async function loadAgentFiles(force) {
    if (loadedOnce && !force) return;
    var seq = ++loadRequestSeq;
    var banner = document.getElementById("filesStatusBanner");
    var refreshBtn = document.getElementById("filesRefreshBtn");
    showErrorBanner("");
    if (banner) banner.textContent = tr("files.loading", "Carregando arquivos...");
    if (refreshBtn) {
      refreshBtn.disabled = true;
      setClassFlag(refreshBtn, "is-loading", true);
    }
    if (!loadedOnce) renderLoadingSkeleton();

    try {
      var api = typeof appApi === "function" ? appApi() : null;
      if (!api || typeof api.ListAgentFiles !== "function") {
        throw new Error("Binding nativo de arquivos indisponível. Atualize os bindings ou reinicie o aplicativo.");
      }
      var list = await api.ListAgentFiles();
      if (seq !== loadRequestSeq) return;
      allFiles = Array.isArray(list) ? list : [];
      loadedOnce = true;
      folderIndex = buildFolderTree();
      if (currentFolder && !findFolderNode(folderIndex, currentFolder)) currentFolder = "";
      pruneProgressStates();
      if (banner) banner.textContent = "";
      renderFiles();
    } catch (err) {
      if (seq !== loadRequestSeq) return;
      var msg = err && err.message ? err.message : String(err);
      if (banner) banner.textContent = "";
      showErrorBanner(tr("files.loadError", "Erro ao carregar arquivos: {error}", { error: msg }));
      if (!loadedOnce) {
        var container = document.getElementById("filesListContainer");
        if (container) container.innerHTML = "";
      }
    } finally {
      if (seq === loadRequestSeq && refreshBtn) {
        refreshBtn.disabled = false;
        setClassFlag(refreshBtn, "is-loading", false);
      }
    }
  }

  function setFileButtonsDisabled(fileID, disabled) {
    var container = document.getElementById("filesListContainer");
    if (!container) return;
    var btns = container.querySelectorAll("button");
    for (var i = 0; i < btns.length; i++) {
      var b = btns[i];
      if (b.dataset.fileSaveas === fileID) {
        b.disabled = disabled;
        b.innerHTML = disabled
          ? '<span class="file-btn-spinner" aria-hidden="true"></span><span>' + escapeHtml(tr("files.downloadingBtn", "Baixando...")) + "</span>"
          : saveAsIconSvg() + "<span>" + escapeHtml(tr("files.saveAs", "Salvar como")) + "</span>";
      }
    }
  }

  async function cancelDownload(fileID) {
    if (!fileID || !downloadingIds[fileID]) return;
    try {
      var api = typeof appApi === "function" ? appApi() : null;
      var cancelled = false;
      if (api && typeof api.CancelAgentFileDownload === "function") {
        cancelled = await api.CancelAgentFileDownload(fileID);
      }
      if (cancelled) {
        var st = progressStates[fileID];
        if (st && st.kind === "loading") {
          st.cancelling = true;
          st.text = tr("files.cancellingDownload", "Cancelando...");
          updateProgressDom(fileID);
        }
      }
    } catch (e) { /* segue: o finally de triggerDownload limpa o estado */ }
  }

  function isDownloadCanceledError(errMsg) {
    var lower = String(errMsg || "").toLowerCase();
    return (
      lower.indexOf("cancelado") !== -1 ||
      lower.indexOf("canceled") !== -1 ||
      lower.indexOf("cancelled") !== -1
    );
  }

  async function triggerDownload(fileID, fileName, chooseLocation) {
    if (downloadingIds[fileID]) return;
    downloadingIds[fileID] = true;
    delete downloadSpeedTrack[fileID];
    setFileButtonsDisabled(fileID, true);
    progressStates[fileID] = { kind: "loading", determinate: false, text: tr("files.preparingDownload", "Preparando download...") };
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
      var doneMsg = tr("files.downloadDoneToast", "Download concluído: {name}", { name: fileName });
      if (statusBanner) {
        statusBanner.textContent = doneMsg;
      }
      if (typeof showToast === "function") {
        showToast(doneMsg, "success");
      }
    } catch (err) {
      var errMsg = err && err.message ? err.message : String(err);
      if (isDownloadCanceledError(errMsg)) {
        delete progressStates[fileID];
      } else {
        progressStates[fileID] = { kind: "error", text: tr("files.downloadFailed", "Falha: {error}", { error: errMsg }) };
        if (statusBanner) {
          statusBanner.textContent = tr("files.downloadErrorStatus", "Erro no download de {name}: {error}", { name: fileName, error: errMsg });
        }
      }
      updateProgressDom(fileID);
    } finally {
      delete downloadingIds[fileID];
      delete downloadSpeedTrack[fileID];
      setFileButtonsDisabled(fileID, false);
    }
  }

  function handleProgressEvent(d) {
    if (!d || !d.fileId || d.done) return;
    var existing = progressStates[d.fileId];
    if (existing && existing.cancelling) return;
    var now = Date.now();
    var written = Number(d.written || 0);
    var track = downloadSpeedTrack[d.fileId];
    if (!track) {
      track = { startedAt: now, lastAt: now, lastWritten: written, bytesPerSec: 0 };
      downloadSpeedTrack[d.fileId] = track;
    } else {
      var dtSec = (now - track.lastAt) / 1000;
      if (dtSec >= 0.25 && written >= track.lastWritten) {
        var inst = (written - track.lastWritten) / dtSec;
        track.bytesPerSec = track.bytesPerSec > 0
          ? (track.bytesPerSec * 0.65 + inst * 0.35)
          : inst;
        track.lastAt = now;
        track.lastWritten = written;
      } else if (track.bytesPerSec === 0 && (now - track.startedAt) >= 400 && written > 0) {
        track.bytesPerSec = written / ((now - track.startedAt) / 1000);
      }
    }

    var pct = typeof d.percentage === "number" ? d.percentage : 0;
    var totalStr = d.total > 0 ? " / " + formatFileSize(d.total) : "";
    var speedStr = track.bytesPerSec >= 1024 ? " • " + formatFileSize(track.bytesPerSec) + "/s" : "";
    progressStates[d.fileId] = {
      kind: "loading",
      determinate: d.total > 0,
      percentage: pct,
      text: tr("files.downloadingProgress", "Baixando: {pct}% ({written}{total})", {
        pct: pct,
        written: formatFileSize(written),
        total: totalStr
      }) + speedStr
    };
    updateProgressDom(d.fileId);
  }

  window.loadAgentFiles = loadAgentFiles;
  window.refreshFilesTranslations = function () {
    if (loadedOnce) renderFiles();
  };

  // Este arquivo NAO e um <script> do index.html: o bootstrap-partials.js o injeta
  // dinamicamente (loadScript -> createElement + appendChild) DENTRO do proprio
  // handler de DOMContentLoaded dele (bootstrap-partials.js:154). Quando este script
  // executa, o DOMContentLoaded JA DISPAROU, entao registrar o handler direto no
  // evento nunca o executaria — foi por isso que a lista aparecia mas o clique em
  // pasta ficava morto. Mesmo padrao de app-chat.js:3329, app-store-updates.js:76,
  // app-screenshot-overlay.js:157 e app-support-chat.js:2555.
  //
  // Ordem garantida pelo bootstrap: ele monta TODAS as partials (linhas 130-137)
  // antes de carregar os APP_SCRIPTS (linha 139), logo os elementos abaixo
  // (#filesListContainer, #filesSearchInput, #filesBreadcrumb, #filesScopeFilter)
  // ja existem no DOM quando o registro roda — inclusive no caminho sincrono
  // (readyState !== "loading"), que e o caso real.
  function runWhenReady(fn) {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", fn);
    } else {
      fn();
    }
  }

  runWhenReady(function () {
    var refreshBtn = document.getElementById("filesRefreshBtn");
    var searchEl = document.getElementById("filesSearchInput");
    var clearSearchBtn = document.getElementById("filesSearchClear");
    var scopeEl = document.getElementById("filesScopeFilter");
    var container = document.getElementById("filesListContainer");

    // Registra "change" no grupo de radios (HTML novo) E no <select> antigo, se
    // existir. A delegacao e feita no <fieldset> que contem os radios, para
    // sobreviver a uma eventual substituicao dos inputs.
    function registerChoice(name, handler) {
      var group = null;
      if (document.querySelector) {
        var anyRadio = document.querySelector('input[name="' + name + '"]');
        if (anyRadio && anyRadio.parentNode) group = anyRadio.parentNode;
      }
      if (group && group.addEventListener) group.addEventListener("change", handler);
      var legacy = document.getElementById(name);
      // Só registra no elemento legado quando ele e de fato um controle de escolha
      // (<select>); no HTML novo ele e um <input type="hidden">, que nunca dispara change.
      if (legacy && legacy.tagName === "SELECT") legacy.addEventListener("change", handler);
    }

    function clearSearchInput(focusInput) {
      if (searchDebounceTimer) {
        clearTimeout(searchDebounceTimer);
        searchDebounceTimer = null;
      }
      if (searchEl) searchEl.value = "";
      syncSearchClearButton();
      renderFiles();
      if (focusInput && searchEl && typeof searchEl.focus === "function") {
        searchEl.focus();
      }
    }

    if (refreshBtn) refreshBtn.addEventListener("click", function () { loadAgentFiles(true); });
    if (searchEl) {
      syncSearchClearButton();
      searchEl.addEventListener("input", function () {
        syncSearchClearButton();
        if (searchDebounceTimer) clearTimeout(searchDebounceTimer);
        searchDebounceTimer = setTimeout(function () {
          searchDebounceTimer = null;
          renderFiles();
        }, 140);
      });
      searchEl.addEventListener("keydown", function (ev) {
        if (ev.key === "Escape" && searchEl.value) {
          ev.preventDefault();
          clearSearchInput(true);
        }
      });
    }
    if (clearSearchBtn) {
      clearSearchBtn.addEventListener("click", function () {
        clearSearchInput(true);
      });
    }
    if (scopeEl) scopeEl.addEventListener("change", renderFiles);

    sortMode = normalizeSortMode(readStoredSortMode() || readChoiceValue("filesSortSelect", sortMode));
    writeChoiceValue("filesSortSelect", sortMode);
    registerChoice("filesSortSelect", function (ev) {
      var target = ev && ev.target;
      var value = (target && typeof target.value === "string" && target.value)
        ? target.value
        : readChoiceValue("filesSortSelect", sortMode);
      sortMode = normalizeSortMode(value);
      writeChoiceValue("filesSortSelect", sortMode);
      storeSortMode(sortMode);
      renderFiles();
    });

    // Modo de exibicao: le a preferencia salva, senao o que o DOM diz, senao "list".
    var stored = readStoredViewMode();
    var fromDom = readViewModeFromDom();
    viewMode = normalizeViewMode(stored || fromDom || viewMode);
    writeChoiceValue("filesViewMode", viewMode);
    registerChoice("filesViewMode", function (ev) {
      // Le o valor do proprio evento quando possivel (radio recem-marcado).
      var target = ev && ev.target;
      var value = (target && typeof target.value === "string" && target.value)
        ? target.value
        : readChoiceValue("filesViewMode", viewMode);
      setViewMode(value);
    });
    applyViewModeClass(container);

    var breadcrumbEl = document.getElementById("filesBreadcrumb");
    var handleFolderNavClick = function (ev) {
      if (!ev.target || !ev.target.closest) return;
      var navEl = ev.target.closest("[data-folder-nav]");
      if (!navEl) return;
      navigateToFolder(navEl.getAttribute("data-folder-nav") || "", { restoreFocus: ev.detail === 0 });
    };
    if (breadcrumbEl) breadcrumbEl.addEventListener("click", handleFolderNavClick);

    if (container) {
      container.addEventListener("click", function (ev) {
        if (!ev.target || !ev.target.closest) return;
        var navEl = ev.target.closest("[data-folder-nav]");
        if (navEl) {
          navigateToFolder(navEl.getAttribute("data-folder-nav") || "", { restoreFocus: ev.detail === 0 });
          return;
        }
        var btn = ev.target.closest("button");
        if (!btn) return;
        if (btn.dataset.jumpFolder !== undefined) {
          if (searchDebounceTimer) {
            clearTimeout(searchDebounceTimer);
            searchDebounceTimer = null;
          }
          if (searchEl) searchEl.value = "";
          syncSearchClearButton();
          navigateToFolder(btn.dataset.jumpFolder || "", { restoreFocus: ev.detail === 0 });
        } else if (btn.dataset.fileSaveas) {
          triggerDownload(btn.dataset.fileSaveas, btn.dataset.fileName || "arquivo", true);
        } else if (btn.dataset.fileCancel) {
          cancelDownload(btn.dataset.fileCancel);
        } else if (btn.dataset.fileDismiss) {
          delete progressStates[btn.dataset.fileDismiss];
          updateProgressDom(btn.dataset.fileDismiss);
        } else if (btn.dataset.openFolder) {
          var api = typeof appApi === "function" ? appApi() : null;
          if (api && typeof api.OpenDownloadedFileFolder === "function") {
            Promise.resolve(api.OpenDownloadedFileFolder(btn.dataset.openFolder)).catch(function (err) {
              var msg = err && err.message ? err.message : String(err);
              var errText = tr("files.openFolderError", "Não foi possível abrir a pasta: {error}", { error: msg });
              if (typeof showToast === "function") {
                showToast(errText, "error");
              }
              var statusBanner = document.getElementById("filesStatusBanner");
              if (statusBanner) statusBanner.textContent = errText;
            });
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

    if (typeof document !== "undefined" && document.addEventListener) {
      document.addEventListener("keydown", function (ev) {
        if (!ev || !ev.altKey || ev.key !== "ArrowLeft" || !currentFolder) return;
        var viewEl = document.getElementById("filesView");
        if (!viewEl || (viewEl.classList && viewEl.classList.contains("hidden"))) return;
        var active = document.activeElement;
        var tag = active && active.tagName ? String(active.tagName).toUpperCase() : "";
        if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
        ev.preventDefault();
        navigateToFolder(folderParent(currentFolder), { restoreFocus: true });
      });
    }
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
    fileIconCategory: fileIconCategory,
    fileIconKinds: fileIconKinds,
    fileExtension: fileExtension,
    fileIconSvg: fileIconSvg,
    getCurrentFolder: function () { return currentFolder; },
    getViewMode: function () { return viewMode; },
    setViewMode: setViewMode,
    normalizeViewMode: normalizeViewMode,
    readStoredViewMode: readStoredViewMode,
    getSortMode: function () { return sortMode; },
    normalizeSortMode: normalizeSortMode,
    getFolderIndex: function () { return folderIndex; },
    setFiles: function (list) { allFiles = Array.isArray(list) ? list : []; folderIndex = buildFolderTree(); currentFolder = ""; },
    // Simula um carregamento completo (usado pelos testes do pill/contadores).
    loadIntoUi: function (list) {
      allFiles = Array.isArray(list) ? list : [];
      loadedOnce = true;
      folderIndex = buildFolderTree();
      // Espelha o caminho real de loadAgentFiles, inclusive a poda de progresso.
      pruneProgressStates();
      currentFolder = "";
      renderFiles();
    },
    renderFiles: renderFiles,
    setProgressStateForTest: function (id, state) {
      if (!state) delete progressStates[id];
      else progressStates[id] = state;
      updateProgressDom(id);
    },
    // Snapshot somente-leitura do estado de progresso (para teste da poda).
    getProgressStates: function () {
      var copy = {};
      for (var id in progressStates) {
        if (Object.prototype.hasOwnProperty.call(progressStates, id)) copy[id] = progressStates[id];
      }
      return copy;
    },
    getDownloadingIds: function () {
      var copy = {};
      for (var id in downloadingIds) {
        if (Object.prototype.hasOwnProperty.call(downloadingIds, id)) copy[id] = downloadingIds[id];
      }
      return copy;
    }
  };
})();