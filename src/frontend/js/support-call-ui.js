"use strict";

// UI mínima da chamada de suporte no companion: banner de toque, barra de
// chamada (mudo/câmera/encerrar), áudio remoto e miniaturas de vídeo. Não é o
// HUD da tela remota (esse fica no console).

(function (root, factory) {
  var api = factory(root || {});
  if (typeof module === "object" && module.exports) module.exports = api;
  if (root) root.DiscoverySupportCallUi = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function (globalObject) {
  "use strict";

  function formatElapsed(startMs, nowMs) {
    var total = Math.max(0, Math.floor((nowMs - startMs) / 1000));
    var h = Math.floor(total / 3600);
    var m = Math.floor((total % 3600) / 60);
    var s = total % 60;
    var mm = (m < 10 ? "0" : "") + m;
    var ss = (s < 10 ? "0" : "") + s;
    return h > 0 ? h + ":" + mm + ":" + ss : mm + ":" + ss;
  }

  function supportParticipant(snapshot) {
    var call = snapshot && snapshot.call;
    var list = call && Array.isArray(call.participants) ? call.participants : [];
    var best = null;
    for (var i = 0; i < list.length; i++) {
      var p = list[i];
      if (!p || p.role === "EndUser" || p.status !== "Active") continue;
      if (!best || p.role === "Host") best = p;
    }
    return best;
  }

  function supportName(snapshot) {
    var p = supportParticipant(snapshot);
    return p && p.displayName ? String(p.displayName) : "o suporte";
  }

  function connectionLabel(snapshot) {
    if (!snapshot.joined) return snapshot.phase === "joining" ? "Entrando na chamada…" : "Chamada ativa — você ainda não entrou";
    if (snapshot.me && snapshot.me.signalConnected === false) return "Reconectando sinalização…";
    var peers = snapshot.peers || [];
    if (!peers.length) return "Conectando…";
    var anyConnected = false, anyFailed = false, anyPending = false;
    for (var i = 0; i < peers.length; i++) {
      var s = peers[i].connectionState;
      if (s === "connected") anyConnected = true;
      else if (s === "failed" || s === "disconnected") anyFailed = true;
      else anyPending = true;
    }
    if (anyFailed) return "Reconectando…";
    if (anyPending) return anyConnected ? "Conectando os demais…" : "Conectando…";
    return "Conectada";
  }

  var OWNER_STORAGE_KEY = "discovery.supportcall.owner";
  var OWNER_CHANNEL_NAME = "discovery-support-call-owner";
  var OWNER_TTL_MS = 6000;
  var OWNER_HEARTBEAT_MS = 2000;
  var windowId = String(Date.now()) + "-" + Math.random().toString(36).slice(2, 10);

  function getStorage() {
    try {
      if (globalObject && globalObject.localStorage) return globalObject.localStorage;
    } catch (_) {}
    return null;
  }

  function readOwnerLease() {
    var storage = getStorage();
    if (!storage) return null;
    try {
      var raw = storage.getItem(OWNER_STORAGE_KEY);
      if (!raw) return null;
      var parsed = JSON.parse(raw);
      if (!parsed || typeof parsed.id !== "string" || typeof parsed.ts !== "number") return null;
      return parsed;
    } catch (_) { return null; }
  }

  function hasOtherLiveOwner() {
    var owner = readOwnerLease();
    if (!owner || !owner.id || owner.id === windowId) return false;
    return (Date.now() - owner.ts) < OWNER_TTL_MS;
  }

  function claimOwnerLease() {
    var storage = getStorage();
    if (!storage) return;
    try {
      storage.setItem(OWNER_STORAGE_KEY, JSON.stringify({ id: windowId, ts: Date.now() }));
    } catch (_) {}
  }

  function releaseOwnerLease(channel) {
    var storage = getStorage();
    if (storage) {
      try {
        var owner = readOwnerLease();
        if (owner && owner.id === windowId) storage.removeItem(OWNER_STORAGE_KEY);
      } catch (_) {}
    }
    if (channel && typeof channel.postMessage === "function") {
      try { channel.postMessage({ type: "released", id: windowId }); } catch (_) {}
    }
  }

  function openOwnerChannel() {
    try {
      if (typeof globalObject.BroadcastChannel === "function") {
        return new globalObject.BroadcastChannel(OWNER_CHANNEL_NAME);
      }
    } catch (_) {}
    return null;
  }

  var MARKUP = [
    '<div class="dcall-layer" id="dcallLayer">',
    '  <section class="dcall-ring" id="dcallRing" role="alertdialog" aria-modal="false" aria-labelledby="dcallRingTitle" aria-describedby="dcallRingText" hidden>',
    '    <div class="dcall-ring-copy">',
    '      <span class="dcall-eyebrow">Chamada de suporte</span>',
    '      <strong id="dcallRingTitle">O suporte quer falar com você</strong>',
    '      <p id="dcallRingText">Aceite para entrar com o microfone. A câmera só liga se você ativar.</p>',
    '    </div>',
    '    <div class="dcall-ring-actions">',
    '      <button type="button" class="dcall-btn dcall-btn--primary" data-dcall-action="accept">Aceitar</button>',
    '      <button type="button" class="dcall-btn" data-dcall-action="decline">Recusar</button>',
    '    </div>',
    '  </section>',
    '  <div class="dcall-surface" id="dcallSurface" hidden>',
    '    <div class="dcall-videos" id="dcallVideos" aria-label="Vídeo dos participantes" hidden></div>',
    '    <section class="dcall-bar" id="dcallBar" role="region" aria-label="Chamada de suporte" hidden>',
    '      <div class="dcall-bar-info" data-dcall-drag="true">',
    '        <span class="dcall-dot" id="dcallDot" aria-hidden="true"></span>',
    '        <div class="dcall-bar-copy">',
    '          <strong id="dcallBarTitle">Chamada de suporte</strong>',
    '          <div class="dcall-status-row">',
    '            <span class="dcall-status" id="dcallBarStatus" role="status">Conectando…</span>',
    '            <span class="dcall-elapsed" id="dcallBarElapsed" aria-live="off" hidden></span>',
    '          </div>',
    '        </div>',
    '      </div>',
    '      <div class="dcall-bar-actions">',
    '        <button type="button" class="dcall-btn dcall-btn--primary" data-dcall-action="join" hidden>Entrar na chamada</button>',
    '        <button type="button" class="dcall-btn dcall-btn--icon" data-dcall-action="toggle-video" aria-label="Recolher vídeo" title="Recolher vídeo" aria-pressed="true" hidden></button>',
    '        <button type="button" class="dcall-btn dcall-btn--icon" data-dcall-action="mute" aria-label="Silenciar microfone" title="Silenciar microfone" aria-pressed="false"></button>',
    '        <button type="button" class="dcall-btn dcall-btn--icon" data-dcall-action="camera" aria-label="Ligar câmera" title="Ligar câmera" aria-pressed="false"></button>',
    '        <button type="button" class="dcall-btn dcall-btn--icon" data-dcall-action="mini-hud" aria-label="Minimizar para Mini-HUD" title="Minimizar chamada para um HUD flutuante próximo ao relógio" hidden></button>',
    '        <button type="button" class="dcall-btn dcall-btn--icon" data-dcall-action="restore-window" aria-label="Voltar ao chat" title="Voltar para a janela do chat" hidden></button>',
    '        <button type="button" class="dcall-btn dcall-btn--icon dcall-btn--danger" data-dcall-action="end" aria-label="Encerrar chamada" title="Encerrar chamada" hidden></button>',
    '      </div>',
    '    </section>',
    '  </div>',
    '  <div class="dcall-notice" id="dcallNotice" role="alert" hidden>',
    '    <span class="dcall-notice-text" id="dcallNoticeText"></span>',
    '    <div class="dcall-notice-actions" id="dcallNoticeActions" hidden></div>',
    '    <button type="button" class="dcall-notice-close" data-dcall-action="dismiss-notice" aria-label="Fechar aviso" title="Fechar aviso"><svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true" focusable="false"><path d="m6 6 12 12M18 6 6 18"/></svg></button>',
    '  </div>',
    '  <div class="dcall-audio" id="dcallAudio" aria-hidden="true"></div>',
    '</div>'
  ].join("\n");

  // Ícones inline (stroke currentColor): os botões de ação da barra e do Mini-HUD
  // são icon-only, com aria-label/title dinâmicos e aria-pressed onde aplicável.
  var ICON_OPEN = '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">';
  var ICONS = {
    micOn: ICON_OPEN + '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21M8.5 21h7"/>' + '</svg>',
    micOff: ICON_OPEN + '<path d="M9 9v2a3 3 0 0 0 4.6 2.5"/><path d="M15 11.5V6a3 3 0 0 0-5.6-1.5"/><path d="M5.5 11a6.5 6.5 0 0 0 10.1 5.3"/><path d="M18.5 12a6.4 6.4 0 0 1-.4 2.1"/><path d="M12 17.5V21M8.5 21h7"/><path d="m4 4 16 16"/>' + '</svg>',
    cameraOn: ICON_OPEN + '<rect x="3" y="6.5" width="12" height="11" rx="2"/><path d="m15 10 6-3v10l-6-3z"/>' + '</svg>',
    cameraOff: ICON_OPEN + '<path d="M15 11.5V8.5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2v-3l6 3V7l-6 3"/><path d="m4 4 16 16"/>' + '</svg>',
    eyeOn: ICON_OPEN + '<path d="M2.5 12s3.5-6 9.5-6 9.5 6 9.5 6-3.5 6-9.5 6-9.5-6-9.5-6Z"/><circle cx="12" cy="12" r="2.5"/>' + '</svg>',
    eyeOff: ICON_OPEN + '<path d="M3 3l18 18"/><path d="M10.6 6.2c.45-.1.92-.2 1.4-.2 6 0 9.5 6 9.5 6a17 17 0 0 1-3.1 3.9"/><path d="M6.7 7.5A16.5 16.5 0 0 0 2.5 12s3.5 6 9.5 6c1.3 0 2.5-.3 3.6-.7"/><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2"/>' + '</svg>',
    miniHud: ICON_OPEN + '<rect x="3" y="5" width="18" height="14" rx="2"/><rect x="12.5" y="11.5" width="6" height="4.5" rx="1"/>' + '</svg>',
    restoreWindow: ICON_OPEN + '<path d="M9 4H4v5M15 20h5v-5M20 9V4h-5M4 15v5h5"/>' + '</svg>',
    phone: ICON_OPEN + '<path d="M22 16.9v3a2 2 0 0 1-2.2 2 19.8 19.8 0 0 1-8.6-3.1 19.5 19.5 0 0 1-6-6A19.8 19.8 0 0 1 2.1 4.2 2 2 0 0 1 4.1 2h3a2 2 0 0 1 2 1.7c.1 1 .4 1.9.7 2.8a2 2 0 0 1-.4 2.1L8.1 9.9a16 16 0 0 0 6 6l1.3-1.3a2 2 0 0 1 2.1-.4c.9.3 1.8.6 2.8.7a2 2 0 0 1 1.7 2Z"/>' + '</svg>',
    endCall: ICON_OPEN + '<path transform="rotate(135 12 12)" d="M22 16.9v3a2 2 0 0 1-2.2 2 19.8 19.8 0 0 1-8.6-3.1 19.5 19.5 0 0 1-6-6A19.8 19.8 0 0 1 2.1 4.2 2 2 0 0 1 4.1 2h3a2 2 0 0 1 2 1.7c.1 1 .4 1.9.7 2.8a2 2 0 0 1-.4 2.1L8.1 9.9a16 16 0 0 0 6 6l1.3-1.3a2 2 0 0 1 2.1-.4c.9.3 1.8.6 2.8.7a2 2 0 0 1 1.7 2Z"/>' + '</svg>',
    close: ICON_OPEN + '<path d="m6 6 12 12M18 6 6 18"/>' + '</svg>'
  };

  // Listeners externos (app-support-chat): recebem TODO snapshot do controller,
  // inclusive mudanças de capabilities sem chamada, para habilitar/desabilitar o Ligar.
  var snapshotListeners = [];
  function notifySnapshotListeners(snapshot) {
    for (var i = 0; i < snapshotListeners.length; i++) {
      try { snapshotListeners[i](snapshot); } catch (_) {}
    }
  }
  function subscribeSnapshots(listener) {
    if (typeof listener !== "function") return function () {};
    snapshotListeners.push(listener);
    return function () {
      var idx = snapshotListeners.indexOf(listener);
      if (idx >= 0) snapshotListeners.splice(idx, 1);
    };
  }
  function currentSnapshot() {
    var inst = globalObject.__discoverySupportCallUi;
    if (!inst || !inst.controller || typeof inst.controller.snapshot !== "function") return null;
    try { return inst.controller.snapshot(); } catch (_) { return null; }
  }

  function describeCallUnavailable(reason) {
    if (reason === "webrtc_disabled") return "O WebRTC está desligado neste escopo. O chat de texto continua funcionando.";
    if (reason === "calls_disabled") return "As chamadas estão desativadas neste escopo. O chat de texto continua funcionando.";
    if (reason === "emergency_disabled") return "As chamadas foram suspensas temporariamente.";
    return "As chamadas não estão disponíveis neste momento.";
  }

  // Fonte única do estado do botão Ligar do compositor (app-support-chat):
  // escondido fora de conversa Active; habilitado SÓ com capability.callAvailable
  // true e sem chamada/operação em andamento. Devolve também a dica (title).
  function callButtonState(chatActive, snapshot) {
    var label = "Iniciar chamada com o suporte";
    if (!chatActive) return { hidden: true, disabled: true, label: label, title: label };
    if (!snapshot || typeof snapshot !== "object") {
      return { hidden: false, disabled: true, label: label, title: "Verificando se as chamadas estão disponíveis…" };
    }
    var inProgress = !!(snapshot.call || snapshot.joined || (snapshot.phase && snapshot.phase !== "idle"));
    var caps = snapshot.capabilities;
    var available = !!(caps && caps.callAvailable === true);
    var title = label;
    if (inProgress) title = "Já existe uma chamada em andamento nesta conversa.";
    else if (!available) title = describeCallUnavailable(caps && caps.callUnavailableReason);
    return { hidden: false, disabled: !(available && !inProgress), label: label, title: title };
  }

  function initSupportCallUi(overrides) {
    overrides = overrides || {};
    if (globalObject.__discoverySupportCallUi) return globalObject.__discoverySupportCallUi;
    if (typeof document === "undefined") return null;
    var useLease = !overrides.controller && !overrides.skipWindowLease;
    if (useLease && hasOtherLiveOwner()) return null;
    var bridge = overrides.bridge || (globalObject.go && globalObject.go.app && globalObject.go.app.App);
    var agentFactory = globalObject.DiscoverySupportCallAgent;
    var mediaFactory = globalObject.DiscoverySupportCallMedia;
    if (!bridge || typeof bridge.SupportCallCurrent !== "function" || !agentFactory || !mediaFactory) return null;

    var ownerChannel = null;
    var ownerTimer = null;
    if (useLease) {
      claimOwnerLease();
      ownerTimer = setInterval(claimOwnerLease, OWNER_HEARTBEAT_MS);
      if (ownerTimer && ownerTimer.unref) ownerTimer.unref();
      ownerChannel = openOwnerChannel();
      if (ownerChannel) {
        ownerChannel.onmessage = function (ev) {
          var data = ev && ev.data;
          if (data && data.type === "wake") wakeForIncomingCall(data.notification);
        };
      }
    }

    var host = document.getElementById("dcallLayer");
    if (!host) {
      host = document.createElement("div");
      host.innerHTML = MARKUP;
      document.body.appendChild(host.firstElementChild);
    }
    var layer = document.getElementById("dcallLayer");
    var surface = document.getElementById("dcallSurface");
    var ring = document.getElementById("dcallRing");
    var ringTitle = document.getElementById("dcallRingTitle");
    var ringText = document.getElementById("dcallRingText");
    var bar = document.getElementById("dcallBar");
    var barTitle = document.getElementById("dcallBarTitle");
    var barStatus = document.getElementById("dcallBarStatus");
    var barElapsed = document.getElementById("dcallBarElapsed");
    var dot = document.getElementById("dcallDot");
    var videos = document.getElementById("dcallVideos");
    var notice = document.getElementById("dcallNotice");
    var noticeText = document.getElementById("dcallNoticeText");
    var noticeActions = document.getElementById("dcallNoticeActions");
    var audioHost = document.getElementById("dcallAudio");
    var btnJoin = layer.querySelector('[data-dcall-action="join"]');
    var btnToggleVideo = layer.querySelector('[data-dcall-action="toggle-video"]');
    var btnMute = layer.querySelector('[data-dcall-action="mute"]');
    var btnCamera = layer.querySelector('[data-dcall-action="camera"]');
    var btnMiniHud = layer.querySelector('[data-dcall-action="mini-hud"]');
    var btnRestoreWin = layer.querySelector('[data-dcall-action="restore-window"]');
    var btnEnd = layer.querySelector('[data-dcall-action="end"]');
    var acceptBtn = layer.querySelector('[data-dcall-action="accept"]');
    var declineBtn = layer.querySelector('[data-dcall-action="decline"]');

    var remoteAudio = new Map();
    var remoteVideo = new Map(); // peerId -> { tile, video, label }
    var localTile = null;
    var localVideo = null;
    var lastSnapshot = null;
    var lastShownErrorKey = "";
    var lastReportedHudKey = "";
    var wasRinging = false;
    var miniHudMode = false;
    var videoCollapsed = false;
    var busy = false;
    var joinedAt = 0;
    var noticeTimer = null;
    var elapsedTimer = null;
    var viewObserver = null;
    var unsubHudMode = null;

    function resolveParticipantName(snapshot, peerId) {
      var call = snapshot && snapshot.call;
      var list = call && Array.isArray(call.participants) ? call.participants : [];
      for (var i = 0; i < list.length; i++) {
        var p = list[i];
        if (p && String(p.id) === String(peerId) && p.displayName) {
          return String(p.displayName);
        }
      }
      return supportName(snapshot);
    }

    function isChatViewVisible() {
      var view = document.getElementById("supportChatView");
      var dock = document.getElementById("scCallDock");
      if (!view || !dock) return false;
      if (view.hidden || (view.classList && view.classList.contains("hidden"))) return false;
      return true;
    }

    function resumeVisibleVideos() {
      remoteVideo.forEach(function (entry) {
        if (entry && entry.video && !entry.tile.hidden) {
          try { var p = entry.video.play(); if (p && p.catch) p.catch(function () {}); } catch (_) {}
        }
      });
      if (localVideo && localTile && !localTile.hidden) {
        try { var lp = localVideo.play(); if (lp && lp.catch) lp.catch(function () {}); } catch (_) {}
      }
    }

    function syncSurfacePlacement() {
      if (!surface) return;
      var dock = document.getElementById("scCallDock");
      var surfaceVisible = !bar.hidden;
      var shouldDock = !miniHudMode && surfaceVisible && isChatViewVisible();
      var targetParent = shouldDock && dock ? dock : layer;

      if (targetParent && surface.parentNode !== targetParent) {
        if (targetParent === layer) {
          layer.insertBefore(surface, notice);
        } else {
          targetParent.appendChild(surface);
        }
        resumeVisibleVideos();
      }
      surface.hidden = !surfaceVisible;
      surface.classList.toggle("dcall-surface--docked", shouldDock);
      surface.classList.toggle("dcall-surface--mini-hud", miniHudMode);
      if (dock) dock.hidden = !shouldDock;
      if (document.body && document.body.classList) {
        document.body.classList.toggle("dcall-active", surfaceVisible && !shouldDock && !miniHudMode);
        document.body.classList.toggle("dcall-mini-hud", miniHudMode && surfaceVisible);
      }
    }

    function reportHudState(joined, hasVisibleVideo) {
      var key = (joined ? "1" : "0") + ":" + (hasVisibleVideo ? "1" : "0");
      if (key === lastReportedHudKey) return;
      lastReportedHudKey = key;
      if (bridge && typeof bridge.SupportCallSetActive === "function") {
        try { Promise.resolve(bridge.SupportCallSetActive(!!joined, !!hasVisibleVideo)).catch(function () {}); } catch (_) {}
      }
    }

    function createVideoTile(isSelf, peerId, labelText) {
      var tile = document.createElement("figure");
      tile.className = "dcall-video-tile" + (isSelf ? " dcall-video-tile--self" : "");
      var video = document.createElement("video");
      video.autoplay = true;
      video.playsInline = true;
      video.muted = true;
      video.className = "dcall-video" + (isSelf ? " dcall-video--self" : "");
      if (isSelf) {
        video.setAttribute("data-dcall-self", "true");
        video.setAttribute("aria-label", "Pré-visualização da sua câmera");
      } else {
        video.setAttribute("data-dcall-peer", peerId);
        video.setAttribute("aria-label", "Vídeo de " + labelText);
      }
      var label = document.createElement("figcaption");
      label.className = "dcall-video-label";
      label.textContent = labelText;
      tile.appendChild(video);
      tile.appendChild(label);
      return { tile: tile, video: video, label: label };
    }

    function hideNotice() {
      notice.hidden = true;
      if (noticeText) noticeText.textContent = "";
      if (noticeActions) { noticeActions.innerHTML = ""; noticeActions.hidden = true; }
      if (noticeTimer) { clearTimeout(noticeTimer); noticeTimer = null; }
    }
    function showNotice(message, options) {
      options = options || {};
      if (!message) { hideNotice(); return; }
      if (noticeText) noticeText.textContent = message;
      else notice.textContent = message;
      if (noticeActions) {
        noticeActions.innerHTML = "";
        if (options.actionLabel && options.actionName) {
          var actionBtn = document.createElement("button");
          actionBtn.type = "button";
          actionBtn.className = "dcall-btn dcall-btn--primary dcall-notice-btn";
          actionBtn.setAttribute("data-dcall-action", options.actionName);
          actionBtn.textContent = options.actionLabel;
          noticeActions.appendChild(actionBtn);
          noticeActions.hidden = false;
        } else {
          noticeActions.hidden = true;
        }
      }
      notice.hidden = false;
      if (noticeTimer) { clearTimeout(noticeTimer); noticeTimer = null; }
      if (!options.sticky) {
        noticeTimer = setTimeout(function () { hideNotice(); }, 8000);
      }
    }

    function syncVideos() {
      var remoteVisibleCount = 0;
      var hasLocalVisible = false;
      remoteVideo.forEach(function (entry, peerId) {
        var video = entry.video;
        var stream = video.srcObject; var hasVideo = false;
        try { hasVideo = !!(stream && stream.getVideoTracks && stream.getVideoTracks().some(function (t) { return t.readyState !== "ended" && !t.muted; })); } catch (_) {}
        entry.tile.hidden = !hasVideo;
        video.hidden = !hasVideo;
        if (hasVideo) {
          entry.label.textContent = resolveParticipantName(lastSnapshot, peerId);
          remoteVisibleCount += 1;
        }
      });
      if (localTile && localVideo && !localTile.hidden) {
        hasLocalVisible = true;
      }
      var totalVisible = remoteVisibleCount + (hasLocalVisible ? 1 : 0);
      var anyVisible = totalVisible > 0;
      var showVideos = anyVisible && (miniHudMode || !videoCollapsed);
      videos.hidden = !showVideos;
      videos.classList.toggle("dcall-videos--pip", remoteVisibleCount === 1 && hasLocalVisible);
      videos.classList.toggle("dcall-videos--grid", remoteVisibleCount >= 2);
      videos.classList.toggle("dcall-videos--grid-many", totalVisible >= 5);
      videos.classList.toggle("dcall-videos--solo", totalVisible === 1 && !(remoteVisibleCount === 1 && hasLocalVisible));
      videos.setAttribute("data-visible-count", String(totalVisible));
      if (btnToggleVideo) {
        btnToggleVideo.hidden = !anyVisible || miniHudMode || !lastSnapshot || !lastSnapshot.joined;
        setIconButton(btnToggleVideo, videoCollapsed ? "eyeOn" : "eyeOff", videoCollapsed ? "Mostrar vídeo" : "Recolher vídeo", !videoCollapsed);
      }
      if (lastSnapshot) {
        reportHudState(!!lastSnapshot.joined, anyVisible);
      }
      return anyVisible;
    }

    function syncLocalVideo(snapshot) {
      var wantsSelf = !!(snapshot && snapshot.joined && snapshot.cameraEnabled);
      var localStream = null;
      var hasLiveVideo = false;
      if (wantsSelf && controller && controller.media && typeof controller.media.getLocalStream === "function") {
        try { localStream = controller.media.getLocalStream(); } catch (_) { localStream = null; }
        try {
          hasLiveVideo = !!(localStream && typeof localStream.getVideoTracks === "function" &&
            localStream.getVideoTracks().some(function (t) { return t && t.readyState !== "ended"; }));
        } catch (_) { hasLiveVideo = false; }
      }
      if (hasLiveVideo && localStream) {
        if (!localTile || !localVideo) {
          var created = createVideoTile(true, "__local__", "Você");
          localTile = created.tile;
          localVideo = created.video;
          videos.appendChild(localTile);
        }
        if (localVideo.srcObject !== localStream) localVideo.srcObject = localStream;
        localTile.hidden = false;
        localVideo.hidden = false;
        try { var lplay = localVideo.play(); if (lplay && lplay.catch) lplay.catch(function () {}); } catch (_) {}
      } else if (localTile && localVideo) {
        try { localVideo.pause(); } catch (_) {}
        localVideo.srcObject = null;
        localTile.hidden = true;
        localVideo.hidden = true;
      }
      syncVideos();
    }

    function unbindRemoteVideoTrackEvents(stream) {
      if (!stream || typeof stream.getVideoTracks !== "function") return;
      var tracks = [];
      try { tracks = stream.getVideoTracks() || []; } catch (_) { tracks = []; }
      for (var i = 0; i < tracks.length; i++) {
        var t = tracks[i];
        if (!t) continue;
        t.onmute = null;
        t.onunmute = null;
        t.onended = null;
      }
    }

    function bindRemoteVideoTrackEvents(stream) {
      if (!stream || typeof stream.getVideoTracks !== "function") return;
      var tracks = [];
      try { tracks = stream.getVideoTracks() || []; } catch (_) { tracks = []; }
      for (var i = 0; i < tracks.length; i++) {
        var t = tracks[i];
        if (!t) continue;
        t.onmute = syncVideos;
        t.onunmute = syncVideos;
        t.onended = syncVideos;
      }
    }

    function handleAudioPlayError(err) {
      if (err && err.name === "NotAllowedError") {
        showNotice("O áudio da chamada foi bloqueado pelo navegador.", {
          actionLabel: "Ativar áudio da chamada",
          actionName: "unblock-audio",
          sticky: true
        });
      }
    }

    function retryRemoteAudioPlayback() {
      var attempts = [];
      remoteAudio.forEach(function (audio) {
        try {
          var p = audio.play();
          if (p && typeof p.then === "function") attempts.push(p);
        } catch (err) {
          attempts.push(Promise.reject(err));
        }
      });
      if (!attempts.length) { hideNotice(); return; }
      Promise.all(attempts).then(function () { hideNotice(); }, handleAudioPlayError);
    }

    function handleRemoteStream(peerId, stream) {
      if (!stream) {
        var audio = remoteAudio.get(peerId); if (audio) { try { audio.pause(); } catch (_) {} audio.srcObject = null; audio.remove(); remoteAudio.delete(peerId); }
        var entry = remoteVideo.get(peerId);
        if (entry) {
          unbindRemoteVideoTrackEvents(entry.video.srcObject);
          try { entry.video.pause(); } catch (_) {}
          entry.video.srcObject = null;
          entry.tile.remove();
          remoteVideo.delete(peerId);
        }
        syncVideos();
        return;
      }
      var audio = remoteAudio.get(peerId);
      if (!audio) { audio = document.createElement("audio"); audio.autoplay = true; audio.playsInline = true; audioHost.appendChild(audio); remoteAudio.set(peerId, audio); }
      audio.srcObject = stream;
      try { var playing = audio.play(); if (playing && playing.catch) playing.catch(handleAudioPlayError); } catch (err) { handleAudioPlayError(err); }
      var entry = remoteVideo.get(peerId);
      if (!entry) {
        entry = createVideoTile(false, peerId, resolveParticipantName(lastSnapshot, peerId));
        if (localTile && localTile.parentNode === videos) {
          videos.insertBefore(entry.tile, localTile);
        } else {
          videos.appendChild(entry.tile);
        }
        remoteVideo.set(peerId, entry);
      }
      if (entry.video.srcObject && entry.video.srcObject !== stream) unbindRemoteVideoTrackEvents(entry.video.srcObject);
      entry.video.srcObject = stream;
      bindRemoteVideoTrackEvents(stream);
      try { var vplay = entry.video.play(); if (vplay && vplay.catch) vplay.catch(function () {}); } catch (_) {}
      syncVideos();
    }

    function updateElapsedText() {
      if (!barElapsed) return;
      if (lastSnapshot && lastSnapshot.joined && joinedAt > 0) {
        barElapsed.textContent = "· " + formatElapsed(joinedAt, Date.now());
        barElapsed.hidden = false;
      } else {
        barElapsed.textContent = "";
        barElapsed.hidden = true;
      }
    }

    function setButtonIcon(button, iconName) {
      if (!button) return;
      if (button.getAttribute("data-dcall-icon") === iconName) return;
      button.innerHTML = ICONS[iconName] || "";
      button.setAttribute("data-dcall-icon", iconName || "");
    }

    function setIconButton(button, iconName, label, pressed) {
      if (!button) return;
      setButtonIcon(button, iconName);
      button.setAttribute("aria-label", label);
      button.setAttribute("title", label);
      if (pressed === true || pressed === false) button.setAttribute("aria-pressed", pressed ? "true" : "false");
    }

    function setBusy(value) { busy = value; layer.classList.toggle("dcall-busy", busy); renderState(lastSnapshot); }

    function renderState(snapshot) {
      if (!snapshot) return;
      lastSnapshot = snapshot;
      notifySnapshotListeners(snapshot);
      var call = snapshot.call;
      var ringing = snapshot.phase === "ringing" && call && call.status === "Ringing";
      var joining = snapshot.phase === "joining";
      var activeCall = call && call.status === "Active" && snapshot.phase !== "ringing" && snapshot.phase !== "idle";

      if (snapshot.joined && !joinedAt) joinedAt = Date.now();
      if (!snapshot.joined) joinedAt = 0;

      ring.hidden = !ringing;
      bar.hidden = !(snapshot.joined || joining || activeCall);
      if (!snapshot.joined) {
        videoCollapsed = false;
      }
      if (ringing) {
        var name = supportName(snapshot);
        ringTitle.textContent = name === "o suporte" ? "O suporte quer falar com você" : name + " quer falar com você";
        ringText.textContent = "Aceite para entrar com o microfone. A câmera só liga se você ativar.";
        acceptBtn.disabled = busy; declineBtn.disabled = busy;
        if (!wasRinging) {
          try { acceptBtn.focus(); } catch (_) {}
        }
      }
      wasRinging = !!ringing;

      if (!bar.hidden) {
        var nm = supportName(snapshot);
        barTitle.textContent = snapshot.joined ? (miniHudMode ? nm : "Chamada com " + nm) : (joining ? "Entrando na chamada…" : "Chamada ativa com " + nm);
        var nextStatus = connectionLabel(snapshot);
        if (barStatus.textContent !== nextStatus) barStatus.textContent = nextStatus;
        updateElapsedText();
        dot.className = "dcall-dot" + (snapshot.joined ? " dcall-dot--on" : "");
        btnJoin.hidden = snapshot.joined || snapshot.phase !== "available";
        btnJoin.disabled = busy;
        btnMute.disabled = busy || !snapshot.joined;
        btnCamera.disabled = busy || !snapshot.joined;
        if (btnMiniHud) {
          btnMiniHud.hidden = miniHudMode || !snapshot.joined || !(bridge && typeof bridge.SupportCallEnterMiniHUD === "function");
          btnMiniHud.disabled = busy || !snapshot.joined;
        }
        if (btnRestoreWin) {
          btnRestoreWin.hidden = !miniHudMode;
          btnRestoreWin.disabled = busy;
        }
        // Após /start + falha de Join a chamada fica Active/phase available, mas
        // ainda não há sessão (snapshot.joined=false). O usuário precisa poder
        // cancelá-la/encerrá-la — controller.endCall usa _call.id sem sessão.
        var canEndCall = !!(snapshot.joined || (snapshot.phase === "available" && call && call.status === "Active"));
        btnEnd.hidden = !canEndCall;
        btnEnd.disabled = busy || !canEndCall;
        setIconButton(btnMute, snapshot.microphoneMuted ? "micOff" : "micOn",
          snapshot.microphoneMuted ? "Reativar microfone" : "Silenciar microfone", !!snapshot.microphoneMuted);
        setIconButton(btnCamera, snapshot.cameraEnabled ? "cameraOn" : "cameraOff",
          snapshot.cameraEnabled ? "Desligar câmera" : "Ligar câmera", !!snapshot.cameraEnabled);
        setButtonIcon(btnMiniHud, "miniHud");
        setButtonIcon(btnRestoreWin, "restoreWindow");
        setIconButton(btnEnd, "endCall", miniHudMode ? "Sair da chamada" : "Encerrar chamada");
      } else {
        updateElapsedText();
      }
      syncSurfacePlacement();
      syncLocalVideo(snapshot);
      var err = snapshot.error;
      if (err && err.message) {
        var errKey = (err.code || "") + ":" + err.message;
        if (errKey !== lastShownErrorKey) {
          lastShownErrorKey = errKey;
          showNotice(err.message);
        }
      } else {
        lastShownErrorKey = "";
      }
    }

    var controller = overrides.controller || agentFactory.create({
      bridge: bridge,
      media: mediaFactory.create(),
      eventSource: overrides.eventSource || globalObject.wails,
      onRemoteStream: handleRemoteStream,
      pollIntervalMs: overrides.pollIntervalMs
    });

    function handleHudModeEvent(ev) {
      var data = ev && ev.data ? ev.data : ev;
      if (data && typeof data.active === "boolean") {
        miniHudMode = data.active;
        renderState(lastSnapshot);
      }
    }
    var hudEvents = overrides.eventSource || globalObject.wails;
    if (hudEvents && typeof hudEvents.on === "function") {
      try { unsubHudMode = hudEvents.on("supportcall:hud-mode", handleHudModeEvent); } catch (_) { unsubHudMode = null; }
    }
    if (typeof globalObject.MutationObserver === "function") {
      var chatViewEl = document.getElementById("supportChatView");
      if (chatViewEl) {
        try {
          viewObserver = new globalObject.MutationObserver(function () {
            if (lastSnapshot) syncSurfacePlacement();
          });
          viewObserver.observe(chatViewEl, { attributes: true, attributeFilter: ["class", "hidden"] });
        } catch (_) { viewObserver = null; }
      }
    }

    controller.subscribe(renderState);
    var handleActionClick = function (event) {
      var target = event.target && event.target.closest ? event.target.closest("[data-dcall-action]") : null;
      if (!target || target.disabled) return;
      // Quando #dcallSurface está dentro de #dcallLayer, evita disparo duplo no bubbling.
      if (event.currentTarget === layer && surface && surface.contains(target)) return;
      var action = target.getAttribute("data-dcall-action");
      if (action === "dismiss-notice") { hideNotice(); return; }
      if (action === "unblock-audio") { retryRemoteAudioPlayback(); return; }
      if (action === "toggle-video") { videoCollapsed = !videoCollapsed; syncVideos(); return; }
      if (action === "mini-hud") {
        if (bridge && typeof bridge.SupportCallEnterMiniHUD === "function") {
          Promise.resolve(bridge.SupportCallEnterMiniHUD()).then(function (ok) {
            if (ok) { miniHudMode = true; renderState(lastSnapshot); }
          }).catch(function () {});
        }
        return;
      }
      if (action === "restore-window") {
        if (bridge && typeof bridge.SupportCallExitMiniHUD === "function") {
          Promise.resolve(bridge.SupportCallExitMiniHUD()).then(function () {
            miniHudMode = false;
            renderState(lastSnapshot);
          }).catch(function () {});
        }
        return;
      }
      if (busy) return;
      var promise = null;
      if (action === "accept") { hideNotice(); setBusy(true); promise = controller.acceptCall(); }
      else if (action === "decline") { hideNotice(); setBusy(true); promise = controller.declineCall(); }
      else if (action === "join") { hideNotice(); setBusy(true); promise = controller.joinActiveCall(); }
      else if (action === "mute") { controller.toggleMicrophoneMute(); renderState(controller.snapshot()); return; }
      else if (action === "camera") { setBusy(true); promise = controller.setCameraEnabled(!lastSnapshot.cameraEnabled); }
      else if (action === "end") { setBusy(true); promise = controller.endCall(); }
      if (!promise) return;
      Promise.resolve(promise).catch(function () {}).then(function () { setBusy(false); renderState(controller.snapshot()); });
    };
    layer.addEventListener("click", handleActionClick);
    if (surface) surface.addEventListener("click", handleActionClick);

    elapsedTimer = setInterval(function () { if (lastSnapshot && lastSnapshot.joined) updateElapsedText(); }, 1000);
    if (elapsedTimer && elapsedTimer.unref) elapsedTimer.unref();

    function releaseLeaseOnUnload() {
      if (ownerTimer) { clearInterval(ownerTimer); ownerTimer = null; }
      if (useLease) releaseOwnerLease(ownerChannel);
      if (ownerChannel) { try { ownerChannel.close(); } catch (_) {} ownerChannel = null; }
    }
    if (useLease && typeof globalObject.addEventListener === "function") {
      globalObject.addEventListener("pagehide", releaseLeaseOnUnload);
      globalObject.addEventListener("beforeunload", releaseLeaseOnUnload);
    }

    var instance = {
      controller: controller, render: function () { renderState(controller.snapshot()); },
      showError: function (message) { showNotice(String(message || "Falha na chamada de suporte.")); },
      handleRemoteStream: handleRemoteStream,
      dispose: function () {
        if (elapsedTimer) clearInterval(elapsedTimer); elapsedTimer = null;
        if (noticeTimer) clearTimeout(noticeTimer); noticeTimer = null;
        if (viewObserver) { try { viewObserver.disconnect(); } catch (_) {} viewObserver = null; }
        if (typeof unsubHudMode === "function") { try { unsubHudMode(); } catch (_) {} unsubHudMode = null; }
        if (surface) surface.removeEventListener("click", handleActionClick);
        layer.removeEventListener("click", handleActionClick);
        if (useLease && typeof globalObject.removeEventListener === "function") {
          globalObject.removeEventListener("pagehide", releaseLeaseOnUnload);
          globalObject.removeEventListener("beforeunload", releaseLeaseOnUnload);
        }
        releaseLeaseOnUnload();
        remoteAudio.forEach(function (audio) { try { audio.pause(); } catch (_) {} audio.srcObject = null; audio.remove(); }); remoteAudio.clear();
        remoteVideo.forEach(function (entry) { unbindRemoteVideoTrackEvents(entry.video.srcObject); try { entry.video.pause(); } catch (_) {} entry.video.srcObject = null; entry.tile.remove(); }); remoteVideo.clear();
        if (localTile && localVideo) { try { localVideo.pause(); } catch (_) {} localVideo.srcObject = null; localTile.remove(); localTile = null; localVideo = null; }
        var dock = document.getElementById("scCallDock");
        if (dock) dock.hidden = true;
        if (surface && surface.parentNode) surface.parentNode.removeChild(surface);
        if (document.body && document.body.classList) {
          document.body.classList.remove("dcall-active");
          document.body.classList.remove("dcall-mini-hud");
        }
        reportHudState(false, false);
        controller.dispose();
        if (layer && layer.parentNode) layer.parentNode.removeChild(layer);
        if (globalObject.__discoverySupportCallUi === instance) globalObject.__discoverySupportCallUi = null;
        notifySnapshotListeners(null);
      }
    };
    globalObject.__discoverySupportCallUi = instance;
    try { instance.ready = Promise.resolve(controller.start()).catch(function () {}); }
    catch (_) { instance.ready = Promise.resolve(); }
    renderState(controller.snapshot());
    return instance;
  }

  var wakePromise = null;
  var wakePending = false;
  var autoInitTimer = null;

  function autoDependenciesReady() {
    if (typeof window === "undefined" || typeof document === "undefined") return false;
    var bridge = window.go && window.go.app && window.go.app.App;
    return !!(bridge && typeof bridge.SupportCallCurrent === "function" &&
      window.DiscoverySupportCallAgent && window.DiscoverySupportCallMedia &&
      window.wails && typeof window.wails.on === "function");
  }

  // O bootstrap carrega dezenas de scripts em sequência. Se as bindings/dependências
  // demorarem mais de 3 s, não desistir de imediato nem consultar a 10 Hz para
  // sempre: 100 ms nas primeiras 30 tentativas e depois 1s → 2s → 4s → 5s (teto).
  function autoInitDelay(attempt) {
    if (attempt < 30) return 100;
    if (attempt === 30) return 1000;
    if (attempt === 31) return 2000;
    if (attempt === 32) return 4000;
    return 5000;
  }

  function scheduleAutoInit(attempt, delay) {
    if (typeof window === "undefined") return;
    autoInitTimer = setTimeout(function () { autoInitTimer = null; autoInit(attempt); }, delay);
  }

  function cancelAutoInit() {
    if (autoInitTimer !== null) {
      try { clearTimeout(autoInitTimer); } catch (_) {}
      autoInitTimer = null;
    }
  }

  function autoInit(attempt) {
    attempt = typeof attempt === "number" ? attempt : 0;
    if (typeof window === "undefined" || typeof document === "undefined") return;
    if (globalObject.__discoverySupportCallUi) return;
    if (autoDependenciesReady()) {
      try {
        if (initSupportCallUi({ bridge: window.go.app.App, eventSource: window.wails })) return;
      } catch (err) {
        if (typeof console !== "undefined" && console.warn) console.warn("[support-call] autoInit falhou; tentando de novo:", err);
      }
    }
    // 33 é o teto da tentativa: a partir daí o timer continua a cada 5 s.
    scheduleAutoInit(Math.min(attempt + 1, 33), autoInitDelay(attempt));
  }

  function waitForSupportCallUi() {
    if (globalObject.__discoverySupportCallUi) return Promise.resolve(globalObject.__discoverySupportCallUi);
    if (typeof window === "undefined" || typeof document === "undefined") return Promise.resolve(null);
    return new Promise(function (resolve) {
      var attempts = 0;
      function tryInit() {
        if (globalObject.__discoverySupportCallUi) { resolve(globalObject.__discoverySupportCallUi); return; }
        if (autoDependenciesReady()) {
          try {
            var created = initSupportCallUi({ bridge: window.go.app.App, eventSource: window.wails });
            if (created) { resolve(created); return; }
          } catch (err) {
            if (typeof console !== "undefined" && console.warn) console.warn("[support-call] falha ao inicializar a UI pelo toque:", err);
          }
        }
        attempts += 1;
        if (attempts >= 50) { resolve(null); return; }
        setTimeout(tryInit, 100);
      }
      tryInit();
    });
  }

  // Um toque pode chegar durante accept/join/decline/end (operation) ou durante
  // outro wake. refreshCurrent(true, true) agora espera a operation acabar; e
  // wakePending garante que, se outro toque chegou nesse meio-tempo, um segundo
  // Current é feito antes de a Promise comum resolver (sem snapshot velho).
  function wakeOnce() {
    wakePending = false;
    return waitForSupportCallUi().then(function (instance) {
      if (!instance) return false;
      return Promise.resolve(instance.ready).then(function () {
        // O erro deste refresh é mostrado por showError abaixo; não o deixar
        // preso em snapshot.error (o poll seguinte poderia mantê-lo na tela).
        return instance.controller.refreshCurrent(true, true);
      }).then(function () {
        instance.render();
        return true;
      }, function (err) {
        var message = err && err.message ? err.message : String(err || "Falha ao consultar a chamada.");
        if (instance && typeof instance.showError === "function") instance.showError("Não foi possível abrir a chamada: " + message);
        return false;
      });
    }).catch(function (err) {
      var existing = globalObject.__discoverySupportCallUi;
      if (existing && typeof existing.showError === "function") {
        existing.showError("Não foi possível abrir a chamada: " + (err && err.message ? err.message : String(err)));
      }
      return false;
    });
  }

  function drainWake() {
    return wakeOnce().then(function (result) {
      if (wakePending) return drainWake();
      return result;
    });
  }

  // Chamado pelo handler real de notification:new (app-core-globals.js) ao
  // receber support_call_ringing. Desperta a UI mesmo se o autoInit tiver
  // expirado e força um SupportCallCurrent imediato (o poll comum pode estar
  // suspenso com a janela no tray). Promise coalescida evita duplicar prompts.
  function wakeForIncomingCall(notification) {
    if (!globalObject.__discoverySupportCallUi && hasOtherLiveOwner()) {
      var ch = openOwnerChannel();
      if (ch) {
        try { ch.postMessage({ type: "wake", notification: notification || null }); ch.close(); } catch (_) {}
      }
      return Promise.resolve(true);
    }
    wakePending = true;
    if (wakePromise) return wakePromise;
    var pending = drainWake();
    var tracked = pending.then(function (result) {
      if (wakePromise === tracked) wakePromise = null;
      return result;
    }, function (err) {
      if (wakePromise === tracked) wakePromise = null;
      throw err;
    });
    wakePromise = tracked;
    return tracked;
  }


  function startNewCall() {
    return waitForSupportCallUi().then(function (instance) {
      if (!instance || !instance.controller || typeof instance.controller.startCall !== "function") {
        var err = new Error("As chamadas não estão disponíveis neste momento.");
        err.code = "call_unavailable";
        throw err;
      }
      return Promise.resolve(instance.controller.startCall()).then(function (snapshot) {
        try { instance.render(); } catch (_) {}
        return snapshot;
      });
    });
  }

  var api = { init: initSupportCallUi, wakeForIncomingCall: wakeForIncomingCall, formatElapsed: formatElapsed, supportName: supportName, connectionLabel: connectionLabel,
    startNewCall: startNewCall, startCall: startNewCall, subscribe: subscribeSnapshots, getSnapshot: currentSnapshot, callButtonState: callButtonState };
  if (typeof module === "object" && module.exports) module.exports = api;
  if (typeof window !== "undefined" && typeof document !== "undefined") {
    if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", function () { scheduleAutoInit(0, 0); }, { once: true });
    else scheduleAutoInit(0, 0);
    window.addEventListener("pagehide", cancelAutoInit);
    window.addEventListener("beforeunload", cancelAutoInit);
  }
  return api;
});
