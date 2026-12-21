import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import path from "node:path";
import { createRequire } from "node:module";
const require = createRequire(import.meta.url);
let JSDOM = null;
try { ({ JSDOM } = require("../../../../DiscoveryRMM_Site/node_modules/jsdom")); } catch (_) { /* teste DOM é opcional */ }
const here = path.dirname(fileURLToPath(import.meta.url));
const frontendDir = path.resolve(here, "..");

function assertComposerCallButton(html, selector) {
  const dom = new JSDOM(html);
  const doc = dom.window.document;
  const actions = doc.querySelector(selector + " .chat-input-actions");
  assert.ok(actions, selector + " deve ter .chat-input-actions");
  const callBtn = actions.querySelector("#scCallBtn");
  assert.ok(callBtn, "deve existir #scCallBtn no compositor do chat do Agent");
  assert.equal(callBtn.tagName, "BUTTON");
  assert.equal(callBtn.type, "button");
  assert.ok(callBtn.classList.contains("chat-icon-btn"));
  assert.ok(callBtn.classList.contains("chat-call-btn"));
  assert.equal(callBtn.hidden, true, "começa escondido até a conversa estar active");
  assert.equal(callBtn.disabled, true, "começa desabilitado até capabilities.callAvailable=true");
  assert.equal(callBtn.getAttribute("aria-label"), "Iniciar chamada de vídeo com o suporte");
  assert.equal(callBtn.getAttribute("title"), "Iniciar chamada de vídeo com o suporte");
  const svg = callBtn.querySelector("svg");
  assert.ok(svg, "ícone de câmera precisa ser SVG inline");
  assert.equal(svg.getAttribute("aria-hidden"), "true");
  assert.ok(svg.querySelector("rect"), "câmera precisa do corpo (rect) em SVG inline");
  const cameraBody = svg.querySelector("rect");
  assert.equal(cameraBody.getAttribute("width"), "12");
  assert.equal(cameraBody.getAttribute("height"), "11");
  const cameraPath = svg.querySelector("path[d]");
  assert.ok(cameraPath, "câmera precisa do path da lente/seta");
  assert.match(cameraPath.getAttribute("d"), /m15 10 6-3v10l-6-3z/);
  assert.equal(svg.querySelectorAll("path").length, 1, "não deve sobrar o path antigo de telefone");
  assert.doesNotMatch(cameraPath.getAttribute("d"), /M22 16\.9/, "ícone antigo de telefone não pode permanecer");
  const ids = [...actions.querySelectorAll("button[id]")].map((b) => b.id);
  const callAt = ids.indexOf("scCallBtn");
  assert.ok(callAt > ids.indexOf("scShotBtn"), "Ligar fica ao lado de capturar");
  assert.ok(callAt < ids.indexOf("scSendBtn"), "Ligar fica ao lado de enviar");
  dom.window.close();
}

test("Composer do Agent: botão Ligar com câmera ao lado de anexar/capturar/enviar nas duas superfícies", { skip: JSDOM ? false : "jsdom não instalado no workspace" }, () => {
  const embedded = readFileSync(path.join(frontendDir, "partials/views/supportChatView.html"), "utf8");
  assertComposerCallButton(embedded, "#scComposer");
  const dedicated = readFileSync(path.join(frontendDir, "chat-window.html"), "utf8");
  assertComposerCallButton(dedicated, ".support-chat-composer");
});

test("app-support-chat integra Ligar ao snapshot de capabilities e ao startNewCall da UI de chamadas", () => {
  const source = readFileSync(path.join(here, "app-support-chat.js"), "utf8");
  assert.match(source, /els\.call = byId\("scCallBtn"\)/);
  assert.match(source, /on\(els\.call, "click", startCallFromComposer\)/);
  assert.match(source, /window\.DiscoverySupportCallUi\.subscribe\(function \(\) \{ renderCallButton\(\); \}\)/);
  assert.match(source, /callUi\.callButtonState\(active, snapshot\)/);
  assert.match(source, /Promise\.resolve\(callUi\.startNewCall\(\)\)/);
  assert.match(source, /\r?\n    renderCallButton\(\);\r?\n/);
});

test("CSS do dock limita altura/câmera local e mantém PiP/grid sem tocar no Mini-HUD fullscreen", () => {
  const css = readFileSync(path.join(frontendDir, "support-chat.css"), "utf8");
  assert.match(css, /\.dcall-surface--docked \.dcall-videos--solo \.dcall-video-tile\s*\{[^}]*max-width:\s*320px/);
  assert.match(css, /\.dcall-surface--docked \.dcall-videos\s*\{[^}]*max-height:\s*240px/);
  assert.match(css, /\.dcall-surface--docked \.dcall-videos--grid\s*\{[^}]*max-height:\s*240px/);
  assert.match(css, /\.dcall-surface--docked \.dcall-video-label\s*\{[^}]*linear-gradient/);
  assert.match(css, /\.dcall-btn--icon\s*\{[^}]*width:\s*34px/);
  assert.match(css, /\.chat-call-btn\[hidden\]\s*\{[^}]*display:\s*none !important/);
  assert.match(css, /\.dcall-surface--mini-hud \.dcall-videos--pip\s*\{[^}]*height:\s*100%/);
  // 7-8 câmeras: 4 colunas (760px => ~184px/tile) cabem em 2 linhas dentro de 240px;
  // acima disso o próprio bloco rola verticalmente, sem cortar a última linha.
  const gridMany = css.match(/\.dcall-surface--docked \.dcall-videos--grid-many\s*\{([^}]*)\}/);
  assert.ok(gridMany, "regra grid-many do dock precisa existir");
  assert.match(gridMany[1], /grid-template-columns:\s*repeat\(4,\s*minmax\(0,\s*1fr\)\)/);
  assert.doesNotMatch(gridMany[1], /repeat\(3/);
  assert.match(gridMany[1], /width:\s*min\(100%,\s*760px\)/);
  assert.match(gridMany[1], /overflow-y:\s*auto/);
});
