import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
const require = createRequire(import.meta.url);
const ui = require("./support-call-ui.js");

test("UI: nome do suporte prioriza Host ativo e formata duração", () => {
  const snapshot = { call: { participants: [
    { id: "h", role: "Host", status: "Active", displayName: "Ana" },
    { id: "g", role: "Guest", status: "Active", displayName: "Carlos" },
    { id: "e", role: "EndUser", status: "Active", displayName: "Cliente" }
  ] } };
  assert.equal(ui.supportName(snapshot), "Ana");
  assert.equal(ui.supportName({ call: { participants: [] } }), "o suporte");
  assert.equal(ui.formatElapsed(0, 65_000), "01:05");
  assert.equal(ui.formatElapsed(0, 3_661_000), "1:01:01");
});

test("UI: rótulo de conexão distingue ingresso, espera, conectado e queda", () => {
  assert.match(ui.connectionLabel({ joined: false, phase: "joining" }), /Entrando/);
  assert.match(ui.connectionLabel({ joined: true, peers: [] }), /Conectando/);
  assert.equal(ui.connectionLabel({ joined: true, peers: [{ connectionState: "connected" }] }), "Conectada");
  assert.equal(ui.connectionLabel({ joined: true, peers: [{ connectionState: "connected" }, { connectionState: "disconnected" }] }), "Reconectando…");
  assert.match(ui.connectionLabel({ joined: true, peers: [{ connectionState: "connected" }, { connectionState: "new" }] }), /Conectando os demais/);
});

test("UI: botão Ligar só habilita com capabilities.callAvailable===true e sem chamada em andamento", () => {
  const available = { callAvailable: true, callUnavailableReason: "available", callsEnabled: true, webRtcEnabled: true };
  let state = ui.callButtonState(false, { phase: "idle", call: null, joined: false, capabilities: available });
  assert.equal(state.hidden, true, "fora de conversa active fica escondido");
  assert.equal(state.disabled, true);

  state = ui.callButtonState(true, null);
  assert.equal(state.hidden, false);
  assert.equal(state.disabled, true, "sem snapshot ainda não pode ligar");
  assert.match(state.title, /Verificando/);

  state = ui.callButtonState(true, { phase: "idle", call: null, joined: false, capabilities: available });
  assert.equal(state.hidden, false);
  assert.equal(state.disabled, false, "conversa active + capability true + sem chamada = habilitado");
  assert.equal(state.label, "Iniciar chamada de vídeo com o suporte");
  assert.equal(state.title, "Iniciar chamada de vídeo com o suporte");

  for (const [reason, pattern] of [["webrtc_disabled", /WebRTC está desligado/], ["calls_disabled", /chamadas estão desativadas/], ["emergency_disabled", /suspensas/], ["desconhecido", /não estão disponíveis/]]) {
    state = ui.callButtonState(true, { phase: "idle", call: null, joined: false, capabilities: { ...available, callAvailable: false, callUnavailableReason: reason } });
    assert.equal(state.disabled, true, reason + " deve desabilitar");
    assert.match(state.title, pattern, reason + " deve explicar no title");
  }
  state = ui.callButtonState(true, { phase: "idle", call: null, joined: false, capabilities: null });
  assert.equal(state.disabled, true);

  for (const busy of [
    { phase: "available", call: { id: "call-1", status: "Active" }, joined: false },
    { phase: "active", call: { id: "call-1", status: "Active" }, joined: true },
    { phase: "joining", call: null, joined: false },
    { phase: "ringing", call: { id: "call-1", status: "Ringing" }, joined: false },
  ]) {
    state = ui.callButtonState(true, { ...busy, capabilities: available });
    assert.equal(state.disabled, true, "não pode iniciar com chamada em andamento (" + busy.phase + ")");
    assert.match(state.title, /chamada em andamento/);
  }
});
