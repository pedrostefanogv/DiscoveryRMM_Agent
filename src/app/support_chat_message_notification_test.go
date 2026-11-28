package app

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"discovery/app/supportchat"
)

func TestShouldNotifySupportChatMessage(t *testing.T) {
	cases := []struct {
		name  string
		state chatWindowState
		want  bool
	}{
		{name: "oculta no tray", state: chatWindowState{Visible: false, Focused: false}, want: true},
		{name: "minimizada", state: chatWindowState{Visible: true, Minimised: true, Focused: true}, want: true},
		{name: "sem foco", state: chatWindowState{Visible: true, Focused: false}, want: true},
		{name: "visivel e focada", state: chatWindowState{Visible: true, Focused: true}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldNotifySupportChatMessage(tc.state); got != tc.want {
				t.Fatalf("shouldNotifySupportChatMessage(%+v) = %t, esperado %t", tc.state, got, tc.want)
			}
		})
	}
}

func TestSupportChatMessageFromSupport(t *testing.T) {
	for _, kind := range []string{"support", "Support", "SUPPORT", " support "} {
		if !supportChatMessageFromSupport(kind) {
			t.Fatalf("authorKind %q deveria ser do atendente", kind)
		}
	}
	for _, kind := range []string{"enduser", "EndUser", "System", "system", ""} {
		if supportChatMessageFromSupport(kind) {
			t.Fatalf("authorKind %q NAO pode notificar", kind)
		}
	}
}

func TestLatestSupportChatMessage(t *testing.T) {
	state := supportchat.State{SessionID: "s1", Messages: []supportchat.Message{
		{ID: "1", AuthorKind: "enduser", Body: "minha mensagem"},
		{ID: "2", AuthorKind: "support", Body: "primeira do atendente"},
		{ID: "3", AuthorKind: "system", Body: "nota de sistema"},
		{ID: "4", AuthorKind: "Support", Body: "ultima do atendente"},
	}}
	got, ok := latestSupportChatMessage(state)
	if !ok || got.ID != "4" {
		t.Fatalf("esperado a ultima do atendente (id 4), got ok=%t msg=%+v", ok, got)
	}

	if _, ok := latestSupportChatMessage(supportchat.State{SessionID: "s1"}); ok {
		t.Fatal("estado sem mensagens nao pode devolver mensagem")
	}
	if _, ok := latestSupportChatMessage(supportchat.State{Messages: []supportchat.Message{
		{ID: "1", AuthorKind: "enduser"},
		{ID: "2", AuthorKind: "system"},
	}}); ok {
		t.Fatal("sem mensagem do atendente nao pode devolver mensagem")
	}
}

func TestSupportChatMessageKeyPriority(t *testing.T) {
	// ClientMessageID tem prioridade: e a chave de idempotencia preservada no
	// eco canonico do servidor.
	got := supportChatMessageKey("s1", supportchat.Message{ClientMessageID: "local-1", ID: "canonica", SequenceNumber: 7})
	if !strings.HasPrefix(got, "s1|") || !strings.Contains(got, "cid:local-1") {
		t.Fatalf("chave inesperada: %q", got)
	}
	// Sem ClientMessageID cai para o ID persistido.
	got = supportChatMessageKey("s1", supportchat.Message{ID: "canonica", SequenceNumber: 7})
	if !strings.Contains(got, "id:canonica") {
		t.Fatalf("chave inesperada: %q", got)
	}
	// Sem IDs cai para a sequencia.
	got = supportChatMessageKey("s1", supportchat.Message{SequenceNumber: 7})
	if !strings.Contains(got, "seq:7") {
		t.Fatalf("chave inesperada: %q", got)
	}
	// Sem nada: CreatedAt+corpo, ainda estavel entre reentregas.
	msg := supportchat.Message{Body: "corpo", CreatedAt: "2026-11-28T15:00:00Z"}
	got = supportChatMessageKey("s1", msg)
	if !strings.Contains(got, "raw:2026-11-28T15:00:00Z|corpo") {
		t.Fatalf("chave inesperada: %q", got)
	}
	if got != supportChatMessageKey("s1", msg) {
		t.Fatal("a chave precisa ser estavel para a mesma mensagem")
	}
}

