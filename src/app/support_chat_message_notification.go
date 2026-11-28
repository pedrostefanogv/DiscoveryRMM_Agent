package app

// Notificação nativa (toast do Windows) de mensagem RECEBIDA no Chat de Suporte.
//
// O convite do suporte já tinha cartão nativo próprio (ver
// support_chat_invite_notification.go), mas depois do aceite NENHUMA mensagem do
// atendente gerava toast: a aba só marcava o item do menu lateral e o usuário com
// a janela no tray, minimizada ou atrás de outro aplicativo não era avisado de
// nada — "a pessoa recebe uma mensagem do suporte e não vê".
//
// Decisões congeladas (ver _diag/SPEC_NOTIF_CHAT_SUPORTE.md):
//   - decisão puramente pela JANELA: notifica quando !Visible || Minimised ||
//     !Focused. Diferente do Chat IA, a aba em tela NÃO entra na decisão (evita
//     depender de SetSupportChatTabActive + regeneração de bindings). Com a
//     janela visível E focada não notifica: o próprio chat ganha destaque;
//   - SOMENTE mensagens do atendente (authorKind "support", case-insensitive).
//     "enduser" (o próprio usuário) e "system" (notas de encerramento) ficam de
//     fora — avisar o usuário da própria mensagem é ruído;
//   - o preview do corpo respeita a preferência de privacidade já existente
//     (chat.notifyPreview, via a.chatPreviewEnabled()): o corpo fica visível no
//     Action Center e na tela de bloqueio;
//   - a entrega pode chegar DUAS vezes (processo dono do NATS emite o estado
//     completo e a UI companion recebe o mesmo estado por IPC; além disso o
//     JetStream reentrega e a reconciliação reemite). A dedupe por chave de
//     mensagem + o debounce de rajada tornam qualquer duplicata inofensiva —
//     inclusive CONCORRENTE: cada evento vira uma goroutine (a.safeGo) e o send
//     é uma chamada COM/PowerShell de dezenas de ms, então duas reemissões em
//     curto intervalo se sobrepõem. Por isso a chave é RESERVADA dentro do mutex
//     ANTES do send (com rollback no erro), como em deliverChatNotification.

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"discovery/app/services/locale"
	"discovery/app/supportchat"
)

const (
	// supportChatMessageNotificationID identifica o toast de mensagem recebida.
	// O mesmo ID volta no callback de clique (OnNotificationResponse) — é por ele
	// que o handler de chat_notifications.go sabe abrir a aba do suporte.
	supportChatMessageNotificationID = "discovery.supportchat.message"

	// supportChatMessageDebounce absorve a RAJADA do atendente (várias mensagens
	// em sequência): o usuário só precisa de um aviso para voltar ao chat.
	supportChatMessageDebounce = 3 * time.Second

	// supportChatMessageFreshness corta mensagens ANTIGAS: o JetStream reentrega
	// o backlog depois de um restart e um toast de algo de horas atrás seria
	// enganoso (o chat já mostra o histórico completo).
	supportChatMessageFreshness = 10 * time.Minute
)

// shouldNotifySupportChatMessage decide se uma mensagem recebida deve notificar.
//
// Só o estado da JANELA importa: com ela oculta (tray), minimizada ou sem foco o
// usuário não está vendo a conversa. A aba em tela não entra aqui de propósito —
// ver o cabeçalho do arquivo.
func shouldNotifySupportChatMessage(state chatWindowState) bool {
	return !state.Visible || state.Minimised || !state.Focused
}

// supportChatMessageFromSupport informa se a mensagem veio do ATENDENTE.
//
// O servidor usa "support"/"enduser"/"system" (ver supportchat/service.go); o
// EqualFold cobre variações de caixa sem criar uma tabela de sinônimos.
func supportChatMessageFromSupport(authorKind string) bool {
	return strings.EqualFold(strings.TrimSpace(authorKind), "support")
}

