import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const agentApi = require("./support-call-agent.js");
const mediaApi = require("./support-call-media.js");

const CALL_ID = "11111111-1111-4111-8111-111111111111";
const SELF_ID = "55555555-5555-4555-8555-555555555555";
const HOST_ID = "11111111-1111-4111-8111-111111111111";
const GUEST_ID = "99999999-9999-4999-8999-999999999999";
const CALL_N = CALL_ID.replace(/-/g, "");
const INBOUND = "tenant.c1.site.s1.agent.a1.supportcall." + CALL_N + ".*.out";
const OUTBOUND = "tenant.c1.site.s1.agent.a1.supportcall." + CALL_N + "." + SELF_ID.replace(/-/g, "") + ".out";

const flush = () => new Promise((resolve) => setImmediate(resolve));
async function waitFor(predicate, label = "condição", timeoutMs = 2000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const value = await predicate();
    if (value) return value;
    await flush();
  }
  throw new Error("timeout aguardando " + label);
}

class FakeTrack {
  constructor(kind, id) {
    this.kind = kind; this.id = id || (kind + "-" + Math.random());
    this.readyState = "live"; this.enabled = true; this.stopCalls = 0; this._handlers = new Map();
  }
  getSettings() { return { deviceId: this.kind + "-default" }; }
  stop() { this.stopCalls += 1; this.readyState = "ended"; }
  addEventListener(type, fn) { if (!this._handlers.has(type)) this._handlers.set(type, new Set()); this._handlers.get(type).add(fn); }
  removeEventListener(type, fn) { if (this._handlers.has(type)) this._handlers.get(type).delete(fn); }
}

class FakeStream {
  constructor(tracks) { this._tracks = []; if (tracks) tracks.forEach((track) => this.addTrack(track)); }
  addTrack(track) { if (!this._tracks.some((item) => item.id === track.id)) this._tracks.push(track); }
  getTracks() { return this._tracks.slice(); }
  getVideoTracks() { return this._tracks.filter((track) => track.kind === "video"); }
}

class FakeSender {
  constructor() { this.calls = []; this.track = null; }
  replaceTrack(track) { this.calls.push(track); this.track = track; return Promise.resolve(); }
}

class FakeTransceiver {
  constructor(kind, direction) {
    this.direction = direction; this.sender = new FakeSender(); this.receiver = { track: { kind } }; this.stopped = false;
  }
}

class FakePC {
  constructor(config, registry) {
    this.config = config; this.registry = registry;
    this.signalingState = "stable"; this.connectionState = "new"; this.iceConnectionState = "new";
    this.localDescription = null; this.remoteDescription = null; this.transceivers = []; this.closed = false;
    this.addedCandidates = []; this.closedCalls = 0; this.offersCreated = 0; this.answersCreated = 0;
  }
  addTransceiver(kind, init) {
    const transceiver = new FakeTransceiver(kind, init && init.direction ? init.direction : "sendrecv");
    this.transceivers.push(transceiver); return transceiver;
  }
  getTransceivers() { return this.transceivers.slice(); }
  async createOffer(options) { this.offersCreated += 1; this.lastOfferOptions = options; return { type: "offer", sdp: "offer-" + this.offersCreated }; }
  async createAnswer() { this.answersCreated += 1; return { type: "answer", sdp: "answer-" + this.answersCreated }; }
  async setLocalDescription(desc) {
    this.localDescription = { type: desc.type, sdp: desc.sdp };
    if (desc.type === "offer") this.signalingState = "have-local-offer";
    else if (desc.type === "answer") this.signalingState = "stable";
  }
  async setRemoteDescription(desc) {
    this.remoteDescription = { type: desc.type, sdp: desc.sdp };
    if (desc.type === "offer") {
      if (this.transceivers.length === 0) {
        this.transceivers.push(new FakeTransceiver("audio", "recvonly"));
        this.transceivers.push(new FakeTransceiver("video", "recvonly"));
      }
      this.signalingState = "have-remote-offer";
    } else if (desc.type === "answer") {
      this.signalingState = "stable";
    }
  }
  async addIceCandidate(candidate) { this.addedCandidates.push(candidate); }
  close() { this.closed = true; this.closedCalls += 1; this.signalingState = "closed"; }
  emitIce(candidate) { if (this.onicecandidate) this.onicecandidate({ candidate }); }
  emitTrack(track, stream) { if (this.ontrack) this.ontrack({ track, streams: stream ? [stream] : [] }); }
}

function makePCFactory() {
  const registry = [];
  const factory = (config) => { const pc = new FakePC(config, registry); registry.push(pc); return pc; };
  return { factory, registry };
}

