"use strict";

// ─────────────────────────────────────────────────────────────────────────────
// Base de mídia das chamadas de suporte no companion.
//
// Esta camada NÃO conhece backend, NATS, chamada ou RTCPeerConnection. Ela
// resolve somente a parte local:
//   - getUserMedia sob demanda (microfone primeiro; câmera começa desligada);
//   - estados observáveis para a UI (ocioso, solicitando, pronto, erro, fechado);
//   - mute sem soltar o microfone e câmera ligada/desligada soltando a track;
//   - troca de dispositivo por replaceTrack, preservando a track anterior em falha;
//   - encerramento idempotente, inclusive se getUserMedia resolver depois do stop.
//
// O controlador da chamada fará a ponte com o transporte: depois de criar cada
// RTCPeerConnection, chama attachSender("audio", sender) e
// attachSender("video", sender). A partir daí, toda troca de track também é
// aplicada aos senders. O módulo não cria negociação nem escolhe topologia.
//
// Uso na UI:
//   var media = window.DiscoverySupportCallMedia.create();
//   media.subscribe(function (snapshot) { render(media.snapshot()); });
//   media.start({ audio: true });                 // nunca pede câmera
//   media.setCameraEnabled(true);                 // só depois de ação explícita
//   media.setMicrophoneMuted(true);
//   await media.switchCamera(deviceId);           // replaceTrack em todos os senders
//   await media.stop();                           // encerra tracks e limpa senders
// ─────────────────────────────────────────────────────────────────────────────

