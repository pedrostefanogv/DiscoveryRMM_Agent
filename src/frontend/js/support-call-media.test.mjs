import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { create, ERROR_CODES } = require("./support-call-media.js");

class FakeTrack {
  constructor(kind, deviceId) {
    this.kind = kind;
    this.deviceId = deviceId;
    this.label = kind + " " + deviceId;
    this.readyState = "live";
    this.enabled = true;
    this.stopCalls = 0;
    this._listeners = new Map();
  }
  getSettings() { return { deviceId: this.deviceId }; }
  stop() { this.stopCalls += 1; this.readyState = "ended"; }
  addEventListener(type, fn) {
    if (!this._listeners.has(type)) this._listeners.set(type, new Set());
    this._listeners.get(type).add(fn);
  }
  removeEventListener(type, fn) {
    if (this._listeners.has(type)) this._listeners.get(type).delete(fn);
  }
  fireEnded() {
    this.readyState = "ended";
    for (const fn of Array.from(this._listeners.get("ended") || [])) fn({ type: "ended", target: this });
  }
}

class FakeStream {
  constructor(tracks) { this._tracks = tracks.slice(); }
  getTracks() { return this._tracks.slice(); }
}

class FakeSender {
  constructor() { this.calls = []; this.failNext = false; }
  replaceTrack(track) {
    if (this.failNext) {
      this.failNext = false;
      return Promise.reject(new Error("sender recusou replaceTrack"));
    }
    this.calls.push(track);
    return Promise.resolve();
  }
}

function browserError(name) {
  const err = new Error(name + " de teste");
  err.name = name;
  return err;
}

function createHarness(options) {
  const requests = [];
  const created = [];
  const mediaDevices = {
    getUserMedia(constraints) {
      requests.push(constraints);
      const kind = constraints.audio ? "audio" : "video";
      const requested = constraints[kind].deviceId && constraints[kind].deviceId.exact;
      const track = new FakeTrack(kind, requested || kind + "-default-" + (created.length + 1));
      created.push(track);
      return Promise.resolve(new FakeStream([track]));
    },
    enumerateDevices() {
      return Promise.resolve([
        { deviceId: "mic-1", kind: "audioinput", label: "Microfone USB", groupId: "g1" },
        { deviceId: "cam-1", kind: "videoinput", label: "Câmera HD", groupId: "g2" },
        { deviceId: "speaker-1", kind: "audiooutput", label: "Alto-falante", groupId: "g3" }
      ]);
    }
  };
  const media = create(Object.assign({ mediaDevices, navigator: {}, MediaStream: FakeStream }, options || {}));
  return { media, mediaDevices, requests, created };
}

const flush = () => new Promise((resolve) => setImmediate(resolve));

test("start pede só microfone por padrão e publica o estado observável", async () => {
  const h = createHarness();
  const pending = h.media.start();
  assert.equal(h.media.snapshot().state, "requesting");
  const snapshot = await pending;
  assert.equal(h.requests.length, 1);
  assert.ok(h.requests[0].audio);
  assert.equal(h.requests[0].video, undefined);
  assert.equal(h.requests[0].audio.echoCancellation, true);
  assert.equal(snapshot.state, "ready");
  assert.equal(snapshot.microphone.state, "live");
  assert.equal(snapshot.camera.state, "off");
  assert.ok(h.media.getAudioTrack());
  assert.equal(h.media.getVideoTrack(), null);
  assert.deepEqual(h.media.getLocalStream().getTracks(), [h.media.getAudioTrack()]);
});

test("mute preserva a track viva e só altera track.enabled", async () => {
  const h = createHarness();
  await h.media.start();
  const track = h.media.getAudioTrack();
  const muted = h.media.setMicrophoneMuted(true);
  assert.equal(track.enabled, false);
  assert.equal(track.readyState, "live");
  assert.equal(muted.microphone.state, "live");
  assert.equal(muted.microphone.muted, true);
  h.media.setMicrophoneMuted(false);
  assert.equal(track.enabled, true);
  assert.equal(track.stopCalls, 0);
});

