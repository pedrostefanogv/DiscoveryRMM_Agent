import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { createRequire } from "node:module";
const require = createRequire(import.meta.url);
let JSDOM = null;
try { ({ JSDOM } = require("../../../../DiscoveryRMM_Site/node_modules/jsdom")); } catch (_) { /* opcional */ }
const skip = JSDOM ? false : "jsdom não instalado no workspace";

const CORE_SOURCE = fs.readFileSync(new URL("./app-core-globals.js", import.meta.url), "utf8");
const AGENT_SOURCE = fs.readFileSync(new URL("./support-call-agent.js", import.meta.url), "utf8");
const UI_SOURCE = fs.readFileSync(new URL("./support-call-ui.js", import.meta.url), "utf8");
const CALL_ID = "11111111-1111-4111-8111-111111111111";
const SELF_ID = "55555555-5555-4555-8555-555555555555";
const HOST_ID = "11111111-1111-4111-8111-111111111111";
const flush = () => new Promise((resolve) => setImmediate(resolve));
async function waitFor(predicate, label, timeoutMs = 2000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const value = predicate();
    if (value) return value;
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  throw new Error("timeout aguardando " + label);
}
function exposeCore(window) {
  window.eval(CORE_SOURCE + "\nwindow.__testHandleNotificationEvent = handleNotificationEvent;");
}

