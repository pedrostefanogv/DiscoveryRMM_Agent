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
