//go:build windows

package app

import (
	"syscall"
	"unsafe"
)

const (
	wdaExcludeFromCapture = 0x00000011
	smCxScreen            = 0
	swpHudFlags           = 0x0001 | 0x0010 | 0x0040 // SWP_NOSIZE | SWP_NOACTIVATE | SWP_SHOWWINDOW
)

var (
	user32Rec                  = syscall.NewLazyDLL("user32.dll")
	procSetWindowDisplayAff    = user32Rec.NewProc("SetWindowDisplayAffinity")
	procGetSystemMetricsRec    = user32Rec.NewProc("GetSystemMetrics")
	procSetWindowPosRec        = user32Rec.NewProc("SetWindowPos")
	procSystemParametersInfoW  = user32Rec.NewProc("SystemParametersInfoW")
)

type hudWorkAreaRect struct {
	Left, Top, Right, Bottom int32
}

// excludeWindowFromCapture oculta o HUD flutuante da captura de tela no Windows
// (WDA_EXCLUDEFROMCAPTURE) para que o usuário veja e arraste sem gravá-lo no GIF.
func excludeWindowFromCapture(win uiWindow) {
	if win == nil {
		return
	}
	hwnd := uintptr(win.NativeWindow())
	if hwnd == 0 {
		return
	}
	_, _, _ = procSetWindowDisplayAff.Call(hwnd, uintptr(wdaExcludeFromCapture))
}

// positionRecordingHudWindow posiciona a barra flutuante no topo central da área útil.
func positionRecordingHudWindow(win uiWindow, hudWidth int) {
	if win == nil {
		return
	}
	hwnd := uintptr(win.NativeWindow())
	if hwnd == 0 {
		return
	}
	var wa hudWorkAreaRect
	const spiGetWorkArea = 0x0030
	ret, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	x := 400
	y := 16
	if ret != 0 && wa.Right > wa.Left {
		x = int(wa.Left) + (int(wa.Right-wa.Left)-hudWidth)/2
		y = int(wa.Top) + 16
	} else {
		screenW, _, _ := procGetSystemMetricsRec.Call(smCxScreen)
		if screenW > uintptr(hudWidth) {
			x = (int(screenW) - hudWidth) / 2
		}
	}
	_, _, _ = procSetWindowPosRec.Call(hwnd, hwndTopMost, uintptr(x), uintptr(y), 0, 0, uintptr(swpHudFlags))
}