test("câmera liga e desliga soltando a captura e usando replaceTrack", async () => {
  const h = createHarness();
  await h.media.start();
  const audioSender = new FakeSender();
  const videoSender = new FakeSender();
  await h.media.attachSender("audio", audioSender);
  await h.media.attachSender("video", videoSender);
  assert.deepEqual(audioSender.calls, [h.media.getAudioTrack()]);
  assert.deepEqual(videoSender.calls, [null]);

  const withCamera = await h.media.setCameraEnabled(true);
  const camera = h.media.getVideoTrack();
  assert.ok(camera);
  assert.equal(withCamera.camera.state, "live");
  assert.equal(h.requests.length, 2);
  assert.equal(videoSender.calls.at(-1), camera);

  const withoutCamera = await h.media.setCameraEnabled(false);
  assert.equal(camera.stopCalls, 1);
  assert.equal(camera.readyState, "ended");
  assert.equal(h.media.getVideoTrack(), null);
  assert.equal(videoSender.calls.at(-1), null);
  assert.equal(withoutCamera.camera.state, "off");
  assert.equal(audioSender.calls.at(-1), h.media.getAudioTrack());
});

test("attachSender depois da captura aplica a track existente e detach para de acompanhar", async () => {
  const h = createHarness();
  await h.media.start();
  const track = h.media.getAudioTrack();
  const sender = new FakeSender();
  await h.media.attachSender("audio", sender);
  assert.deepEqual(sender.calls, [track]);
  h.media.detachSender("audio", sender);
  await h.media.setMicrophoneMuted(true);
  assert.deepEqual(sender.calls, [track]);
});

test("troca de câmera via replaceTrack nos vários pares e para a track antiga", async () => {
  const h = createHarness();
  await h.media.start();
  await h.media.setCameraEnabled(true);
  const oldCamera = h.media.getVideoTrack();
  const senderA = new FakeSender();
  const senderB = new FakeSender();
  await h.media.attachSender("video", senderA);
  await h.media.attachSender("video", senderB);

  const snapshot = await h.media.switchCamera("cam-2");
  const newCamera = h.media.getVideoTrack();
  assert.notEqual(newCamera, oldCamera);
  assert.equal(newCamera.deviceId, "cam-2");
  assert.equal(oldCamera.stopCalls, 1);
  assert.equal(snapshot.camera.deviceId, "cam-2");
  assert.equal(senderA.calls.at(-1), newCamera);
  assert.equal(senderB.calls.at(-1), newCamera);
  assert.equal(h.requests.at(-1).video.deviceId.exact, "cam-2");
});

test("falha ao trocar microfone mantém a track anterior e não mexe nos senders", async () => {
  const h = createHarness();
  await h.media.start();
  const oldTrack = h.media.getAudioTrack();
  const sender = new FakeSender();
  await h.media.attachSender("audio", sender);
  const original = h.mediaDevices.getUserMedia;
  h.mediaDevices.getUserMedia = (constraints) => {
    h.requests.push(constraints);
    return Promise.reject(browserError("NotAllowedError"));
  };
  await assert.rejects(h.media.switchMicrophone("mic-2"), (err) => err.code === ERROR_CODES.PERMISSION_DENIED);
  assert.equal(h.media.getAudioTrack(), oldTrack);
  assert.equal(oldTrack.stopCalls, 0);
  assert.deepEqual(sender.calls, [oldTrack]);
  const snapshot = h.media.snapshot();
  assert.equal(snapshot.state, "ready");
  assert.equal(snapshot.microphone.error.code, "permission_denied");
  h.mediaDevices.getUserMedia = original;
});

