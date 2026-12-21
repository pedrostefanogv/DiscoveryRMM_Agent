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

test("UI DOM: timer imediato 00:00 com aria-live=off, notice não trava e fecha no X, End oculto fora da chamada, foco no Aceitar, autoplay e self-preview", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, async () => {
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
  const controller = {
    media: { getLocalStream: () => (snapshot.cameraEnabled ? fakeLocalStream : null) },
    snapshot: () => snapshot,
    subscribe(fn) { listeners.push(fn); return () => {}; },
    async start() { return snapshot; },
    toggleMicrophoneMute() { snapshot = { ...snapshot, microphoneMuted: !snapshot.microphoneMuted }; listeners.forEach((fn) => fn(snapshot)); return snapshot; },
    async dispose() {},
  };
  const bridge = { SupportCallCurrent() { return Promise.resolve(snapshot); } };
  let instance = null;
  try {
    instance = ui.init({ controller, bridge, eventSource: { on() { return () => {}; } } });
    const doc = dom.window.document;
    const acceptBtn = doc.querySelector('[data-dcall-action="accept"]');
    assert.equal(doc.activeElement, acceptBtn, "foco deve ir para Aceitar quando o banner de toque abre");

    // Fase available (não joined): botão Encerrar oculto e desabilitado
    snapshot = { phase: "available", call: { ...call, status: "Active" }, joined: false, me: null, peers: [], microphoneMuted: false, cameraEnabled: false, error: null };
    listeners.forEach((fn) => fn(snapshot));
    const endBtn = doc.querySelector('[data-dcall-action="end"]');
    assert.equal(endBtn.hidden, true);
    assert.equal(endBtn.disabled, true);
    assert.equal(doc.body.classList.contains("dcall-active"), true);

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
    assert.equal(doc.querySelector('[data-dcall-action="mute"]').textContent, "Silenciar mic");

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