func TestSupportChatMessageFresh(t *testing.T) {
	now := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	if !supportChatMessageFresh(now.Format(time.RFC3339), now) {
		t.Fatal("mensagem de agora deveria ser fresca")
	}
	if !supportChatMessageFresh("", now) {
		t.Fatal("CreatedAt vazio deveria ser tratado como fresco")
	}
	if !supportChatMessageFresh("nao-e-data", now) {
		t.Fatal("CreatedAt invalido deveria ser tratado como fresco")
	}
	if supportChatMessageFresh(now.Add(-30*time.Minute).Format(time.RFC3339), now) {
		t.Fatal("mensagem de 30min atras NAO pode notificar (replay do JetStream)")
	}
}

// supportNotifySender captura os toasts entregues e permite forcar erro.
//
// O contador e protegido por mutex porque a entrega roda em goroutines (o
// caminho real e a.safeGo + send COM/PowerShell): sem isso o teste de
// concorrencia acusaria DATA RACE no proprio fake em vez do defeito.
type supportNotifySender struct {
	mu   sync.Mutex
	sent []uiNotificationOptions
	err  error
	// delay alarga o send (que no caminho real e uma chamada COM/PowerShell de
	// dezenas de ms): assim as entregas concorrentes chegam na checagem de dedupe
	// enquanto a primeira ainda esta enviando, exercitando o TOCTOU do D1.
	delay time.Duration
	// entered conta quantas entregas alcancaram o send (sob o mesmo mutex).
	entered int
}

func (s *supportNotifySender) send(opts uiNotificationOptions) error {
	s.mu.Lock()
	s.entered++
	s.sent = append(s.sent, opts)
	delay := s.delay
	err := s.err
	s.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	return err
}

// count devolve quantos toasts foram entregues.
func (s *supportNotifySender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

// enteredCount devolve quantas entregas alcancaram o send.
func (s *supportNotifySender) enteredCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entered
}

