//go:build windows

package screen

import (
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// ── DISPLAYCONFIG_SDR_WHITE_LEVEL ──
//
// O DWM compõe o desktop HDR em scRGB FP16 linear, onde 1.0 = 80 nits.
// Conteúdo SDR é composto no nível de "Brilho do conteúdo SDR" escolhido pelo
// usuário: com 160 nits, um #FFFFFF SDR vale 2.0 no frame capturado. Esses
// dados vêm de DISPLAYCONFIG_SDR_WHITE_LEVEL (winuser/wingdi): multiplicador
// de 80 nits vezes 1000 (2000 = 160 nits). Sem essa normalização, todo o
// conteúdo SDR aparece lavado/estourado no captura HDR→SDR.
//
// As funções abaixo espelham os structs do Windows SDK 10.0.26100 (wingdi.h)
// e são chamadas uma vez na criação do capturer.

const (
	qdcOnlyActivePaths                   = 0x00000002
	displayConfigErrorInsufficientBuffer = 122
	displayConfigGetSourceName           = 1
	displayConfigGetSDRWhiteLevel        = 11
	displayConfigPathActive              = 0x00000001

	// sizeof(DISPLAYCONFIG_MODE_INFO) no SDK x64/x86: header 16 + união 48.
	// Só o buffer é alocado; o conteúdo dele não é interpretado aqui.
	displayConfigModeInfoSize = 64
)

type displayConfigLUID struct {
	LowPart  uint32
	HighPart int32
}

type displayConfigDeviceInfoHeader struct {
	Type      uint32
	Size      uint32
	AdapterID displayConfigLUID
	ID        uint32
}

type displayConfigRational struct {
	Numerator   uint32
	Denominator uint32
}

type displayConfigPathSourceInfo struct {
	AdapterID   displayConfigLUID
	ID          uint32
	ModeInfoIdx uint32
	StatusFlags uint32
}

type displayConfigPathTargetInfo struct {
	AdapterID        displayConfigLUID
	ID               uint32
	ModeInfoIdx      uint32
	OutputTechnology uint32
	Rotation         uint32
	Scaling          uint32
	RefreshRate      displayConfigRational
	ScanLineOrdering uint32
	TargetAvailable  int32
	StatusFlags      uint32
}

type displayConfigPathInfo struct {
	SourceInfo displayConfigPathSourceInfo
	TargetInfo displayConfigPathTargetInfo
	Flags      uint32
}

type displayConfigSourceDeviceName struct {
	Header            displayConfigDeviceInfoHeader
	ViewGdiDeviceName [32]uint16
}

type displayConfigSDRWhiteLevel struct {
	Header        displayConfigDeviceInfoHeader
	SDRWhiteLevel uint32
}

var (
	procGetDisplayConfigBufferSizes = syscall.NewLazyDLL("user32.dll").NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig          = syscall.NewLazyDLL("user32.dll").NewProc("QueryDisplayConfig")
	procDisplayConfigGetDeviceInfo  = syscall.NewLazyDLL("user32.dll").NewProc("DisplayConfigGetDeviceInfo")
)

// querySDRWhiteLevel devolve o valor cru de DISPLAYCONFIG_SDR_WHITE_LEVEL do
// monitor cujo nome GDI é deviceName (ex.: `\\.\DISPLAY1`). Retorna 0 quando a
// API não está disponível, o monitor não é encontrado ou o valor é inválido;
// o chamador usa 80 nits nesse caso.
func querySDRWhiteLevel(deviceName string) uint32 {
	deviceName = strings.TrimSpace(deviceName)
	if deviceName == "" {
		return 0
	}

	// A lista de caminhos pode mudar entre as duas chamadas; em
	// ERROR_INSUFFICIENT_BUFFER, refaz a consulta com os contadores novos.
	for attempt := 0; attempt < 2; attempt++ {
		var pathCount, modeCount uint32
		status, _, _ := procGetDisplayConfigBufferSizes.Call(qdcOnlyActivePaths,
			uintptr(unsafe.Pointer(&pathCount)), uintptr(unsafe.Pointer(&modeCount)))
		if status != 0 || pathCount == 0 {
			return 0
		}

		paths := make([]displayConfigPathInfo, pathCount)
		modes := make([]byte, int(modeCount)*displayConfigModeInfoSize)
		var modePtr uintptr
		if len(modes) > 0 {
			modePtr = uintptr(unsafe.Pointer(&modes[0]))
		}
		status, _, _ = procQueryDisplayConfig.Call(qdcOnlyActivePaths,
			uintptr(unsafe.Pointer(&pathCount)), uintptr(unsafe.Pointer(&paths[0])),
			uintptr(unsafe.Pointer(&modeCount)), modePtr,
			uintptr(0))
		runtime.KeepAlive(paths)
		runtime.KeepAlive(modes)
		if uint32(status) == displayConfigErrorInsufficientBuffer {
			continue
		}
		if status != 0 {
			return 0
		}

		n := int(pathCount)
		if n > len(paths) {
			n = len(paths)
		}
		for i := 0; i < n; i++ {
			p := &paths[i]
			if p.Flags&displayConfigPathActive == 0 {
				continue
			}

			var srcName displayConfigSourceDeviceName
			srcName.Header.Type = displayConfigGetSourceName
			srcName.Header.Size = uint32(unsafe.Sizeof(srcName))
			srcName.Header.AdapterID = p.SourceInfo.AdapterID
			srcName.Header.ID = p.SourceInfo.ID
			r, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&srcName)))
			runtime.KeepAlive(p)
			if r != 0 {
				continue
			}
			if !strings.EqualFold(syscall.UTF16ToString(srcName.ViewGdiDeviceName[:]), deviceName) {
				continue
			}

			var white displayConfigSDRWhiteLevel
			white.Header.Type = displayConfigGetSDRWhiteLevel
			white.Header.Size = uint32(unsafe.Sizeof(white))
			white.Header.AdapterID = p.TargetInfo.AdapterID
			white.Header.ID = p.TargetInfo.ID
			r, _, _ = procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&white)))
			runtime.KeepAlive(p)
			if r != 0 {
				return 0
			}
			return white.SDRWhiteLevel
		}
		return 0
	}
	return 0
}
