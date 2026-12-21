import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
const require = createRequire(import.meta.url);
const ui = require("./support-call-ui.js");

let JSDOM = null;
try { ({ JSDOM } = require("../../../../DiscoveryRMM_Site/node_modules/jsdom")); } catch (_) { /* teste DOM é opcional */ }

test("UI DOM: banner de toque, aceite e barra ativa com mudo/câmera/encerrar", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
  const previous = { window: globalThis.window, document: globalThis.document, agent: globalThis.DiscoverySupportCallAgent, media: globalThis.DiscoverySupportCallMedia };
  globalThis.window = dom.window; globalThis.document = dom.window.document;
  globalThis.DiscoverySupportCallAgent = { create() { throw new Error("não deveria criar controller com override"); } };
  globalThis.DiscoverySupportCallMedia = { create() { throw new Error("não deveria criar mídia com override"); } };
  const listeners = [];
  let accepted = 0, declined = 0, muted = 0, camera = 0, ended = 0;
  const call = { status: "Ringing", participants: [{ id: "h", role: "Host", status: "Active", displayName: "Ana" }] };
  let snapshot = { phase: "ringing", call, joined: false, me: null, peers: [], microphoneMuted: false, cameraEnabled: false, error: null };
  const controller = {
    snapshot: () => snapshot,
    subscribe(fn) { listeners.push(fn); return () => {}; },
    async start() { return snapshot; },
    async acceptCall() { accepted += 1; snapshot = { ...snapshot, phase: "joining", call: { ...call, status: "Active" } }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async declineCall() { declined += 1; snapshot = { ...snapshot, phase: "idle", call: null }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async joinActiveCall() { return snapshot; },
    toggleMicrophoneMute() { muted += 1; snapshot = { ...snapshot, microphoneMuted: !snapshot.microphoneMuted }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async setCameraEnabled(value) { camera += 1; snapshot = { ...snapshot, cameraEnabled: !!value }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async endCall() { ended += 1; snapshot = { ...snapshot, phase: "idle", call: null, joined: false }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async dispose() {},
  };
  const bridge = { SupportCallCurrent() { return Promise.resolve(snapshot); } };
  try {
    const instance = ui.init({ controller, bridge, eventSource: { on() { return () => {}; } } });
    const doc = dom.window.document;
    const ring = doc.getElementById("dcallRing"); const bar = doc.getElementById("dcallBar");
    assert.equal(ring.hidden, false);
    assert.match(doc.getElementById("dcallRingTitle").textContent, /Ana quer falar com você/);
    assert.equal(bar.hidden, true);
    ring.querySelector('[data-dcall-action="accept"]').click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(accepted, 1);
    assert.equal(ring.hidden, true);
    assert.equal(bar.hidden, false);
    // O controller fake emite joining; a UI mostra progresso e não perde o feedback.
    assert.match(doc.getElementById("dcallBarTitle").textContent, /Entrando/);
    // Promove para active/joined e re-renderiza pelo mesmo listener.
    snapshot = { phase: "active", call: { ...call, status: "Active" }, joined: true, me: { participantId: "e", generation: 1 }, peers: [{ connectionState: "connected" }], microphoneMuted: false, cameraEnabled: false, error: null };
    listeners.forEach((fn) => fn(snapshot));
    assert.equal(bar.hidden, false);
    assert.match(doc.getElementById("dcallBarStatus").textContent, /Conectada/);
    bar.querySelector('[data-dcall-action="mute"]').click();
    assert.equal(muted, 1);
    bar.querySelector('[data-dcall-action="camera"]').click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(camera, 1);
    assert.equal(dom.window.document.querySelector('[data-dcall-action="camera"]').getAttribute("aria-pressed"), "true");
    bar.querySelector('[data-dcall-action="end"]').click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(ended, 1);
    assert.equal(bar.hidden, true);
    instance.dispose();
  } finally {
    dom.window.close();
    globalThis.window = previous.window; globalThis.document = previous.document;
    globalThis.DiscoverySupportCallAgent = previous.agent; globalThis.DiscoverySupportCallMedia = previous.media;
  }
});

test("UI wake: toque durante wake em voo agenda um trailing refreshCurrent e compartilha a promise", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
  const previous = { window: globalThis.window, document: globalThis.document, agent: globalThis.DiscoverySupportCallAgent, media: globalThis.DiscoverySupportCallMedia };
  globalThis.window = dom.window; globalThis.document = dom.window.document;
  globalThis.DiscoverySupportCallAgent = { create() { throw new Error("não deveria criar controller com override"); } };
  globalThis.DiscoverySupportCallMedia = { create() { throw new Error("não deveria criar mídia com override"); } };
  let snapshot = { phase: "idle", call: null, joined: false, me: null, peers: [], microphoneMuted: false, cameraEnabled: false, error: null };
  let refreshCalls = 0;
  const pendingRefresh = [];
  const controller = {
    snapshot: () => snapshot,
    subscribe() { return () => {}; },
    async start() { return snapshot; },
    refreshCurrent() {
      refreshCalls += 1;
      return new Promise((resolve) => pendingRefresh.push(() => { snapshot = { ...snapshot, phase: "ringing" }; resolve(snapshot); }));
    },
    async dispose() {},
  };
  let instance = null;
  try {
    instance = ui.init({ controller, bridge: { SupportCallCurrent() { return Promise.resolve(snapshot); } }, eventSource: { on() { return () => {}; } } });
    await instance.ready;
    const first = ui.wakeForIncomingCall({});
    const duplicate = ui.wakeForIncomingCall({});
    assert.equal(first, duplicate, "toques repetidos compartilham a mesma Promise");
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(refreshCalls, 1);
    const duringWake = ui.wakeForIncomingCall({});
    assert.equal(duringWake, first, "toque durante o wake pendente usa a mesma Promise");
    pendingRefresh.shift()();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(refreshCalls, 2, "toque durante wake em voo exige um refresh trailing");
    pendingRefresh.shift()();
    assert.equal(await first, true);
    assert.equal(await duringWake, true);
    assert.equal(refreshCalls, 2, "não pode entrar em loop de refresh sem novo toque");
  } finally {
    if (instance) await Promise.resolve(instance.dispose());
    dom.window.close();
    globalThis.window = previous.window; globalThis.document = previous.document;
    globalThis.DiscoverySupportCallAgent = previous.agent; globalThis.DiscoverySupportCallMedia = previous.media;
  }
});

test("UI DOM: timer imediato 00:00 com aria-live=off, notice não trava e fecha no X, End disponível em available, foco no Aceitar, autoplay e self-preview", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
  const previous = { window: globalThis.window, document: globalThis.document, agent: globalThis.DiscoverySupportCallAgent, media: globalThis.DiscoverySupportCallMedia };
  globalThis.window = dom.window; globalThis.document = dom.window.document;
  globalThis.DiscoverySupportCallAgent = { create() { throw new Error("override"); } };
  globalThis.DiscoverySupportCallMedia = { create() { throw new Error("override"); } };
  const listeners = [];
  const call = { status: "Ringing", participants: [{ id: "h", role: "Host", status: "Active", displayName: "Ana" }] };
  let snapshot = { phase: "ringing", call, joined: false, me: null, peers: [], microphoneMuted: false, cameraEnabled: false, error: null };
  const fakeLocalTrack = { kind: "video", readyState: "live" };
  const fakeLocalStream = { getVideoTracks: () => [fakeLocalTrack] };
  let endCalls = 0;
  const controller = {
    media: { getLocalStream: () => (snapshot.cameraEnabled ? fakeLocalStream : null) },
    snapshot: () => snapshot,
    subscribe(fn) { listeners.push(fn); return () => {}; },
    async start() { return snapshot; },
    toggleMicrophoneMute() { snapshot = { ...snapshot, microphoneMuted: !snapshot.microphoneMuted }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async endCall() { endCalls += 1; snapshot = { ...snapshot, phase: "idle", call: null, joined: false }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async dispose() {},
  };
  const bridge = { SupportCallCurrent() { return Promise.resolve(snapshot); } };
  let instance = null;
  try {
    instance = ui.init({ controller, bridge, eventSource: { on() { return () => {}; } } });
    const doc = dom.window.document;
    const acceptBtn = doc.querySelector('[data-dcall-action="accept"]');
    const endBtn = doc.querySelector('[data-dcall-action="end"]');
    assert.equal(doc.activeElement, acceptBtn, "foco deve ir para Aceitar quando o banner de toque abre");
    assert.equal(endBtn.hidden, true, "durante o toque ainda não há chamada ativa para encerrar");

    // Fase available (não joined) após SupportCallStart + falha de Join: a chamada
    // está Active; o usuário PRECISA poder encerrá-la/cancelá-la mesmo sem sessão.
    snapshot = { phase: "available", call: { ...call, status: "Active" }, joined: false, me: null, peers: [], microphoneMuted: false, cameraEnabled: false, error: { code: "join_failed", message: "Falha ao entrar na chamada." } };
    listeners.forEach((fn) => fn(snapshot));
    assert.equal(endBtn.hidden, false, "chamada Active em available precisa mostrar Encerrar");
    assert.equal(endBtn.disabled, false);
    assert.equal(endBtn.getAttribute("aria-label"), "Encerrar chamada");
    assert.equal(endBtn.getAttribute("title"), "Encerrar chamada");
    assert.equal(endBtn.getAttribute("data-dcall-icon"), "endCall");
    assert.ok(endBtn.querySelector("svg"));
    assert.equal(doc.body.classList.contains("dcall-active"), true);
    endBtn.click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(endCalls, 1, "Encerrar em available chama controller.endCall (sem session)");
    assert.equal(snapshot.call, null);
    assert.equal(doc.getElementById("dcallBar").hidden, true, "após encerrar a faixa da chamada some");

    // Entra na chamada: 00:00 aparece imediatamente em span aria-live=off separado do role=status
    snapshot = { phase: "active", call: { ...call, status: "Active" }, joined: true, me: { participantId: "e", generation: 1 }, peers: [{ connectionState: "connected" }], microphoneMuted: false, cameraEnabled: false, error: { code: "err1", message: "Falha temporária" } };
    listeners.forEach((fn) => fn(snapshot));
    const barStatus = doc.getElementById("dcallBarStatus");
    const barElapsed = doc.getElementById("dcallBarElapsed");
    assert.equal(barStatus.getAttribute("role"), "status");
    assert.equal(barStatus.textContent, "Conectada");
    assert.equal(barElapsed.getAttribute("aria-live"), "off");
    assert.equal(barElapsed.hidden, false);
    assert.match(barElapsed.textContent, /00:00/);
    assert.equal(endBtn.hidden, false);
    const muteBtn = doc.querySelector('[data-dcall-action="mute"]');
    assert.equal(muteBtn.getAttribute("aria-label"), "Silenciar microfone");
    assert.equal(muteBtn.getAttribute("title"), "Silenciar microfone");
    assert.equal(muteBtn.textContent.trim(), "", "botão de mic deve ser icon-only");
    assert.ok(muteBtn.querySelector("svg"), "botão de mic precisa ter SVG inline");

    // Notice exibe erro, fecha no botão X e não reabre no próximo render com o mesmo erro
    const notice = doc.getElementById("dcallNotice");
    assert.equal(notice.hidden, false);
    doc.querySelector('[data-dcall-action="dismiss-notice"]').click();
    assert.equal(notice.hidden, true);
    listeners.forEach((fn) => fn(snapshot));
    assert.equal(notice.hidden, true, "mesmo erro não deve reabrir notice fechado manualmente");

    // Self-camera preview renderiza vídeo espelhado
    snapshot = { ...snapshot, cameraEnabled: true };
    listeners.forEach((fn) => fn(snapshot));
    const selfVideo = doc.querySelector('[data-dcall-self="true"]');
    assert.ok(selfVideo, "preview local deve ser criado quando câmera ativa");
    assert.equal(selfVideo.hidden, false);
    assert.equal(selfVideo.muted, true);
    assert.equal(doc.getElementById("dcallVideos").hidden, false);

    // Remote track listeners são limpos ao remover stream; autoplay NotAllowedError mostra botão
    const remoteTrack = { kind: "video", readyState: "live", muted: false, onmute: null, onunmute: null, onended: null };
    const remoteStream = { getVideoTracks: () => [remoteTrack] };
    const origCreate = doc.createElement.bind(doc);
    let playAttempts = 0;
    doc.createElement = (tag) => {
      const el = origCreate(tag);
      if (tag === "audio") {
        el.play = () => {
          playAttempts += 1;
          if (playAttempts === 1) { const e = new Error("blocked"); e.name = "NotAllowedError"; return Promise.reject(e); }
          return Promise.resolve();
        };
        el.pause = () => {};
      }
      if (tag === "video") { el.play = () => Promise.resolve(); el.pause = () => {}; }
      return el;
    };
    instance.handleRemoteStream("peer-1", remoteStream);
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(typeof remoteTrack.onmute, "function");
    assert.equal(notice.hidden, false);
    const unblockBtn = doc.querySelector('[data-dcall-action="unblock-audio"]');
    assert.ok(unblockBtn, "NotAllowedError deve mostrar botão Ativar áudio da chamada");
    assert.match(unblockBtn.textContent, /Ativar áudio da chamada/);
    unblockBtn.click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(playAttempts, 2);
    assert.equal(notice.hidden, true, "desbloquear áudio fecha o aviso");

    instance.handleRemoteStream("peer-1", null);
    assert.equal(remoteTrack.onmute, null, "listener onmute deve ser limpo na remoção do stream");
    assert.equal(remoteTrack.onunmute, null);
    assert.equal(remoteTrack.onended, null);

    instance.dispose();
    assert.equal(doc.body.classList.contains("dcall-active"), false);
  } finally {
    if (instance) instance.dispose();
    dom.window.close();
    globalThis.window = previous.window; globalThis.document = previous.document;
    globalThis.DiscoverySupportCallAgent = previous.agent; globalThis.DiscoverySupportCallMedia = previous.media;
  }
});

test("UI lease: janela secundária não instancia segundo SupportCallAgent enquanto a primária segura o lease", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/chat-window.html" });
  const previous = { window: globalThis.window, document: globalThis.document, localStorage: globalThis.localStorage, agent: globalThis.DiscoverySupportCallAgent, media: globalThis.DiscoverySupportCallMedia };
  globalThis.window = dom.window; globalThis.document = dom.window.document; globalThis.localStorage = dom.window.localStorage;
  let createdCount = 0;
  globalThis.DiscoverySupportCallAgent = { create() { createdCount += 1; return { snapshot: () => ({ phase: "idle", call: null, joined: false, peers: [] }), subscribe: () => () => {}, start: async () => {}, dispose: async () => {} }; } };
  globalThis.DiscoverySupportCallMedia = { create() { return {}; } };
  try {
    dom.window.localStorage.setItem("discovery.supportcall.owner", JSON.stringify({ id: "other-main-window", ts: Date.now() }));
    const blocked = ui.init({ bridge: { SupportCallCurrent: async () => ({}) }, eventSource: { on: () => () => {} } });
    assert.equal(blocked, null, "não deve inicializar segunda instância com outro owner ativo");
    assert.equal(createdCount, 0);

    // Quando o lease expira, a janela pode assumir
    dom.window.localStorage.setItem("discovery.supportcall.owner", JSON.stringify({ id: "other-main-window", ts: Date.now() - 10000 }));
    const taken = ui.init({ bridge: { SupportCallCurrent: async () => ({}) }, eventSource: { on: () => () => {} } });
    assert.ok(taken, "deve assumir quando lease anterior expirou");
    assert.equal(createdCount, 1);
    taken.dispose();
  } finally {
    dom.window.close();
    globalThis.window = previous.window; globalThis.document = previous.document; globalThis.localStorage = previous.localStorage;
    globalThis.DiscoverySupportCallAgent = previous.agent; globalThis.DiscoverySupportCallMedia = previous.media;
  }
});

test("UI dock PiP e Mini-HUD: acopla no chat sem cobrir composer, ativa PiP e alterna Mini-HUD sem disparo duplo", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
  const dom = new JSDOM('<!doctype html><html><body><main id="supportChatView"><div id="scCallDock" hidden></div></main></body></html>', { url: "http://localhost/" });
  const previous = { window: globalThis.window, document: globalThis.document, agent: globalThis.DiscoverySupportCallAgent, media: globalThis.DiscoverySupportCallMedia };
  globalThis.window = dom.window; globalThis.document = dom.window.document;
  globalThis.DiscoverySupportCallAgent = { create() { throw new Error("override"); } };
  globalThis.DiscoverySupportCallMedia = { create() { throw new Error("override"); } };
  const listeners = [];
  const hudReports = [];
  let hudEnterCalls = 0;
  let hudExitCalls = 0;
  let muteCalls = 0;
  let hudEventCb = null;
  const call = { status: "Active", participants: [{ id: "h", role: "Host", status: "Active", displayName: "Pedro Stéfano" }] };
  let snapshot = { phase: "active", call, joined: true, me: { participantId: "e", generation: 1 }, peers: [{ connectionState: "connected" }], microphoneMuted: false, cameraEnabled: true, error: null };
  const fakeLocalStream = { getVideoTracks: () => [{ kind: "video", readyState: "live" }] };
  const fakeRemoteStream = { getVideoTracks: () => [{ kind: "video", readyState: "live", muted: false, onmute: null, onunmute: null, onended: null }] };
  const controller = {
    media: { getLocalStream: () => fakeLocalStream },
    snapshot: () => snapshot,
    subscribe(fn) { listeners.push(fn); return () => {}; },
    async start() { return snapshot; },
    toggleMicrophoneMute() { muteCalls += 1; snapshot = { ...snapshot, microphoneMuted: !snapshot.microphoneMuted }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async setCameraEnabled(value) { snapshot = { ...snapshot, cameraEnabled: !!value }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async dispose() {},
  };
  const bridge = {
    SupportCallCurrent: async () => snapshot,
    SupportCallSetActive: async (active, hasVideo) => { hudReports.push({ active, hasVideo }); },
    SupportCallEnterMiniHUD: async () => { hudEnterCalls += 1; return true; },
    SupportCallExitMiniHUD: async () => { hudExitCalls += 1; return true; },
  };
  let instance = null;
  try {
    instance = ui.init({
      controller,
      bridge,
      eventSource: {
        on(name, cb) {
          if (name === "supportcall:hud-mode") hudEventCb = cb;
          return () => {};
        },
      },
    });
    const doc = dom.window.document;
    const dock = doc.getElementById("scCallDock");
    const surface = doc.getElementById("dcallSurface");
    const videos = doc.getElementById("dcallVideos");

    assert.equal(dock.hidden, false, "dock deve aparecer quando aba de chat está visível");
    assert.equal(surface.parentNode, dock, "surface deve estar acoplada em #scCallDock");
    assert.equal(doc.body.classList.contains("dcall-active"), false, "não deve reservar padding-bottom quando acoplada");

    // Todos os botões de ação do HUD são ícone inline com nome acessível; os de
    // aceite/recusa/entrada (não presentes nesta fase) seguem podendo ser texto.
    for (const action of ["toggle-video", "mute", "camera", "mini-hud", "restore-window", "end"]) {
      const iconButton = doc.querySelector(`[data-dcall-action="${action}"]`);
      assert.ok(iconButton, "botão " + action + " deve existir");
      assert.equal(iconButton.classList.contains("dcall-btn--icon"), true, "botão " + action + " deve ter alvo de ícone");
      assert.ok(iconButton.querySelector("svg"), "botão " + action + " deve ter SVG inline");
      assert.equal(iconButton.textContent.trim(), "", "botão " + action + " não deve ter texto visível");
      assert.ok(iconButton.getAttribute("aria-label"), "botão " + action + " precisa de aria-label");
      assert.ok(iconButton.getAttribute("title"), "botão " + action + " precisa de title");
    }
    assert.equal(doc.querySelector('[data-dcall-action="mute"]').getAttribute("aria-pressed"), "false");
    assert.equal(doc.querySelector('[data-dcall-action="camera"]').getAttribute("aria-pressed"), "true");
    assert.equal(doc.querySelector('[data-dcall-action="toggle-video"]').getAttribute("aria-pressed"), "true");
    assert.equal(doc.querySelector('[data-dcall-action="camera"]').getAttribute("data-dcall-icon"), "cameraOn");
    assert.ok(doc.querySelector('.dcall-notice-close svg'), "fechar aviso também é botão-ícone");

    instance.handleRemoteStream("h", fakeRemoteStream);
    assert.equal(videos.classList.contains("dcall-videos--pip"), true, "1 remoto + local deve ativar modo PiP");
    assert.equal(videos.classList.contains("dcall-videos--solo"), false);
    assert.equal(hudReports.some((r) => r.active === true && r.hasVideo === true), true);

    // Entrar no Mini-HUD move a surface de volta para #dcallLayer e ativa body.dcall-mini-hud
    doc.querySelector('[data-dcall-action="mini-hud"]').click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(hudEnterCalls, 1);
    assert.equal(doc.body.classList.contains("dcall-mini-hud"), true);
    assert.equal(surface.parentNode, doc.getElementById("dcallLayer"));

    // Clique em mute no Mini-HUD não pode disparar duas vezes por bubbling!
    doc.querySelector('[data-dcall-action="mute"]').click();
    assert.equal(muteCalls, 1, "mute deve disparar apenas 1 vez dentro do Mini-HUD");
    assert.equal(snapshot.microphoneMuted, true);
    const mutedMiniBtn = doc.querySelector('[data-dcall-action="mute"]');
    assert.equal(mutedMiniBtn.getAttribute("aria-pressed"), "true");
    assert.equal(mutedMiniBtn.getAttribute("aria-label"), "Reativar microfone");
    assert.equal(mutedMiniBtn.getAttribute("title"), "Reativar microfone");
    assert.equal(mutedMiniBtn.getAttribute("data-dcall-icon"), "micOff");
    assert.equal(doc.querySelector('[data-dcall-action="restore-window"]').getAttribute("aria-label"), "Voltar ao chat");
    assert.equal(doc.querySelector('[data-dcall-action="restore-window"]').getAttribute("data-dcall-icon"), "restoreWindow");
    assert.equal(doc.querySelector('[data-dcall-action="end"]').getAttribute("aria-label"), "Sair da chamada");

    // Recolher/restaurar volta para #scCallDock
    doc.querySelector('[data-dcall-action="restore-window"]').click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(hudExitCalls, 1);
    assert.equal(doc.body.classList.contains("dcall-mini-hud"), false);
    assert.equal(surface.parentNode, dock);
    assert.equal(doc.querySelector('[data-dcall-action="end"]').getAttribute("aria-label"), "Encerrar chamada");

    // Câmera on/off e recolher/mostrar vídeo atualizam ícone, label, title e aria-pressed.
    doc.querySelector('[data-dcall-action="camera"]').click();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(snapshot.cameraEnabled, false);
    assert.equal(doc.querySelector('[data-dcall-action="camera"]').getAttribute("aria-pressed"), "false");
    assert.equal(doc.querySelector('[data-dcall-action="camera"]').getAttribute("aria-label"), "Ligar câmera");
    assert.equal(doc.querySelector('[data-dcall-action="camera"]').getAttribute("data-dcall-icon"), "cameraOff");
    doc.querySelector('[data-dcall-action="toggle-video"]').click();
    assert.equal(doc.querySelector('[data-dcall-action="toggle-video"]').getAttribute("aria-pressed"), "false");
    assert.equal(doc.querySelector('[data-dcall-action="toggle-video"]').getAttribute("aria-label"), "Mostrar vídeo");
    assert.equal(doc.querySelector('[data-dcall-action="toggle-video"]').getAttribute("data-dcall-icon"), "eyeOn");
    assert.equal(videos.hidden, true);

    // Evento externo supportcall:hud-mode também alterna o modo corretamente.
    assert.equal(typeof hudEventCb, "function");
    hudEventCb({ data: { active: true, hasVideo: true } });
    assert.equal(doc.body.classList.contains("dcall-mini-hud"), true);

    instance.dispose();
    assert.equal(doc.getElementById("dcallSurface"), null, "dispose deve remover surface mesmo se movida");
    assert.equal(doc.body.classList.contains("dcall-mini-hud"), false);
  } finally {
    if (instance) instance.dispose();
    dom.window.close();
    globalThis.window = previous.window; globalThis.document = previous.document;
    globalThis.DiscoverySupportCallAgent = previous.agent; globalThis.DiscoverySupportCallMedia = previous.media;
  }
});

test("UI dock câmeras: local sozinha é solo compacto, 1 remoto+local PiP, 2+ remotos grid, 7-8 tiles sem cortar e câmera off sem placeholder", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
  const dom = new JSDOM('<!doctype html><html><body><main id="supportChatView"><div id="scCallDock" hidden></div></main></body></html>', { url: "http://localhost/" });
  const previous = { window: globalThis.window, document: globalThis.document, agent: globalThis.DiscoverySupportCallAgent, media: globalThis.DiscoverySupportCallMedia };
  globalThis.window = dom.window; globalThis.document = dom.window.document;
  globalThis.DiscoverySupportCallAgent = { create() { throw new Error("override"); } };
  globalThis.DiscoverySupportCallMedia = { create() { throw new Error("override"); } };
  const listeners = [];
  const call = { id: "call-1", status: "Active", participants: [{ id: "h", role: "Host", status: "Active", displayName: "Pedro" }, { id: "g", role: "Guest", status: "Active", displayName: "Ana" }] };
  let snapshot = { phase: "active", call, capabilities: { callAvailable: true, callUnavailableReason: "available" }, joined: true, me: { participantId: "e", generation: 1 }, peers: [{ connectionState: "connected" }], microphoneMuted: false, cameraEnabled: true, error: null };
  const localTrack = { kind: "video", readyState: "live" };
  const localStream = { getVideoTracks: () => [localTrack] };
  let startCalls = 0;
  const controller = {
    media: { getLocalStream: () => localStream },
    snapshot: () => snapshot,
    subscribe(fn) { listeners.push(fn); return () => {}; },
    async start() { return snapshot; },
    async startCall() { startCalls += 1; return snapshot; },
    async dispose() {},
  };
  const bridge = { SupportCallCurrent: async () => snapshot, SupportCallSetActive: async () => {} };
  let instance = null;
  try {
    instance = ui.init({ controller, bridge, eventSource: { on: () => () => {} } });
    await instance.ready;
    const doc = dom.window.document;
    const videos = doc.getElementById("dcallVideos");
    assert.equal(videos.hidden, false);
    assert.equal(videos.classList.contains("dcall-videos--solo"), true, "local sozinho usa layout solo compacto");
    assert.equal(videos.classList.contains("dcall-videos--pip"), false);
    assert.equal(videos.classList.contains("dcall-videos--grid"), false);
    assert.equal(videos.getAttribute("data-visible-count"), "1");
    assert.ok(videos.querySelector('[data-dcall-self="true"]'), "preview local existe");
    assert.ok(videos.querySelector(".dcall-video-tile--self").classList.contains("dcall-video-tile"));

    const remote1 = { getVideoTracks: () => [{ kind: "video", readyState: "live", muted: false, onmute: null, onunmute: null, onended: null }] };
    const remote2 = { getVideoTracks: () => [{ kind: "video", readyState: "live", muted: false, onmute: null, onunmute: null, onended: null }] };
    instance.handleRemoteStream("h", remote1);
    assert.equal(videos.classList.contains("dcall-videos--pip"), true, "1 remoto + local é PiP");
    assert.equal(videos.classList.contains("dcall-videos--solo"), false);
    assert.equal(videos.getAttribute("data-visible-count"), "2");
    const selfTile = videos.querySelector(".dcall-video-tile--self");
    const remoteTile = videos.querySelector('[data-dcall-peer="h"]').closest(".dcall-video-tile");
    assert.equal(selfTile.hidden, false, "self visível ao lado do remoto");
    assert.equal(remoteTile.hidden, false);
    assert.equal(selfTile.querySelector(".dcall-video-label").textContent, "Você", "self no dock mantém legenda");
    assert.equal(remoteTile.querySelector(".dcall-video-label").textContent, "Pedro", "remoto no dock mantém legenda");
    instance.handleRemoteStream("g", remote2);
    assert.equal(videos.classList.contains("dcall-videos--grid"), true, "2+ remotos usa grid");
    assert.equal(videos.classList.contains("dcall-videos--pip"), false);
    assert.equal(videos.classList.contains("dcall-videos--solo"), false);
    assert.equal(videos.getAttribute("data-visible-count"), "3");

    instance.handleRemoteStream("h", null);
    instance.handleRemoteStream("g", null);
    assert.equal(videos.classList.contains("dcall-videos--solo"), true);
    // Câmera off: nenhuma tile/placeholder visível; só o vídeo local some e a câmera não preenche espaço.
    snapshot = { ...snapshot, cameraEnabled: false };
    listeners.forEach((fn) => fn(snapshot));
    assert.equal(videos.hidden, true, "sem câmeras nenhum wrapper de vídeo aparece");
    assert.equal(videos.querySelectorAll(".dcall-video-tile:not([hidden])").length, 0, "sem placeholder quando câmera off");
    assert.equal(videos.classList.contains("dcall-videos--solo"), false);
    assert.equal(doc.querySelector('[data-dcall-self="true"]').hidden, true);
    instance.handleRemoteStream("h", remote1);
    instance.handleRemoteStream("g", remote2);
    assert.equal(videos.classList.contains("dcall-videos--grid"), true, "câmera local off não impede grid dos remotos");

    // 7-8 câmeras: grid-many com 4 colunas -> 7 e 8 tiles em 2 linhas dentro de 240px.
    let extraId = 0;
    function addExtraRemote() {
      extraId += 1;
      instance.handleRemoteStream("extra-" + extraId, { getVideoTracks: () => [{ kind: "video", readyState: "live", muted: false, onmute: null, onunmute: null, onended: null }] });
    }
    for (let i = 0; i < 5; i++) addExtraRemote();
    assert.equal(videos.getAttribute("data-visible-count"), "7");
    assert.equal(videos.classList.contains("dcall-videos--grid-many"), true, "7 tiles usam grid-many de 4 colunas");
    assert.equal(videos.querySelectorAll(".dcall-video-tile:not([hidden])").length, 7);
    addExtraRemote();
    assert.equal(videos.getAttribute("data-visible-count"), "8");
    assert.equal(videos.classList.contains("dcall-videos--grid-many"), true, "8 tiles usam grid-many de 4 colunas");
    assert.equal(videos.querySelectorAll(".dcall-video-tile:not([hidden])").length, 8);

    // API global usada pelo app-support-chat: subscribe recebe snapshot e startNewCall usa o controller.
    let received = null;
    const unsub = ui.subscribe((next) => { received = next; });
    listeners.forEach((fn) => fn(snapshot));
    assert.equal(received, snapshot);
    assert.deepEqual(ui.getSnapshot().capabilities, snapshot.capabilities);
    assert.equal(ui.startCall, ui.startNewCall);
    await ui.startNewCall();
    assert.equal(startCalls, 1);
    unsub();
  } finally {
    if (instance) instance.dispose();
    dom.window.close();
    globalThis.window = previous.window; globalThis.document = previous.document;
    globalThis.DiscoverySupportCallAgent = previous.agent; globalThis.DiscoverySupportCallMedia = previous.media;
  }
});