// supportChatMessageKey monta a chave de deduplicação da mensagem.
//
// A mesma mensagem pode chegar várias vezes com identificadores diferentes: o
// eco canônico do servidor troca o id otimista pelo persistido. Por isso a
// preferência é ClientMessageID (idempotência do emissor, preservado nos dois
// lados), depois ID, depois o número de sequência e, por fim, um par
// CreatedAt+corpo como última rede.
func supportChatMessageKey(sessionID string, m supportchat.Message) string {
	base := strings.TrimSpace(sessionID) + "|"
	if id := strings.TrimSpace(m.ClientMessageID); id != "" {
		return base + "cid:" + id
	}
	if id := strings.TrimSpace(m.ID); id != "" {
		return base + "id:" + id
	}
	if m.SequenceNumber > 0 {
		return base + "seq:" + strconv.FormatInt(m.SequenceNumber, 10)
	}
	return base + "raw:" + strings.TrimSpace(m.CreatedAt) + "|" + m.Body
}

// latestSupportChatMessage devolve a ÚLTIMA mensagem do atendente do estado.
//
// Varre do fim para o começo: o transcript sempre tem a mensagem mais nova no
// final e um estado com histórico completo não pode notificar algo antigo. O
// segundo retorno é false quando não há nenhuma mensagem do suporte — caso
// normal de um estado "waiting" (convite) ou de um snapshot sem transcript.
func latestSupportChatMessage(state supportchat.State) (supportchat.Message, bool) {
	for i := len(state.Messages) - 1; i >= 0; i-- {
		if supportChatMessageFromSupport(state.Messages[i].AuthorKind) {
			return state.Messages[i], true
		}
	}
	return supportchat.Message{}, false
}

// supportChatMessageFresh informa se a mensagem é recente o bastante para virar
// toast.
//
// CreatedAt vazio ou não parseável devolve TRUE de propósito: os formatos
// conhecidos são RFC3339/RFC3339Nano e o usuário NÃO pode perder uma mensagem
// real só porque o relógio/campo veio estranho. O corte só vale para uma data
// claramente antiga.
func supportChatMessageFresh(createdAt string, now time.Time) bool {
	raw := strings.TrimSpace(createdAt)
	if raw == "" {
		return true
	}
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return true
	}
	return now.Sub(at) <= supportChatMessageFreshness
}

// supportChatMessageNotificationText monta título/corpo localizados do toast.
//
// pt-BR é o padrão (mesma convenção de locale.DetectPreferredLocale) e en-US é o
// único outro idioma tratado, seguindo o restante do produto. O texto passa por
// neutralizeToastInterpolation porque o fallback do PowerShell do wintoast embute
// o XML num here-string que interpola $var/$(comando) — e aqui a origem é texto
// digitado por outra pessoa.
func supportChatMessageNotificationText(authorName, body, lang string, includePreview bool) (string, string) {
	english := strings.EqualFold(strings.TrimSpace(lang), "en-US")
	name := strings.TrimSpace(authorName)
	preview := ""
	if includePreview {
		preview = chatResponsePreview(body)
	}

	var title, text string
	if english {
		title = "New support message"
		if name != "" {
			title = "New message from " + name
		}
		if preview != "" {
			text = preview
		} else {
			text = "Open the Support Chat to read the message."
		}
	} else {
		title = "Nova mensagem do suporte"
		if name != "" {
			title = "Nova mensagem de " + name
		}
		if preview != "" {
			text = preview
		} else {
			text = "Abra o Chat do Suporte para ver a mensagem."
		}
	}
	return neutralizeToastInterpolation(title), neutralizeToastInterpolation(text)
}

// openSupportChatFromNotification traz a janela principal para a frente e abre a
// aba do Chat do Suporte.
//
// O backend não conhece a view ativa: executa o helper exposto pelo frontend
// (window.__discoveryShowSupportChat em app-support-chat.js), o mesmo caminho
// usado pelo convite em app-init.js.
func (a *App) openSupportChatFromNotification() {
	if a == nil {
		return
	}
	a.ShowMainWindow()
	if a.mainWindow != nil {
		a.mainWindow.ExecJS("window.__discoveryShowSupportChat && window.__discoveryShowSupportChat();")
	}
}

