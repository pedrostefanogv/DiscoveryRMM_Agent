"use strict";

(function () {
  var PARTIALS = [
    { mountId: "sidebarMount", path: "partials/sidebar.html" },
    { mountId: "mainMount", path: "partials/main-shell.html" },
    { mountId: "topbarMount", path: "partials/topbar.html" },
    { mountId: "statusViewMount", path: "partials/views/statusView.html" },
    { mountId: "storeViewMount", path: "partials/views/storeView.html" },
    { mountId: "updatesViewMount", path: "partials/views/updatesView.html" },
    { mountId: "filesViewMount", path: "partials/views/filesView.html" },
    {
      mountId: "inventoryViewMount",
      path: "partials/views/inventoryView.html",
    },
    { mountId: "logsViewMount", path: "partials/views/logsView.html" },
    { mountId: "chatViewMount", path: "partials/views/chatView.html" },
    { mountId: "supportViewMount", path: "partials/views/supportView.html" },
    {
      mountId: "knowledgeViewMount",
      path: "partials/views/knowledgeView.html",
    },
    {
      mountId: "supportChatViewMount",
      path: "partials/views/supportChatView.html",
    },
    {
      mountId: "automationViewMount",
      path: "partials/views/automationView.html",
    },
    { mountId: "debugViewMount", path: "partials/views/debugView.html" },
    // Página dedicada de sensores (aba só-de-debug). Mantém a ordem do menu:
    // Debug -> Sensores -> Notificações.
    { mountId: "sensorViewMount", path: "partials/views/sensorView.html" },
    { mountId: "psadtViewMount", path: "partials/views/psadtView.html" },
    { mountId: "p2pViewMount", path: "partials/views/p2pView.html" },
    {
      mountId: "zeroTouchConfigViewMount",
      path: "partials/views/zeroTouchConfigView.html",
    },
  ];

  var APP_SCRIPTS = [
    "js/debug-http-bridge.js",
    "js/app-utils.js",
    "js/app-core-globals.js",
    "js/app-window.js",
    // Estado de "aguardando liberação do servidor" (overlay + telas de
    // conteúdo). Precisa carregar ANTES de app-store-updates/app-support/
    // app-knowledge, que consomem o modo nas telas de espera.
    "js/server-authorization.js",
    "js/app-store-updates.js",
    "js/app-files.js",
    "js/app-inventory.js",
    // Bundle A2UI (renderer de interfaces geradas por IA). Deve carregar
    // ANTES de app-chat.js, que consome window.A2uiChat.
    "a2ui-bundle.js",
    // Captura de tela: precisa carregar ANTES de app-chat.js (o mapa de
    // handlers de evento do chat referencia onScreenshotRequest/onScreenshotOverlayClose).
    "js/app-screenshot.js",
    "js/app-chat.js",
    "js/app-support.js",
    "js/app-knowledge.js",
    // Base de mídia das chamadas do suporte (getUserMedia/tracks, sem rede).
    // Carrega antes do chat, que é quem monta os controles da chamada.
    "js/support-call-media.js",
    // Controlador + UI mínima da chamada de suporte (toque/aceite/malha/barra).
    "js/support-call-agent.js",
    "js/support-call-ui.js",
    // Chat de suporte embutido (aba da janela principal — sem segunda janela
    // WebView2; ver support_chat_window.go / REVISAO_CHAT_SUPORTE_AGENT.md).
    "js/app-support-chat.js",
    "js/app-automation.js",
    "js/app-p2p.js",
    "js/app-status.js",
    "js/app-debug.js",
    "js/psadt-debug.js",
    "js/app-zero-touch-config.js",
    "app.js",
    "js/app-init.js",
  ];

  function showBootstrapError(message) {
    var container = document.createElement("div");
    container.style.position = "fixed";
    container.style.inset = "12px";
    container.style.zIndex = "99999";
    container.style.padding = "14px";
    container.style.borderRadius = "10px";
    var rootStyles = getComputedStyle(document.documentElement);
    container.style.background =
      rootStyles.getPropertyValue("--danger").trim() || "#c1121f";
    container.style.color =
      rootStyles.getPropertyValue("--on-accent").trim() || "#ffffff";
    container.style.fontFamily = "Space Grotesk, sans-serif";
    container.style.fontSize = "14px";
    container.textContent = message;
    document.body.appendChild(container);
  }

  function loadScript(src) {
    return new Promise(function (resolve, reject) {
      var script = document.createElement("script");
      script.src = src;
      script.async = false;
      script.onload = function () {
        resolve();
      };
      script.onerror = function () {
        reject(new Error("Falha ao carregar script: " + src));
      };
      document.body.appendChild(script);
    });
  }

  async function loadPartial(partial) {
    var mount = document.getElementById(partial.mountId);
    if (!mount) {
      throw new Error("Mount nao encontrado: " + partial.mountId);
    }

    var response = await fetch(partial.path, { cache: "no-store" });
    if (!response.ok) {
      throw new Error(
        "Falha ao carregar parcial: " +
          partial.path +
          " (" +
          response.status +
          ")",
      );
    }

    mount.innerHTML = await response.text();
  }

  async function bootstrap() {
    if (PARTIALS.length > 0) {
      var shellCount = Math.min(2, PARTIALS.length);
      await Promise.all(PARTIALS.slice(0, shellCount).map(loadPartial));
    }
    if (PARTIALS.length > 2) {
      await Promise.all(PARTIALS.slice(2).map(loadPartial));
    }

    for (var j = 0; j < APP_SCRIPTS.length; j += 1) {
      await loadScript(APP_SCRIPTS[j]);
      if (
        APP_SCRIPTS[j] === "js/app-utils.js" &&
        typeof initApplicationLocale === "function"
      ) {
        await initApplicationLocale();
      }
    }

    if (typeof initColorModeSync === "function") {
      initColorModeSync();
    }
  }

  document.addEventListener("DOMContentLoaded", function () {
    bootstrap().catch(function (error) {
      console.error(error);
      showBootstrapError(
        "Erro ao montar UI modular: " +
          (error && error.message ? error.message : "desconhecido"),
      );
    });
  });
})();