function callFixture(status, version = 1) {
  return {
    id: CALL_ID, chatSessionId: "44444444-4444-4444-8444-444444444444", ticketId: null, agentId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    status, version, initiatedByUserId: HOST_ID, createdAt: "2026-12-19T22:00:00Z", ringExpiresAt: "2026-12-19T22:01:00Z",
    acceptedAt: null, startedAt: null, endedAt: null, endReason: null,
    participants: [
      { id: HOST_ID, userId: HOST_ID, agentId: null, displayName: "Atendente N1", role: "Host", status: "Active" },
      { id: SELF_ID, userId: null, agentId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", displayName: "Pessoa atendida", role: "EndUser", status: "Active" },
      { id: GUEST_ID, userId: GUEST_ID, agentId: null, displayName: "Especialista N3", role: "Guest", status: "Active" }
    ]
  };
}

function joinFixture(generation = 1) {
  const call = callFixture("Active", 3);
  return {
    callId: CALL_ID, participantId: SELF_ID, role: "EndUser", generation, callVersion: 3,
    leaseExpiresAt: "2026-12-19T22:30:00Z",
    iceServers: [{ urls: ["stun:stun.example:3478"] }, { urls: ["turn:turn.example:3478"], username: "u", credential: "c" }],
    signal: { jwt: "jwt", nkeySeed: "seed", publicKey: "pub", expiresAtUtc: "2026-12-19T22:20:00Z",
      publishSubjects: [OUTBOUND], subscribeSubjects: [INBOUND], outboundSubject: OUTBOUND, inboundSubject: INBOUND },
    call
  };
}

function stateFixture(extra = {}) {
  const call = extra.call === undefined ? callFixture("Ringing") : extra.call;
  return Object.assign({
    hasCall: call !== null, call, joined: false, signalState: "disconnected", signalConnected: false,
    participantId: "", role: "", generation: 0, callVersion: 0, leaseExpiresAt: "",
  }, extra);
}

function makeEvents() {
  const handlers = new Map();
  const installOrder = [];
  return {
    installOrder,
    on(name, cb) {
      installOrder.push(name);
      if (!handlers.has(name)) handlers.set(name, new Set());
      handlers.get(name).add(cb);
      return () => handlers.get(name).delete(cb);
    },
    emit(name, data) {
      const set = handlers.get(name);
      if (set) for (const cb of Array.from(set)) cb(data);
    },
    count(name) { return handlers.has(name) ? handlers.get(name).size : 0; }
  };
}

function makeBridge(events) {
  const bridge = {
    current: stateFixture(),
    log: [], published: [], fail: {},
    async SupportCallCurrent() { bridge.log.push("Current"); bridge.eventInstallCountAtCurrent = events.count("supportcall:state"); return bridge.current; },
    async SupportCallAccept(id) { bridge.log.push("Accept"); if (bridge.fail.accept) throw bridge.fail.accept; return callFixture("Active", 3); },
    async SupportCallDecline(id) { bridge.log.push("Decline"); return callFixture("Declined"); },
    async SupportCallStart() { bridge.log.push("Start"); if (bridge.fail.start) throw bridge.fail.start; return bridge.startResult || callFixture("Active", 3); },
    async SupportCallJoin(id) { bridge.log.push("Join"); if (bridge.fail.join) throw bridge.fail.join; return bridge.join || joinFixture(1); },
    async SupportCallEnd(id) { bridge.log.push("End"); if (bridge.fail.end) throw bridge.fail.end; return callFixture("Ended"); },
    async SupportCallLeave(id) { bridge.log.push("Leave"); return callFixture("Ended"); },
    async SupportCallPublishSignal(callId, generation, payloadJson) {
      bridge.published.push({ callId, generation, payload: JSON.parse(payloadJson) });
      if (bridge.fail.publish) throw bridge.fail.publish;
    },
  };
  return bridge;
}

function makeMedia(log) {
  const created = { audio: [], video: [] };
  const devices = {
    async getUserMedia(constraints) {
      const kind = constraints.audio ? "audio" : "video";
      log.push("gum:" + kind);
      const track = new FakeTrack(kind); created[kind].push(track);
      return new FakeStream([track]);
    },
  };
  const media = mediaApi.create({ mediaDevices: devices, navigator: {}, MediaStream: FakeStream });
  return { media, created };
}

function wireFrom(participantId, wire, generation = 1) {
  return {
    callId: CALL_ID, participantId: SELF_ID, generation: generation,
    fromParticipantId: participantId,
    subject: INBOUND.replace("*", participantId.replace(/-/g, "")),
    payloadJson: JSON.stringify(Object.assign({ v: 1 }, wire)),
  };
}

function makeHarness() {
  const events = makeEvents();
  const bridge = makeBridge(events);
  const mar = makeMedia(bridge.log);
  const pc = makePCFactory();
  const remote = { calls: [] };
  const controller = agentApi.create({
    bridge, media: mar.media, eventSource: events, peerConnectionFactory: pc.factory,
    MediaStream: FakeStream, pollIntervalMs: 0, readyDuplicateWindowMs: 1500,
    onRemoteStream: (id, stream) => remote.calls.push({ id, stream }),
  });
  return { controller, bridge, events, media: mar.media, createdTracks: mar.created, pcs: pc.registry, remote };
}

async function joinHarness() {
  const h = makeHarness();
  await h.controller.start();
  await h.controller.acceptCall();
  return h;
}

function isPublishedWire(bridge, type, kind) {
  return bridge.published.find((item) => item.payload.type === type && (kind === undefined || item.payload.signal.kind === kind));
}

test("instala listeners antes de Current/Join, aceita só depois de pedir microfone e faz join", async () => {
  const h = makeHarness();
  const started = h.controller.start();
  await started;
  assert.equal(h.controller.snapshot().phase, "ringing");
  assert.equal(h.bridge.eventInstallCountAtCurrent, 1);
  assert.deepEqual(h.events.installOrder.slice(0, 2), ["supportcall:state", "supportcall:signal"]);
  await h.controller.acceptCall();
  assert.deepEqual(h.bridge.log.filter((x) => x === "gum:audio" || x === "Accept" || x === "Join"), ["gum:audio", "Accept", "Join"]);
  assert.equal(h.createdTracks.audio.length, 1);
  assert.equal(h.createdTracks.video.length, 0, "aceite não pode pedir câmera");
  assert.equal(h.controller.snapshot().phase, "active");
  assert.equal(h.controller.snapshot().me.participantId, SELF_ID);
  const ready = isPublishedWire(h.bridge, "ready");
  assert.ok(ready, "deve publicar ready broadcast após o join");
  assert.equal(ready.payload.to, "*");
  assert.equal(ready.generation, 1);
});

test("chave menor oferece cada par; maior cria answerer e responde à oferta com transceptores sendrecv", async () => {
  const h = await joinHarness();
  assert.equal(h.pcs.length, 1, "answerer do host (chave menor que a nossa) já deve existir");
  const hostPc = h.pcs[0];
  assert.equal(hostPc.transceivers.length, 0, "answerer não pode criar transceptores antes da oferta");

  // Host (chave menor) anuncia presença: responder ready direcionado sem ofertar.
  h.events.emit("supportcall:signal", wireFrom(HOST_ID, { type: "ready", to: "*" }));
  await waitFor(() => h.bridge.published.some((p) => p.payload.type === "ready" && p.payload.to === HOST_ID), "ready direcionado ao host");
  assert.equal(isPublishedWire(h.bridge, "signal", "offer"), undefined);

  // Guest (chave maior) anuncia presença: nós somos o ofertante depois do ready DELE.
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "ready", to: "*" }));
  const offer = await waitFor(() => isPublishedWire(h.bridge, "signal", "offer"), "offer ao guest");
  assert.equal(offer.payload.to, GUEST_ID);
  assert.equal(offer.payload.signal.kind, "offer");
  assert.equal(offer.payload.signal.generation, 1);
  assert.equal(h.pcs.length, 2);
  const guestPc = h.pcs.find((pc) => pc.signalingState === "have-local-offer");
  assert.ok(guestPc);
  assert.equal(guestPc.transceivers.length, 2);
  assert.ok(guestPc.transceivers.every((tx) => tx.direction === "sendrecv"));
  assert.equal(guestPc.transceivers[0].sender.calls.at(-1), h.media.getAudioTrack());
  assert.equal(guestPc.transceivers[1].sender.calls.at(-1), null);

  // O host nos envia uma oferta: somos answerer, adotamos os transceptores dele.
  h.events.emit("supportcall:signal", wireFrom(HOST_ID, { type: "signal", to: SELF_ID, signal: { kind: "offer", generation: 1, sdp: "host-offer", iceRestart: false } }));
  const answer = await waitFor(() => isPublishedWire(h.bridge, "signal", "answer"), "answer ao host");
  assert.equal(answer.payload.to, HOST_ID);
  assert.equal(answer.payload.signal.sdp, "answer-1");
  assert.equal(hostPc.transceivers.length, 2);
  assert.ok(hostPc.transceivers.every((tx) => tx.direction === "sendrecv"));
  assert.equal(hostPc.transceivers[0].sender.calls.at(-1), h.media.getAudioTrack());
  assert.equal(hostPc.localDescription.type, "answer");

  // Candidate antes da answer fica bufferizado; com a answer é aplicado.
  assert.equal(guestPc.addedCandidates.length, 0);
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "signal", to: SELF_ID, signal: { kind: "candidate", generation: 1, candidate: { candidate: "candidate:1", sdpMid: "0", sdpMLineIndex: 0 } } }));
  await flush();
  assert.equal(guestPc.addedCandidates.length, 0, "candidate deve esperar a answer");
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "signal", to: SELF_ID, signal: { kind: "answer", generation: 1, sdp: "guest-answer" } }));
  await waitFor(() => guestPc.addedCandidates.length === 1, "candidate aplicado depois da answer");
  assert.equal(h.bridge.published.length > 0, true);
});