test("replaceTrack rejeitado restaura a track antiga nos senders e para a nova", async () => {
  const h = createHarness();
  await h.media.start();
  const oldTrack = h.media.getAudioTrack();
  const senderA = new FakeSender();
  const senderB = new FakeSender();
  await h.media.attachSender("audio", senderA);
  await h.media.attachSender("audio", senderB);
  senderB.failNext = true;

  await assert.rejects(h.media.switchMicrophone("mic-2"), (err) => err.code === ERROR_CODES.SENDER_REJECTED);
  const newTrack = h.created.at(-1);
  assert.notEqual(newTrack, oldTrack);
  assert.equal(newTrack.stopCalls, 1);
  assert.equal(h.media.getAudioTrack(), oldTrack);
  assert.equal(senderA.calls.at(-1), oldTrack);
  assert.equal(senderB.calls.at(-1), oldTrack);
  const snapshot = h.media.snapshot();
  assert.equal(snapshot.state, "ready");
  assert.equal(snapshot.microphone.state, "live");
  assert.equal(snapshot.microphone.error.code, "sender_rejected");
});

test("desligar câmera enquanto getUserMedia está pendente descarta a track ao resolver", async () => {
  const h = createHarness();
  await h.media.start();
  let resolveCapture;
  let lateTrack;
  h.mediaDevices.getUserMedia = (constraints) => {
    h.requests.push(constraints);
    return new Promise((resolve) => { resolveCapture = resolve; });
  };
  const turningOn = h.media.setCameraEnabled(true);
  await flush();
  assert.equal(h.media.snapshot().camera.state, "requesting");
  const turningOff = h.media.setCameraEnabled(false);
  lateTrack = new FakeTrack("video", "late-camera");
  resolveCapture(new FakeStream([lateTrack]));
  await Promise.all([turningOn, turningOff]);
  assert.equal(lateTrack.stopCalls, 1);
  assert.equal(h.media.getVideoTrack(), null);
  assert.equal(h.media.snapshot().camera.state, "off");
});

test("stop durante captura pendente para a stream tardia, nunca a expõe e é idempotente", async () => {
  const h = createHarness();
  await h.media.start();
  const audio = h.media.getAudioTrack();
  const sender = new FakeSender();
  await h.media.attachSender("audio", sender);
  let resolveCapture;
  h.mediaDevices.getUserMedia = (constraints) => {
    h.requests.push(constraints);
    return new Promise((resolve) => { resolveCapture = resolve; });
  };
  const enabling = h.media.setCameraEnabled(true);
  await flush();
  const stopping = h.media.stop();
  assert.equal(audio.stopCalls, 1);
  assert.equal(h.media.snapshot().state, "closed");
  const lateTrack = new FakeTrack("video", "late-camera");
  resolveCapture(new FakeStream([lateTrack]));
  await enabling;
  await stopping;
  assert.equal(lateTrack.stopCalls, 1);
  assert.equal(h.media.getVideoTrack(), null);
  assert.equal(sender.calls.at(-1), null);
  assert.equal(h.media.snapshot().state, "closed");
  await h.media.stop();
  assert.equal(audio.stopCalls, 1);
  await assert.rejects(h.media.start(), (err) => err.code === ERROR_CODES.CLOSED);
  await assert.rejects(h.media.setCameraEnabled(true), (err) => err.code === ERROR_CODES.CLOSED);
});

test("permissão negada vira erro normalizado e uma nova tentativa consegue capturar", async () => {
  const h = createHarness();
  const original = h.mediaDevices.getUserMedia;
  let fail = true;
  h.mediaDevices.getUserMedia = (constraints) => {
    if (fail) { fail = false; h.requests.push(constraints); return Promise.reject(browserError("NotAllowedError")); }
    return original(constraints);
  };
  await assert.rejects(h.media.start(), (err) => err.code === ERROR_CODES.PERMISSION_DENIED);
  let snapshot = h.media.snapshot();
  assert.equal(snapshot.state, "error");
  assert.equal(snapshot.microphone.state, "error");
  assert.equal(snapshot.lastError.code, "permission_denied");
  snapshot = await h.media.start();
  assert.equal(snapshot.state, "ready");
  assert.equal(snapshot.microphone.error, null);
  assert.ok(h.media.getAudioTrack());
});