func supportNotifySupportMessage(id string) supportchat.Message {
	return supportchat.Message{
		ID:         id,
		AuthorKind: "support",
		AuthorName: "Ana",
		Body:       "Bom dia, o chamado segue em analise.",
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
}

func TestDeliverSupportChatMessageNotification(t *testing.T) {
	a := NewApp(AppStartupOptions{})

	// (a) janela visivel e focada: nao envia nada.
	focused := chatWindowState{Visible: true, Focused: true}
	sender := &supportNotifySender{}
	if a.deliverSupportChatMessageNotification("s1", supportNotifySupportMessage("m1"), focused, true, sender.send) {
		t.Fatal("com a janela focada nao deveria notificar")
	}
	if len(sender.sent) != 0 {
		t.Fatalf("esperado 0 envios, got %d", len(sender.sent))
	}

	// (b) janela oculta: envia 1 vez, com ID/kind corretos.
	hidden := chatWindowState{Visible: false, Focused: false}
	if !a.deliverSupportChatMessageNotification("s1", supportNotifySupportMessage("m2"), hidden, true, sender.send) {
		t.Fatal("com a janela oculta deveria notificar")
	}
	if len(sender.sent) != 1 {
		t.Fatalf("esperado 1 envio, got %d", len(sender.sent))
	}
	opts := sender.sent[0]
	if opts.ID != supportChatMessageNotificationID {
		t.Fatalf("ID inesperado: %q", opts.ID)
	}
	if kind, _ := opts.Data["kind"].(string); kind != "supportchat.message" {
		t.Fatalf("kind inesperado: %+v", opts.Data)
	}
	if sessionID, _ := opts.Data["sessionId"].(string); sessionID != "s1" {
		t.Fatalf("sessionId inesperado: %+v", opts.Data)
	}
	if opts.ThreadID != "" {
		t.Fatalf("ThreadID nao deve ser usado: %q", opts.ThreadID)
	}
	if !strings.Contains(opts.Body, "chamado segue em analise") {
		t.Fatalf("corpo deveria conter o preview: %q", opts.Body)
	}
	if !strings.Contains(opts.Title, "Ana") {
		t.Fatalf("titulo deveria citar o atendente: %q", opts.Title)
	}

	// (c) reentrega da MESMA mensagem: nao envia de novo.
	if a.deliverSupportChatMessageNotification("s1", supportNotifySupportMessage("m2"), hidden, true, sender.send) {
		t.Fatal("reentrega da mesma mensagem deveria ser suprimida")
	}
	if len(sender.sent) != 1 {
		t.Fatalf("esperado 1 envio apos dedupe, got %d", len(sender.sent))
	}

	// (d) mensagem NOVA: passa assim que o debounce expira.
	a.supportChatNotifyMessageMu.Lock()
	a.supportChatNotifyLastMessageAt = time.Now().Add(-supportChatMessageDebounce - time.Second)
	a.supportChatNotifyMessageMu.Unlock()
	if !a.deliverSupportChatMessageNotification("s1", supportNotifySupportMessage("m3"), hidden, true, sender.send) {
		t.Fatal("mensagem nova apos o debounce deveria notificar")
	}
	if len(sender.sent) != 2 {
		t.Fatalf("esperado 2 envios, got %d", len(sender.sent))
	}
}

// TestDeliverSupportChatMessageNotificationErrorReleasesRetry garante que uma
// falha de envio NAO marca a mensagem: a proxima tentativa volta a sair.
func TestDeliverSupportChatMessageNotificationErrorReleasesRetry(t *testing.T) {
	a := NewApp(AppStartupOptions{})
	hidden := chatWindowState{Visible: false, Focused: false}
	msg := supportNotifySupportMessage("m1")

	failing := &supportNotifySender{err: errors.New("envio indisponivel")}
	if a.deliverSupportChatMessageNotification("s1", msg, hidden, true, failing.send) {
		t.Fatal("envio com erro deveria devolver false")
	}
	a.supportChatNotifyMessageMu.Lock()
	marked := a.supportChatNotifyLastMessage
	a.supportChatNotifyMessageMu.Unlock()
	if marked != "" {
		t.Fatalf("falha de envio nao pode marcar a mensagem: %q", marked)
	}

	// Mesma mensagem de novo, agora com sucesso: precisa sair.
	sender := &supportNotifySender{}
	if !a.deliverSupportChatMessageNotification("s1", msg, hidden, true, sender.send) {
		t.Fatal("apos falha, a mensagem deveria ser tentada de novo")
	}
	if len(sender.sent) != 1 {
		t.Fatalf("esperado 1 envio, got %d", len(sender.sent))
	}
}

func TestMaybeNotifySupportChatMessageNilSafe(t *testing.T) {
	var nilApp *App
	nilApp.maybeNotifySupportChatMessage(supportchat.State{SessionID: "s1", Messages: []supportchat.Message{
		supportNotifySupportMessage("m1"),
	}})

	a := NewApp(AppStartupOptions{})
	// Sem servico nativo registrado: nao envia e nao panica.
	a.maybeNotifySupportChatMessage(supportchat.State{SessionID: "s1", Messages: []supportchat.Message{
		supportNotifySupportMessage("m1"),
	}})

	// Sem sender injetado tambem nao entrega.
	if a.deliverSupportChatMessageNotification("s1", supportNotifySupportMessage("m1"), chatWindowState{}, true, nil) {
		t.Fatal("sender nil nao pode entregar")
	}
}

func TestSetNativeNotificationsNilSafeOnSupportMessage(t *testing.T) {
	a := NewApp(AppStartupOptions{})
	a.SetNativeNotifications(nil)
	a.openSupportChatFromNotification()
}

func TestSupportChatMessageNotificationText(t *testing.T) {
	title, body := supportChatMessageNotificationText("Ana", "Bom dia!", "pt-BR", true)
	if title != "Nova mensagem de Ana" || body != "Bom dia!" {
		t.Fatalf("pt-BR inesperado: %q / %q", title, body)
	}
	title, body = supportChatMessageNotificationText("", "Hello!", "en-US", true)
	if title != "New support message" || body != "Hello!" {
		t.Fatalf("en-US inesperado: %q / %q", title, body)
	}
	// Sem preview: texto generico e nada do corpo vaza.
	secret := "senha do cofre: hunter2"
	_, body = supportChatMessageNotificationText("Ana", secret, "pt-BR", false)
	if strings.Contains(body, secret) {
		t.Fatalf("corpo sem preview vazou o conteudo: %q", body)
	}
	// Fallback do PowerShell interpola $var/$(comando): o $ precisa ser
	// neutralizado com zero-width space.
	_, body = supportChatMessageNotificationText("Ana", "$(calc)", "pt-BR", true)
	if strings.Contains(body, "$(") {
		t.Fatalf("interpolacao do PowerShell nao foi neutralizada: %q", body)
	}
}

func TestSupportChatStateFromIPCPayload(t *testing.T) {
	payload := map[string]any{
		"name":      supportChatStateEventName,
		"status":    supportchat.StatusActive,
		"sessionId": "s1",
		"messages": []any{
			map[string]any{"id": "m1", "authorKind": "support", "body": "oi"},
		},
	}
	state, ok := supportChatStateFromIPCPayload(payload)
	if !ok || state.SessionID != "s1" || state.Status != supportchat.StatusActive || len(state.Messages) != 1 {
		t.Fatalf("estado inesperado: ok=%t state=%+v", ok, state)
	}
	if !supportChatMessageFromSupport(state.Messages[0].AuthorKind) {
		t.Fatalf("authorKind perdido no round-trip: %+v", state.Messages[0])
	}

	// Valor cru sob ipcEventRawKey (evento emitido com UM argumento).
	raw := map[string]any{ipcEventRawKey: map[string]any{
		"status": supportchat.StatusActive, "sessionId": "s2",
	}}
	if state, ok := supportChatStateFromIPCPayload(raw); !ok || state.SessionID != "s2" {
		t.Fatalf("payload sob ipcEventRawKey deveria ser aceito: ok=%t state=%+v", ok, state)
	}

	if _, ok := supportChatStateFromIPCPayload(nil); ok {
		t.Fatal("payload nil nao pode converter")
	}
	if _, ok := supportChatStateFromIPCPayload(map[string]any{"status": supportchat.StatusActive}); ok {
		t.Fatal("sem sessionId nao pode converter")
	}
}

// TestDeliverSupportChatMessageNotificationConcurrentSameMessage cobre o D1:
// entregas CONCORRENTES da MESMA mensagem nao podem gerar mais de um toast.
// Antes da correcao a chave era gravada so DEPOIS do send, fora do mutex, e
// todas as goroutines passavam pela checagem (TOCTOU) e enviavam — o teste
// adversarial do verificador provou "envios=2".
//
// O fake atrasa o send (delay): sem a reserva dentro do mutex isso alarga a
// janela critica e TODAS as 8 goroutines enviam (reproduzido: envios=8). Com a
// reserva, exatamente 1 vence. Roda com -race; o fake e protegido por mutex.
func TestDeliverSupportChatMessageNotificationConcurrentSameMessage(t *testing.T) {
	const goroutines = 8

	a := NewApp(AppStartupOptions{})
	hidden := chatWindowState{Visible: false, Focused: false}
	msg := supportNotifySupportMessage("m1")
	// delay: mantem o vencedor dentro do send enquanto os outros chegam na
	// checagem de dedupe, sem travar ninguem indefinidamente.
	sender := &supportNotifySender{delay: 25 * time.Millisecond}

	results := make([]bool, goroutines)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start // largada simultanea
			results[idx] = a.deliverSupportChatMessageNotification("s1", msg, hidden, true, sender.send)
		}(i)
	}
	close(start)
	wg.Wait()

	sent := sender.count()
	if sent != 1 {
		t.Fatalf("entregas concorrentes da MESMA mensagem -> envios=%d, esperado 1", sent)
	}
	if entered := sender.enteredCount(); entered != 1 {
		t.Fatalf("apenas uma entrega pode alcancar o send, got %d", entered)
	}
	winners := 0
	for _, ok := range results {
		if ok {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("exatamente 1 entrega deve devolver true, got %d", winners)
	}
}