test("mute, câmera opt-in via replaceTrack nos dois peers e cleanup ao encerrar", async () => {
  const h = await joinHarness();
  // Conclui os dois pares com offer do host e answer do guest.
  h.events.emit("supportcall:signal", wireFrom(HOST_ID, { type: "signal", to: SELF_ID, signal: { kind: "offer", generation: 1, sdp: "host-offer", iceRestart: false } }));
  await waitFor(() => isPublishedWire(h.bridge, "signal", "answer"), "answer host");
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "ready", to: "*" }));
  await waitFor(() => isPublishedWire(h.bridge, "signal", "offer"), "offer guest");
  const guestPc = h.pcs.find((pc) => pc.signalingState === "have-local-offer");
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "signal", to: SELF_ID, signal: { kind: "answer", generation: 1, sdp: "guest-answer" } }));
  await waitFor(() => guestPc.remoteDescription && guestPc.remoteDescription.type === "answer", "answer do guest");
  guestPc.emitTrack(new FakeTrack("video"), null);
  await flush();
  const audio = h.media.getAudioTrack();
  h.controller.setMicrophoneMuted(true);
  assert.equal(audio.enabled, false);
  assert.equal(h.controller.snapshot().microphoneMuted, true);
  h.controller.setMicrophoneMuted(false);
  assert.equal(audio.enabled, true);

  await h.controller.setCameraEnabled(true);
  const camera = h.media.getVideoTrack();
  assert.ok(camera);
  assert.equal(h.createdTracks.video.length, 1);
  for (const pc of h.pcs) assert.equal(pc.transceivers.find((tx) => tx.receiver.track.kind === "video").sender.calls.at(-1), camera);
  await h.controller.setCameraEnabled(false);
  assert.equal(camera.stopCalls, 1);
  assert.equal(h.controller.snapshot().cameraEnabled, false);
  for (const pc of h.pcs) assert.equal(pc.transceivers.find((tx) => tx.receiver.track.kind === "video").sender.calls.at(-1), null);

  const pcs = h.pcs.slice();
  await h.controller.endCall();
  assert.ok(pcs.every((pc) => pc.closed), "encerrar deve fechar todos os peers");
  assert.equal(audio.stopCalls, 1);
  assert.equal(h.controller.snapshot().phase, "idle");
  assert.ok(h.remote.calls.some((c) => c.stream === null), "UI deve ser avisada para soltar o stream remoto");
  assert.ok(h.bridge.log.includes("End"));
});

