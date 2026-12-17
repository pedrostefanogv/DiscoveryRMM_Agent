package app

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stubLazyShowWindow implementa os métodos de uiWindow chamados por
// ShowMainWindow / raiseWindowToFront / FitWindowToWorkArea.
type stubLazyShowWindow struct {
	uiWindow
	showCalls atomic.Int32
}

func (s *stubLazyShowWindow) SetAlwaysOnTop(bool)           {}
func (s *stubLazyShowWindow) IsMinimised() bool               { return false }
func (s *stubLazyShowWindow) UnMinimise()                     {}
func (s *stubLazyShowWindow) Show()                           { s.showCalls.Add(1) }
func (s *stubLazyShowWindow) Focus()                          {}
func (s *stubLazyShowWindow) IsFocused() bool                 { return true }
func (s *stubLazyShowWindow) NativeWindow() uintptr           { return 0 }
func (s *stubLazyShowWindow) GetScreen() (*uiScreen, error)   { return nil, nil }
func (s *stubLazyShowWindow) Flash(bool)                      {}

// TestEnsureMainWindowReentrantSameThreadDoesNotDeadlock garante que uma
// chamada reentrante a ensureMainWindow na UI main thread (como um segundo
// evento de wndProc disparado durante o message pump do WebView2) devolve
// errMainWindowCreationReentrant imediatamente em vez de entrar em deadlock no
// loop de espera, permitindo que a chamada externa conclua a criação.
func TestEnsureMainWindowReentrantSameThreadDoesNotDeadlock(t *testing.T) {
	prev := currentOSThreadID
	currentOSThreadID = func() uint32 { return 4242 }
	t.Cleanup(func() { currentOSThreadID = prev })

	a := &App{}
	a.mainThreadTID.Store(4242)
	wantWin := &fakeChatWindow{}
	reentrantErrCh := make(chan error, 1)

	a.SetWindowFactory(func() uiWindow {
		_, err := a.ensureMainWindow()
		reentrantErrCh <- err
		return wantWin
	})

	done := make(chan struct{})
	var outerWin uiWindow
	var outerErr error
	go func() {
		outerWin, outerErr = a.ensureMainWindow()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ensureMainWindow entrou em deadlock na reentrância na main thread")
	}

	if outerErr != nil {
		t.Fatalf("ensureMainWindow externo falhou: %v", outerErr)
	}
	if outerWin != wantWin {
		t.Fatalf("ensureMainWindow devolveu janela %v, quer %v", outerWin, wantWin)
	}

	reentrantErr := <-reentrantErrCh
	if !errors.Is(reentrantErr, errMainWindowCreationReentrant) {
		t.Fatalf("chamada reentrante devolveu %v, quer errMainWindowCreationReentrant", reentrantErr)
	}
}

// TestEnsureMainWindowWorkerSameThreadIDDoesNotFalsePositive garante que duas
// goroutines worker rodando na mesma thread OS (diferente de mainThreadTID)
// NÃO disparam falso positivo de reentrância: a segunda aguarda a criação e
// recebe a janela publicada.
func TestEnsureMainWindowWorkerSameThreadIDDoesNotFalsePositive(t *testing.T) {
	prev := currentOSThreadID
	currentOSThreadID = func() uint32 { return 7777 }
	t.Cleanup(func() { currentOSThreadID = prev })

	a := &App{}
	a.mainThreadTID.Store(4242)
	wantWin := &fakeChatWindow{}
	inFactory := make(chan struct{})
	releaseFactory := make(chan struct{})

	var calls atomic.Int32
	a.SetWindowFactory(func() uiWindow {
		calls.Add(1)
		close(inFactory)
		<-releaseFactory
		return wantWin
	})

	firstDone := make(chan struct{})
	var firstWin uiWindow
	var firstErr error
	go func() {
		firstWin, firstErr = a.ensureMainWindow()
		close(firstDone)
	}()

	<-inFactory

	secondDone := make(chan struct{})
	var secondWin uiWindow
	var secondErr error
	go func() {
		secondWin, secondErr = a.ensureMainWindow()
		close(secondDone)
	}()

	time.Sleep(100 * time.Millisecond)
	close(releaseFactory)

	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("primeira chamada ensureMainWindow não concluiu")
	}
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("segunda chamada ensureMainWindow não concluiu")
	}

	if firstErr != nil || secondErr != nil {
		t.Fatalf("erros inesperados: first=%v second=%v", firstErr, secondErr)
	}
	if firstWin != wantWin || secondWin != wantWin {
		t.Fatalf("janelas divergentes: first=%v second=%v want=%v", firstWin, secondWin, wantWin)
	}
	if calls.Load() != 1 {
		t.Fatalf("factory chamada %d vezes, quer 1", calls.Load())
	}
}

// TestEnsureMainWindowConcurrentDifferentThreadsWaits garante que chamadores
// em threads OS distintas continuam aguardando a criação em curso e recebem
// a mesma janela publicada, sem criar uma segunda instância.
func TestEnsureMainWindowConcurrentDifferentThreadsWaits(t *testing.T) {
	prev := currentOSThreadID
	var seq atomic.Uint32
	currentOSThreadID = func() uint32 { return seq.Add(1) }
	t.Cleanup(func() { currentOSThreadID = prev })

	a := &App{}
	wantWin := &fakeChatWindow{}
	inFactory := make(chan struct{})
	releaseFactory := make(chan struct{})

	var calls atomic.Int32
	a.SetWindowFactory(func() uiWindow {
		calls.Add(1)
		close(inFactory)
		<-releaseFactory
		return wantWin
	})

	firstDone := make(chan struct{})
	var firstWin uiWindow
	var firstErr error
	go func() {
		firstWin, firstErr = a.ensureMainWindow()
		close(firstDone)
	}()

	<-inFactory

	secondDone := make(chan struct{})
	var secondWin uiWindow
	var secondErr error
	go func() {
		secondWin, secondErr = a.ensureMainWindow()
		close(secondDone)
	}()

	time.Sleep(100 * time.Millisecond)
	close(releaseFactory)

	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("primeira chamada ensureMainWindow não concluiu")
	}
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("segunda chamada ensureMainWindow não concluiu")
	}

	if firstErr != nil || secondErr != nil {
		t.Fatalf("erros inesperados: first=%v second=%v", firstErr, secondErr)
	}
	if firstWin != wantWin || secondWin != wantWin {
		t.Fatalf("janelas divergentes: first=%v second=%v want=%v", firstWin, secondWin, wantWin)
	}
	if calls.Load() != 1 {
		t.Fatalf("factory chamada %d vezes, quer 1", calls.Load())
	}
}

// TestShowMainWindowConcurrentLazyCreation garante que chamadas concorrentes a
// ShowMainWindow (como clique + duplo-clique no tray) não geram corrida de dados
// em a.mainWindow e exibem a janela criada uma única vez.
func TestShowMainWindowConcurrentLazyCreation(t *testing.T) {
	a := &App{}
	win := &stubLazyShowWindow{}
	var factoryCalls atomic.Int32
	a.SetWindowFactory(func() uiWindow {
		factoryCalls.Add(1)
		time.Sleep(30 * time.Millisecond)
		return win
	})

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.ShowMainWindow()
		}()
	}
	wg.Wait()

	if factoryCalls.Load() != 1 {
		t.Fatalf("factory chamada %d vezes, quer 1", factoryCalls.Load())
	}
	if win.showCalls.Load() != 4 {
		t.Fatalf("Show() chamado %d vezes, quer 4", win.showCalls.Load())
	}
}