// TestDeliverSupportChatMessageNotificationDebounceDoesNotReToastLater cobre o
// D2: a mensagem absorvida pelo debounce precisa ser marcada. Sem isso, uma
// reentrega da MESMA mensagem depois dos 3s (replay do JetStream, reemissao de
// estado) produzia um toast tardio de algo ja mostrado na rajada.
func TestDeliverSupportChatMessageNotificationDebounceDoesNotReToastLater(t *testing.T) {
	a := NewApp(AppStartupOptions{})
	hidden := chatWindowState{Visible: false, Focused: false}
	sender := &supportNotifySender{}

	m1 := supportNotifySupportMessage("m1")
	if !a.deliverSupportChatMessageNotification("s1", m1, hidden, true, sender.send) {
		t.Fatal("m1 (primeira da rajada) deveria notificar")
	}
	m2 := supportNotifySupportMessage("m2")
	if a.deliverSupportChatMessageNotification("s1", m2, hidden, true, sender.send) {
		t.Fatal("m2 deveria ser absorvida pelo debounce")
	}
	if sender.count() != 1 {
		t.Fatalf("esperado 1 envio na rajada, got %d", sender.count())
	}

	// Passa o debounce e reentrega m2 (a absorvida): NAO pode notificar. Este e o
	// caso do D2 ("replay da m2 (ja entregue e absorvida) notificou=true"). A
	// marcacao e UM slot (o ultimo evento do estado e sempre a ultima mensagem do
	// atendente, entao a rajada marca a mensagem mais recente — que e justamente a
	// que um replay depois do debounce reprojetaria).
	a.supportChatNotifyMessageMu.Lock()
	a.supportChatNotifyLastMessageAt = time.Now().Add(-supportChatMessageDebounce - time.Second)
	a.supportChatNotifyMessageMu.Unlock()

	if a.deliverSupportChatMessageNotification("s1", m2, hidden, true, sender.send) {
		t.Fatal("m2 absorvida pelo debounce nao pode notificar depois do debounce")
	}
	if sender.count() != 1 {
		t.Fatalf("nenhum envio adicional para B, got %d envios", sender.count())
	}

	// A mensagem NOVA m3 volta a sair normalmente depois do debounce.
	m3 := supportNotifySupportMessage("m3")
	if !a.deliverSupportChatMessageNotification("s1", m3, hidden, true, sender.send) {
		t.Fatal("mensagem nova apos o debounce deveria notificar")
	}
	if sender.count() != 2 {
		t.Fatalf("esperado 2 envios ao final, got %d", sender.count())
	}
}