test("renovação de geração atualiza lease sem recriar peers; geração antiga não publica", async () => {
  const h = await joinHarness();
  h.events.emit("supportcall:signal", wireFrom(HOST_ID, { type: "signal", to: SELF_ID, signal: { kind: "offer", generation: 1, sdp: "host-offer", iceRestart: false } }));
  await waitFor(() => isPublishedWire(h.bridge, "signal", "answer"), "answer host");
  const pcsBefore = h.pcs.slice();
  const pc = pcsBefore[0];
  const readyCountBefore = h.bridge.published.filter((p) => p.payload.type === "ready").length;
  h.events.emit("supportcall:state", stateFixture({ hasCall: true, call: callFixture("Active", 3), joined: true, participantId: SELF_ID, role: "EndUser", generation: 2, callVersion: 4, leaseExpiresAt: "2026-12-19T22:30:00Z", signalState: "connecting", signalConnected: false }));
  await flush();
  // Evento atrasado da geração antiga tem de ser descartado silenciosamente.
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "ready", to: "*" }, 1));
  await flush();
  assert.equal(h.bridge.published.filter((p) => p.payload.type === "ready").length, readyCountBefore, "ready da geração antiga não pode ser respondido");
  assert.equal(h.controller.snapshot().me.generation, 2);
  assert.equal(h.controller.snapshot().joined, true);
  assert.deepEqual(h.pcs, pcsBefore, "rejoin não pode recriar RTCPeerConnections");
  assert.equal(pc.closed, false);
  h.events.emit("supportcall:state", stateFixture({ hasCall: true, call: callFixture("Active", 3), joined: true, participantId: SELF_ID, role: "EndUser", generation: 2, callVersion: 4, leaseExpiresAt: "2026-12-19T22:30:00Z", signalState: "subscribed", signalConnected: true }));
  await flush();
  pc.emitIce({ candidate: "candidate:renewed", sdpMid: "0", sdpMLineIndex: 0 });
  await waitFor(() => h.bridge.published.some((p) => p.payload.signal && p.payload.signal.kind === "candidate" && p.generation === 2), "candidate com geração 2");
  assert.equal(h.pcs.length, pcsBefore.length);
});

test("estado terminal da ponte (joined=false) derruba peers, pára tracks e mostra erro", async () => {
  const h = await joinHarness();
  h.events.emit("supportcall:state", stateFixture({ hasCall: true, call: callFixture("Active", 3), joined: false, generation: 0, lastErrorCode: "call_ended", lastErrorMessage: "A chamada já terminou." }));
  await waitFor(() => h.pcs.every((pc) => pc.closed) && h.controller.snapshot().joined === false, "teardown por estado terminal");
  assert.equal(h.createdTracks.audio[0].stopCalls, 1);
  assert.equal(h.controller.snapshot().error.code, "call_ended");
  assert.equal(h.controller.snapshot().phase, "idle");
});

test("recusa de microfone não aceita nem chama Join e volta para ringing com erro", async () => {
  const h = makeHarness();
  h.media = h.controller.media;
  h.media.start = async () => { const err = new Error("microfone negado"); err.name = "NotAllowedError"; throw err; };
  await h.controller.start();
  await assert.rejects(h.controller.acceptCall(), /microfone negado/);
  assert.equal(h.bridge.log.includes("Accept"), false);
  assert.equal(h.bridge.log.includes("Join"), false);
  assert.equal(h.controller.snapshot().phase, "ringing");
  assert.equal(h.controller.snapshot().error.code, "permission_denied");
});

test("Current atualiza toque e Recusar chama Decline sem pedir microfone", async () => {
  const h = makeHarness();
  h.bridge.current = stateFixture({ call: null, callVersion: 0 });
  await h.controller.start();
  assert.equal(h.controller.snapshot().phase, "idle");
  h.bridge.current = stateFixture();
  await h.controller.refreshCurrent();
  assert.equal(h.controller.snapshot().phase, "ringing");
  await h.controller.declineCall();
  assert.ok(h.bridge.log.includes("Decline"));
  assert.equal(h.bridge.log.includes("gum:audio"), false);
  assert.equal(h.controller.snapshot().phase, "idle");
  assert.equal(h.controller.snapshot().call, null);
});

