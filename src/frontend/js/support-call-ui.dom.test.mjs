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