(function (root, factory) {
  var api = factory(root || {});
  if (typeof module === "object" && module.exports) module.exports = api;
  if (root) root.DiscoverySupportCallMedia = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function (globalObject) {
  "use strict";

  var VERSION = 1;

  var ERROR_CODES = Object.freeze({
    UNSUPPORTED: "unsupported",
    CLOSED: "closed",
    INVALID_KIND: "invalid_kind",
    PERMISSION_DENIED: "permission_denied",
    NOT_FOUND: "not_found",
    DEVICE_BUSY: "device_busy",
    CONSTRAINTS: "constraints",
    INSECURE_CONTEXT: "insecure_context",
    ABORTED: "aborted",
    NO_TRACK: "no_track",
    SENDER_REJECTED: "sender_rejected",
    TRACK_ENDED: "track_ended",
    UNKNOWN: "unknown"
  });

  function makeError(code, name, message, kind, cause) {
    var err = new Error(message || "Falha na captura de mídia.");
    err.name = name || "SupportCallMediaError";
    err.code = code || ERROR_CODES.UNKNOWN;
    if (kind) err.kind = kind;
    if (cause !== undefined) err.cause = cause;
    return err;
  }

  function publicError(err) {
    if (!err) return null;
    return {
      code: err.code || ERROR_CODES.UNKNOWN,
      name: err.name || "SupportCallMediaError",
      message: err.message || "Falha na captura de mídia.",
      kind: err.kind || ""
    };
  }

  function isTransientCameraFailure(err) {
    if (!err) return false;
    var name = err.name ? String(err.name) : "";
    var message = err.message ? String(err.message).toLowerCase() : "";
    if (name === "NotReadableError" || name === "TrackStartError" || name === "AbortError") return true;
    return message.indexOf("failed to allocate videosource") >= 0 ||
      message.indexOf("failed to allocate video source") >= 0 ||
      message.indexOf("could not start video source") >= 0;
  }

  function normalizedBrowserError(err, kind) {
    var browserName = (err && err.name) ? String(err.name) : "Error";
    var byName = {
      NotAllowedError: [ERROR_CODES.PERMISSION_DENIED, "Permissão de câmera/microfone negada."],
      PermissionDeniedError: [ERROR_CODES.PERMISSION_DENIED, "Permissão de câmera/microfone negada."],
      NotFoundError: [ERROR_CODES.NOT_FOUND, "Nenhum dispositivo de mídia compatível foi encontrado."],
      DevicesNotFoundError: [ERROR_CODES.NOT_FOUND, "Nenhum dispositivo de mídia compatível foi encontrado."],
      NotReadableError: [ERROR_CODES.DEVICE_BUSY, "O dispositivo está ocupado ou não pôde ser lido."],
      TrackStartError: [ERROR_CODES.DEVICE_BUSY, "O dispositivo está ocupado ou não pôde ser lido."],
      OverconstrainedError: [ERROR_CODES.CONSTRAINTS, "O dispositivo não atende às restrições solicitadas."],
      ConstraintNotSatisfiedError: [ERROR_CODES.CONSTRAINTS, "O dispositivo não atende às restrições solicitadas."],
      SecurityError: [ERROR_CODES.INSECURE_CONTEXT, "A captura exige uma origem segura (HTTPS/localhost)."],
      AbortError: [ERROR_CODES.ABORTED, "A captura foi interrompida."],
      TypeError: [ERROR_CODES.CONSTRAINTS, "As restrições de captura são inválidas."]
    };
    var known = byName[browserName];
    var code = known ? known[0] : (typeof err.code === "string" && err.code ? err.code : ERROR_CODES.UNKNOWN);
    var message = known ? known[1] : ((err && err.message) || "Falha ao acessar o dispositivo de mídia.");
    var lowerMessage = String((err && err.message) || "").toLowerCase();
    if (lowerMessage.indexOf("failed to allocate videosource") >= 0 ||
        lowerMessage.indexOf("failed to allocate video source") >= 0 ||
        lowerMessage.indexOf("could not start video source") >= 0) {
      code = ERROR_CODES.DEVICE_BUSY;
    }
    if (code === ERROR_CODES.DEVICE_BUSY) {
      message = kind === "video"
        ? "Não foi possível iniciar a câmera. Ela pode estar em uso por outro aplicativo — feche-o e tente novamente."
        : "Não foi possível iniciar o microfone. Ele pode estar em uso por outro aplicativo — feche-o e tente novamente.";
    }
    return makeError(code, browserName, message, kind, err);
  }

  function isLiveTrack(track) {
    return !!track && track.readyState !== "ended";
  }

  function stopTrack(track) {
    if (!track || typeof track.stop !== "function") return;
    try { track.stop(); } catch (_) { /* limpeza best-effort */ }
  }

  function stopStream(stream) {
    if (!stream || typeof stream.getTracks !== "function") return;
    var tracks = [];
    try { tracks = stream.getTracks() || []; } catch (_) { tracks = []; }
    for (var i = 0; i < tracks.length; i++) stopTrack(tracks[i]);
  }

  function trackList(stream) {
    if (!stream) return [];
    try {
      if (typeof stream.getTracks === "function") return Array.prototype.slice.call(stream.getTracks() || []);
    } catch (_) { /* stream inválido */ }
    return [];
  }

  function deviceIdOf(track) {
    if (!track || typeof track.getSettings !== "function") return "";
    try {
      var settings = track.getSettings() || {};
      return settings.deviceId ? String(settings.deviceId) : "";
    } catch (_) { return ""; }
  }

  function trackLabel(track) {
    return (track && track.label) ? String(track.label) : "";
  }

  function shallowCopy(value) {
    if (!value || typeof value !== "object") return value;
    var copy = {};
    for (var key in value) {
      if (Object.prototype.hasOwnProperty.call(value, key)) copy[key] = value[key];
    }
    return copy;
  }

  function hasCaptureApi(options) {
    options = options || {};
    if (typeof options.getUserMedia === "function") return true;
    var devices = options.mediaDevices || null;
    if (devices && typeof devices.getUserMedia === "function") return true;
    if (options.navigator && options.navigator.mediaDevices) {
      return typeof options.navigator.mediaDevices.getUserMedia === "function";
    }
    if (options.navigator === null) return false;
    return !!(globalObject && globalObject.navigator && globalObject.navigator.mediaDevices &&
      typeof globalObject.navigator.mediaDevices.getUserMedia === "function");
  }

  /**
   * @param {object} [options]
   * @param {object} [options.mediaDevices] Injetável em testes.
   * @param {function} [options.getUserMedia] Injetável em testes.
   * @param {object} [options.navigator] Injetável em testes.
   * @param {function} [options.MediaStream] Construtor injetável em testes.
   * @param {object} [options.audioConstraints] Extras para o microfone.
   * @param {object} [options.videoConstraints] Extras para a câmera.
   * @param {number[]} [options.cameraRetryDelays] Backoff das 2 retentativas de câmera (padrão [250, 700] ms).
   * @param {function} [options.sleep] Injetável em testes; recebe os ms do backoff.
   */
  function SupportCallMedia(options) {
    options = options || {};
    this._mediaDevices = options.mediaDevices || null;
    this._getUserMediaOverride = typeof options.getUserMedia === "function" ? options.getUserMedia : null;
    this._navigator = Object.prototype.hasOwnProperty.call(options, "navigator") ? options.navigator : null;
    this._MediaStream = options.MediaStream || null;

    this._audioConstraints = shallowCopy(options.audioConstraints) || {};
    this._videoConstraints = shallowCopy(options.videoConstraints) || {};
    this._cameraRetryDelays = Array.isArray(options.cameraRetryDelays)
      ? options.cameraRetryDelays.slice()
      : [250, 700];
    this._sleep = typeof options.sleep === "function"
      ? options.sleep
      : function (ms) { return new Promise(function (resolve) { setTimeout(resolve, ms); }); };

    this._desired = { audio: false, video: false };
    this._muted = false;
    this._device = { audio: "", video: "" };
    this._tracks = { audio: null, video: null };
    this._trackRequestedDevice = { audio: "", video: "" };
    this._trackDeviceId = { audio: "", video: "" };
    this._kindState = { audio: "off", video: "off" };
    this._kindError = { audio: null, video: null };
    this._senders = { audio: [], video: [] };
    this._workers = { audio: null, video: null };
    this._endedHandlers = new Map();
    this._listeners = [];
    this._closed = false;
    this._epoch = 0;
  }

  SupportCallMedia.prototype._isKind = function (kind) {
    return kind === "audio" || kind === "video";
  };

  SupportCallMedia.prototype._mediaApi = function () {
    if (this._mediaDevices && typeof this._mediaDevices.getUserMedia === "function") return this._mediaDevices;
    var nav = this._navigator || globalObject.navigator || null;
    if (nav && nav.mediaDevices && typeof nav.mediaDevices.getUserMedia === "function") return nav.mediaDevices;
    return null;
  };

  SupportCallMedia.prototype._requestUserMedia = function (kind, requestedDevice) {
    var self = this;
    var constraints = {};
    var base = kind === "audio"
      ? { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 }
      : { width: { ideal: 640, max: 640 }, height: { ideal: 360, max: 360 }, frameRate: { ideal: 15, max: 24 } };
    var extra = kind === "audio" ? this._audioConstraints : this._videoConstraints;
    var merged = {};
    var key;
    for (key in base) if (Object.prototype.hasOwnProperty.call(base, key)) merged[key] = base[key];
    for (key in extra) if (Object.prototype.hasOwnProperty.call(extra, key)) merged[key] = extra[key];
    if (requestedDevice) merged.deviceId = { exact: requestedDevice };
    else if (!merged.deviceId) delete merged.deviceId;
    constraints[kind] = merged;

    var invoke;
    if (this._getUserMediaOverride) {
      invoke = function () { return self._getUserMediaOverride(constraints); };
    } else {
      var api = this._mediaApi();
      if (!api) {
        return Promise.reject(makeError(
          ERROR_CODES.UNSUPPORTED,
          "NotSupportedError",
          "Captura de câmera/microfone não está disponível nesta janela.",
          kind
        ));
      }
      invoke = function () { return api.getUserMedia(constraints); };
    }
    return Promise.resolve().then(invoke);
  };

  SupportCallMedia.prototype._takeTrack = function (kind, stream) {
    var tracks = trackList(stream);
    var chosen = null;
    for (var i = 0; i < tracks.length; i++) {
      var candidate = tracks[i];
      if (!chosen && candidate && candidate.kind === kind && isLiveTrack(candidate)) chosen = candidate;
      else stopTrack(candidate);
    }
    if (!chosen) {
      stopStream(stream);
      throw makeError(ERROR_CODES.NO_TRACK, "NotFoundError", "O dispositivo não entregou uma track utilizável.", kind);
    }
    try { chosen.contentHint = kind === "audio" ? "speech" : "motion"; } catch (_) { /* best-effort */ }
    return chosen;
  };

  SupportCallMedia.prototype._setKindError = function (kind, err) {
    var error = err && err.code ? err : normalizedBrowserError(err, kind);
    this._kindError[kind] = publicError(error);
    this._kindState[kind] = "error";
    this._emit("change", { kind: kind, error: publicError(error) });
    return error;
  };

  SupportCallMedia.prototype._wireTrack = function (kind, track) {
    var self = this;
    if (!track || typeof track.addEventListener !== "function") return;
    var handler = function () { self._onTrackEnded(kind, track); };
    this._endedHandlers.set(track, handler);
    try { track.addEventListener("ended", handler); } catch (_) { /* track sem EventTarget */ }
  };

  SupportCallMedia.prototype._unwireTrack = function (track) {
    if (!track) return;
    var handler = this._endedHandlers.get(track);
    this._endedHandlers.delete(track);
    if (handler && typeof track.removeEventListener === "function") {
      try { track.removeEventListener("ended", handler); } catch (_) { /* ignore */ }
    }
  };

  SupportCallMedia.prototype._onTrackEnded = function (kind, track) {
    if (this._closed || this._tracks[kind] !== track) return;
    this._unwireTrack(track);
    this._tracks[kind] = null;
    this._trackRequestedDevice[kind] = "";
    this._trackDeviceId[kind] = "";
    this._desired[kind] = false;
    var error = makeError(ERROR_CODES.TRACK_ENDED, "TrackEndedError", "O dispositivo de mídia foi encerrado.", kind);
    this._kindError[kind] = publicError(error);
    this._kindState[kind] = "ended";
    var senders = this._senders[kind].slice();
    for (var i = 0; i < senders.length; i++) {
      try {
        var pending = senders[i].replaceTrack(null);
        if (pending && typeof pending.catch === "function") pending.catch(function () {});
      } catch (_) { /* a track já terminou; o sender não pode continuar publicando */ }
    }
    this._emit("trackended", { kind: kind });
    this._emit("change", { kind: kind });
  };

  /**
   * Troca a track em todos os senders. Em caso de falha, tenta restaurar a track
   * anterior nos senders já alterados e propaga SENDER_REJECTED. A track nova
   * continua pertencendo ao chamador, que deve pará-la em caso de erro.
   */
  SupportCallMedia.prototype._replaceOnSenders = function (kind, newTrack) {
    var oldTrack = this._tracks[kind] || null;
    var senders = this._senders[kind].slice();
    var changed = [];
    var index = 0;

    function step() {
      if (index >= senders.length) return Promise.resolve();
      var sender = senders[index++];
      var called;
      try { called = sender.replaceTrack(newTrack); }
      catch (err) { return Promise.reject(err); }
      return Promise.resolve(called).then(function () {
        changed.push(sender);
        return step();
      });
    }

    return step().catch(function (cause) {
      var rollback = [];
      for (var i = changed.length - 1; i >= 0; i--) {
        try { rollback.push(Promise.resolve(changed[i].replaceTrack(oldTrack))); }
        catch (_) { /* melhor esforço para restaurar */ }
      }
      return Promise.allSettled(rollback).then(function () {
        throw makeError(ERROR_CODES.SENDER_REJECTED, "SenderReplaceError", "Não foi possível trocar a track no envio.", kind, cause);
      });
    });
  };

  /**
   * Aplica a track nova (ou null) aos senders e só então comita o estado local.
   * Deve ser chamado serializado pelo worker de cada kind.
   */
  SupportCallMedia.prototype._swapTrack = async function (kind, newTrack, expectedEpoch) {
    var oldTrack = this._tracks[kind] || null;
    newTrack = newTrack || null;
    if (oldTrack === newTrack) return true;
    var epoch = expectedEpoch !== undefined ? expectedEpoch : this._epoch;
    if (this._closed || this._epoch !== epoch) {
      stopTrack(newTrack);
      return false;
    }

    var senders = this._senders[kind].slice();
    var teardownError = null;
    if (newTrack === null) {
      // Desligar câmera é uma ação de privacidade: mesmo que um sender rejeite
      // replaceTrack(null), a captura local PRECISA parar. O sender fica
      // apontando para uma track já encerrada (não publica mais frames); o erro
      // aparece no snapshot sem devolver a câmera ao estado ligado.
      var results = await Promise.allSettled(senders.map(function (sender) {
        try { return Promise.resolve(sender.replaceTrack(null)); }
        catch (err) { return Promise.reject(err); }
      }));
      for (var i = 0; i < results.length; i++) {
        if (results[i].status === "rejected") {
          teardownError = makeError(ERROR_CODES.SENDER_REJECTED, "SenderReplaceError", "A câmera foi desligada, mas um envio recusou a troca da track.", kind, results[i].reason);
          break;
        }
      }
    } else {
      try {
        await this._replaceOnSenders(kind, newTrack);
      } catch (err) {
        if (!this._closed && this._epoch === epoch) this._setKindError(kind, err);
        throw err;
      }
    }

    if (this._closed || this._epoch !== epoch) {
      stopTrack(newTrack);
      await Promise.allSettled(senders.map(function (sender) {
        try { return Promise.resolve(sender.replaceTrack(null)); } catch (_) { return Promise.resolve(); }
      }));
      return false;
    }

    this._tracks[kind] = newTrack;
    if (newTrack) {
      newTrack.enabled = kind === "audio" ? !this._muted : true;
      this._wireTrack(kind, newTrack);
      this._kindState[kind] = "live";
      this._kindError[kind] = null;
    } else {
      this._kindState[kind] = "off";
      this._kindError[kind] = teardownError ? publicError(teardownError) : null;
    }
    if (oldTrack && oldTrack !== newTrack) {
      this._unwireTrack(oldTrack);
      stopTrack(oldTrack);
    }
    this._emit("trackchanged", { kind: kind, track: newTrack });
    this._emit("change", { kind: kind });
    return true;
  };

  /**
   * Reconciliation loop por kind: desejado (ligado/desligado) x track atual.
   * Ideias locais são aplicadas em sequência; desligar durante um getUserMedia
   * pendente faz a track resolvida ser descartada sem aparecer na UI.
   */
  SupportCallMedia.prototype._ensureKind = function (kind) {
    var self = this;
    if (this._closed) return Promise.reject(makeError(ERROR_CODES.CLOSED, "ClosedError", "A mídia da chamada já foi encerrada.", kind));
    if (this._workers[kind]) return this._workers[kind];

    var worker = (async function () {
      var startEpoch = self._epoch;
      acquisition: for (;;) {
        if (self._closed || self._epoch !== startEpoch) return;
        var wanted = self._desired[kind];
        var current = self._tracks[kind];
        var currentLive = isLiveTrack(current);
        var wantedDevice = self._device[kind] || "";

        if (!wanted) {
          // Limpa erro de uma tentativa anterior. Se _swapTrack(null) falhar
          // em um sender, ele deixa um aviso em _kindError e NÃO o apagamos
          // aqui: a captura local já foi parada (privacidade primeiro).
          self._kindError[kind] = null;
          if (currentLive) {
            self._kindState[kind] = "off";
            self._emit("change", { kind: kind });
            await self._swapTrack(kind, null, startEpoch);
          }
          if (!self._closed && self._epoch === startEpoch) {
            self._kindState[kind] = "off";
            self._trackRequestedDevice[kind] = "";
            self._trackDeviceId[kind] = "";
            self._emit("change", { kind: kind });
          }
          return;
        }

        if (currentLive && self._trackRequestedDevice[kind] === wantedDevice) {
          self._kindState[kind] = "live";
          self._kindError[kind] = null;
          self._emit("change", { kind: kind });
          return;
        }

        self._kindState[kind] = "requesting";
        self._kindError[kind] = null;
        self._emit("change", { kind: kind });

        var requestedDevice = wantedDevice;
        var stream;
        var retryIndex = 0;
        var retryDelays = kind === "video" ? (self._cameraRetryDelays || []) : [];
        for (;;) {
          try {
            stream = await self._requestUserMedia(kind, requestedDevice);
            break;
          } catch (err) {
            if (self._closed || self._epoch !== startEpoch) return;
            if (!self._desired[kind]) {
              self._kindState[kind] = "off";
              self._emit("change", { kind: kind });
              return;
            }
            var captureError = err && err.code ? err : normalizedBrowserError(err, kind);
            if (retryIndex < retryDelays.length && isTransientCameraFailure(err)) {
              // Câmera ocupada/transitória (ex.: NotReadableError / Failed to
              // allocate videosource): tenta de novo com backoff, ainda como
              // "requesting" e sem mostrar o erro bruto. Desligar/stop cancela.
              await self._sleep(retryDelays[retryIndex]);
              retryIndex += 1;
              if (self._closed || self._epoch !== startEpoch) return;
              if (!self._desired[kind]) {
                self._kindState[kind] = "off";
                self._emit("change", { kind: kind });
                return;
              }
              if ((self._device[kind] || "") !== requestedDevice) continue acquisition;
              continue;
            }
            self._setKindError(kind, captureError);
            throw captureError;
          }
        }

        if (self._closed || self._epoch !== startEpoch || !self._desired[kind]) {
          stopStream(stream);
          if (self._closed || self._epoch !== startEpoch) return;
          continue;
        }

        var newTrack;
        try {
          newTrack = self._takeTrack(kind, stream);
        } catch (trackError) {
          stopStream(stream);
          if (!self._closed && self._epoch === startEpoch) self._setKindError(kind, trackError);
          throw trackError;
        }

        var swapped = false;
        try {
          swapped = await self._swapTrack(kind, newTrack, startEpoch);
        } catch (swapError) {
          stopTrack(newTrack);
          if (self._closed || self._epoch !== startEpoch) return;
          throw swapError;
        }
        if (!swapped) {
          stopTrack(newTrack);
          if (self._closed || self._epoch !== startEpoch) return;
          continue;
        }

        self._trackRequestedDevice[kind] = requestedDevice;
        self._trackDeviceId[kind] = deviceIdOf(newTrack);
        self._kindState[kind] = "live";
        self._kindError[kind] = null;
        self._emit("change", { kind: kind });

        // O usuário pode ter escolhido outro dispositivo durante o await.
        if ((self._device[kind] || "") !== requestedDevice) continue;
        return;
      }
    })();

    var tracked = worker.then(
      function (value) {
        if (self._workers[kind] === tracked) self._workers[kind] = null;
        self._emit("change", { kind: kind });
        return value;
      },
      function (err) {
        if (self._workers[kind] === tracked) self._workers[kind] = null;
        self._emit("change", { kind: kind, error: publicError(err) });
        throw err;
      }
    );
    this._workers[kind] = tracked;
    return tracked;
  };

  /**
   * Inicia o acesso à mídia. Microfone é o padrão; câmera só é pedida com
   * video:true (o fluxo de chamada nunca deve pedir câmera automaticamente).
   */
  SupportCallMedia.prototype.start = function (options) {
    var self = this;
    if (this._closed) return Promise.reject(makeError(ERROR_CODES.CLOSED, "ClosedError", "A mídia da chamada já foi encerrada."));
    options = options || {};
    if (Object.prototype.hasOwnProperty.call(options, "audioDeviceId")) this._device.audio = this._deviceId(options.audioDeviceId);
    if (Object.prototype.hasOwnProperty.call(options, "videoDeviceId")) this._device.video = this._deviceId(options.videoDeviceId);

    this._desired.audio = options.audio !== false;
    this._desired.video = options.video === true;

    // Reconcilia os dois kinds: isso também desliga uma track que já estivesse
    // viva se start() fosse chamado de novo com aquele kind desabilitado.
    var jobs = [this._ensureKind("audio"), this._ensureKind("video")];
    return Promise.allSettled(jobs).then(function (results) {
      for (var i = 0; i < results.length; i++) {
        if (results[i].status === "rejected") throw results[i].reason;
      }
      return self.snapshot();
    });
  };

  SupportCallMedia.prototype._deviceId = function (value) {
    return typeof value === "string" ? value : "";
  };

  /**
   * Mute lógico: mantém a track viva (indicador de microfone continua aceso) e
   * só controla track.enabled. Para soltar a captura, use stop()/close().
   */
  SupportCallMedia.prototype.setMicrophoneMuted = function (muted) {
    this._muted = !!muted;
    var track = this._tracks.audio;
    if (isLiveTrack(track)) track.enabled = !this._muted;
    this._emit("change", { kind: "audio", muted: this._muted });
    return this.snapshot();
  };

  /**
   * Câmera desligada = solta a captura (stop + replaceTrack(null)) e apaga o
   * indicador do sistema. Religar pede getUserMedia de novo, com gesto da UI.
   */
  SupportCallMedia.prototype.setCameraEnabled = function (enabled) {
    if (this._closed) return Promise.reject(makeError(ERROR_CODES.CLOSED, "ClosedError", "A mídia da chamada já foi encerrada.", "video"));
    this._desired.video = !!enabled;
    return this._ensureKind("video").then(this.snapshot.bind(this));
  };

  SupportCallMedia.prototype.switchMicrophone = function (deviceId) {
    this._device.audio = this._deviceId(deviceId);
    if (this._desired.audio) return this._ensureKind("audio").then(this.snapshot.bind(this));
    return Promise.resolve(this.snapshot());
  };

  SupportCallMedia.prototype.switchCamera = function (deviceId) {
    this._device.video = this._deviceId(deviceId);
    if (this._desired.video) return this._ensureKind("video").then(this.snapshot.bind(this));
    return Promise.resolve(this.snapshot());
  };

  SupportCallMedia.prototype.setAudioDevice = function (deviceId) { return this.switchMicrophone(deviceId); };
  SupportCallMedia.prototype.setVideoDevice = function (deviceId) { return this.switchCamera(deviceId); };

  /**
   * Registra um RTCRtpSender (um por peer da malha). Se já houver track viva,
   * ela é aplicada imediatamente; sem track, o sender fica sem publicação.
   */
  SupportCallMedia.prototype.attachSender = function (kind, sender) {
    if (!this._isKind(kind)) return Promise.reject(makeError(ERROR_CODES.INVALID_KIND, "TypeError", "Tipo de mídia inválido: use audio ou video."));
    if (!sender || typeof sender.replaceTrack !== "function") {
      return Promise.reject(makeError(ERROR_CODES.INVALID_KIND, "TypeError", "O sender precisa implementar replaceTrack."));
    }
    if (this._closed) return Promise.reject(makeError(ERROR_CODES.CLOSED, "ClosedError", "A mídia da chamada já foi encerrada.", kind));
    if (this._senders[kind].indexOf(sender) < 0) this._senders[kind].push(sender);

    var self = this;
    var epoch = this._epoch;
    var track = isLiveTrack(this._tracks[kind]) ? this._tracks[kind] : null;
    var called;
    try { called = sender.replaceTrack(track); }
    catch (err) {
      this.detachSender(kind, sender);
      return Promise.reject(makeError(ERROR_CODES.SENDER_REJECTED, "SenderReplaceError", "Não foi possível anexar a track ao envio.", kind, err));
    }
    return Promise.resolve(called).then(function () {
      if (self._closed || self._epoch !== epoch) {
        self.detachSender(kind, sender);
        try { return sender.replaceTrack(null); } catch (_) { return null; }
      }
      return null;
    }, function (err) {
      self.detachSender(kind, sender);
      throw makeError(ERROR_CODES.SENDER_REJECTED, "SenderReplaceError", "Não foi possível anexar a track ao envio.", kind, err);
    }).then(function () { return self.snapshot(); });
  };

  SupportCallMedia.prototype.detachSender = function (kind, sender) {
    if (!this._isKind(kind)) return;
    var index = this._senders[kind].indexOf(sender);
    if (index >= 0) this._senders[kind].splice(index, 1);
  };

  SupportCallMedia.prototype.getAudioTrack = function () {
    return isLiveTrack(this._tracks.audio) ? this._tracks.audio : null;
  };

  SupportCallMedia.prototype.getVideoTrack = function () {
    return isLiveTrack(this._tracks.video) ? this._tracks.video : null;
  };

  /** Stream local só com tracks vivas (para autoimagem/preview, sempre mudas). */
  SupportCallMedia.prototype.getLocalStream = function () {
    var tracks = [];
    if (isLiveTrack(this._tracks.audio)) tracks.push(this._tracks.audio);
    if (isLiveTrack(this._tracks.video)) tracks.push(this._tracks.video);
    if (!tracks.length) return null;
    var Ctor = this._MediaStream || globalObject.MediaStream || null;
    if (typeof Ctor !== "function") return null;
    try { return new Ctor(tracks); } catch (_) { return null; }
  };

  SupportCallMedia.prototype.listDevices = function () {
    var api = this._mediaDevices || (this._navigator && this._navigator.mediaDevices) ||
      (globalObject.navigator && globalObject.navigator.mediaDevices) || null;
    if (!api || typeof api.enumerateDevices !== "function") return Promise.resolve([]);
    return Promise.resolve(api.enumerateDevices()).then(function (devices) {
      var out = [];
      for (var i = 0; i < (devices || []).length; i++) {
        var d = devices[i] || {};
        if (d.kind !== "audioinput" && d.kind !== "videoinput") continue;
        out.push({ deviceId: d.deviceId || "", kind: d.kind, label: d.label || "", groupId: d.groupId || "" });
      }
      return out;
    });
  };

  SupportCallMedia.prototype._topState = function () {
    if (this._closed) return "closed";
    if (isLiveTrack(this._tracks.audio) || isLiveTrack(this._tracks.video)) return "ready";
    if (this._workers.audio || this._workers.video) return "requesting";
    if (this._kindError.audio || this._kindError.video) return "error";
    return "idle";
  };

  function kindSnapshot(self, kind) {
    var track = self._tracks[kind];
    var state = self._kindState[kind];
    // Uma falha de troca de dispositivo não apaga a track anterior que foi
    // restaurada: o kind continua "live" e o erro fica disponível em error.
    if (isLiveTrack(track)) state = "live";
    var out = {
      state: state,
      deviceId: self._trackDeviceId[kind] || "",
      label: trackLabel(track),
      error: self._kindError[kind] ? shallowCopy(self._kindError[kind]) : null
    };
    if (kind === "audio") out.muted = self._muted;
    return out;
  }

  SupportCallMedia.prototype.snapshot = function () {
    var last = this._kindError.audio || this._kindError.video || null;
    return {
      version: VERSION,
      state: this._topState(),
      microphone: kindSnapshot(this, "audio"),
      camera: kindSnapshot(this, "video"),
      lastError: last ? shallowCopy(last) : null
    };
  };

  SupportCallMedia.prototype.subscribe = function (listener) {
    if (typeof listener !== "function") throw new TypeError("listener precisa ser uma função");
    var self = this;
    this._listeners.push(listener);
    return function () {
      var index = self._listeners.indexOf(listener);
      if (index >= 0) self._listeners.splice(index, 1);
    };
  };

  SupportCallMedia.prototype._emit = function (type, detail) {
    if (!this._listeners.length) return;
    var snapshot = this.snapshot();
    var event = { type: type, detail: detail || null };
    var listeners = this._listeners.slice();
    for (var i = 0; i < listeners.length; i++) {
      try { listeners[i](snapshot, event); } catch (_) { /* um listener não derruba a mídia */ }
    }
  };

  /**
   * Libera tracks e senders da chamada atual sem fechar permanentemente a
   * instância (volta ao estado idle para permitir uma nova chamada na mesma
   * janela companion).
   */
  SupportCallMedia.prototype._releaseInternal = function (permanent) {
    this._epoch++;
    this._desired.audio = false;
    this._desired.video = false;
    this._muted = false;
    this._workers.audio = null;
    this._workers.video = null;

    var audio = this._tracks.audio;
    var video = this._tracks.video;
    this._tracks.audio = null;
    this._tracks.video = null;
    this._trackRequestedDevice.audio = "";
    this._trackRequestedDevice.video = "";
    this._trackDeviceId.audio = "";
    this._trackDeviceId.video = "";
    this._kindState.audio = "off";
    this._kindState.video = "off";
    this._kindError.audio = null;
    this._kindError.video = null;
    this._unwireTrack(audio);
    this._unwireTrack(video);
    stopTrack(audio);
    stopTrack(video);

    var senders = this._senders.audio.concat(this._senders.video);
    this._senders.audio = [];
    this._senders.video = [];
    var cleanup = [];
    for (var i = 0; i < senders.length; i++) {
      try { cleanup.push(Promise.resolve(senders[i].replaceTrack(null))); }
      catch (_) { cleanup.push(Promise.resolve()); }
    }
    var self = this;
    this._emit(permanent ? "closed" : "released", null);
    return Promise.allSettled(cleanup).then(function () { return self.snapshot(); });
  };

  SupportCallMedia.prototype.release = function () {
    if (this._closed) return Promise.resolve(this.snapshot());
    return this._releaseInternal(false);
  };

  /**
   * Encerra tudo. É idempotente e síncrono na parada das tracks (o indicador de
   * câmera/microfone apaga imediatamente); a Promise aguarda o replaceTrack(null)
   * best-effort dos senders. getUserMedia que resolver depois encontra epoch
   * diferente e tem a stream parada sem nunca ser exposta.
   */
  SupportCallMedia.prototype.stop = function () {
    if (this._closed) return Promise.resolve(this.snapshot());
    this._closed = true;
    return this._releaseInternal(true);
  };

  SupportCallMedia.prototype.close = function () { return this.stop(); };

  return {
    VERSION: VERSION,
    ERROR_CODES: ERROR_CODES,
    SupportCallMedia: SupportCallMedia,
    create: function (options) { return new SupportCallMedia(options); },
    isSupported: function (options) { return hasCaptureApi(options || {}); }
  };
});