// maybeNotifySupportChatMessage é o gancho chamado quando o estado do chat de
// suporte muda (standalone, no closure Emit do serviço) e quando ele chega do
// serviço por IPC (modo companion).
//
// Precede a decisão de janela com as mesmas guardas do chat de IA: sem serviço
// nativo, sem ServiceStartup concluído, em modo serviço (não há UI local) ou
// durante o shutdown não faz sentido notificar.
func (a *App) maybeNotifySupportChatMessage(state supportchat.State) {
	if a == nil || a.nativeNotifications == nil {
		return
	}
	if !a.nativeNotificationsStarted.Load() {
		return
	}
	if a.RuntimeFlags.ServiceMode {
		return
	}
	if a.QuitRequested.Load() {
		return
	}
	msg, ok := latestSupportChatMessage(state)
	if !ok {
		return
	}
	if !supportChatMessageFresh(msg.CreatedAt, time.Now()) {
		// Replay antigo (backlog do JetStream após restart): o chat já mostra o
		// histórico; um toast de agora induziria o usuário a erro.
		return
	}

	sessionID := strings.TrimSpace(state.SessionID)
	includePreview := a.chatPreviewEnabled()
	// O estado REAL da janela é lido DENTRO da goroutine: os getters do Wails são
	// InvokeSync e bloqueariam a thread principal se este método fosse chamado
	// nela (o Emit do serviço pode rodar na main thread em alguns caminhos).
	a.safeGo(func() {
		var windowState chatWindowState
		if a.mainWindow == nil {
			// Janela ainda não criada (autostart no tray + criação preguiçosa):
			// nada está em tela, então a notificação DEVE sair.
			windowState = chatWindowState{Visible: false, Minimised: true, Focused: false}
		} else {
			windowState = chatWindowState{
				Visible:   a.mainWindow.IsVisible(),
				Minimised: a.mainWindow.IsMinimised(),
				Focused:   a.mainWindow.IsFocused(),
			}
		}
		a.deliverSupportChatMessageNotification(sessionID, msg, windowState, includePreview, a.nativeNotifications.SendNotification)
	})
}

