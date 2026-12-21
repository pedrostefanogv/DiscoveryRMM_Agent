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
    '  <section class="dcall-bar" id="dcallBar" role="region" aria-label="Chamada de suporte" hidden>',
    '    <div class="dcall-bar-info">',
    '      <span class="dcall-dot" id="dcallDot" aria-hidden="true"></span>',
    '      <div class="dcall-bar-copy">',
    '        <strong id="dcallBarTitle">Chamada de suporte</strong>',
    '        <div class="dcall-status-row">',
    '          <span class="dcall-status" id="dcallBarStatus" role="status">Conectando…</span>',
    '          <span class="dcall-elapsed" id="dcallBarElapsed" aria-live="off" hidden></span>',
    '        </div>',
    '      </div>',
    '    </div>',
    '    <div class="dcall-bar-actions">',
    '      <button type="button" class="dcall-btn dcall-btn--primary" data-dcall-action="join" hidden>Entrar na chamada</button>',
    '      <button type="button" class="dcall-btn" data-dcall-action="mute" aria-pressed="false">Silenciar mic</button>',
    '      <button type="button" class="dcall-btn" data-dcall-action="camera" aria-pressed="false">Câmera</button>',
    '      <button type="button" class="dcall-btn dcall-btn--danger" data-dcall-action="end" hidden>Encerrar</button>',
    '    </div>',
    '  </section>',
    '  <div class="dcall-videos" id="dcallVideos" aria-label="Vídeo dos participantes" hidden></div>',
    '  <div class="dcall-notice" id="dcallNotice" role="alert" hidden>',
    '    <span class="dcall-notice-text" id="dcallNoticeText"></span>',
    '    <div class="dcall-notice-actions" id="dcallNoticeActions" hidden></div>',
    '    <button type="button" class="dcall-notice-close" data-dcall-action="dismiss-notice" aria-label="Fechar aviso">&times;</button>',
    '  </div>',
    '  <div class="dcall-audio" id="dcallAudio" aria-hidden="true"></div>',
    '</div>'
  ].join("\n");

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
    var btnMute = layer.querySelector('[data-dcall-action="mute"]');
    var btnCamera = layer.querySelector('[data-dcall-action="camera"]');
    var btnEnd = layer.querySelector('[data-dcall-action="end"]');
    var acceptBtn = layer.querySelector('[data-dcall-action="accept"]');
    var declineBtn = layer.querySelector('[data-dcall-action="decline"]');

    var remoteAudio = new Map();
    var remoteVideo = new Map();
    var localVideo = null;
    var lastSnapshot = null;
    var lastShownErrorKey = "";
    var wasRinging = false;
    var busy = false;
    var joinedAt = 0;
    var noticeTimer = null;
    var elapsedTimer = null;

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
      var anyVisible = false;
      remoteVideo.forEach(function (video) {
        var stream = video.srcObject; var hasVideo = false;
        try { hasVideo = !!(stream && stream.getVideoTracks && stream.getVideoTracks().some(function (t) { return t.readyState !== "ended" && !t.muted; })); } catch (_) {}
        video.hidden = !hasVideo;
        if (hasVideo) anyVisible = true;
      });
      if (localVideo && !localVideo.hidden) anyVisible = true;
      videos.hidden = !anyVisible;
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
        if (!localVideo) {
          localVideo = document.createElement("video");
          localVideo.autoplay = true;
          localVideo.playsInline = true;
          localVideo.muted = true;
          localVideo.className = "dcall-video dcall-video--self";
          localVideo.setAttribute("data-dcall-self", "true");
          localVideo.setAttribute("aria-label", "Pré-visualização da sua câmera");
          videos.appendChild(localVideo);
        }
        if (localVideo.srcObject !== localStream) localVideo.srcObject = localStream;
        localVideo.hidden = false;
        try { var lplay = localVideo.play(); if (lplay && lplay.catch) lplay.catch(function () {}); } catch (_) {}
      } else if (localVideo) {
        try { localVideo.pause(); } catch (_) {}
        localVideo.srcObject = null;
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
        var video = remoteVideo.get(peerId); if (video) { unbindRemoteVideoTrackEvents(video.srcObject); try { video.pause(); } catch (_) {} video.srcObject = null; video.remove(); remoteVideo.delete(peerId); }
        syncVideos();
        return;
      }
      var audio = remoteAudio.get(peerId);
      if (!audio) { audio = document.createElement("audio"); audio.autoplay = true; audio.playsInline = true; audioHost.appendChild(audio); remoteAudio.set(peerId, audio); }
      audio.srcObject = stream;
      try { var playing = audio.play(); if (playing && playing.catch) playing.catch(handleAudioPlayError); } catch (err) { handleAudioPlayError(err); }
      var video = remoteVideo.get(peerId);
      if (!video) {
        video = document.createElement("video"); video.autoplay = true; video.playsInline = true; video.muted = true;
        video.className = "dcall-video"; video.setAttribute("data-dcall-peer", peerId);
        videos.appendChild(video); remoteVideo.set(peerId, video);
      }
      if (video.srcObject && video.srcObject !== stream) unbindRemoteVideoTrackEvents(video.srcObject);
      video.srcObject = stream;
      bindRemoteVideoTrackEvents(stream);
      try { var vplay = video.play(); if (vplay && vplay.catch) vplay.catch(function () {}); } catch (_) {}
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

    function setBusy(value) { busy = value; layer.classList.toggle("dcall-busy", busy); renderState(lastSnapshot); }

    function renderState(snapshot) {
      if (!snapshot) return;
      lastSnapshot = snapshot;
      var call = snapshot.call;
      var ringing = snapshot.phase === "ringing" && call && call.status === "Ringing";
      var joining = snapshot.phase === "joining";
      var activeCall = call && call.status === "Active" && snapshot.phase !== "ringing" && snapshot.phase !== "idle";

      if (snapshot.joined && !joinedAt) joinedAt = Date.now();
      if (!snapshot.joined) joinedAt = 0;

      ring.hidden = !ringing;
      bar.hidden = !(snapshot.joined || joining || activeCall);
      if (document.body && document.body.classList) {
        document.body.classList.toggle("dcall-active", !bar.hidden);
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
        barTitle.textContent = snapshot.joined ? "Chamada com " + nm : (joining ? "Entrando na chamada…" : "Chamada ativa com " + nm);
        var nextStatus = connectionLabel(snapshot);
        if (barStatus.textContent !== nextStatus) barStatus.textContent = nextStatus;
        updateElapsedText();
        dot.className = "dcall-dot" + (snapshot.joined ? " dcall-dot--on" : "");
        btnJoin.hidden = snapshot.joined || snapshot.phase !== "available";
        btnJoin.disabled = busy;
        btnMute.disabled = busy || !snapshot.joined;
        btnCamera.disabled = busy || !snapshot.joined;
        btnEnd.hidden = !snapshot.joined;
        btnEnd.disabled = busy || !snapshot.joined;
        btnMute.setAttribute("aria-pressed", snapshot.microphoneMuted ? "true" : "false");
        btnMute.textContent = snapshot.microphoneMuted ? "Reativar mic" : "Silenciar mic";
        btnCamera.setAttribute("aria-pressed", snapshot.cameraEnabled ? "true" : "false");
        btnCamera.textContent = snapshot.cameraEnabled ? "Desligar câmera" : "Câmera";
      } else {
        updateElapsedText();
      }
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

    controller.subscribe(renderState);
    layer.addEventListener("click", function (event) {
      var target = event.target && event.target.closest ? event.target.closest("[data-dcall-action]") : null;
      if (!target || target.disabled) return;
      var action = target.getAttribute("data-dcall-action");
      if (action === "dismiss-notice") { hideNotice(); return; }
      if (action === "unblock-audio") { retryRemoteAudioPlayback(); return; }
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
    });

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
        if (useLease && typeof globalObject.removeEventListener === "function") {
          globalObject.removeEventListener("pagehide", releaseLeaseOnUnload);
          globalObject.removeEventListener("beforeunload", releaseLeaseOnUnload);
        }
        releaseLeaseOnUnload();
        remoteAudio.forEach(function (audio) { try { audio.pause(); } catch (_) {} audio.srcObject = null; audio.remove(); }); remoteAudio.clear();
        remoteVideo.forEach(function (video) { unbindRemoteVideoTrackEvents(video.srcObject); try { video.pause(); } catch (_) {} video.srcObject = null; video.remove(); }); remoteVideo.clear();
        if (localVideo) { try { localVideo.pause(); } catch (_) {} localVideo.srcObject = null; localVideo.remove(); localVideo = null; }
        if (document.body && document.body.classList) document.body.classList.remove("dcall-active");
        controller.dispose();
        if (layer && layer.parentNode) layer.parentNode.removeChild(layer);
        if (globalObject.__discoverySupportCallUi === instance) globalObject.__discoverySupportCallUi = null;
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

  var api = { init: initSupportCallUi, wakeForIncomingCall: wakeForIncomingCall, formatElapsed: formatElapsed, supportName: supportName, connectionLabel: connectionLabel };
  if (typeof module === "object" && module.exports) module.exports = api;
  if (typeof window !== "undefined" && typeof document !== "undefined") {
    if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", function () { scheduleAutoInit(0, 0); }, { once: true });
    else scheduleAutoInit(0, 0);
    window.addEventListener("pagehide", cancelAutoInit);
    window.addEventListener("beforeunload", cancelAutoInit);
  }
  return api;
});