test("fim inesperado da track atualiza o estado e não reabre a câmera sozinho", async () => {
  const h = createHarness();
  await h.media.start();
  await h.media.setCameraEnabled(true);
  const camera = h.media.getVideoTrack();
  camera.fireEnded();
  await flush();
  assert.equal(h.media.getVideoTrack(), null);
  const snapshot = h.media.snapshot();
  assert.equal(snapshot.camera.state, "ended");
  assert.equal(snapshot.camera.error.code, "track_ended");
  assert.equal(h.requests.length, 2);
  const retried = await h.media.setCameraEnabled(true);
  assert.ok(h.media.getVideoTrack());
  assert.equal(retried.camera.state, "live");
});

test("falha de replaceTrack ao desligar câmera ainda apaga a captura local", async () => {
  const h = createHarness();
  await h.media.start();
  await h.media.setCameraEnabled(true);
  const camera = h.media.getVideoTrack();
  const sender = new FakeSender();
  await h.media.attachSender("video", sender);
  sender.failNext = true;
  const snapshot = await h.media.setCameraEnabled(false);
  assert.equal(camera.stopCalls, 1);
  assert.equal(h.media.getVideoTrack(), null);
  assert.equal(snapshot.camera.state, "off");
  assert.equal(snapshot.camera.error.code, "sender_rejected");
  assert.equal(sender.calls.at(-1), camera);
});

test("subscribe recebe snapshot/evento, para de receber após unsubscribe e isola erro de listener", async () => {
  const h = createHarness();
  const events = [];
  const unsubscribe = h.media.subscribe((snapshot, event) => events.push({ state: snapshot.state, type: event.type }));
  h.media.subscribe(() => { throw new Error("listener quebrado"); });
  await h.media.start();
  assert.ok(events.some((e) => e.state === "requesting"));
  assert.ok(events.some((e) => e.state === "ready"));
  const count = events.length;
  unsubscribe();
  h.media.setMicrophoneMuted(true);
  assert.equal(events.length, count);
  assert.equal(h.media.snapshot().state, "ready");
});

test("lista apenas entradas de microfone e câmera e informa suporte", async () => {
  const h = createHarness();
  const devices = await h.media.listDevices();
  assert.deepEqual(devices.map((d) => d.deviceId), ["mic-1", "cam-1"]);
  assert.equal(devices[1].kind, "videoinput");
  const api = require("./support-call-media.js");
  assert.equal(api.isSupported({ navigator: {} }), false);
  assert.equal(api.isSupported({ navigator: { mediaDevices: { getUserMedia() {} } } }), true);
});

test("release libera tracks e senders, volta para idle e permite iniciar uma 2a chamada", async () => {
  const h = createHarness();
  await h.media.start();
  const audio1 = h.media.getAudioTrack();
  const sender = new FakeSender();
  await h.media.attachSender("audio", sender);

  const released = await h.media.release();
  assert.equal(audio1.stopCalls, 1);
  assert.equal(sender.calls.at(-1), null);
  assert.equal(released.state, "idle");
  assert.equal(h.media.getAudioTrack(), null);

  const started2 = await h.media.start();
  assert.equal(started2.state, "ready");
  assert.ok(h.media.getAudioTrack());
  assert.notEqual(h.media.getAudioTrack(), audio1);
});

test("constraints incluem channelCount mono, cap max 640x360 no vídeo e contentHint nas tracks", async () => {
  const h = createHarness();
  await h.media.start();
  assert.equal(h.requests[0].audio.channelCount, 1);
  assert.equal(h.media.getAudioTrack().contentHint, "speech");

  await h.media.setCameraEnabled(true);
  assert.equal(h.requests[1].video.width.max, 640);
  assert.equal(h.requests[1].video.height.max, 360);
  assert.equal(h.media.getVideoTrack().contentHint, "motion");
});