test("refresh forçado do toque espera o poll em voo e busca Current de novo (não devolve snapshot antigo)", async () => {
  const h = makeHarness();
  h.bridge.current = stateFixture({ call: null, callVersion: 0 });
  await h.controller.start();
  h.bridge.current = stateFixture(); // toque passou a existir no servidor
  let releaseSlow = null, slowCalls = 0;
  const originalCurrent = h.bridge.SupportCallCurrent.bind(h.bridge);
  h.bridge.SupportCallCurrent = function () {
    slowCalls += 1;
    if (slowCalls === 1) return new Promise((resolve) => { releaseSlow = () => resolve(stateFixture({ call: null, callVersion: 0 })); });
    return originalCurrent();
  };
  h.controller._pollOnce(); // poll antigo começa e fica pendente com "sem chamada"
  assert.equal(typeof releaseSlow, "function");
  const wake = h.controller.refreshCurrent(false, true);
  await flush();
  assert.equal(slowCalls, 1, "refresh forçado espera o poll em voo antes de consultar de novo");
  releaseSlow();
  await wake;
  assert.equal(slowCalls, 2, "depois do poll antigo deve fazer um Current novo");
  assert.equal(h.controller.snapshot().phase, "ringing", "o snapshot antigo não pode esconder o toque");
});

test("refresh forçado aguarda a operação em andamento e faz o Current depois que ela termina", async () => {
  const h = makeHarness();
  await h.controller.start();
  let releaseDecline = null;
  let currentCalls = 0;
  const originalCurrent = h.bridge.SupportCallCurrent.bind(h.bridge);
  h.bridge.SupportCallCurrent = function () { currentCalls += 1; return originalCurrent(); };
  const originalDecline = h.bridge.SupportCallDecline.bind(h.bridge);
  h.bridge.SupportCallDecline = function (id) { return new Promise((resolve) => { releaseDecline = () => resolve(originalDecline(id)); }); };
  const decline = h.controller.declineCall();
  const forced = h.controller.refreshCurrent(false, true);
  await flush();
  assert.equal(typeof releaseDecline, "function");
  assert.equal(currentCalls, 0, "toque durante a operação não pode devolver snapshot velho nem consultar antes");
  releaseDecline();
  await decline;
  await forced;
  assert.equal(currentCalls, 1, "refresh forçado espera a operação e então consulta Current uma vez");
  assert.equal(h.controller.snapshot().phase, "ringing", "o estado novo depois da operação é aplicado");
});

test("parser do envelope replica o console: ready, signal tipado, remetente pelo subject", () => {
  assert.deepEqual(agentApi.parseWire({ v: 1, type: "ready", to: "*" }), { v: 1, type: "ready", to: "*" });
  assert.equal(agentApi.parseWire({ v: 1, type: "signal", to: "*", signal: { kind: "offer", generation: 1, sdp: "x" } }), null);
  assert.equal(agentApi.parseWire({ v: 1, type: "signal", to: "x", signal: { kind: "offer", generation: 0, sdp: "x" } }), null);
  const parsed = agentApi.parseWire(JSON.stringify({ v: 1, type: "signal", to: "x", signal: { kind: "candidate", generation: 2, candidate: { candidate: "candidate:1", sdpMid: "0", sdpMLineIndex: 0 } } }));
  assert.equal(parsed.signal.kind, "candidate");
  assert.equal(agentApi.senderKeyFromSubject(INBOUND, INBOUND.replace("*", HOST_ID.replace(/-/g, ""))), agentApi.participantKey(HOST_ID));
  assert.equal(agentApi.senderKeyFromSubject(INBOUND, INBOUND.replace("*", HOST_ID.replace(/-/g, "")).replace(".out", ".in")), null);
  assert.equal(agentApi.senderKeyFromSubject(INBOUND, "outro." + INBOUND), null);
});

test("segunda chamada funciona apos encerrar a primeira ou apos falha no aceite (reusa SupportCallMedia)", async () => {
  const h = makeHarness();
  await h.controller.start();
  h.bridge.fail.accept = new Error("falha transitoria no accept");
  await assert.rejects(h.controller.acceptCall(), /falha transitoria/);
  assert.equal(h.controller.snapshot().phase, "ringing");
  assert.equal(h.media.snapshot().state, "idle", "falha no aceite nao pode fechar permanentemente a midia");

  h.bridge.fail.accept = null;
  await h.controller.acceptCall();
  assert.equal(h.controller.snapshot().phase, "active");
  await h.controller.endCall();
  assert.equal(h.controller.snapshot().phase, "idle");
  assert.equal(h.media.snapshot().state, "idle", "encerrar chamada nao pode fechar permanentemente a midia");

  // Segunda chamada na mesma janela companion
  h.bridge.current = stateFixture();
  await h.controller.refreshCurrent();
  assert.equal(h.controller.snapshot().phase, "ringing");
  await h.controller.acceptCall();
  assert.equal(h.controller.snapshot().phase, "active");
  assert.ok(h.media.getAudioTrack());
});