function ringingPayload() {
  return {
    id: "notif-support-ring-1", eventType: "support_call_ringing", topic: "support-call",
    title: "Chamada de suporte recebida",
    message: "O suporte quer iniciar uma chamada de voz. Aceite para participar.",
    mode: "notify_only", layout: "toast", severity: "medium", timeoutSeconds: 0,
    metadata: { payload: { callId: CALL_ID, sessionId: "44444444-4444-4444-8444-444444444444", agentId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" } },
  };
}
function ringingCall() {
  return {
    id: CALL_ID, chatSessionId: "44444444-4444-4444-8444-444444444444", ticketId: null,
    agentId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", status: "Ringing", version: 1,
    initiatedByUserId: HOST_ID, createdAt: "2026-12-20T14:00:00Z", ringExpiresAt: "2026-12-20T14:01:00Z",
    participants: [
      { id: HOST_ID, userId: HOST_ID, agentId: null, displayName: "Atendente N1", role: "Host", status: "Active" },
      { id: SELF_ID, userId: null, agentId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", displayName: "Pessoa atendida", role: "EndUser", status: "Invited" },
    ],
  };
}

test("handler real: support_call_ringing acorda a UI, não vira toast e notificações genéricas seguem com toast", { skip }, async () => {
  const dom = new JSDOM("<!doctype html><html><body><div id=\"toastContainer\"></div></body></html>", { runScripts: "outside-only", url: "http://localhost/" });
  try {
    const w = dom.window;
    const wakeCalls = [];
    w.DiscoverySupportCallUi = { wakeForIncomingCall(notification) { wakeCalls.push(notification); return Promise.resolve(true); } };
    exposeCore(w);
    const payload = ringingPayload();
    w.__testHandleNotificationEvent(payload);
    w.__testHandleNotificationEvent(payload);
    await flush();
    assert.equal(wakeCalls.length, 2);
    assert.equal(wakeCalls[0], payload);
    assert.equal(w.document.querySelectorAll("#toastContainer .toast").length, 0, "toque não pode gerar toast só informativo");
    assert.equal(w.document.getElementById("ntfModalOverlay"), null, "toque não deve abrir o modal genérico");

    w.__testHandleNotificationEvent({ id: "n-gen-1", eventType: "install_failed", title: "Falha na instalação", message: "Pacote X falhou.", severity: "high", mode: "notify_only", layout: "toast", metadata: {} });
    await flush();
    const toasts = w.document.querySelectorAll("#toastContainer .toast");
    assert.equal(toasts.length, 1, "notificação genérica continua gerando toast");
    assert.match(toasts[0].textContent, /Falha na instalação/);
    assert.equal(wakeCalls.length, 2, "genérica não chama o acordar de chamada");
  } finally { dom.window.close(); }
});

test("handler real: UI ausente ou wake indisponível cai no toast genérico antigo (não descarta o aviso)", { skip }, async () => {
  const modes = [
    { name: "UI ausente", install() {} },
    { name: "wake lança", install(w) { w.DiscoverySupportCallUi = { wakeForIncomingCall() { throw new Error("wake boom"); } }; } },
    { name: "wake retorna false", install(w) { w.DiscoverySupportCallUi = { wakeForIncomingCall() { return Promise.resolve(false); } }; } },
    { name: "wake rejeita", install(w) { w.DiscoverySupportCallUi = { wakeForIncomingCall() { return Promise.reject(new Error("wake boom")); } }; } },
  ];
  for (const mode of modes) {
    const dom = new JSDOM("<!doctype html><html><body><div id=\"toastContainer\"></div></body></html>", { runScripts: "outside-only", url: "http://localhost/" });
    try {
      const w = dom.window;
      w.console.error = function () {}; w.console.warn = function () {};
      mode.install(w);
      exposeCore(w);
      w.__testHandleNotificationEvent(ringingPayload());
      await flush();
      const toasts = w.document.querySelectorAll("#toastContainer .toast");
      assert.equal(toasts.length, 1, mode.name + ": fallback deve mostrar o toast genérico");
      assert.match(toasts[0].textContent, /Chamada de suporte recebida: O suporte quer iniciar uma chamada de voz/, mode.name);
    } finally { dom.window.close(); }
  }
});

test("autoInit preserva 100 ms iniciais, faz backoff até 5 s e limpa o timer no unload", { skip }, () => {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { runScripts: "outside-only", url: "http://localhost/" });
  try {
    const w = dom.window;
    const scheduled = [];
    const cleared = [];
    w.setTimeout = function (fn, delay) { scheduled.push({ fn, delay, id: scheduled.length + 1 }); return scheduled.length; };
    w.clearTimeout = function (id) { cleared.push(id); };
    w.eval(UI_SOURCE);
    // JSDOM começa em readyState "loading": dispara o listener de boot do módulo.
    if (!scheduled.length) w.document.dispatchEvent(new w.Event("DOMContentLoaded"));
    const boot = scheduled.shift();
    assert.equal(boot.delay, 0, "boot agenda o primeiro autoInit no próximo tick");
    boot.fn(); // autoInit(0)
    for (let i = 0; i < 30; i += 1) {
      const task = scheduled.shift();
      assert.ok(task, "retry inicial não pode parar na tentativa " + i);
      assert.equal(task.delay, 100, "primeiras 30 tentativas continuam a 100 ms");
      task.fn();
    }
    // Depois das 30 tentativas de 100 ms: 1 s, 2 s, 4 s e teto de 5 s.
    for (const expectedDelay of [1000, 2000, 4000, 5000, 5000]) {
      const task = scheduled.shift();
      assert.ok(task, "deve continuar reagendando");
      assert.equal(task.delay, expectedDelay, "backoff esperado após as tentativas iniciais");
      task.fn();
    }
    assert.ok(scheduled.length >= 1, "deve existir uma nova tentativa pendente");
    assert.equal(scheduled[scheduled.length - 1].delay, 5000, "continua desacelerado a 5 s, sem desistir");
    const pendingId = scheduled[scheduled.length - 1].id;
    w.dispatchEvent(new w.Event("pagehide"));
    assert.ok(cleared.includes(pendingId), "pagehide limpa o timer pendente do autoInit");
  } finally { dom.window.close(); }
});

test("handler → UI real: toque sem autoInit abre banner acionável, aceitar usa controller e mostra erro; recusar fecha", { skip }, async () => {
  const dom = new JSDOM("<!doctype html><html><body><div id=\"toastContainer\"></div></body></html>", { runScripts: "outside-only", url: "http://localhost/" });
  const w = dom.window;
  const log = [];
  try {
    const ringCall = ringingCall();
    const ringingState = { hasCall: true, call: ringCall, joined: false, signalState: "disconnected", signalConnected: false, generation: 0 };
    const bridge = {
      async SupportCallCurrent() { log.push("current"); return ringingState; },
      async SupportCallAccept() { log.push("accept"); const error = new Error("A chamada já foi encerrada."); error.code = "call_ended"; throw error; },
      async SupportCallDecline() { log.push("decline"); return Object.assign({}, ringCall, { status: "Declined" }); },
    };
    const media = {
      subscribe() { return function () {}; },
      snapshot() { return { microphone: { muted: false }, camera: { state: "idle" } }; },
      async start(constraints) { log.push("gum:" + (constraints && constraints.audio ? "audio" : "?")); return {}; },
      async stop() { log.push("media-stop"); },
      setMicrophoneMuted() {}, setCameraEnabled() { return Promise.resolve(); }, attachSender() { return Promise.resolve(); }, detachSender() {},
    };
    const wailsHandlers = {};
    w.wails = { on(name, handler) { wailsHandlers[name] = handler; return function () {}; } };
    w.go = { app: { App: bridge } };
    w.DiscoverySupportCallMedia = { create() { return media; } };
    // Ordem real de carregamento (sem RTCPeerConnection: o erro de aceite ocorre antes do Join).
    w.eval(AGENT_SOURCE);
    w.eval(UI_SOURCE);
    exposeCore(w);
    assert.equal(w.__discoverySupportCallUi, undefined, "autoInit ainda não rodou neste tick; o toque precisa acordar a UI");
    assert.equal(typeof w.DiscoverySupportCallUi.wakeForIncomingCall, "function");

    const originalWake = w.DiscoverySupportCallUi.wakeForIncomingCall;
    const wakePromises = [];
    w.DiscoverySupportCallUi.wakeForIncomingCall = function (notification) {
      const p = originalWake.call(this, notification); wakePromises.push(p); return p;
    };
    const payload = ringingPayload();
    w.__testHandleNotificationEvent(payload);
    w.__testHandleNotificationEvent(payload);
    await flush();
    assert.equal(wakePromises.length, 2);
    assert.equal(wakePromises[0], wakePromises[1], "toques repetidos compartilham o mesmo wake (sem duplicar prompt)");
    assert.equal(await wakePromises[0], true);

    const doc = w.document;
    const ring = doc.getElementById("dcallRing");
    const notice = doc.getElementById("dcallNotice");
    assert.equal(doc.querySelectorAll(".dcall-layer").length, 1, "uma só camada/banner");
    assert.equal(doc.querySelectorAll("#dcallRing").length, 1, "um só banner de toque");
    assert.equal(ring.hidden, false, "banner acionável visível após a notificação");
    assert.match(doc.getElementById("dcallRingTitle").textContent, /Atendente N1 quer falar com você/);
    assert.match(ring.querySelector('[data-dcall-action="accept"]').textContent, /Aceitar/);
    assert.match(ring.querySelector('[data-dcall-action="decline"]').textContent, /Recusar/);
    assert.equal(doc.querySelectorAll("#toastContainer .toast").length, 0, "toque não mostrou toast sem ações");
    assert.ok(log.includes("current"), "acordar chamou SupportCallCurrent");

    // Aceitar: botão → controller existente → microfone primeiro (gesto) → Accept; erro fica visível.
    ring.querySelector('[data-dcall-action="accept"]').click();
    await waitFor(() => log.includes("accept"), "chamada de SupportCallAccept");
    assert.ok(log.indexOf("gum:audio") >= 0 && log.indexOf("gum:audio") < log.indexOf("accept"), "gesto pede microfone antes do Accept");
    await waitFor(() => !notice.hidden && /encerrada/i.test(notice.textContent), "erro de aceite visível");
    assert.equal(ring.hidden, false, "após erro o banner continua disponível para nova ação");

    // Recusar: botão → controller.declineCall → API Decline e banner some.
    ring.querySelector('[data-dcall-action="decline"]').click();
    await waitFor(() => log.includes("decline") && ring.hidden, "decline e fechamento do banner");
    assert.equal(wakePromises[0], wakePromises[1]);
  } finally {
    if (w.__discoverySupportCallUi) await Promise.resolve(w.__discoverySupportCallUi.dispose());
    dom.window.close();
  }
});
