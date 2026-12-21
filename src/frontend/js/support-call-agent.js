"use strict";

// ─────────────────────────────────────────────────────────────────────────────
// Controlador da chamada de suporte no companion (Agent).
//
// A ponte Go (SupportCall*) é a dona do HTTP/NATS/lease. Este módulo é a malha
// WebRTC local + estado da UI. O envelope e os papéis são os MESMOS do console:
//
//   {v:1,type:'signal',to:'<participantId>',signal:{kind,...}}
//   {v:1,type:'ready',to:'*' | '<participantId>'}
//
// O remetente vem SEMPRE do subject (SignalEvent.subject), nunca do corpo. A
// chave normalizada MENOR oferece cada par; o outro lado cria o peer como
// answerer (sem addTransceiver antecipado) e adota os transceptores da oferta
// remota como sendrecv. Oferta só depois de receber 'ready' do par.
//
// Este arquivo não toca no console nem no backend.
// ─────────────────────────────────────────────────────────────────────────────

(function (root, factory) {
  var api = factory(root || {});
  if (typeof module === "object" && module.exports) module.exports = api;
  if (root) root.DiscoverySupportCallAgent = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function (globalObject) {
  "use strict";

  var WIRE_VERSION = 1;
  var READY_DUPLICATE_MS = 1500;
  var MAX_REMOTE_PEERS = 3;
  var MAX_BUFFERED_REMOTE_CANDIDATES = 64;
  var POLL_RINGING_MS = 4000;
  var POLL_ACTIVE_MS = 15000;
  var POLL_IDLE_MS = 20000;
  var POLL_HIDDEN_MS = 60000;
  var POLL_MAX_BACKOFF_MS = 60000;
  var ICE_DISCONNECTED_RESTART_MS = 5500;
  var ICE_RESTART_COOLDOWN_MS = 4000;
  var AUDIO_MAX_BITRATE = 40000;
  var VIDEO_MAX_BITRATE_1V1 = 500000;
  var VIDEO_MAX_BITRATE_MULTI = 300000;
  var VIDEO_MAX_FRAMERATE = 15;

  function makeError(code, message) {
    var err = new Error(message || "Falha na chamada de suporte.");
    err.code = code || "support_call_error";
    return err;
  }

  function isRecord(value) {
    return typeof value === "object" && value !== null && !Array.isArray(value);
  }

  function isPositiveInt(value) { return typeof value === "number" && Number.isInteger(value) && value > 0; }
  function isNonNegativeInt(value) { return typeof value === "number" && Number.isInteger(value) && value >= 0; }

  function participantKey(value) {
    return String(value == null ? "" : value).trim().toLowerCase().replace(/-/g, "");
  }

  function parseCandidate(value) {
    if (!isRecord(value) || typeof value.candidate !== "string" || value.candidate.length === 0) return null;
    var candidate = { candidate: value.candidate };
    if (value.sdpMid === null || typeof value.sdpMid === "string") candidate.sdpMid = value.sdpMid;
    if (value.sdpMLineIndex === null || (typeof value.sdpMLineIndex === "number" && Number.isInteger(value.sdpMLineIndex))) {
      candidate.sdpMLineIndex = value.sdpMLineIndex;
    }
    if (value.usernameFragment === null || typeof value.usernameFragment === "string") candidate.usernameFragment = value.usernameFragment;
    return candidate;
  }

  function parseSignal(input) {
    var value = input;
    if (typeof value === "string") {
      try { value = JSON.parse(value); } catch (_) { return null; }
    }
    if (!isRecord(value) || typeof value.kind !== "string") return null;
    if (value.kind === "offer") {
      if (!isPositiveInt(value.generation) || typeof value.sdp !== "string" || value.sdp.length === 0) return null;
      if (value.iceRestart !== undefined && typeof value.iceRestart !== "boolean") return null;
      return { kind: "offer", generation: value.generation, sdp: value.sdp, iceRestart: value.iceRestart === true };
    }
    if (value.kind === "answer") {
      if (!isPositiveInt(value.generation) || typeof value.sdp !== "string" || value.sdp.length === 0) return null;
      return { kind: "answer", generation: value.generation, sdp: value.sdp };
    }
    if (value.kind === "candidate") {
      var candidate = parseCandidate(value.candidate);
      if (!isPositiveInt(value.generation) || !candidate) return null;
      return { kind: "candidate", generation: value.generation, candidate: candidate };
    }
    if (value.kind === "restart-request") {
      if (!isNonNegativeInt(value.generation)) return null;
      return { kind: "restart-request", generation: value.generation };
    }
    return null;
  }

  // Mesmo parser do supportCallWire.ts do console. Retorna uma cópia só com
  // campos conhecidos; nunca devolve a referência de entrada.
  function parseWire(input) {
    var value = input;
    if (typeof value === "string") {
      try { value = JSON.parse(value); } catch (_) { return null; }
    }
    if (!isRecord(value) || value.v !== WIRE_VERSION) return null;
    if (typeof value.to !== "string" || value.to.trim().length === 0) return null;
    if (value.type === "ready") return { v: WIRE_VERSION, type: "ready", to: value.to };
    if (value.type === "signal") {
      if (value.to === "*") return null;
      var signal = parseSignal(value.signal);
      if (!signal) return null;
      return { v: WIRE_VERSION, type: "signal", to: value.to, signal: signal };
    }
    return null;
  }

  function serializeWire(message) { return JSON.stringify(message); }

  // Mesmo casamento do supportCallWire.ts: o '*' fica no meio de '.*.out'.
  function senderKeyFromSubject(inboundPattern, subject) {
    var pattern = String(inboundPattern == null ? "" : inboundPattern).split(".");
    var parts = String(subject == null ? "" : subject).split(".");
    if (!pattern.length || pattern.length !== parts.length) return null;
    if (pattern[pattern.length - 1] !== "out") return null;
    if (pattern[pattern.length - 2] !== "*") return null;
    for (var i = 0; i < pattern.length; i += 1) {
      if (pattern[i] === "*") continue;
      if (pattern[i] !== parts[i]) return null;
    }
    var sender = parts[parts.length - 2];
    return sender ? participantKey(sender) : null;
  }

  function normalizeError(err) {
    if (!err) return { code: "support_call_error", message: "Falha na chamada de suporte." };
    var code = err.code || "";
    var message = err.message || String(err || "");
    if (!code) {
      var match = /^\s*\[([^\]]+)\]\s*(.*)$/.exec(message);
      if (match) { code = match[1]; message = match[2] || message; }
    }
    if (err.name === "NotAllowedError") code = code || "permission_denied";
    return { code: code || "support_call_error", message: message || "Falha na chamada de suporte." };
  }

  function browserErrorName(err) { return err && err.name ? err.name : "SupportCallAgentError"; }

  function sameTrackList(a, b) {
    if (!a || !b) return false;
    try { return a.id === b.id; } catch (_) { return false; }
  }

  function copyCandidate(candidate) {
    if (!candidate) return null;
    var init = typeof candidate.toJSON === "function" ? candidate.toJSON() : candidate;
    if (!isRecord(init) || typeof init.candidate !== "string" || init.candidate.length === 0) return null;
    var out = { candidate: init.candidate };
    if (init.sdpMid !== undefined) out.sdpMid = init.sdpMid;
    if (init.sdpMLineIndex !== undefined) out.sdpMLineIndex = init.sdpMLineIndex;
    if (init.usernameFragment !== undefined) out.usernameFragment = init.usernameFragment;
    return out;
  }

  function SupportCallAgent(options) {
    options = options || {};
    if (!options.bridge) throw makeError("missing_bridge", "A ponte Go das chamadas não foi informada.");
    this.bridge = options.bridge;
    this.media = options.media || (globalObject.DiscoverySupportCallMedia && globalObject.DiscoverySupportCallMedia.create && globalObject.DiscoverySupportCallMedia.create());
    if (!this.media) throw makeError("missing_media", "O módulo de mídia da chamada não está disponível.");
    this.eventSource = options.eventSource || (globalObject.wails && typeof globalObject.wails.on === "function" ? globalObject.wails : null);
    this._peerConnectionFactory = options.peerConnectionFactory || null;
    this._MediaStream = options.MediaStream || globalObject.MediaStream || null;
    this._now = options.now || function () { return Date.now(); };
    this._adaptivePoll = options.pollIntervalMs === undefined;
    this._pollMs = options.pollIntervalMs === undefined ? POLL_RINGING_MS : options.pollIntervalMs;
    this._readyDuplicateMs = options.readyDuplicateWindowMs === undefined ? READY_DUPLICATE_MS : options.readyDuplicateWindowMs;
    this._iceDisconnectedRestartMs = options.iceDisconnectedRestartMs === undefined ? ICE_DISCONNECTED_RESTART_MS : options.iceDisconnectedRestartMs;
    this._iceRestartCooldownMs = options.iceRestartCooldownMs === undefined ? ICE_RESTART_COOLDOWN_MS : options.iceRestartCooldownMs;
    this._onRemoteStream = typeof options.onRemoteStream === "function" ? options.onRemoteStream : null;
    this._setInterval = options.setInterval || function (fn, ms) { return globalObject.setInterval(fn, ms); };
    this._clearInterval = options.clearInterval || function (id) { globalObject.clearInterval(id); };
    this._setTimeout = options.setTimeout || function (fn, ms) { return globalObject.setTimeout(fn, ms); };
    this._clearTimeout = options.clearTimeout || function (id) { globalObject.clearTimeout(id); };
    this._document = Object.prototype.hasOwnProperty.call(options, "document") ? options.document : (globalObject.document || null);

    this._listeners = [];
    this._listenersInstalled = false;
    this._offs = [];
    this._pollTimer = null;
    this._pollStarted = false;
    this._pollInFlight = null;
    this._pollErrorCount = 0;
    this._visibilityHandler = null;
    this._disposed = false;
    this._phase = "idle";
    this._call = null;
    this._capabilities = null;
    this._session = null;
    this._error = null;
    this._operation = null;
    this._operationWaiters = [];
    this._busy = false;
    this._incomingQueue = Promise.resolve();
    this._rosterQueue = Promise.resolve();
    this._pendingSignals = [];
    this._peers = new Map();
    this._peerSetup = new Map();
    this._peerReadyAt = new Map();
    this._mediaOff = typeof this.media.subscribe === "function" ? this.media.subscribe(this._onMediaChange.bind(this)) : null;
  }

  SupportCallAgent.prototype._onMediaChange = function () { this._emit(); };

  SupportCallAgent.prototype._bridge = function (method, args) {
    var fn = this.bridge ? this.bridge[method] : null;
    if (typeof fn !== "function") return Promise.reject(makeError("binding_unavailable", "Bindings de chamada indisponíveis: " + method));
    try { return Promise.resolve(fn.apply(this.bridge, args || [])); }
    catch (err) { return Promise.reject(err); }
  };

  SupportCallAgent.prototype._installListeners = function () {
    if (this._listenersInstalled) return true;
    if (!this.eventSource || typeof this.eventSource.on !== "function") {
      throw makeError("events_unavailable", "Não foi possível receber eventos de chamada do Wails.");
    }
    var self = this;
    var offState = this.eventSource.on("supportcall:state", function (data) { self._onBridgeStateEvent(data); });
    var offSignal = this.eventSource.on("supportcall:signal", function (data) { self._onSignalEvent(data); });
    this._offs.push(offState, offSignal);
    this._listenersInstalled = true;
    return true;
  };

  SupportCallAgent.prototype.subscribe = function (listener) {
    if (typeof listener !== "function") throw new TypeError("listener precisa ser uma função");
    this._listeners.push(listener);
    var self = this;
    return function () {
      var i = self._listeners.indexOf(listener);
      if (i >= 0) self._listeners.splice(i, 1);
    };
  };

  SupportCallAgent.prototype._emit = function () {
    if (!this._listeners.length) return;
    var snapshot = this.snapshot();
    var listeners = this._listeners.slice();
    for (var i = 0; i < listeners.length; i++) {
      try { listeners[i](snapshot); } catch (_) { /* um observador não derruba a chamada */ }
    }
  };

  SupportCallAgent.prototype.snapshot = function () {
    var media = null;
    try { media = this.media && typeof this.media.snapshot === "function" ? this.media.snapshot() : null; } catch (_) { media = null; }
    var session = this._session;
    var peers = [];
    this._peers.forEach(function (peer) {
      peers.push({
        participantId: peer.participantId, role: peer.role, generation: peer.generation,
        connectionState: peer.pc.connectionState || "new",
        iceConnectionState: peer.pc.iceConnectionState || "new",
        hasRemoteAudio: peer.remoteKinds.has("audio"), hasRemoteVideo: peer.remoteKinds.has("video")
      });
    });
    peers.sort(function (a, b) { return participantKey(a.participantId).localeCompare(participantKey(b.participantId)); });
    return {
      phase: this._phase, call: this._call, capabilities: this._capabilities || null, joined: !!session,
      me: session ? {
        participantId: session.participantId, generation: session.generation, role: session.role,
        leaseExpiresAt: session.leaseExpiresAt, signalConnected: session.signalConnected
      } : null,
      peers: peers,
      microphoneMuted: !!(media && media.microphone && media.microphone.muted),
      cameraEnabled: !!(media && media.camera && media.camera.state === "live"),
      error: this._error ? { code: this._error.code, message: this._error.message } : null
    };
  };

  SupportCallAgent.prototype._setError = function (err) {
    this._error = normalizeError(err);
    this._emit();
  };

  SupportCallAgent.prototype._nextPollDelayMs = function () {
    if (this._pollMs <= 0) return 0;
    var base;
    if (!this._adaptivePoll) {
      base = this._pollMs;
    } else if (this._document && this._document.visibilityState === "hidden") {
      base = POLL_HIDDEN_MS;
    } else if (this._phase === "ringing") {
      base = POLL_RINGING_MS;
    } else if (this._phase === "active" || this._phase === "joining") {
      base = POLL_ACTIVE_MS;
    } else {
      base = POLL_IDLE_MS;
    }
    if (this._pollErrorCount > 0) {
      return Math.min(POLL_MAX_BACKOFF_MS, base * Math.pow(2, Math.min(this._pollErrorCount, 4)));
    }
    return base;
  };

  SupportCallAgent.prototype._clearPollTimer = function () {
    if (this._pollTimer) {
      try { this._clearTimeout(this._pollTimer); } catch (_) {}
      this._pollTimer = null;
    }
  };

  SupportCallAgent.prototype._scheduleNextPoll = function () {
    this._clearPollTimer();
    if (this._disposed || !this._pollStarted || this._pollMs <= 0) return;
    var delay = this._nextPollDelayMs();
    if (delay <= 0) return;
    var self = this;
    this._pollTimer = this._setTimeout(function () {
      self._pollTimer = null;
      self._pollOnce();
    }, delay);
    if (this._pollTimer && typeof this._pollTimer.unref === "function") this._pollTimer.unref();
  };

  SupportCallAgent.prototype._installVisibilityListener = function () {
    if (this._visibilityHandler || !this._document || typeof this._document.addEventListener !== "function") return;
    var self = this;
    this._visibilityHandler = function () {
      if (self._disposed) return;
      if (self._document && self._document.visibilityState !== "hidden") {
        self._clearPollTimer();
        self._pollOnce();
      } else {
        self._scheduleNextPoll();
      }
    };
    try { this._document.addEventListener("visibilitychange", this._visibilityHandler); } catch (_) { this._visibilityHandler = null; }
  };

  SupportCallAgent.prototype.start = async function () {
    if (this._disposed) throw makeError("disposed", "O controlador da chamada já foi encerrado.");
    this._installListeners();
    try {
      await this.refreshCurrent(true);
      this._pollErrorCount = 0;
    } catch (_) {
      this._pollErrorCount += 1;
      /* sem chamada/config no boot é normal */
    }
    if (!this._disposed && this._pollMs > 0) {
      this._pollStarted = true;
      this._installVisibilityListener();
      this._scheduleNextPoll();
    }
    return this.snapshot();
  };

  SupportCallAgent.prototype._pollOnce = function () {
    if (this._disposed || this._operation || this._pollInFlight) return;
    var self = this;
    this._pollInFlight = this.refreshCurrent(true).then(
      function () { self._pollErrorCount = 0; },
      function () { self._pollErrorCount += 1; }
    ).finally(function () {
      self._pollInFlight = null;
      if (!self._disposed) self._scheduleNextPoll();
    });
  };

  // suppressErrors=true é para o boot/poll silencioso. force=true é para o toque:
  // espera um poll já em voo terminar e faz OUTRO Current, para não devolver um
  // snapshot antigo (sem chamada) que tinha começado antes do toque chegar.
  SupportCallAgent.prototype.refreshCurrent = async function (suppressErrors, force) {
    if (this._disposed) return this.snapshot();
    if (this._operation) {
      if (!force) return this.snapshot();
      // Toque recebido no meio de accept/join/decline/end: esperar a operação
      // terminar e então fazer o Current pedido pelo toque (nunca devolver o
      // snapshot velho como se fosse a leitura nova).
      await this.whenIdle();
      if (this._disposed) return this.snapshot();
      return this.refreshCurrent(suppressErrors, true);
    }
    if (this._pollInFlight) {
      if (!force) return this._pollInFlight.then(this.snapshot.bind(this), this.snapshot.bind(this));
      try { await this._pollInFlight; } catch (_) {}
      if (this._disposed || this._operation) return this.snapshot();
    }
    var st;
    try {
      st = await this._bridge("SupportCallCurrent", []);
    } catch (err) {
      if (!suppressErrors) { this._error = normalizeError(err); this._emit(); }
      throw err;
    }
    if (this._disposed || this._operation) return this.snapshot();
    await this._applyBridgeState(st, true);
    return this.snapshot();
  };

  SupportCallAgent.prototype._onBridgeStateEvent = function (data) {
    if (this._disposed || this._operation || !data || typeof data !== "object") return;
    this._applyBridgeState(data, false).catch(this._setError.bind(this));
  };

  SupportCallAgent.prototype._callStatus = function () { return this._call && this._call.status ? String(this._call.status) : ""; };

  // Resolve after its operation ends; used by a forced refresh (toque). The
  // operation promise can reject; this waiter only cares that it finished.
  SupportCallAgent.prototype.whenIdle = function () {
    if (!this._operation) return Promise.resolve();
    var self = this;
    return new Promise(function (resolve) { self._operationWaiters.push(resolve); });
  };

  SupportCallAgent.prototype._finishOperation = function () {
    this._operation = null;
    var waiters = this._operationWaiters.splice(0);
    for (var i = 0; i < waiters.length; i++) {
      try { waiters[i](); } catch (_) {}
    }
  };

  SupportCallAgent.prototype._applyBridgeState = async function (state, fromCurrent) {
    if (this._disposed || !state || typeof state !== "object") return;
    // Capabilities vêm em TODO SupportCallStateDto/Current, inclusive quando não
    // há chamada. Atualizar antes do ramo sem-chamada (que retorna cedo) e emitir
    // quando mudarem; senão o botão Ligar do compositor nunca sairia do disabled.
    if (Object.prototype.hasOwnProperty.call(state, "capabilities")) {
      var nextCapabilities = state.capabilities && typeof state.capabilities === "object" ? state.capabilities : null;
      var capabilitiesChanged = false;
      try { capabilitiesChanged = JSON.stringify(nextCapabilities) !== JSON.stringify(this._capabilities); } catch (_) { capabilitiesChanged = true; }
      this._capabilities = nextCapabilities;
      if (capabilitiesChanged) this._emit();
    }
    var prevPhase = this._phase;
    var call = state.call && typeof state.call === "object" ? state.call : null;
    if (!state.hasCall || !call) {
      if (this._session) {
        var previousError = state.lastErrorCode ? { code: state.lastErrorCode, message: state.lastErrorMessage || "A chamada foi encerrada." } : null;
        this._phase = "idle"; this._call = null;
        if (previousError) this._error = previousError;
        await this._teardownSession("bridge_no_call", true);
        if (this._disposed) return;
      } else if (this._phase === "ringing" || this._phase === "available") {
        this._phase = "idle"; this._call = null; this._emit();
      } else if (this._error) {
        this._error = null; this._emit();
      }
      if (this._phase !== prevPhase) this._scheduleNextPoll();
      return;
    }
    var prev = this._call;
    var prevVersion = prev && typeof prev.version === "number" ? prev.version : 0;
    var nextVersion = typeof state.callVersion === "number" && state.callVersion > 0
      ? state.callVersion
      : (call && typeof call.version === "number" ? call.version : 0);
    var versionChanged = !fromCurrent && prevVersion > 0 && nextVersion > prevVersion;
    if (!prev || call.version >= prev.version) this._call = call;
    call = this._call || call;

    if (this._session) {
      if (state.joined === false || !call || call.status !== "Active") {
        var terminal = state.lastErrorCode ? { code: state.lastErrorCode, message: state.lastErrorMessage || "A chamada foi encerrada." } : null;
        this._phase = "idle"; this._call = null;
        if (terminal) this._error = terminal;
        await this._teardownSession("bridge_terminal", true);
        if (this._disposed) return;
        if (this._phase !== prevPhase) this._scheduleNextPoll();
        return;
      }
      if (this._session.callId !== call.id) {
        this._phase = "available"; this._call = call;
        await this._teardownSession("call_changed", true);
        if (this._disposed) return;
        if (this._phase !== prevPhase) this._scheduleNextPoll();
        return;
      }
      // A renovação de credencial incrementa a geração. NÃO recriar a malha:
      // só atualizar lease/geração e continuar usando os mesmos peers.
      if (typeof state.generation === "number" && state.generation >= this._session.generation) {
        this._session.generation = state.generation;
      }
      if (state.leaseExpiresAt) this._session.leaseExpiresAt = state.leaseExpiresAt;
      if (state.role) this._session.role = state.role;
      this._session.signalConnected = state.signalConnected !== false;
      this._phase = "active";
      this._emit();
      if (this._phase !== prevPhase) this._scheduleNextPoll();
      this._scheduleSyncRoster();
      if (versionChanged && this._pollMs > 0) this._pollOnce();
      return;
    }

    if (call.status === "Ringing") {
      this._phase = "ringing"; this._error = null; this._emit();
      if (this._phase !== prevPhase) this._scheduleNextPoll();
      return;
    }
    if (call.status === "Active") {
      this._phase = "available"; this._emit();
      if (this._phase !== prevPhase) this._scheduleNextPoll();
      return;
    }
    this._phase = "idle"; this._call = null; this._emit();
    if (this._phase !== prevPhase) this._scheduleNextPoll();
  };

  SupportCallAgent.prototype._scheduleSyncRoster = function () {
    var self = this;
    this._rosterQueue = this._rosterQueue.then(function () { return self._syncRosterNow(); });
    this._rosterQueue = this._rosterQueue.catch(function (err) { if (!self._disposed && self._session) self._setError(err); });
    return this._rosterQueue;
  };

  SupportCallAgent.prototype._refreshForIncoming = async function () {
    try {
      var st = await this._bridge("SupportCallCurrent", []);
      if (!this._operation && !this._disposed) await this._applyBridgeState(st, true);
    } catch (_) { /* roster pode continuar o último conhecido */ }
  };

  SupportCallAgent.prototype.acceptCall = async function () {
    if (this._disposed) throw makeError("disposed", "O controlador da chamada já foi encerrado.");
    if (this._operation) throw makeError("busy", "Já existe uma operação de chamada em andamento.");
    this._installListeners();
    var call = this._call;
    if (!call || call.status !== "Ringing") throw makeError("no_ringing_call", "Não há chamada aguardando aceite.");
    this._operation = "accept"; this._error = null; this._pendingSignals = []; this._phase = "joining"; this._emit();
    try {
      // getUsuarioMedia PRIMEIRO: é o gesto explícito do botão Aceitar que
      // autoriza o microfone. A câmera não é pedida aqui.
      await this.media.start({ audio: true });
      var accepted = await this._bridge("SupportCallAccept", [call.id]);
      if (accepted && accepted.id) this._call = accepted;
      var join = await this._bridge("SupportCallJoin", [call.id]);
      await this._activateJoin(join);
      this._phase = "active"; this._error = null;
      this._finishOperation();
      this._scheduleNextPoll();
      this._emit();
      return this.snapshot();
    } catch (err) {
      this._error = normalizeError(err);
      this._pendingSignals = [];
      if (this._session) await this._teardownSession("accept_failed", true);
      else { try { await (typeof this.media.release === "function" ? this.media.release() : this.media.stop()); } catch (_) { /* melhor esforço */ } }
      if (this._call && this._call.status === "Active") this._phase = "available";
      else if (this._call && this._call.status === "Ringing") this._phase = "ringing";
      else { this._phase = "idle"; this._call = null; }
      this._finishOperation();
      this._scheduleNextPoll();
      this._emit();
      throw err;
    }
  };

  SupportCallAgent.prototype.joinActiveCall = async function () {
    if (this._disposed) throw makeError("disposed", "O controlador da chamada já foi encerrado.");
    if (this._operation) throw makeError("busy", "Já existe uma operação de chamada em andamento.");
    this._installListeners();
    if (!this._call || this._call.status !== "Active" || this._session) throw makeError("no_active_call", "Não há chamada ativa para entrar.");
    this._operation = "join"; this._error = null; this._pendingSignals = []; this._phase = "joining"; this._emit();
    try {
      await this.media.start({ audio: true });
      var join = await this._bridge("SupportCallJoin", [this._call.id]);
      await this._activateJoin(join);
      this._phase = "active"; this._finishOperation(); this._scheduleNextPoll(); this._emit(); return this.snapshot();
    } catch (err) {
      this._error = normalizeError(err);
      this._pendingSignals = [];
      if (this._session) await this._teardownSession("join_failed", true);
      else { try { await (typeof this.media.release === "function" ? this.media.release() : this.media.stop()); } catch (_) {} }
      this._phase = "available"; this._finishOperation(); this._scheduleNextPoll(); this._emit(); throw err;
    }
  };

  // Fluxo Agent inicia: o gesto do botão autoriza o microfone antes de POST
  // /start. O backend devolve a chamada Active (Host Owner fica Invited; o
  // Agent já é EndUser Active); em seguida fazermos Join como no aceite.
  SupportCallAgent.prototype.startCall = async function () {
    if (this._disposed) throw makeError("disposed", "O controlador da chamada já foi encerrado.");
    if (this._operation) throw makeError("busy", "Já existe uma operação de chamada em andamento.");
    this._installListeners();
    if (this._call || this._session) throw makeError("call_in_progress", "Já existe uma chamada em andamento nesta conversa.");
    if (!this._capabilities || this._capabilities.callAvailable !== true) {
      var reason = this._capabilities && this._capabilities.callUnavailableReason;
      var message = reason === "webrtc_disabled"
        ? "O WebRTC está desligado neste escopo. O chat de texto continua funcionando."
        : reason === "calls_disabled"
          ? "As chamadas estão desativadas neste escopo. O chat de texto continua funcionando."
          : reason === "emergency_disabled"
            ? "As chamadas foram suspensas temporariamente."
            : "As chamadas não estão disponíveis neste momento.";
      throw makeError("call_unavailable", message);
    }
    this._operation = "start"; this._error = null; this._pendingSignals = []; this._phase = "joining"; this._emit();
    try {
      await this.media.start({ audio: true });
      var started = await this._bridge("SupportCallStart", []);
      if (!started || !started.id) throw makeError("invalid_start", "O servidor não devolveu a chamada iniciada.");
      this._call = started;
      this._emit();
      var join = await this._bridge("SupportCallJoin", [started.id]);
      await this._activateJoin(join);
      this._phase = "active"; this._error = null;
      this._finishOperation();
      this._scheduleNextPoll();
      this._emit();
      return this.snapshot();
    } catch (err) {
      this._error = normalizeError(err);
      this._pendingSignals = [];
      if (this._session) await this._teardownSession("start_failed", true);
      else { try { await (typeof this.media.release === "function" ? this.media.release() : this.media.stop()); } catch (_) {} }
      if (this._call && this._call.status === "Active") this._phase = "available";
      else if (this._call && this._call.status === "Ringing") this._phase = "ringing";
      else { this._phase = "idle"; this._call = null; }
      this._finishOperation();
      this._scheduleNextPoll();
      this._emit();
      throw err;
    }
  };

  SupportCallAgent.prototype.declineCall = async function () {
    if (this._disposed) throw makeError("disposed", "O controlador da chamada já foi encerrado.");
    if (this._operation) throw makeError("busy", "Já existe uma operação de chamada em andamento.");
    this._installListeners();
    var call = this._call;
    if (!call || call.status !== "Ringing") throw makeError("no_ringing_call", "Não há chamada aguardando aceite.");
    this._operation = "decline"; this._error = null; this._emit();
    try {
      await this._bridge("SupportCallDecline", [call.id]);
      this._call = null; this._phase = "idle"; this._finishOperation(); this._scheduleNextPoll(); this._emit();
      return this.snapshot();
    } catch (err) {
      this._error = normalizeError(err); this._finishOperation(); this._scheduleNextPoll(); this._emit(); throw err;
    }
  };

  SupportCallAgent.prototype._finishCall = async function (method) {
    if (this._disposed) throw makeError("disposed", "O controlador da chamada já foi encerrado.");
    if (this._operation) throw makeError("busy", "Já existe uma operação de chamada em andamento.");
    var callId = this._session ? this._session.callId : (this._call ? this._call.id : "");
    if (!callId) return this.snapshot();
    this._operation = "finish"; this._error = null;
    var failure = null;
    try { await this._bridge(method, [callId]); } catch (err) { failure = err; }
    await this._teardownSession("user_finish", true);
    this._call = null; this._phase = "idle";
    if (failure) this._error = normalizeError(failure);
    this._finishOperation(); this._scheduleNextPoll(); this._emit();
    if (failure) throw failure;
    return this.snapshot();
  };

  SupportCallAgent.prototype.endCall = function () { return this._finishCall("SupportCallEnd"); };
  SupportCallAgent.prototype.leaveCall = function () { return this._finishCall("SupportCallLeave"); };

  SupportCallAgent.prototype.toggleMicrophoneMute = function () {
    var snap = this.media.snapshot();
    var muted = !!(snap && snap.microphone && snap.microphone.muted);
    this.media.setMicrophoneMuted(!muted);
    this._emit();
    return this.snapshot();
  };

  SupportCallAgent.prototype.setMicrophoneMuted = function (muted) {
    this.media.setMicrophoneMuted(!!muted); this._emit(); return this.snapshot();
  };

  SupportCallAgent.prototype.setCameraEnabled = async function (enabled) {
    try { await this.media.setCameraEnabled(!!enabled); this._error = null; this._emit(); return this.snapshot(); }
    catch (err) { this._error = normalizeError(err); this._emit(); throw err; }
  };

  SupportCallAgent.prototype.toggleCamera = function () {
    var snap = this.media.snapshot();
    var on = !!(snap && snap.camera && (snap.camera.state === "live" || snap.camera.state === "requesting"));
    return this.setCameraEnabled(!on);
  };

  SupportCallAgent.prototype._publishWire = async function (message) {
    var session = this._session;
    if (!session) return false;
    try {
      await this._bridge("SupportCallPublishSignal", [session.callId, session.generation, serializeWire(message)]);
      return true;
    } catch (err) {
      if (!this._disposed && this._session === session) this._error = normalizeError(err);
      return false;
    }
  };

  SupportCallAgent.prototype._activateJoin = async function (join) {
    if (!join || !join.callId || !join.participantId || !join.signal || !join.signal.inboundSubject || !join.signal.outboundSubject) {
      throw makeError("invalid_join", "O join da chamada não devolveu os dados de sinalização esperados.");
    }
    this._teardownPeersOnly();
    this._session = {
      callId: join.callId, participantId: join.participantId, role: join.role,
      generation: join.generation, leaseExpiresAt: join.leaseExpiresAt || "",
      signalConnected: true, inboundPattern: join.signal.inboundSubject,
      outboundSubject: join.signal.outboundSubject,
      iceServers: Array.isArray(join.iceServers) ? join.iceServers : []
    };
    if (join.call) this._call = join.call;
    this._peerReadyAt.clear();
    var pending = this._pendingSignals; this._pendingSignals = [];
    for (var i = 0; i < pending.length; i++) {
      if (pending[i] && pending[i].callId === join.callId) this._onSignalEvent(pending[i]);
    }
    await this._scheduleSyncRoster();
    await this._publishWire({ v: WIRE_VERSION, type: "ready", to: "*" });
    this._emit();
  };

  SupportCallAgent.prototype._onSignalEvent = function (event) {
    if (this._disposed || !event || typeof event !== "object") return;
    if (!this._session) {
      if (this._operation === "accept" || this._operation === "join" || this._operation === "start") this._pendingSignals.push(event);
      return;
    }
    if (event.callId && event.callId !== this._session.callId) return;
    // A ponte marca cada evento com a geração LOCAL que o recebeu. Depois de
    // uma renovação, eventos atrasados da conexão antiga não podem voltar a
    // mexer na malha. Um evento da geração nova pode chegar antes do state
    // correspondente: nesse caso adiantamos a geração local para responder
    // pelo transporte atual.
    if (typeof event.generation === "number") {
      if (event.generation < this._session.generation) return;
      if (event.generation > this._session.generation) this._session.generation = event.generation;
    }
    var self = this;
    this._incomingQueue = this._incomingQueue.then(function () { return self._processSignalEvent(event); }, function () { return self._processSignalEvent(event); });
    this._incomingQueue = this._incomingQueue.catch(function (err) { if (!self._disposed && self._session) self._setError(err); });
  };

  SupportCallAgent.prototype._findParticipant = function (senderKey) {
    var call = this._call; if (!call || !Array.isArray(call.participants)) return null;
    for (var i = 0; i < call.participants.length; i++) {
      var p = call.participants[i];
      if (p && participantKey(p.id) === senderKey && p.status === "Active") return p;
    }
    return null;
  };

  SupportCallAgent.prototype._processSignalEvent = async function (event) {
    var session = this._session; if (!session) return;
    var senderKey = senderKeyFromSubject(session.inboundPattern, event.subject);
    if (!senderKey) return;
    if (senderKey === participantKey(session.participantId)) return;
    var wire = parseWire(event.payloadJson);
    if (!wire) return;
    if (wire.to !== "*" && participantKey(wire.to) !== participantKey(session.participantId)) return;
    var sender = this._findParticipant(senderKey);
    if (!sender && (wire.type === "ready" || (wire.type === "signal" && wire.signal.kind === "offer"))) {
      await this._refreshForIncoming();
      if (this._session !== session) return;
      sender = this._findParticipant(senderKey);
    }
    if (!sender) return;
    if (wire.type === "ready") { await this._handlePeerReady(sender, wire.to === "*"); return; }
    var peer = this._peers.get(senderKey);
    if (!peer) {
      if (wire.signal.kind !== "offer") return;
      peer = await this._ensurePeer(sender, false);
      if (!peer || this._disposed) return;
    }
    await this._enqueuePeer(peer, function () { return this._handlePeerSignal(peer, wire.signal); }.bind(this));
  };

  SupportCallAgent.prototype._handlePeerReady = async function (participant, broadcast) {
    if (this._disposed || !this._session) return;
    var key = participantKey(participant.id);
    var now = this._now();
    var hadReady = this._peerReadyAt.has(key);
    var previous = this._peerReadyAt.get(key);
    var duplicate = hadReady && previous !== undefined && now - previous < this._readyDuplicateMs;
    this._peerReadyAt.set(key, now);
    if (broadcast) await this._publishWire({ v: WIRE_VERSION, type: "ready", to: participant.id });
    if (this._disposed || !this._session) return;
    if (!duplicate && hadReady && this._peers.has(key)) this._disposePeer(key);
    await this._scheduleSyncRoster();
  };

  SupportCallAgent.prototype._shouldOfferTo = function (participantId) {
    if (!this._session) return false;
    return participantKey(this._session.participantId) < participantKey(participantId);
  };

  SupportCallAgent.prototype._syncRosterNow = async function () {
    var session = this._session; var call = this._call;
    if (!session || !call || call.status !== "Active" || this._disposed) return;
    var selfKey = participantKey(session.participantId);
    var active = [];
    var activeKeys = new Set();
    for (var i = 0; i < (call.participants || []).length; i++) {
      var p = call.participants[i];
      if (!p || p.status !== "Active" || participantKey(p.id) === selfKey) continue;
      active.push(p); activeKeys.add(participantKey(p.id));
    }
    for (var key of Array.from(this._peers.keys())) {
      if (!activeKeys.has(key)) { this._disposePeer(key); this._peerReadyAt.delete(key); }
    }
    for (var j = 0; j < active.length; j++) {
      var participant = active[j]; var pkey = participantKey(participant.id);
      if (this._peers.has(pkey) || this._peerSetup.has(pkey)) continue;
      if (this._shouldOfferTo(participant.id)) {
        if (!this._peerReadyAt.has(pkey)) continue;
        await this._ensurePeer(participant, true);
      } else {
        await this._ensurePeer(participant, false);
      }
      if (this._disposed || this._session !== session) return;
    }
    this._emit();
  };

  SupportCallAgent.prototype._peerConnection = function () {
    var config = {
      iceServers: (this._session && this._session.iceServers) ? this._session.iceServers.map(function (s) {
        var r = { urls: s.urls };
        if (s.username) r.username = s.username; if (s.credential) r.credential = s.credential; return r;
      }) : [],
      bundlePolicy: "max-bundle",
      rtcpMuxPolicy: "require"
    };
    if (this._peerConnectionFactory) return this._peerConnectionFactory(config);
    if (typeof globalObject.RTCPeerConnection !== "function") throw makeError("webrtc_unavailable", "RTCPeerConnection não está disponível nesta janela.");
    return new globalObject.RTCPeerConnection(config);
  };

  SupportCallAgent.prototype._applySenderLimits = async function (sender, kind) {
    if (!sender || typeof sender.getParameters !== "function" || typeof sender.setParameters !== "function") return;
    try {
      var params = sender.getParameters() || {};
      if (!Array.isArray(params.encodings) || !params.encodings.length) params.encodings = [{}];
      if (kind === "audio") {
        params.encodings[0].maxBitrate = AUDIO_MAX_BITRATE;
      } else if (kind === "video") {
        var peerCount = this._peers ? this._peers.size : 1;
        params.encodings[0].maxBitrate = peerCount > 1 ? VIDEO_MAX_BITRATE_MULTI : VIDEO_MAX_BITRATE_1V1;
        params.encodings[0].maxFramerate = VIDEO_MAX_FRAMERATE;
        params.degradationPreference = "maintain-framerate";
      }
      await sender.setParameters(params);
    } catch (_) { /* best-effort para mocks e WebViews sem setParameters completo */ }
  };

  SupportCallAgent.prototype._reapplyVideoSenderLimits = function () {
    var self = this;
    this._peers.forEach(function (p) {
      if (!p.disposed && p.videoTransceiver && p.videoTransceiver.sender && p.sendersAttached.video) {
        self._applySenderLimits(p.videoTransceiver.sender, "video").catch(function () {});
      }
    });
  };

  SupportCallAgent.prototype._ensurePeer = function (participant, offerer) {
    var key = participantKey(participant.id);
    var existing = this._peers.get(key); if (existing) return Promise.resolve(existing);
    var settingUp = this._peerSetup.get(key); if (settingUp) return settingUp;
    var self = this;
    var task = (async function () {
      if (self._peers.size >= MAX_REMOTE_PEERS) throw makeError("peer_limit", "A chamada aceita no máximo quatro participantes.");
      var pc = self._peerConnection();
      var peer = {
        participantId: participant.id, role: offerer ? "offerer" : "answerer", pc: pc,
        audioTransceiver: null, videoTransceiver: null, generation: 0, remoteAppliedGeneration: 0,
        pendingAnswerGeneration: null, pendingIceRestart: false, disposed: false,
        remoteStream: null, remoteTracks: new Set(), remoteKinds: new Set(),
        candidateBuffers: new Map(), bufferedCandidateCount: 0, queue: Promise.resolve(),
        sendersAttached: { audio: false, video: false },
        iceDisconnectTimer: null, lastIceRestartAt: 0
      };
      self._peers.set(key, peer);
      self._bindPeerEvents(peer);
      try {
        if (offerer) {
          peer.audioTransceiver = pc.addTransceiver("audio", { direction: "sendrecv" });
          peer.videoTransceiver = pc.addTransceiver("video", { direction: "sendrecv" });
          await self._attachPeerSenders(peer);
          await self._negotiate(peer, false);
        }
      } catch (err) {
        self._disposePeer(key);
        throw err;
      }
      self._reapplyVideoSenderLimits();
      self._emit();
      return peer;
    })();
    this._peerSetup.set(key, task);
    task.then(
      function () { if (self._peerSetup.get(key) === task) self._peerSetup.delete(key); },
      function () { if (self._peerSetup.get(key) === task) self._peerSetup.delete(key); }
    );
    return task;
  };

  SupportCallAgent.prototype._clearPeerIceTimer = function (peer) {
    if (peer && peer.iceDisconnectTimer) {
      try { this._clearTimeout(peer.iceDisconnectTimer); } catch (_) {}
      peer.iceDisconnectTimer = null;
    }
  };

  SupportCallAgent.prototype._triggerPeerIceRestart = function (peer) {
    if (!peer || peer.disposed || this._disposed || !this._session) return;
    var now = this._now();
    if (peer.lastIceRestartAt && (now - peer.lastIceRestartAt) < this._iceRestartCooldownMs) return;
    peer.lastIceRestartAt = now;
    if (peer.role === "offerer") {
      var self = this;
      this._enqueuePeer(peer, function () { return self._negotiate(peer, true); }).catch(function () {});
    } else if (peer.generation > 0) {
      this._sendSignal(peer, { kind: "restart-request", generation: peer.generation });
    }
  };

  SupportCallAgent.prototype._bindPeerEvents = function (peer) {
    var self = this; var pc = peer.pc;
    pc.onicecandidate = function (event) {
      if (peer.disposed || self._disposed || !event || !event.candidate) return;
      var candidate = copyCandidate(event.candidate);
      if (!candidate || peer.generation < 1) return;
      self._sendSignal(peer, { kind: "candidate", generation: peer.generation, candidate: candidate });
    };
    pc.onconnectionstatechange = function () { if (!peer.disposed && !self._disposed) self._emit(); };
    pc.oniceconnectionstatechange = function () {
      if (peer.disposed || self._disposed) return;
      var iceState = pc.iceConnectionState;
      if (iceState === "connected" || iceState === "completed" || iceState === "closed") {
        self._clearPeerIceTimer(peer);
      } else if (iceState === "disconnected" && self._session) {
        if (!peer.iceDisconnectTimer) {
          peer.iceDisconnectTimer = self._setTimeout(function () {
            peer.iceDisconnectTimer = null;
            if (peer.disposed || self._disposed || !self._session) return;
            if (pc.iceConnectionState === "disconnected" || pc.iceConnectionState === "failed") {
              self._triggerPeerIceRestart(peer);
            }
          }, self._iceDisconnectedRestartMs);
          if (peer.iceDisconnectTimer && typeof peer.iceDisconnectTimer.unref === "function") peer.iceDisconnectTimer.unref();
        }
      } else if (iceState === "failed" && self._session) {
        self._clearPeerIceTimer(peer);
        self._triggerPeerIceRestart(peer);
      }
      self._emit();
    };
    pc.ontrack = function (event) { self._acceptRemoteTrack(peer, event); };
  };

  SupportCallAgent.prototype._acceptRemoteTrack = function (peer, event) {
    if (peer.disposed || this._disposed || !event || !event.track) return;
    var track = event.track;
    var stream = peer.remoteStream;
    if (!stream) {
      stream = (event.streams && event.streams[0]) || (this._MediaStream ? new this._MediaStream() : null);
      if (!stream) return;
      peer.remoteStream = stream;
    }
    try {
      if (!stream.getTracks().some(function (item) { return item.id === track.id; })) stream.addTrack(track);
    } catch (_) { return; }
    peer.remoteTracks.add(track);
    if (track.kind === "audio" || track.kind === "video") peer.remoteKinds.add(track.kind);
    if (this._onRemoteStream) { try { this._onRemoteStream(peer.participantId, stream); } catch (_) {} }
    this._emit();
  };

  SupportCallAgent.prototype._attachPeerSenders = async function (peer) {
    if (peer.audioTransceiver && !peer.sendersAttached.audio) {
      await this.media.attachSender("audio", peer.audioTransceiver.sender);
      peer.sendersAttached.audio = true;
      await this._applySenderLimits(peer.audioTransceiver.sender, "audio");
    }
    if (peer.videoTransceiver && !peer.sendersAttached.video) {
      await this.media.attachSender("video", peer.videoTransceiver.sender);
      peer.sendersAttached.video = true;
      await this._applySenderLimits(peer.videoTransceiver.sender, "video");
    }
  };

  SupportCallAgent.prototype._sendSignal = function (peer, signal) {
    if (peer.disposed || !this._session) return;
    var self = this;
    this._publishWire({ v: WIRE_VERSION, type: "signal", to: peer.participantId, signal: signal }).catch(function () {});
  };

  SupportCallAgent.prototype._enqueuePeer = function (peer, operation) {
    var run = peer.queue.then(operation, operation);
    peer.queue = run.then(function () {}, function () {});
    return run;
  };

  SupportCallAgent.prototype._negotiate = async function (peer, iceRestart) {
    if (peer.disposed || !this._session) return;
    var pc = peer.pc;
    if (pc.signalingState !== "stable" || peer.pendingAnswerGeneration !== null) { peer.pendingIceRestart = true; return; }
    var generation = peer.generation + 1;
    peer.generation = generation;
    this._discardBufferedBelow(peer, generation);
    try {
      var offer = await pc.createOffer(iceRestart ? { iceRestart: true } : undefined);
      if (peer.disposed || !this._session) return;
      peer.pendingAnswerGeneration = generation;
      await pc.setLocalDescription(offer);
      if (peer.disposed || !this._session) return;
      var sdp = (pc.localDescription && pc.localDescription.sdp) || offer.sdp;
      this._sendSignal(peer, { kind: "offer", generation: generation, sdp: sdp, iceRestart: !!iceRestart });
      peer.pendingIceRestart = false;
      this._emit();
    } catch (err) {
      if (peer.pendingAnswerGeneration === generation) peer.pendingAnswerGeneration = null;
      throw err;
    }
  };

  SupportCallAgent.prototype._adoptAnswererTransceivers = function (peer) {
    var transceivers = peer.pc.getTransceivers();
    var audio = null, video = null;
    for (var i = 0; i < transceivers.length; i++) {
      var t = transceivers[i];
      if (t.stopped === true) continue;
      var kind = t.receiver && t.receiver.track && t.receiver.track.kind;
      if (kind === "audio" && !audio) audio = t;
      if (kind === "video" && !video) video = t;
    }
    if (!audio || !video) throw makeError("missing_transceiver", "A oferta remota não criou áudio e vídeo.");
    if (audio.direction !== "sendrecv") audio.direction = "sendrecv";
    if (video.direction !== "sendrecv") video.direction = "sendrecv";
    peer.audioTransceiver = audio; peer.videoTransceiver = video;
  };

  SupportCallAgent.prototype._handlePeerSignal = async function (peer, signal) {
    if (peer.disposed || this._disposed) return false;
    try {
      if (signal.kind === "offer") return await this._handleOffer(peer, signal);
      if (signal.kind === "answer") return await this._handleAnswer(peer, signal);
      if (signal.kind === "candidate") return await this._handleCandidate(peer, signal);
      if (signal.kind === "restart-request") return await this._handleRestartRequest(peer, signal);
      return false;
    } catch (err) {
      if (peer.disposed || this._disposed) return false;
      throw err;
    }
  };

  SupportCallAgent.prototype._handleOffer = async function (peer, signal) {
    if (peer.role !== "answerer" || signal.generation <= peer.generation) return false;
    var pc = peer.pc;
    await pc.setRemoteDescription({ type: "offer", sdp: signal.sdp });
    if (peer.disposed || this._disposed) return false;
    peer.generation = signal.generation; peer.remoteAppliedGeneration = signal.generation;
    this._discardBufferedBelow(peer, signal.generation);
    this._adoptAnswererTransceivers(peer);
    await this._attachPeerSenders(peer);
    if (peer.disposed || this._disposed) return false;
    var answer = await pc.createAnswer();
    if (peer.disposed || this._disposed) return false;
    await pc.setLocalDescription(answer);
    if (peer.disposed || this._disposed) return false;
    var sdp = (pc.localDescription && pc.localDescription.sdp) || answer.sdp;
    this._sendSignal(peer, { kind: "answer", generation: signal.generation, sdp: sdp });
    await this._flushBuffered(peer, signal.generation);
    this._emit();
    return true;
  };

  SupportCallAgent.prototype._handleAnswer = async function (peer, signal) {
    if (peer.role !== "offerer" || peer.pendingAnswerGeneration !== signal.generation || signal.generation !== peer.generation) return false;
    var pc = peer.pc;
    await pc.setRemoteDescription({ type: "answer", sdp: signal.sdp });
    if (peer.disposed || this._disposed) return false;
    peer.pendingAnswerGeneration = null; peer.remoteAppliedGeneration = peer.generation;
    this._discardBufferedBelow(peer, peer.generation);
    await this._flushBuffered(peer, peer.generation);
    this._emit();
    if (peer.pendingIceRestart && !peer.disposed) await this._negotiate(peer, true);
    return true;
  };

  SupportCallAgent.prototype._handleCandidate = async function (peer, signal) {
    if (signal.generation < peer.generation) return false;
    if (signal.generation === peer.generation && peer.remoteAppliedGeneration === signal.generation) {
      try { await peer.pc.addIceCandidate(signal.candidate); return true; } catch (_) { return false; }
    }
    if (peer.bufferedCandidateCount >= MAX_BUFFERED_REMOTE_CANDIDATES) return false;
    var buffer = peer.candidateBuffers.get(signal.generation) || [];
    buffer.push(signal.candidate); peer.candidateBuffers.set(signal.generation, buffer);
    peer.bufferedCandidateCount += 1; return true;
  };

  SupportCallAgent.prototype._handleRestartRequest = async function (peer, signal) {
    if (peer.role !== "offerer" || signal.generation !== peer.generation) return false;
    if (peer.pc.signalingState === "stable" && peer.pendingAnswerGeneration === null) await this._negotiate(peer, true);
    else peer.pendingIceRestart = true;
    return true;
  };

  SupportCallAgent.prototype._discardBufferedBelow = function (peer, generation) {
    var self = this;
    Array.from(peer.candidateBuffers.keys()).forEach(function (g) {
      if (g >= generation) return;
      var list = peer.candidateBuffers.get(g); peer.candidateBuffers.delete(g); peer.bufferedCandidateCount -= list.length;
    });
  };

  SupportCallAgent.prototype._flushBuffered = async function (peer, generation) {
    var list = peer.candidateBuffers.get(generation);
    if (!list || !list.length) { peer.candidateBuffers.delete(generation); return; }
    peer.candidateBuffers.delete(generation); peer.bufferedCandidateCount -= list.length;
    for (var i = 0; i < list.length; i++) {
      if (peer.disposed || this._disposed) return;
      try { await peer.pc.addIceCandidate(list[i]); } catch (_) {}
    }
  };

  SupportCallAgent.prototype._detachPeerSenders = function (peer) {
    try { if (peer.audioTransceiver) this.media.detachSender("audio", peer.audioTransceiver.sender); } catch (_) {}
    try { if (peer.videoTransceiver) this.media.detachSender("video", peer.videoTransceiver.sender); } catch (_) {}
  };

  SupportCallAgent.prototype._disposePeer = function (key) {
    var peer = this._peers.get(key); if (!peer) return;
    peer.disposed = true;
    this._clearPeerIceTimer(peer);
    var pc = peer.pc;
    pc.onicecandidate = null; pc.onconnectionstatechange = null; pc.oniceconnectionstatechange = null; pc.ontrack = null;
    this._detachPeerSenders(peer);
    try { pc.close(); } catch (_) {}
    var tracks = Array.from(peer.remoteTracks);
    for (var i = 0; i < tracks.length; i++) { try { tracks[i].stop(); } catch (_) {} }
    peer.remoteTracks.clear(); peer.remoteKinds.clear(); peer.candidateBuffers.clear();
    this._peers.delete(key);
    if (peer.remoteStream && this._onRemoteStream) { try { this._onRemoteStream(peer.participantId, null); } catch (_) {} }
    peer.remoteStream = null;
    this._reapplyVideoSenderLimits();
    this._emit();
  };

  SupportCallAgent.prototype._teardownPeersOnly = function () {
    Array.from(this._peers.keys()).forEach(this._disposePeer.bind(this));
    this._peerSetup.clear(); this._peerReadyAt.clear();
  };

  SupportCallAgent.prototype._teardownSession = async function (reason, stopMedia) {
    this._session = null;
    this._teardownPeersOnly();
    this._pendingSignals = [];
    if (stopMedia) {
      try {
        if (reason === "dispose" || typeof this.media.release !== "function") await this.media.stop();
        else await this.media.release();
      } catch (_) {}
    }
    this._emit();
  };

  SupportCallAgent.prototype.dispose = async function () {
    if (this._disposed) return;
    this._disposed = true;
    this._pollStarted = false;
    this._clearPollTimer();
    if (this._visibilityHandler && this._document && typeof this._document.removeEventListener === "function") {
      try { this._document.removeEventListener("visibilitychange", this._visibilityHandler); } catch (_) {}
      this._visibilityHandler = null;
    }
    for (var i = 0; i < this._offs.length; i++) { if (typeof this._offs[i] === "function") { try { this._offs[i](); } catch (_) {} } }
    this._offs = []; this._listenersInstalled = false;
    if (this._mediaOff) { try { this._mediaOff(); } catch (_) {} this._mediaOff = null; }
    await this._teardownSession("dispose", true);
    this._listeners = [];
  };

  return {
    WIRE_VERSION: WIRE_VERSION,
    READY_DUPLICATE_MS: READY_DUPLICATE_MS,
    SupportCallAgent: SupportCallAgent,
    create: function (options) { return new SupportCallAgent(options); },
    parseWire: parseWire,
    parseSignal: parseSignal,
    serializeWire: serializeWire,
    participantKey: participantKey,
    senderKeyFromSubject: senderKeyFromSubject,
    normalizeError: normalizeError
  };
});