test("iceConnectionState failed dispara ICE restart no offerer e restart-request no answerer", async () => {
  const h = await joinHarness();
  // Host (offerer remoto, somos answerer)
  h.events.emit("supportcall:signal", wireFrom(HOST_ID, { type: "signal", to: SELF_ID, signal: { kind: "offer", generation: 1, sdp: "host-offer", iceRestart: false } }));
  await waitFor(() => isPublishedWire(h.bridge, "signal", "answer"), "answer host");
  const hostPc = h.pcs[0];

  // Guest (somos offerer)
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "ready", to: "*" }));
  await waitFor(() => isPublishedWire(h.bridge, "signal", "offer"), "offer guest");
  const guestPc = h.pcs.find((pc) => pc !== hostPc);
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "signal", to: SELF_ID, signal: { kind: "answer", generation: 1, sdp: "guest-answer" } }));
  await waitFor(() => guestPc.signalingState === "stable", "guest stable");

  // Answerer sofre falha de ICE -> envia restart-request
  hostPc.iceConnectionState = "failed";
  hostPc.oniceconnectionstatechange();
  const restartReq = await waitFor(() => isPublishedWire(h.bridge, "signal", "restart-request"), "restart-request ao host");
  assert.equal(restartReq.payload.to, HOST_ID);
  assert.equal(restartReq.payload.signal.generation, 1);

  // Offerer sofre falha de ICE -> renegocia com iceRestart: true
  guestPc.iceConnectionState = "failed";
  guestPc.oniceconnectionstatechange();
  const restartOffer = await waitFor(
    () => h.bridge.published.find((item) => item.payload.type === "signal" && item.payload.signal.kind === "offer" && item.payload.signal.iceRestart === true),
    "offer iceRestart ao guest"
  );
  assert.equal(restartOffer.payload.to, GUEST_ID);
  assert.equal(restartOffer.payload.signal.generation, 2);
  assert.deepEqual(guestPc.lastOfferOptions, { iceRestart: true });
});

test("RTCPeerConnection usa max-bundle/rtcpMuxPolicy require e aplica limites de bitrate/framerate nos senders", async () => {
  const h = await joinHarness();
  const applied = [];
  const attachParams = (pc) => {
    for (const tx of pc.transceivers) {
      if (!tx.sender.getParameters) {
        let params = { encodings: [{}] };
        tx.sender.getParameters = () => structuredClone(params);
        tx.sender.setParameters = async (next) => { params = structuredClone(next); applied.push({ kind: tx.receiver.track.kind, params }); };
      }
    }
  };
  // Intercepta addTransceiver no próximo PC para inspecionar setParameters
  const origFactory = h.controller._peerConnectionFactory;
  h.controller._peerConnectionFactory = (config) => {
    const pc = origFactory(config);
    const origAdd = pc.addTransceiver.bind(pc);
    pc.addTransceiver = (kind, init) => {
      const tx = origAdd(kind, init);
      attachParams(pc);
      return tx;
    };
    return pc;
  };
  const hostPc = h.pcs[0];
  assert.equal(hostPc.config.bundlePolicy, "max-bundle");
  assert.equal(hostPc.config.rtcpMuxPolicy, "require");

  // Guest (somos offerer, 2 peers ativos na malha -> video bitrate 300_000)
  h.events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "ready", to: "*" }));
  await waitFor(() => isPublishedWire(h.bridge, "signal", "offer"), "offer guest");
  const audioLimit = applied.find((a) => a.kind === "audio");
  const videoLimit = applied.find((a) => a.kind === "video");
  assert.ok(audioLimit, "deve aplicar setParameters no sender de áudio");
  assert.equal(audioLimit.params.encodings[0].maxBitrate, 40000);
  assert.ok(videoLimit, "deve aplicar setParameters no sender de vídeo");
  assert.equal(videoLimit.params.encodings[0].maxBitrate, 300000);
  assert.equal(videoLimit.params.encodings[0].maxFramerate, 15);
  assert.equal(videoLimit.params.degradationPreference, "maintain-framerate");
});