// TestDeliverSupportChatMessageNotificationFocusedMarksSeen cobre o D3: a
// mensagem que chegou com a janela VISIVEL E FOCADA (sem toast) e considerada
// VISTA e precisa ser marcada. Sem a marca, qualquer evento posterior que apenas
// reemita o estado (nota de sistema, eco do usuario, reconciliacao) reprojetava
// essa mensagem ANTIGA num toast ao perder o foco.
//
// A marcacao NAO pode bloquear mensagem NOVA: e por chave de mensagem, nao um
// "silencio" — a proxima mensagem do atendente com a janela oculta sai.
func TestDeliverSupportChatMessageNotificationFocusedMarksSeen(t *testing.T) {
	a := NewApp(AppStartupOptions{})
	focused := chatWindowState{Visible: true, Focused: true}
	hidden := chatWindowState{Visible: false, Focused: false}
	sender := &supportNotifySender{}

	m1 := supportNotifySupportMessage("m1")
	if a.deliverSupportChatMessageNotification("s1", m1, focused, true, sender.send) {
		t.Fatal("com a janela visivel e focada nao deveria notificar")
	}
	if sender.count() != 0 {
		t.Fatalf("esperado 0 envios com a janela focada, got %d", sender.count())
	}

	// Evento posterior reemite o estado ja com a janela sem foco: a m1 JA foi
	// vista, nao pode virar toast.
	if a.deliverSupportChatMessageNotification("s1", m1, hidden, true, sender.send) {
		t.Fatal("mensagem ANTIGA ja vista nao pode notificar depois")
	}
	if sender.count() != 0 {
		t.Fatalf("esperado 0 envios apos a reprojecao, got %d", sender.count())
	}

	// Mensagem NOVA com a janela oculta: precisa sair (a marca nao e um silencio).
	m2 := supportNotifySupportMessage("m2")
	if !a.deliverSupportChatMessageNotification("s1", m2, hidden, true, sender.send) {
		t.Fatal("mensagem NOVA com a janela oculta deveria notificar")
	}
	if sender.count() != 1 {
		t.Fatalf("esperado 1 envio da mensagem nova, got %d", sender.count())
	}
}
