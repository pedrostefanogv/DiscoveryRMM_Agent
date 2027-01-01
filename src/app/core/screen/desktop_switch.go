//go:build windows

package screen

// Desktop switch detection (base: MeshAgent kvm.c CheckDesktopSwitch).
//
// Quando o desktop ativo muda (tela de logon, lock screen, prompt UAC/secure
// desktop), a captura GDI/DXGI pode continuar retornando o desktop antigo ou
// falhar. O padrão do MeshAgent é: a cada iteração do loop de captura, abrir o
// input desktop (OpenInputDesktop), anexar o thread a ele (SetThreadDesktop) e
// comparar o nome do desktop (GetUserObjectInformationA). Se mudou → o caller
// força um refresh (novo frame completo).

import (
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procOpenInputDesktop          = user32DLL.NewProc("OpenInputDesktop")
	procGetThreadDesktop          = user32DLL.NewProc("GetThreadDesktop")
	procCloseDesktop              = user32DLL.NewProc("CloseDesktop")
	procSetThreadDesktop          = user32DLL.NewProc("SetThreadDesktop")
	procGetUserObjectInformationW = user32DLL.NewProc("GetUserObjectInformationW")
)

const (
	UOI_NAME                 = 2
	desktopSwitchCheckWindow = 250 * time.Millisecond
	maxTrackedDesktopThreads = 64
)

type threadDesktopState struct {
	name      string
	checkedAt time.Time
}

var (
	threadDesktopMu     sync.Mutex
	threadDesktopStates = make(map[uint32]threadDesktopState)
)

// CheckDesktopSwitch anexa o thread atual ao input desktop ativo e retorna
// true quando o desktop mudou desde a última chamada DESTE THREAD (ex.:
// usuário travou a tela, UAC apareceu, voltou para o desktop Default).
//
// Otimização: usa GetCurrentThreadId() + janela de throttle (250ms) em vez de
// runtime.Stack() + 3 syscalls Win32 em todo frame e todo mousemove.
func CheckDesktopSwitch() (bool, error) {
	tid := windows.GetCurrentThreadId()
	now := time.Now()

	threadDesktopMu.Lock()
	prev, loaded := threadDesktopStates[tid]
	threadDesktopMu.Unlock()
	if loaded && now.Sub(prev.checkedAt) < desktopSwitchCheckWindow {
		return false, nil
	}

	h, _, callErr := procOpenInputDesktop.Call(
		0, // dwFlags
		0, // fInherit
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.GENERIC_EXECUTE, // dwDesiredAccess
	)
	if h == 0 {
		return false, fmt.Errorf("OpenInputDesktop falhou: %v", callErr)
	}
	defer procCloseDesktop.Call(h)

	// Nome do desktop (WCHAR[]) em buffer na stack (zero alocação no heap).
	var buf [256]uint16
	var needed uint32
	ok, _, _ := procGetUserObjectInformationW.Call(
		h,
		UOI_NAME,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if ok == 0 {
		return false, fmt.Errorf("GetUserObjectInformationW falhou")
	}
	name := windows.UTF16ToString(buf[:])

	// Só chama SetThreadDesktop se o desktop atual do thread diferir do input
	// desktop ativo. Em threads com janela/hook já no desktop "Default",
	// SetThreadDesktop falha com ERROR_BUSY ("The requested resource is in use").
	curDesktop, _, _ := procGetThreadDesktop.Call(uintptr(tid))
	needSet := true
	if curDesktop != 0 {
		var curBuf [256]uint16
		var curNeeded uint32
		if okCur, _, _ := procGetUserObjectInformationW.Call(
			curDesktop,
			UOI_NAME,
			uintptr(unsafe.Pointer(&curBuf[0])),
			uintptr(len(curBuf)*2),
			uintptr(unsafe.Pointer(&curNeeded)),
		); okCur != 0 {
			curName := windows.UTF16ToString(curBuf[:])
			if strings.EqualFold(curName, name) {
				needSet = false
			}
		}
	}
	if needSet {
		if ret, _, setErr := procSetThreadDesktop.Call(h); ret == 0 {
			// Atualiza timestamp para respeitar throttle de 250ms e evitar spam de log.
			threadDesktopMu.Lock()
			threadDesktopStates[tid] = threadDesktopState{name: name, checkedAt: now}
			threadDesktopMu.Unlock()
			return false, fmt.Errorf("SetThreadDesktop falhou: %v", setErr)
		}
	}

	threadDesktopMu.Lock()
	if len(threadDesktopStates) >= maxTrackedDesktopThreads {
		for k, v := range threadDesktopStates {
			if now.Sub(v.checkedAt) > 30*time.Second {
				delete(threadDesktopStates, k)
			}
		}
	}
	prev, loaded = threadDesktopStates[tid]
	threadDesktopStates[tid] = threadDesktopState{name: name, checkedAt: now}
	threadDesktopMu.Unlock()

	if !loaded {
		return false, nil
	}
	return prev.name != name, nil
}

// CurrentDesktopName retorna o nome do input desktop ativo (diagnóstico).
func CurrentDesktopName() string {
	h, _, _ := procOpenInputDesktop.Call(0, 0,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.GENERIC_EXECUTE)
	if h == 0 {
		return ""
	}
	defer procCloseDesktop.Call(h)
	buf := make([]uint16, 256)
	var needed uint32
	ok, _, _ := procGetUserObjectInformationW.Call(
		h, UOI_NAME,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)),
	)
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// IsSecureDesktop indica se o input desktop ativo é um desktop seguro —
// tela de logon ("Winlogon"), lock screen ou prompt UAC ("Winlogon" ou
// nomes como "Winlogon"/"Screen-saver"). Nestes desktops a Desktop
// Duplication API (DXGI) NÃO entrega conteúdo confiável (frames congelados,
// timeout eterno ou preto) — o MeshAgent usa captura GDI pura por isso.
// O caller usa isso para trocar o capturer DXGI→GDI enquanto o desktop
// seguro estiver ativo.
func IsSecureDesktop() bool {
	name := strings.ToLower(CurrentDesktopName())
	if name == "" {
		// Sem input desktop acessível (ex.: sessão 0) — assume seguro para
		// forçar GDI, que é o caminho que funciona via BitBlt no desktop
		// anexado por SetThreadDesktop.
		return true
	}
	// "default" é o desktop normal do usuário. Qualquer outro nome
	// (winlogon, screen-saver, etc.) é um desktop seguro.
	return name != "default"
}