test("câmera: NotReadableError transitório faz 2 retries com backoff [250,700] e sucesso na 3ª tentativa", async () => {
  const waits = [];
  const h = createHarness({ sleep: (ms) => { waits.push(ms); return Promise.resolve(); } });
  let failures = 2;
  const original = h.mediaDevices.getUserMedia;
  h.mediaDevices.getUserMedia = (constraints) => {
    if (failures > 0) {
      failures -= 1;
      h.requests.push(constraints);
      const err = new Error("Failed to allocate videosource");
      err.name = "NotReadableError";
      return Promise.reject(err);
    }
    return original(constraints);
  };
  const snap = await h.media.setCameraEnabled(true);
  assert.deepEqual(waits, [250, 700], "deve esperar 250ms e 700ms entre as 3 tentativas");
  assert.equal(h.requests.length, 3, "1 tentativa + 2 retries");
  assert.ok(h.media.getVideoTrack());
  assert.equal(snap.camera.state, "live");
  assert.equal(snap.camera.error, null);
});

test("câmera: sucesso normal não aciona o backoff", async () => {
  const waits = [];
  const h = createHarness({ sleep: (ms) => { waits.push(ms); return Promise.resolve(); } });
  const snap = await h.media.setCameraEnabled(true);
  assert.deepEqual(waits, []);
  assert.equal(h.requests.length, 1);
  assert.equal(snap.camera.state, "live");
});

test("câmera: falha persistente (Failed to allocate videosource) vira device_busy com mensagem humana", async () => {
  const waits = [];
  const h = createHarness({ sleep: (ms) => { waits.push(ms); return Promise.resolve(); } });
  let attempts = 0;
  h.mediaDevices.getUserMedia = (constraints) => {
    attempts += 1;
    h.requests.push(constraints);
    const err = new Error("Failed to allocate videosource");
    err.name = "Error";
    return Promise.reject(err);
  };
  await assert.rejects(h.media.setCameraEnabled(true), (err) => {
    assert.equal(err.code, ERROR_CODES.DEVICE_BUSY);
    assert.match(err.message, /câmera/i);
    assert.match(err.message, /em uso por outro aplicativo/i);
    assert.match(err.message, /tente novamente/i);
    return true;
  });
  assert.deepEqual(waits, [250, 700]);
  assert.equal(attempts, 3, "falha persistente deve tentar 3 vezes e então mostrar o erro");
  const snap = h.media.snapshot();
  assert.equal(snap.camera.state, "error");
  assert.equal(snap.camera.error.code, ERROR_CODES.DEVICE_BUSY);
  assert.match(snap.camera.error.message, /câmera/i);
});

test("câmera: desligar durante o backoff cancela o retry e não pede a câmera de novo", async () => {
  const waits = [];
  let releaseSleep = null;
  const h = createHarness({ sleep: (ms) => { waits.push(ms); return new Promise((resolve) => { releaseSleep = resolve; }); } });
  let attempts = 0;
  h.mediaDevices.getUserMedia = () => {
    attempts += 1;
    const err = new Error("Failed to allocate videosource");
    err.name = "NotReadableError";
    return Promise.reject(err);
  };
  const enabling = h.media.setCameraEnabled(true);
  await flush();
  assert.equal(attempts, 1);
  assert.equal(typeof releaseSleep, "function");
  const disabling = h.media.setCameraEnabled(false);
  releaseSleep();
  await Promise.allSettled([enabling, disabling]);
  assert.deepEqual(waits, [250]);
  assert.equal(attempts, 1, "não pode pedir a câmera de novo depois que o usuário desligou");
  assert.equal(h.media.getVideoTrack(), null);
  assert.equal(h.media.snapshot().camera.state, "off");
});