test("polling adaptativo ajusta intervalo por fase/visibilidade, faz backoff e reage a callVersion do heartbeat", async () => {
  const events = makeEvents();
  const bridge = makeBridge(events);
  const mar = makeMedia(bridge.log);
  const pc = makePCFactory();
  const scheduled = [];
  let nextId = 1;
  const docListeners = new Map();
  const fakeDoc = {
    visibilityState: "visible",
    addEventListener(type, fn) { docListeners.set(type, fn); },
    removeEventListener(type) { docListeners.delete(type); },
  };
  const controller = agentApi.create({
    bridge, media: mar.media, eventSource: events, peerConnectionFactory: pc.factory,
    MediaStream: FakeStream, document: fakeDoc,
    setTimeout(fn, ms) { const id = nextId++; scheduled.push({ id, fn, ms, cleared: false }); return id; },
    clearTimeout(id) { const item = scheduled.find((x) => x.id === id); if (item) item.cleared = true; },
  });

  // Boot em ringing -> 4000ms
  await controller.start();
  assert.equal(scheduled.at(-1).ms, 4000);

  // Aceita -> active -> 15000ms
  await controller.acceptCall();
  bridge.current = stateFixture({ hasCall: true, call: callFixture("Active", 4), joined: true, participantId: SELF_ID, role: "EndUser", generation: 1, callVersion: 4, signalConnected: true });
  assert.equal(scheduled.at(-1).ms, 15000);

  // Heartbeat incrementa callVersion -> dispara poll imediato
  const currentBefore = bridge.log.filter((x) => x === "Current").length;
  events.emit("supportcall:state", stateFixture({ hasCall: true, call: callFixture("Active", 4), joined: true, participantId: SELF_ID, role: "EndUser", generation: 1, callVersion: 4, signalConnected: true }));
  await flush();
  assert.equal(bridge.log.filter((x) => x === "Current").length, currentBefore + 1);

  // Oculta janela -> 60000ms
  fakeDoc.visibilityState = "hidden";
  docListeners.get("visibilitychange")();
  assert.equal(scheduled.at(-1).ms, 60000);

  // Volta a ficar visível -> dispara poll imediato
  const beforeVisible = bridge.log.filter((x) => x === "Current").length;
  fakeDoc.visibilityState = "visible";
  docListeners.get("visibilitychange")();
  await flush();
  assert.equal(bridge.log.filter((x) => x === "Current").length, beforeVisible + 1);

  // Erro no poll -> backoff exponencial (15000 * 2 = 30000, depois 60000)
  const origCurrent = bridge.SupportCallCurrent.bind(bridge);
  bridge.SupportCallCurrent = async () => { throw new Error("offline"); };
  controller._pollOnce();
  await flush();
  assert.equal(scheduled.at(-1).ms, 30000);
  controller._pollOnce();
  await flush();
  assert.equal(scheduled.at(-1).ms, 60000);

  // Sucesso reseta backoff
  bridge.SupportCallCurrent = origCurrent;
  controller._pollOnce();
  await flush();
  assert.equal(scheduled.at(-1).ms, 15000);

  await controller.dispose();
});

test("ICE restart dispara após disconnected prolongado, cancela ao reconectar e respeita cooldown", async () => {
  let now = 10000;
  const timers = [];
  let nextId = 1;
  const events = makeEvents();
  const bridge = makeBridge(events);
  const mar = makeMedia(bridge.log);
  const pc = makePCFactory();
  const controller = agentApi.create({
    bridge, media: mar.media, eventSource: events, peerConnectionFactory: pc.factory,
    MediaStream: FakeStream, pollIntervalMs: 0, now: () => now,
    iceDisconnectedRestartMs: 5500, iceRestartCooldownMs: 4000,
    setTimeout(fn, ms) { const entry = { id: nextId++, fn, ms, cleared: false }; timers.push(entry); return entry.id; },
    clearTimeout(id) { const entry = timers.find((t) => t.id === id); if (entry) entry.cleared = true; },
  });
  await controller.start();
  await controller.acceptCall();
  events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "ready", to: "*" }));
  await waitFor(() => isPublishedWire(bridge, "signal", "offer"), "offer guest");
  const guestPc = pc.registry.find((p) => p.signalingState === "have-local-offer");
  events.emit("supportcall:signal", wireFrom(GUEST_ID, { type: "signal", to: SELF_ID, signal: { kind: "answer", generation: 1, sdp: "guest-answer" } }));
  await waitFor(() => guestPc.signalingState === "stable", "guest stable");

  // Disconnected mas reconecta antes do timer -> timer cancelado, sem ICE restart
  guestPc.iceConnectionState = "disconnected";
  guestPc.oniceconnectionstatechange();
  const firstTimer = timers.at(-1);
  assert.equal(firstTimer.ms, 5500);
  guestPc.iceConnectionState = "connected";
  guestPc.oniceconnectionstatechange();
  assert.equal(firstTimer.cleared, true);

  // Disconnected prolongado -> dispara ICE restart
  guestPc.iceConnectionState = "disconnected";
  guestPc.oniceconnectionstatechange();
  const secondTimer = timers.at(-1);
  assert.equal(secondTimer.cleared, false);
  now += 5500;
  secondTimer.fn();
  await waitFor(() => guestPc.offersCreated === 2, "ICE restart após disconnected prolongado");
  assert.deepEqual(guestPc.lastOfferOptions, { iceRestart: true });

  // Falha imediata dentro do cooldown de 4000ms não dispara outro restart
  now += 1000;
  guestPc.iceConnectionState = "failed";
  guestPc.oniceconnectionstatechange();
  await flush();
  assert.equal(guestPc.offersCreated, 2, "cooldown deve suprimir restart imediato duplicado");

  await controller.dispose();
});

test("cameraEnabled fica false enquanto camera.state está em requesting", async () => {
  const h = await joinHarness();
  let resolveCam;
  h.media._mediaDevices.getUserMedia = () => new Promise((resolve) => { resolveCam = resolve; });
  const pending = h.controller.setCameraEnabled(true);
  await flush();
  assert.equal(h.media.snapshot().camera.state, "requesting");
  assert.equal(h.controller.snapshot().cameraEnabled, false);
  resolveCam(new FakeStream([new FakeTrack("video")]));
  await pending;
  assert.equal(h.controller.snapshot().cameraEnabled, true);
  await h.controller.dispose();
});

function capabilityFixture(extra = {}) {
  return Object.assign({
    webRtcEnabled: true, callsEnabled: true, emergencyDisabled: false,
    callAvailable: true, callUnavailableReason: "available", webRtcSource: "Global", callsSource: "Global"
  }, extra);
}

