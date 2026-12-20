package app

// Política local de câmera/microfone das janelas do companion.
//
// A decisão final é do WebView2: uiPermissionDefault pede autorização ao
// usuário (não concede silenciosamente). O módulo JS support-call-media.js só
// chama getUserMedia depois de um gesto explícito da interface. As demais
// janelas recebem negação explícita no adapter (fail-closed).
//
// A janela principal também é hospedeira do chat embutido — ver
// EMBEDDED_IN_MAIN_WINDOW em app-support-chat.js. A janela dedicada
// support-chat (quando habilitada) recebe a mesma política. Infelizmente o
// Wails v3.1 só permite política por janela; não existe recorte por aba.

func supportCallMediaChatPermissions() map[uiPermissionType]uiPermission {
	return map[uiPermissionType]uiPermission{
		uiPermissionMicrophone: uiPermissionDefault,
		uiPermissionCamera:     uiPermissionDefault,
	}
}

// supportCallMediaRestrictedPermissions é o fallback para janelas que não
// declararam política própria (overlays, HUD de gravação etc.). O mapa não é
// vazio de propósito: no Wails v3.1 um windowsWebviewWindow sem política recebe
// SetGlobalPermission(Allow), inclusive para câmera e microfone.
func supportCallMediaRestrictedPermissions() map[uiPermissionType]uiPermission {
	return map[uiPermissionType]uiPermission{
		uiPermissionMicrophone: uiPermissionDeny,
		uiPermissionCamera:     uiPermissionDeny,
	}
}