// deliverSupportChatMessageNotification aplica decisão + dedupe + debounce +
// envio e devolve true quando o toast saiu.
//
// O sender é injetado para o teste com fake: application.Window (estado real)
// não é mockável, então o caminho completo é exercitado por aqui — mesma
// estrutura de deliverChatNotification.
func (a *App) deliverSupportChatMessageNotification(
	sessionID string,
	msg supportchat.Message,
	state chatWindowState,
	includePreview bool,
	send func(uiNotificationOptions) error,
) bool {
	if a == nil || send == nil {
		return false
	}

	key := supportChatMessageKey(sessionID, msg)

	a.supportChatNotifyMessageMu.Lock()
	if key == a.supportChatNotifyLastMessage {
		// Reentrega/replay exato da mesma mensagem (ou uma mensagem anterior que
		// já foi absorvida pelo debounce / já estava em tela quando chegou).
		a.supportChatNotifyMessageMu.Unlock()
		return false
	}
	if !shouldNotifySupportChatMessage(state) {
		// Usuário com a janela à vista: ele ESTÁ lendo o chat, então a mensagem
		// conta como vista. Marcar a chave (sem tocar no debounce) evita que um
		// evento posterior que só reemita o estado — nota de sistema, eco do
		// usuário, reconciliação — reprojete esta mensagem ANTIGA num toast
		// quando a janela perder o foco.
		a.supportChatNotifyLastMessage = key
		a.supportChatNotifyMessageMu.Unlock()
		return false
	}
	if !a.supportChatNotifyLastMessageAt.IsZero() && time.Since(a.supportChatNotifyLastMessageAt) < supportChatMessageDebounce {
		// Rajada do atendente: o primeiro toast já chamou o usuário de volta.
		// Marca TAMBÉM a chave absorvida: a mesma mensagem reentregue depois do
		// debounce (replay do JetStream, reemissão de estado) não pode gerar um
		// toast tardio de algo que o usuário já viu na rajada.
		a.supportChatNotifyLastMessage = key
		a.supportChatNotifyMessageMu.Unlock()
		return false
	}

	// RESERVA a chave e o timestamp DENTRO do mutex, ANTES do send: o send é uma
	// chamada COM/PowerShell de dezenas de ms e duas entregas CONCORRENTES da
	// mesma mensagem passariam as duas pela checagem acima (TOCTOU) e gerariam
	// dois toasts. prevKey/prevAt guardam o estado para o rollback do erro.
	prevKey, prevAt := a.supportChatNotifyLastMessage, a.supportChatNotifyLastMessageAt
	a.supportChatNotifyLastMessage = key
	a.supportChatNotifyLastMessageAt = time.Now()
	a.supportChatNotifyMessageMu.Unlock()

	title, body := supportChatMessageNotificationText(msg.AuthorName, msg.Body, locale.DetectPreferredLocale(), includePreview)
	opts := uiNotificationOptions{
		ID:    supportChatMessageNotificationID,
		Title: title,
		Body:  body,
		Data: map[string]interface{}{
			"kind":      "supportchat.message",
			"sessionId": sessionID,
		},
		// ThreadID não é usado pelo mesmo motivo do Chat IA: no backend Windows
		// ele vira um caption visível e o header gerado não preenche o atributo
		// obrigatório "arguments" do toast.
	}
	if iconURL := a.ensureNotificationIcon(); iconURL != "" {
		opts.Attachments = []uiNotificationAttachment{
			{Path: iconURL, Type: "appLogoOverride"},
		}
	}

	if err := send(opts); err != nil {
		// ROLLBACK da reserva: um erro (ex.: caminho COM do wintoast) libera nova
		// tentativa em vez de "queimar" a mensagem. Restaura o par anterior — que
		// normalmente está vazio — para não deixar a chave gravada nem consumir o
		// debounce de uma entrega que não saiu.
		a.supportChatNotifyMessageMu.Lock()
		a.supportChatNotifyLastMessage = prevKey
		a.supportChatNotifyLastMessageAt = prevAt
		a.supportChatNotifyMessageMu.Unlock()
		a.Logs.Append("[supportchat] aviso: envio nativo retornou erro (toast pode ter saído pelo fallback do PowerShell): " + err.Error())
		return false
	}

	// A reserva feita antes do send já é a marca definitiva: nada a gravar aqui.
	return true
}

// supportChatStateFromIPCPayload reconstrói um supportchat.State a partir do
// payload IPC de "supportchat:state".
//
// O contrato do pipe espalha os campos do evento no próprio payload (ver
// buildIPCEventPayload) — o caminho normal é o mapa direto, mas o valor cru sob
// ipcEventRawKey também é aceito porque o evento pode ser emitido com um único
// argumento. As json tags de supportchat.State batem com os nomes do payload
// (camelCase), então o round-trip JSON é o conversor mais barato e tolerante.
//
// Devolve false quando status ou sessionId estão ausentes: um snapshot sem
// sessão (ex.: limpeza local) não tem mensagem para notificar.
func supportChatStateFromIPCPayload(payload map[string]any) (supportchat.State, bool) {
	var empty supportchat.State
	if payload == nil {
		return empty, false
	}
	source := payload
	if raw, ok := payload[ipcEventRawKey].(map[string]any); ok {
		source = raw
	}
	if supportChatField(source, "status") == "" || supportChatField(source, "sessionId") == "" {
		return empty, false
	}
	raw, err := json.Marshal(source)
	if err != nil {
		return empty, false
	}
	var state supportchat.State
	if err := json.Unmarshal(raw, &state); err != nil {
		return empty, false
	}
	return state, true
}