test("capabilities são propagadas sem chamada e o startCall pede microfone antes do POST /start e faz Join", async () => {
  const h = makeHarness();
  h.bridge.current = stateFixture({ call: null, callVersion: 0, capabilities: capabilityFixture() });
  await h.controller.start();
  assert.equal(h.controller.snapshot().phase, "idle");
  assert.equal(h.controller.snapshot().call, null);
  assert.deepEqual(h.controller.snapshot().capabilities, capabilityFixture());

  // Estado sem chamada (e sem mudança de fase) ainda atualiza capabilities e emite.
  const seen = [];
  const off = h.controller.subscribe((snapshot) => seen.push(snapshot.capabilities && snapshot.capabilities.callAvailable));
  h.events.emit("supportcall:state", stateFixture({ call: null, callVersion: 0, capabilities: capabilityFixture({ callAvailable: false, callUnavailableReason: "calls_disabled" }) }));
  await waitFor(() => h.controller.snapshot().capabilities && h.controller.snapshot().capabilities.callAvailable === false, "capabilities no snapshot sem chamada");
  assert.equal(seen.at(-1), false, "mudança de capabilities precisa emitir para a UI");
  await assert.rejects(h.controller.startCall(), (err) => err.code === "call_unavailable" && /desativadas/.test(err.message));
  assert.equal(h.bridge.log.includes("Start"), false, "capability negada não pode chamar o backend");
  off();

  h.events.emit("supportcall:state", stateFixture({ call: null, callVersion: 0, capabilities: capabilityFixture() }));
  await waitFor(() => h.controller.snapshot().capabilities && h.controller.snapshot().capabilities.callAvailable === true, "capabilities reabilitadas");
  const pending = h.controller.startCall();
  assert.equal(h.controller.snapshot().phase, "joining");
  let idleResolved = false;
  const idle = h.controller.whenIdle().then(() => { idleResolved = true; });
  await assert.rejects(h.controller.startCall(), (err) => err.code === "busy", "startCall concorrente precisa respeitar a operation");
  const result = await pending;
  await idle;
  assert.equal(idleResolved, true, "whenIdle deve resolver ao fim da operação start");
  assert.equal(result.phase, "active");
  assert.equal(result.joined, true);
  assert.equal(result.call.status, "Active");
  assert.equal(h.bridge.log.filter((x) => x === "Start").length, 1);
  assert.equal(h.bridge.log.filter((x) => x === "Join").length, 1);
  assert.ok(h.bridge.log.indexOf("gum:audio") < h.bridge.log.indexOf("Start"), "media.start(audio) antes do POST /start");
  assert.ok(h.bridge.log.indexOf("Start") < h.bridge.log.indexOf("Join"), "SupportCallStart antes de SupportCallJoin");
  assert.equal(result.me.role, "EndUser");
  await h.controller.dispose();
});

test("startCall trata falha do Join: libera mídia, mantém a chamada ativa para retry e sai da operation", async () => {
  const h = makeHarness();
  h.bridge.current = stateFixture({ call: null, callVersion: 0, capabilities: capabilityFixture() });
  await h.controller.start();
  const boom = new Error("join falhou"); boom.code = "network_error";
  h.bridge.startResult = callFixture("Active", 3);
  h.bridge.fail.join = boom;
  await assert.rejects(h.controller.startCall(), (err) => err.code === "network_error");
  const snap = h.controller.snapshot();
  assert.equal(snap.phase, "available", "chamada criada continua ativa aguardando retry de Join");
  assert.equal(snap.joined, false);
  assert.equal(snap.call.id, CALL_ID);
  assert.equal(snap.error.code, "network_error");
  assert.equal(h.media.snapshot().state, "idle", "mídia deve ser liberada quando o Join falha");
  assert.equal(h.bridge.log.filter((x) => x === "Start").length, 1);
  assert.equal(h.bridge.log.filter((x) => x === "Join").length, 1);
  // A operation foi finalizada no erro: outro startCall não fica preso em busy;
  // ainda há chamada ativa, então a guarda correta é call_in_progress.
  await assert.rejects(h.controller.startCall(), (err) => err.code === "call_in_progress");
  // Sem sessão (Join falhou) ainda é possível encerrar: endCall usa _call.id.
  const ended = await h.controller.endCall();
  assert.equal(ended.phase, "idle");
  assert.equal(ended.call, null);
  assert.equal(ended.joined, false);
  assert.equal(h.bridge.log.filter((x) => x === "End").length, 1, "SupportCallEnd deve ser chamado com o id da chamada available");
  await h.controller.dispose();
});

test("startCall não chama /start quando o microfone é recusado", async () => {
  const h = makeHarness();
  h.bridge.current = stateFixture({ call: null, callVersion: 0, capabilities: capabilityFixture() });
  await h.controller.start();
  h.media._mediaDevices.getUserMedia = async () => { const err = new Error("negado"); err.name = "NotAllowedError"; throw err; };
  await assert.rejects(h.controller.startCall());
  const snap = h.controller.snapshot();
  assert.equal(snap.phase, "idle");
  assert.equal(snap.call, null);
  assert.equal(h.bridge.log.includes("Start"), false);
  assert.equal(snap.error.code, "permission_denied");
  await h.controller.dispose();
});
