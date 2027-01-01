//go:build windows

package screen

import (
	"fmt"
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// ── DXGI Desktop Duplication API ──
//
// Documentação: https://learn.microsoft.com/windows/win32/direct3ddxgi/desktop-dup-api
//
// VTable slots verificados contra Windows SDK 10.0.22621.0 (dxgi.h, dxgi1_2.h, d3d11.h):
//
//   IDXGIFactory1:       7=EnumAdapters, 12=EnumAdapters1, 13=IsCurrent
//   IDXGIAdapter1:       7=EnumOutputs, 8=GetDesc, 10=GetDesc1
//   IDXGIOutput:         7=GetDesc
//   IDXGIOutput1:        22=DuplicateOutput
//   IDXGIOutputDuplication: 8=AcquireNextFrame, 9=GetFrameDirtyRects,
//                          10=GetFrameMoveRects, 14=ReleaseFrame
//     (base 3 = IUnknown QI/AddRef/Release; IDXGIObject ocupa 3..7 = SetPrivateData,
//      SetPrivateDataInterface, GetPrivateData, GetParent, GetDesc — por isso
//      AcquireNextFrame cai em 8. Conferido contra
//      go-d3d/dxgi/dxgi_vtbl.go:134-146, onde GetDesc vem imediatamente antes de
//      AcquireNextFrame, e GetFrameDirtyRects/GetFrameMoveRects logo depois.)
//   ID3D11Device:        3=CreateTexture2D, 4=CreateTexture2D (alternate)
//     — NOTA: slot 5 é CreateBuffer. CreateTexture2D = slot 5 na verdade.
//     — Revisando: ID3D11Device: 0-2(IUnknown), 3-4(VK/private), 5=CreateTexture2D
//   ID3D11DeviceContext: 14=Map, 15=Unmap, 47=CopyResource

// ── COM VTable dispatch ──
// Em COM x64, "this" (interface pointer) DEVE ser o primeiro argumento.
// syscall.SyscallN(fn, this, arg1, arg2, arg3, ...) → fn(this, arg1, ...)
//
// Segurança de ponteiro: interfaces COM são memória nativa (não-GC), então
// converter o ponteiro da interface para unsafe.Pointer é seguro. O analyzer
// unsafeptr reclama da conversão uintptr→Pointer; para manter o padrão limpo,
// recebemos o ponteiro como unsafe.Pointer (não uintptr) e o mantemos vivo
// durante a chamada via runtime.KeepAlive.

func comCall(ptr unsafe.Pointer, slot int, args ...uintptr) (r1, r2 uintptr, err syscall.Errno) {
	// A interface COM é um ponteiro para o ponteiro da vtable (memória nativa,
	// não-GC). Lê o ponteiro da vtable e depois o endereço do slot via unsafe.Add
	// (sem conversão uintptr→Pointer, que o analyzer unsafeptr rejeita).
	vtable := *(*unsafe.Pointer)(ptr)
	fn := *(*uintptr)(unsafe.Add(vtable, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	var stack [16]uintptr
	var all []uintptr
	if 1+len(args) <= len(stack) {
		stack[0] = uintptr(ptr) // this (conversão no último momento)
		copy(stack[1:], args)
		all = stack[:1+len(args)]
	} else {
		all = make([]uintptr, 1+len(args))
		all[0] = uintptr(ptr)
		copy(all[1:], args)
	}
	r1, r2, err = syscall.SyscallN(fn, all...)
	// Mantém ptr vivo até depois da chamada (evita GC durante syscall)
	runtime.KeepAlive(ptr)
	return
}

func comRelease(ptr unsafe.Pointer) {
	if ptr != nil {
		comCall(ptr, 2)
	}
}

// ── GUIDs ──

type windowsGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	IID_IDXGIFactory1 = windowsGUID{0x770aae78, 0xf26f, 0x4dba, [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	IID_IDXGIOutput1  = windowsGUID{0x00cddea8, 0x939b, 0x4b83, [8]byte{0xa3, 0x40, 0xa6, 0x85, 0x22, 0x66, 0x66, 0xcc}}
	IID_IDXGIOutput5  = windowsGUID{0x80a07424, 0xab52, 0x42eb, [8]byte{0x83, 0x3c, 0x0c, 0x42, 0xfd, 0x28, 0x2d, 0x98}}
)

// ── DLL procs ──

var (
	procCreateDXGIFactory1 = syscall.NewLazyDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	procD3D11CreateDevice  = syscall.NewLazyDLL("d3d11.dll").NewProc("D3D11CreateDevice")
)

// ── VTable slots (verificados) ──

const (
	slotQueryInterface          = 0
	slotFactoryEnumAdapters1    = 12
	slotAdapterEnumOutputs      = 7
	slotOutputGetDesc           = 7
	slotOutput1DuplicateOutput  = 22
	slotOutput5DuplicateOutput1 = 26
	// Os índices abaixo contam a partir do INÍCIO da interface (incluindo os 3
	// de IUnknown), que é como comCall navega a vtable. Confira a ordem real de
	// IDXGIOutputDuplication: GetDesc, AcquireNextFrame, GetFrameDirtyRects,
	// GetFrameMoveRects, GetFramePointerShape, MapDesktopSurface,
	// UnMapDesktopSurface, ReleaseFrame.
	slotDupAcquireNextFrame   = 8
	slotDupGetFrameDirtyRects = 9
	slotDupGetFrameMoveRects  = 10
	slotDupReleaseFrame       = 14
	slotDevCreateTexture2D    = 5
	slotCtxMap                   = 14
	slotCtxUnmap                 = 15
	slotCtxCopySubresourceRegion = 46
	slotCtxCopyResource          = 47
	slotCtxUpdateSubresource     = 48
)

// ── Structs ──

type dxgiOutduplFrameInfo struct {
	LastPresentTime           int64
	LastMouseUpdateTime       int64
	AccumulatedFrames         uint32
	RectsCoalesced            int32
	ProtectedContentMaskedOut int32
	PointerPosition           dxgiOutduplPointerPosition
	TotalMetadataBufferSize   uint32
	PointerShapeBufferSize    uint32
}

type dxgiOutduplPointerPosition struct {
	Position point
	Visible  int32
}

type point struct{ X, Y int32 }

type dxgiOutputDesc struct {
	DeviceName         [32]uint16
	DesktopCoordinates rect
	AttachedToDesktop  int32
	Rotation           uint32
	Monitor            syscall.Handle
}

type rect struct{ Left, Top, Right, Bottom int32 }

// dxgiRect é o RECT do Win32 (mesmo layout de rect). Existe como alias nomeado
// porque GetFrameDirtyRects escreve um ARRAY deste tipo — usar rect direto
// deixaria a intenção menos explícita no ponto de conversão para DirtyRect.
type dxgiRect = rect

// dxgiOutduplMoveRect espelha DXGI_OUTDUPL_MOVE_RECT (SourcePoint + DestinationRect).
type dxgiOutduplMoveRect struct {
	SourcePoint point
	DestRect    rect
}

type d3d11Texture2DDesc struct {
	Width, Height, MipLevels, ArraySize         uint32
	Format                                      uint32
	SampleCount, SampleQuality                  uint32
	Usage, BindFlags, CPUAccessFlags, MiscFlags uint32
}

type d3d11MappedSubresource struct {
	Data       unsafe.Pointer // ponteiro para memória GPU mapeada (não-GC)
	RowPitch   uint32
	DepthPitch uint32
}

// ── Constantes ──

const (
	DXGI_ERROR_WAIT_TIMEOUT   = 0x887A0027
	DXGI_ERROR_ACCESS_LOST    = 0x887A0020
	DXGI_ERROR_DEVICE_REMOVED = 0x887A0005
	DXGI_ERROR_DEVICE_RESET   = 0x887A0007
	DXGI_ERROR_NOT_FOUND      = 0x887A0002
	// DXGI_ERROR_MORE_DATA: GetFrameDirtyRects/GetFrameMoveRects devolvem este
	// HRESULT quando o buffer passado é menor que o necessário, e escrevem em
	// *pRequiredBufferSize o tamanho REAL. É o protocolo de crescimento da API.
	DXGI_ERROR_MORE_DATA = 0x887A000B

	DXGI_FORMAT_B8G8R8A8_UNORM = 87
	DXGI_FORMAT_R8G8B8A8_UNORM = 28

	D3D_DRIVER_TYPE_UNKNOWN  = 0
	D3D_DRIVER_TYPE_HARDWARE = 1
	D3D_DRIVER_TYPE_WARP     = 5
	D3D11_SDK_VERSION        = 7

	D3D11_USAGE_DEFAULT               = 0
	D3D11_USAGE_STAGING               = 3
	D3D11_BIND_SHADER_RESOURCE        = 0x8
	D3D11_BIND_RENDER_TARGET          = 0x20
	D3D11_CREATE_DEVICE_BGRA_SUPPORT  = 0x20
	D3D11_CREATE_DEVICE_VIDEO_SUPPORT = 0x800
	D3D11_CPU_ACCESS_READ             = 0x20000
	D3D11_MAP_READ                    = 1
)

// ── Capturer ──

type dxgiCapturer struct {
	factory, adapter, output, output1  unsafe.Pointer
	duplication, d3dDevice, d3dContext unsafe.Pointer

	width, height    int
	originX, originY int // origem do output no desktop virtual (DesktopCoordinates)
	monitorIndex     int

	// calib resolve a ordem dos canais (RGBA vs BGRA) — ver channel_order.go.
	// A seed é determinística: esta captura CRIA a staging em B8G8R8A8 e força
	// esse formato no DuplicateOutput1, então quando ele aceita (forcedFormat)
	// os bytes são BGRA por construção. No fallback o formato é o nativo do
	// desktop (indefinido) e a calibração por GDI decide.
	calib channelCalibrator

	// forcedFormat: true quando IDXGIOutput5::DuplicateOutput1 aceitou o formato
	// forçado (stagingFormat). Antes essa informação era descartada e o
	// capturer caía no palpite; hoje ela vira seed da ordem de canais.
	forcedFormat bool

	// HDR / Advanced Color: quando o monitor é HDR, captura em scRGB
	// (R16G16B16A16_FLOAT, 8 bytes/px) e o pipeline aplica tone mapping.
	hdr           bool
	colorSpace    uint32
	bytesPerPixel int
	// sdrWhiteLevel é o DISPLAYCONFIG_SDR_WHITE_LEVEL do output (×1000 de 80 nits).
	// Vai no Frame para o tone mapping normalizar o conteúdo SDR corretamente.
	sdrWhiteLevel uint32

	lastResource  unsafe.Pointer
	stagingTex    unsafe.Pointer
	gpuTex        unsafe.Pointer
	stagingMapped bool

	// ── Dirty rects de HARDWARE (Fase 6, 2026-11-20) ──
	//
	// A duplicação já sabe ONDE a tela mudou (GetFrameDirtyRects). Esses rects
	// eram descartados: o pipeline só aproveitava o "mudou/não mudou" implícito
	// no timeout do AcquireNextFrame, e como decideFrameKind exige len(rects)>0
	// para entrar em tile-mode, TODO frame saía como JPEG da tela inteira —
	// medido em produção a 3440x1440 (~5 MP recomprimidos por quadro).
	//
	// dirtyBuf é o buffer de RECT nativo reutilizado entre frames (a API cresce
	// a lista via DXGI_ERROR_MORE_DATA, então guardamos a capacidade).
	// rectsFrame é a tradução para DirtyRect em coordenadas do frame, válida até
	// o próximo AcquireNextFrame (mesmo contrato do Frame.Data).
	dirtyBuf       []dxgiRect
	moveBuf        []dxgiOutduplMoveRect
	rectsFrame     []DirtyRect
	dirtyOnlyFrame []DirtyRect
	moveRectsFrame []MoveRect

	// lastHadMetadata registra se o último frame trouxe metadados de dirty rect.
	// TotalMetadataBufferSize==0 significa "sem informação de região" (o DXGI
	// não rastreou) — nesse caso devolvemos nil e o pipeline manda frame
	// completo, que é o comportamento seguro.
	lastHadMetadata bool

	// firstFrameDelivered indica que pelo menos um frame integral já foi
	// copiado para frameBuf e calibrado; a partir daqui atualizações só de
	// cursor (LastPresentTime==0) podem ser descartadas e cópias GPU→CPU podem
	// ser parciais nos dirty rects.
	firstFrameDelivered bool
	// gpuFrameValid indica que c.gpuTex já recebeu pelo menos um frame válido
	// em VRAM (usado para não descartar o 1º frame zero-copy e para re-encodar
	// em pedidos de keyframe com tela estática).
	gpuFrameValid bool

	// frameBuf é reutilizado entre frames (otimização de churn de GC: antes
	// era um make([]byte, w*h*bpp) por frame — ~8 MB SDR / ~16 MB HDR @1080p
	// a 30fps). c.mu protege o acesso; o consumidor copia antes do próximo
	// acquire (mesmo contrato dos demais capturers).
	frameBuf            []byte
	forceFullCopy       atomic.Bool
	realDxgiFrames      atomic.Int64
	consecutiveTimeouts atomic.Int32

	mu     sync.Mutex
	closed bool
}

// ForceFullFrame garante que o próximo AcquireNextFrame copie a textura inteira
// da GPU em vez de apenas os dirty rects (usado em pedidos de keyframe).
func (c *dxgiCapturer) ForceFullFrame() {
	c.forceFullCopy.Store(true)
}

// isDXGIAccessLostHR informa se o HRESULT indica perda de duplicação/device DXGI.
func isDXGIAccessLostHR(hr uintptr) bool {
	switch uint32(hr) {
	case DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_DEVICE_REMOVED, DXGI_ERROR_DEVICE_RESET:
		return true
	}
	return false
}

// selectDXGIStagingFormat devolve o DXGI_FORMAT da textura staging conforme o
// modo HDR efetivo (após negociação do DuplicateOutput1/fallback).
func selectDXGIStagingFormat(hdr bool) uint32 {
	if hdr {
		return DXGI_FORMAT_R16G16B16A16_FLOAT
	}
	return DXGI_FORMAT_B8G8R8A8_UNORM
}

func NewDXGICapturer(monitorIndex int) (Capturer, error) {
	runtime.LockOSThread()
	c := &dxgiCapturer{monitorIndex: monitorIndex}

	// 1. CreateDXGIFactory1
	hr, _, _ := procCreateDXGIFactory1.Call(
		uintptr(unsafe.Pointer(&IID_IDXGIFactory1)),
		uintptr(unsafe.Pointer(&c.factory)),
	)
	if hr != 0 {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("CreateDXGIFactory1: HRESULT 0x%X", uint32(hr))
	}

	// 2 & 3. Enumera outputs em todos os adaptadores DXGI (suporte a multi-GPU /
	// notebooks híbridos iGPU+dGPU) até localizar o índice monitorIndex.
	curOutIdx := 0
	for adapterIdx := uint32(0); ; adapterIdx++ {
		var adapter unsafe.Pointer
		hr, _, _ = comCall(c.factory, slotFactoryEnumAdapters1, uintptr(adapterIdx), uintptr(unsafe.Pointer(&adapter)))
		if hr != 0 || adapter == nil {
			break
		}
		found := false
		for outIdx := uint32(0); ; outIdx++ {
			var out unsafe.Pointer
			ohr, _, _ := comCall(adapter, slotAdapterEnumOutputs, uintptr(outIdx), uintptr(unsafe.Pointer(&out)))
			if ohr != 0 || out == nil {
				break
			}
			if curOutIdx == monitorIndex {
				c.adapter = adapter
				c.output = out
				found = true
				break
			}
			comRelease(out)
			curOutIdx++
		}
		if found {
			break
		}
		comRelease(adapter)
	}
	if c.adapter == nil || c.output == nil {
		comRelease(c.factory)
		c.factory = nil
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("EnumOutputs(%d): monitor não encontrado nos adaptadores DXGI (total=%d)", monitorIndex, curOutIdx)
	}

	// 4. QueryInterface IDXGIOutput1
	hr, _, _ = comCall(c.output, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IDXGIOutput1)), uintptr(unsafe.Pointer(&c.output1)))
	if hr != 0 || c.output1 == nil {
		comRelease(c.output)
		comRelease(c.adapter)
		comRelease(c.factory)
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("QI IDXGIOutput1: HRESULT 0x%X", uint32(hr))
	}

	// 5. GetDesc — resolução
	var desc dxgiOutputDesc
	_, _, _ = comCall(c.output, slotOutputGetDesc, uintptr(unsafe.Pointer(&desc)))
	c.width = int(desc.DesktopCoordinates.Right - desc.DesktopCoordinates.Left)
	c.height = int(desc.DesktopCoordinates.Bottom - desc.DesktopCoordinates.Top)
	// Origem do output no desktop virtual FÍSICO: DesktopCoordinates.Left/Top
	// (pode ser negativo com monitores à esquerda/acima do primário). Consumido
	// pelo InputController para mapear o mouse (frame → desktop → 0..65535).
	c.originX = int(desc.DesktopCoordinates.Left)
	c.originY = int(desc.DesktopCoordinates.Top)
	if c.width <= 0 {
		c.width = 1920
	}
	if c.height <= 0 {
		c.height = 1080
	}

	// 5b. Detecta Advanced Color / HDR (IDXGIOutput6::GetDesc1).
	// Se o monitor é HDR, capturamos em scRGB (R16G16B16A16_FLOAT) e o
	// pipeline aplica tone mapping HDR→SDR. Caso contrário, BGRA 8-bit.
	ac, _ := DetectAdvancedColor(monitorIndex)
	c.hdr = ac != nil && ac.IsHDR
	c.colorSpace = 0
	c.bytesPerPixel = 4
	if c.hdr {
		c.colorSpace = ac.ColorSpace
		c.bytesPerPixel = 8
		c.sdrWhiteLevel = ac.SDRWhiteLevel
		if c.sdrWhiteLevel > 0 {
			log.Printf("[screen] HDR ativo no monitor %d: %s; SDRWhiteLevel=%d (%.0f nits)",
				monitorIndex, ac.ColorSpaceName, c.sdrWhiteLevel, float64(c.sdrWhiteLevel)*80.0/1000.0)
		} else {
			log.Printf("[screen] HDR ativo no monitor %d: %s; SDR white level indisponível — tone map usa 80 nits",
				monitorIndex, ac.ColorSpaceName)
		}
	}

	// 6. D3D11CreateDevice no MESMO adaptador do output (pAdapter != nil exige
	// D3D_DRIVER_TYPE_UNKNOWN = 0). Garante compatibilidade em setups multi-GPU.
	var d3dDevice, d3dContext unsafe.Pointer
	var fl uint32
	devFlags := uintptr(D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT)
	hr, _, _ = procD3D11CreateDevice.Call(
		uintptr(c.adapter), uintptr(D3D_DRIVER_TYPE_UNKNOWN),
		uintptr(0), devFlags, uintptr(0), uintptr(0),
		uintptr(D3D11_SDK_VERSION),
		uintptr(unsafe.Pointer(&d3dDevice)),
		uintptr(unsafe.Pointer(&fl)),
		uintptr(unsafe.Pointer(&d3dContext)),
	)
	if hr != 0 {
		hr, _, _ = procD3D11CreateDevice.Call(
			uintptr(c.adapter), uintptr(D3D_DRIVER_TYPE_UNKNOWN),
			uintptr(0), uintptr(0), uintptr(0), uintptr(0),
			uintptr(D3D11_SDK_VERSION),
			uintptr(unsafe.Pointer(&d3dDevice)),
			uintptr(unsafe.Pointer(&fl)),
			uintptr(unsafe.Pointer(&d3dContext)),
		)
	}
	if hr != 0 {
		hr, _, _ = procD3D11CreateDevice.Call(
			uintptr(0), uintptr(D3D_DRIVER_TYPE_WARP),
			uintptr(0), uintptr(0), uintptr(0), uintptr(0),
			uintptr(D3D11_SDK_VERSION),
			uintptr(unsafe.Pointer(&d3dDevice)),
			uintptr(unsafe.Pointer(&fl)),
			uintptr(unsafe.Pointer(&d3dContext)),
		)
	}
	if hr != 0 || d3dDevice == nil || d3dContext == nil {
		comRelease(c.output1)
		comRelease(c.output)
		comRelease(c.adapter)
		comRelease(c.factory)
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("D3D11CreateDevice: HRESULT 0x%X", uint32(hr))
	}
	c.d3dDevice = d3dDevice
	c.d3dContext = d3dContext

	// 7. DuplicateOutput1 via IDXGIOutput5 com formato forçado ANTES de criar a
	// textura staging: se DuplicateOutput1 falhar em monitor HDR e cair para o
	// fallback SDR (c.hdr = false), a staging precisa nascer em B8G8R8A8_UNORM
	// (e não R16G16B16A16_FLOAT, o que causava CopyResource silencioso → tela preta).
	var supportedFormats [1]uint32
	supportedFormats[0] = selectDXGIStagingFormat(c.hdr)
	var output5 unsafe.Pointer
	qiHr, _, _ := comCall(c.output, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IDXGIOutput5)), uintptr(unsafe.Pointer(&output5)))
	if qiHr == 0 && output5 != nil {
		hr, _, _ = comCall(output5, slotOutput5DuplicateOutput1,
			uintptr(c.d3dDevice),
			uintptr(0), // Flags
			uintptr(1), // SupportedFormatsCount
			uintptr(unsafe.Pointer(&supportedFormats[0])),
			uintptr(unsafe.Pointer(&c.duplication)),
		)
		comRelease(output5)
	} else {
		hr = 1 // força fallback para DuplicateOutput (IDXGIOutput1)
	}
	if hr == 0 && c.duplication != nil {
		// DuplicateOutput1 aceitou o formato forçado: a duplicação entrega
		// exatamente stagingFormat (BGRA em SDR).
		c.forcedFormat = true
	} else {
		// Fallback: DuplicateOutput (formato nativo) — se o desktop for
		// R8G8B8A8, as cores podem ficar invertidas, mas é melhor que falhar.
		hr, _, _ = comCall(c.output1, slotOutput1DuplicateOutput, uintptr(c.d3dDevice), uintptr(unsafe.Pointer(&c.duplication)))
		c.forcedFormat = false
		// Se caiu no fallback, o formato pode não ser o esperado — desativa HDR
		// para não interpretar bytes errados.
		if c.hdr {
			c.hdr = false
			c.colorSpace = 0
			c.bytesPerPixel = 4
		}
	}
	if hr != 0 || c.duplication == nil {
		comRelease(c.d3dContext)
		comRelease(c.d3dDevice)
		comRelease(c.output1)
		comRelease(c.output)
		comRelease(c.adapter)
		comRelease(c.factory)
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("DuplicateOutput1: HRESULT 0x%X", uint32(hr))
	}

	// 8. CreateTexture2D staging com o formato EFETIVO após negociação HDR/SDR.
	stagingFormat := selectDXGIStagingFormat(c.hdr)
	sd := d3d11Texture2DDesc{
		Width: uint32(c.width), Height: uint32(c.height),
		MipLevels: 1, ArraySize: 1,
		Format:      stagingFormat,
		SampleCount: 1, SampleQuality: 0,
		Usage:     D3D11_USAGE_STAGING,
		BindFlags: 0, CPUAccessFlags: D3D11_CPU_ACCESS_READ, MiscFlags: 0,
	}
	hr, _, _ = comCall(c.d3dDevice, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&sd)), 0, uintptr(unsafe.Pointer(&c.stagingTex)))
	if hr != 0 || c.stagingTex == nil {
		comRelease(c.duplication)
		comRelease(c.d3dContext)
		comRelease(c.d3dDevice)
		comRelease(c.output1)
		comRelease(c.output)
		comRelease(c.adapter)
		comRelease(c.factory)
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("CreateTexture2D staging: HRESULT 0x%X", uint32(hr))
	}

	// 9. Ordem de canais determinística + cache do processo.
	// A staging foi criada em stagingFormat e o DuplicateOutput1 o aceitou
	// (forcedFormat) ⇒ os bytes são exatamente stagingFormat ⇒ BGRA (SDR).
	// No fallback o formato é o NATIVO do desktop (indefinido) ⇒ seed
	// desconhecida e a calibração por GDI decide. Antes desta mudança o padrão
	// era cego (BGRA/RGBA) e a cor errada ia para a tela até a calibração
	// concluir (incidente de 2026-10-29).
	seed := ChannelOrderUnknown
	if c.forcedFormat && !c.hdr {
		seed = ChannelOrderBGRA
	}
	c.calib = newChannelCalibratorWithKey(
		channelOrderCacheKey("dxgi-manual", monitorIndex, c.width, c.height), seed)

	return c, nil
}

// ChannelOrderPending informa se a ordem dos canais (R↔B) ainda não foi
// decidida — o loop de captura segura a publicação até o gate.
func (c *dxgiCapturer) ChannelOrderPending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.calib.Resolved()
}

// ChannelOrderName devolve a ordem efetiva atual, para log de diagnóstico.
// c.mu: a ordem é escrita por apply() dentro de AcquireNextFrame.
func (c *dxgiCapturer) ChannelOrderName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calib.Order().String() + " (" + c.calib.SeedFrom() + ")"
}

func (c *dxgiCapturer) AcquireNextFrame() (*Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil, fmt.Errorf("capturador fechado")
	}

	var fi dxgiOutduplFrameInfo
	var res unsafe.Pointer

	// Timeout curto (16ms) no 1º frame ou pedido de keyframe evita esperar 200ms
	// antes do snapshot GDI quando a tela está parada ou em VM sem DWM present.
	timeoutMs := uintptr(200)
	if !c.firstFrameDelivered || c.forceFullCopy.Load() {
		timeoutMs = 16
	}
	hr, _, _ := comCall(c.duplication, slotDupAcquireNextFrame,
		timeoutMs,
		uintptr(unsafe.Pointer(&fi)),
		uintptr(unsafe.Pointer(&res)),
	)

	if uint32(hr) == DXGI_ERROR_WAIT_TIMEOUT {
		c.consecutiveTimeouts.Add(1)
		// Garante 1º frame imediato em desktop 100% estático (evita deadlock
		// quando o viewer pede keyframe antes de qualquer Present do DWM).
		if !c.firstFrameDelivered || c.forceFullCopy.Load() {
			if gdiFrame, gerr := c.captureFirstFrameGDI(); gerr == nil {
				c.forceFullCopy.Store(false)
				c.firstFrameDelivered = true
				c.rectsFrame = nil
				c.dirtyOnlyFrame = nil
				c.moveRectsFrame = nil
				c.lastHadMetadata = false
				return gdiFrame, nil
			}
		}
		return nil, ErrNoNewFrame
	}
	if isDXGIAccessLostHR(hr) {
		return nil, fmt.Errorf("%w: HRESULT 0x%X", ErrDXGIAccessLost, uint32(hr))
	}
	if hr != 0 {
		return nil, fmt.Errorf("AcquireNextFrame: HRESULT 0x%X", uint32(hr))
	}
	if res == nil {
		return nil, fmt.Errorf("desktopResource nulo")
	}

	c.lastResource = res

	// Quando apenas o cursor de hardware atualizou (LastPresentTime == 0 e sem
	// metadados de pixels sujos), não há mudança de imagem na tela: com cursor
	// separado (.cursor em 60Hz), descartar evita copiar e comprimir a tela
	// inteira a cada movimento do mouse.
	if c.firstFrameDelivered && fi.LastPresentTime == 0 && fi.TotalMetadataBufferSize == 0 {
		c.releaseLocked()
		return nil, ErrNoNewFrame
	}

	// ── Dirty rects de HARDWARE (Fase 6, 2026-11-20) ──
	//
	// A duplicação já respondeu ONDE a tela mudou — de graça, junto do frame
	// que ela acabou de entregar. Antes esta informação era descartada e o
	// pipeline ficava com rects=nil, o que desliga o tile-mode (decideFrameKind
	// exige len(rects)>0) e faz TODO frame sair como JPEG da tela inteira.
	// Medido em produção a 3440x1440: ~5 MP recomprimidos por quadro mesmo
	// quando só o cursor se moveu.
	//
	// TotalMetadataBufferSize==0 significa que o DXGI não rastreou regiões
	// neste frame (acontece após mode change, por exemplo). Nesse caso deixamos
	// rectsFrame nil — o chamador trata como "frame completo", que é seguro.
	c.captureDirtyRectsLocked(&fi)

	// CopyResource exige ID3D11Resource/ID3D11Texture2D, não IDXGIResource:
	// sem QueryInterface o D3D11 descarta a cópia em silêncio e a staging fica preta.
	var desktopTex unsafe.Pointer
	hr, _, _ = comCall(res, slotQueryInterface, uintptr(unsafe.Pointer(&IID_ID3D11Texture2D)), uintptr(unsafe.Pointer(&desktopTex)))
	if hr != 0 || desktopTex == nil {
		c.releaseLocked()
		return nil, fmt.Errorf("QI ID3D11Texture2D: HRESULT 0x%X", uint64(hr))
	}

	partialCopy := !c.forceFullCopy.Load() &&
		c.firstFrameDelivered &&
		c.calib.Verified() &&
		!c.hdr &&
		len(c.rectsFrame) > 0 &&
		DirtyRectsCoverage(c.rectsFrame, c.width, c.height) < 0.85
	if !partialCopy {
		c.forceFullCopy.Store(false)
		comCall(c.d3dContext, slotCtxCopyResource, uintptr(c.stagingTex), uintptr(desktopTex))
	} else {
		// Otimização nativa D3D11: copia da VRAM para a staging APENAS os
		// dirty rects via CopySubresourceRegion (slot 46), evitando copiar
		// ~19,8 MB (3440x1440) inteiros quando só uma pequena região mudou.
		for _, r := range c.rectsFrame {
			x0 := max(0, r.X)
			y0 := max(0, r.Y)
			x1 := min(c.width, r.X+r.Width)
			y1 := min(c.height, r.Y+r.Height)
			if x1 <= x0 || y1 <= y0 {
				continue
			}
			box := d3d11Box{
				Left:   uint32(x0),
				Top:    uint32(y0),
				Front:  0,
				Right:  uint32(x1),
				Bottom: uint32(y1),
				Back:   1,
			}
			comCall(c.d3dContext, slotCtxCopySubresourceRegion,
				uintptr(c.stagingTex), 0,
				uintptr(x0), uintptr(y0), 0,
				uintptr(desktopTex), 0,
				uintptr(unsafe.Pointer(&box)),
			)
		}
	}
	comRelease(desktopTex)

	// Map: staging → CPU
	var mapped d3d11MappedSubresource
	hr, _, _ = comCall(c.d3dContext, slotCtxMap,
		uintptr(c.stagingTex),
		uintptr(0),
		uintptr(D3D11_MAP_READ),
		uintptr(0), // MapFlags = 0: aguarda CopyResource/CopySubresourceRegion concluir
		uintptr(unsafe.Pointer(&mapped)),
	)
	if hr != 0 {
		c.releaseLocked()
		return nil, fmt.Errorf("Map: HRESULT 0x%X", uint64(hr))
	}
	c.stagingMapped = true

	bpp := c.bytesPerPixel
	bufSize := c.width * c.height * bpp
	// Buffer reutilizável: elimina ~8-16 MB de alocação por frame (otimização
	// de churn de GC). O consumidor copia antes do próximo acquire.
	if cap(c.frameBuf) < bufSize {
		c.frameBuf = make([]byte, bufSize)
		c.firstFrameDelivered = false
		partialCopy = false
	}
	frameData := c.frameBuf[:bufSize]

	if mapped.Data != nil && mapped.RowPitch > 0 {
		// mapped.Data aponta para memória GPU staging (não-GC) — o campo já é
		// unsafe.Pointer, então unsafe.Slice/unsafe.Add operam sem conversão uintptr.
		rowPitch := int(mapped.RowPitch)
		if partialCopy {
			needSwap := c.calib.Order() == ChannelOrderRGBA
			for _, r := range c.rectsFrame {
				x0 := max(0, r.X)
				y0 := max(0, r.Y)
				x1 := min(c.width, r.X+r.Width)
				y1 := min(c.height, r.Y+r.Height)
				if x1 <= x0 || y1 <= y0 {
					continue
				}
				spanBytes := (x1 - x0) * bpp
				for y := y0; y < y1; y++ {
					srcOff := y*rowPitch + x0*bpp
					dstOff := y*c.width*bpp + x0*bpp
					row := unsafe.Add(mapped.Data, uintptr(srcOff))
					dstSlice := frameData[dstOff : dstOff+spanBytes]
					copy(dstSlice, unsafe.Slice((*byte)(row), spanBytes))
					if needSwap {
						swapRB_BGRA(dstSlice)
					}
				}
			}
		} else if rowPitch == c.width*bpp {
			copy(frameData, unsafe.Slice((*byte)(mapped.Data), bufSize))
		} else {
			for y := 0; y < c.height; y++ {
				srcOff := y * rowPitch
				dstOff := y * c.width * bpp
				row := unsafe.Add(mapped.Data, uintptr(srcOff))
				copy(frameData[dstOff:], unsafe.Slice((*byte)(row), c.width*bpp))
			}
		}
	}

	// Unmap
	comCall(c.d3dContext, slotCtxUnmap, uintptr(c.stagingTex), uintptr(0))
	c.stagingMapped = false

	frame := &Frame{
		Data:          frameData,
		Width:         c.width,
		Height:        c.height,
		Stride:        c.width * bpp,
		OriginX:       c.originX,
		OriginY:       c.originY,
		ColorSpace:    c.colorSpace,
		SDRWhiteLevel: c.sdrWhiteLevel,
	}
	if !partialCopy {
		// Normaliza a ordem de canais para BGRA (contrato dos encoders). Quando o
		// DuplicateOutput1 falha e caímos no DuplicateOutput nativo, o formato pode
		// ser R8G8B8A8 — a calibração detecta e corrige em vez de inverter R↔B.
		c.calib.apply(frame)
	}
	c.firstFrameDelivered = true
	c.realDxgiFrames.Add(1)
	c.consecutiveTimeouts.Store(0)
	return frame, nil
}

// Geometry retorna a origem e dimensões do output no desktop virtual físico.
func (c *dxgiCapturer) Geometry() (x, y, w, h int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.originX, c.originY, c.width, c.height
}

func (c *dxgiCapturer) ReleaseFrame() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseLocked()
}

func (c *dxgiCapturer) releaseLocked() {
	if c.stagingMapped {
		comCall(c.d3dContext, slotCtxUnmap, uintptr(c.stagingTex), uintptr(0))
		c.stagingMapped = false
	}
	if c.lastResource != nil {
		comCall(c.duplication, slotDupReleaseFrame) // 0 params
		comRelease(c.lastResource)
		c.lastResource = nil
	}
}

func (c *dxgiCapturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	c.gpuFrameValid = false
	c.releaseLocked()
	for _, p := range []unsafe.Pointer{c.duplication, c.gpuTex, c.stagingTex, c.d3dContext, c.d3dDevice, c.output1, c.output, c.adapter, c.factory} {
		if p != nil {
			comRelease(p)
		}
	}
	c.duplication = nil
	c.gpuTex = nil
	c.stagingTex = nil
	c.d3dContext = nil
	c.d3dDevice = nil
	c.output1 = nil
	c.output = nil
	c.adapter = nil
	c.factory = nil
	runtime.UnlockOSThread()
	return nil
}

// D3D11Device retorna o ponteiro nativo (*ID3D11Device) para compartilhamento zero-copy.
func (c *dxgiCapturer) D3D11Device() uintptr {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.d3dDevice == nil {
		return 0
	}
	return uintptr(c.d3dDevice)
}

// CanZeroCopyGPU informa se o capturer suporta entrega direta de textura D3D11 BGRA.
func (c *dxgiCapturer) CanZeroCopyGPU() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.hdr && c.forcedFormat && c.d3dDevice != nil && c.d3dContext != nil && c.duplication != nil
}

// AcquireNextGPUFrame captura o próximo frame diretamente na textura GPU (VRAM)
// sem staging/Map/memcpy para a CPU.
func (c *dxgiCapturer) AcquireNextGPUFrame() (uintptr, int, int, int, int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return 0, 0, 0, 0, 0, fmt.Errorf("capturer fechado")
	}
	if c.hdr || !c.forcedFormat || c.d3dDevice == nil || c.d3dContext == nil || c.duplication == nil {
		return 0, 0, 0, 0, 0, fmt.Errorf("zero-copy GPU indisponível")
	}

	if c.gpuTex == nil {
		gd := d3d11Texture2DDesc{
			Width: uint32(c.width), Height: uint32(c.height),
			MipLevels: 1, ArraySize: 1,
			Format:      DXGI_FORMAT_B8G8R8A8_UNORM,
			SampleCount: 1, SampleQuality: 0,
			Usage:     D3D11_USAGE_DEFAULT,
			BindFlags: D3D11_BIND_SHADER_RESOURCE | D3D11_BIND_RENDER_TARGET,
		}
		hr, _, _ := comCall(c.d3dDevice, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&gd)), 0, uintptr(unsafe.Pointer(&c.gpuTex)))
		if hr != 0 || c.gpuTex == nil {
			return 0, 0, 0, 0, 0, fmt.Errorf("CreateTexture2D gpuTex: HRESULT 0x%X", uint64(hr))
		}
	}

	c.releaseLocked()

	var fi dxgiOutduplFrameInfo
	var res unsafe.Pointer
	hr, _, _ := comCall(c.duplication, slotDupAcquireNextFrame,
		uintptr(200),
		uintptr(unsafe.Pointer(&fi)),
		uintptr(unsafe.Pointer(&res)),
	)
	if uint32(hr) == DXGI_ERROR_WAIT_TIMEOUT {
		return 0, 0, 0, 0, 0, ErrNoNewFrame
	}
	if isDXGIAccessLostHR(hr) {
		return 0, 0, 0, 0, 0, fmt.Errorf("%w: HRESULT 0x%X", ErrDXGIAccessLost, uint32(hr))
	}
	if hr != 0 || res == nil {
		return 0, 0, 0, 0, 0, fmt.Errorf("AcquireNextFrame: HRESULT 0x%X", uint32(hr))
	}

	// Não descartar o 1º frame zero-copy (nem frames com metadados de pixels sujos)
	// quando LastPresentTime == 0; só descartamos atualizações puras de cursor
	// depois que a textura GPU já recebeu ao menos um frame válido.
	if c.gpuFrameValid && fi.LastPresentTime == 0 && fi.TotalMetadataBufferSize == 0 {
		comCall(c.duplication, slotDupReleaseFrame)
		comRelease(res)
		return 0, 0, 0, 0, 0, ErrNoNewFrame
	}

	var desktopTex unsafe.Pointer
	hr, _, _ = comCall(res, slotQueryInterface, uintptr(unsafe.Pointer(&IID_ID3D11Texture2D)), uintptr(unsafe.Pointer(&desktopTex)))
	if hr != 0 || desktopTex == nil {
		comCall(c.duplication, slotDupReleaseFrame)
		comRelease(res)
		return 0, 0, 0, 0, 0, fmt.Errorf("QI ID3D11Texture2D: HRESULT 0x%X", uint32(hr))
	}

	comCall(c.d3dContext, slotCtxCopyResource, uintptr(c.gpuTex), uintptr(desktopTex))
	// Aplica a máscara do banner diretamente na textura VRAM para manter
	// zero-copy GPU ativo sem vazar o cartão de aviso do operador.
	patchGPUFrameBanner(c.d3dContext, c.gpuTex, c.width, c.height, c.originX, c.originY)
	comRelease(desktopTex)
	comCall(c.duplication, slotDupReleaseFrame)
	comRelease(res)

	c.gpuFrameValid = true
	// Invalida o buffer CPU (frameBuf): se a sessão sair do zero-copy depois
	// (ex.: SuspendVideo, mudança de escala), o próximo AcquireNextFrame CPU
	// fará cópia integral em vez de partialCopy sobre um frameBuf desatualizado.
	c.firstFrameDelivered = false
	c.forceFullCopy.Store(true)

	return uintptr(c.gpuTex), c.width, c.height, c.originX, c.originY, nil
}

// LastGPUFrame devolve a última textura GPU válida já copiada em VRAM sem
// chamar AcquireNextFrame, permitindo atender pedidos de keyframe/IDR em tela
// estática no caminho zero-copy.
func (c *dxgiCapturer) LastGPUFrame() (uintptr, int, int, int, int, bool) {
	if c == nil {
		return 0, 0, 0, 0, 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.gpuFrameValid || c.gpuTex == nil {
		return 0, 0, 0, 0, 0, false
	}
	return uintptr(c.gpuTex), c.width, c.height, c.originX, c.originY, true
}

// ReleaseGPUFrame é no-op porque AcquireNextGPUFrame já executa CopyResource + ReleaseFrame.
func (c *dxgiCapturer) ReleaseGPUFrame() {}

// HasHardwareDirtyRects informa que este capturer decide por HARDWARE se a tela
// mudou: AcquireNextFrame usa IDXGIOutputDuplication com timeout de 200 ms e
// devolve DXGI_ERROR_WAIT_TIMEOUT quando nada mudou (tratado como "sem frame").
// O diff de software do pipeline é redundante aqui — ver
// HardwareDirtyRectsReporter em capturer.go.
func (c *dxgiCapturer) HasHardwareDirtyRects() bool { return true }

// HardwareDirtyRects devolve as regiões alteradas reportadas pela GPU no último
// frame, em coordenadas do FRAME e já recortadas/consolidadas para o protocolo
// de tiles do viewer. Ver DirtyRectsReporter em capturer.go.
//
// Devolve nil quando o DXGI não trouxe metadados de região neste frame — o
// chamador interpreta nil como "frame completo" (nunca como idle: idle chega
// como erro de timeout no AcquireNextFrame).
//
// Contrato de validade: a slice é válida até o próximo AcquireNextFrame.
func (c *dxgiCapturer) HardwareDirtyRects() []DirtyRect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.lastHadMetadata {
		return nil
	}
	return c.rectsFrame
}

// captureDirtyRectsLocked consulta GetFrameDirtyRects e traduz o resultado para
// coordenadas do frame. Chamado com c.mu JÁ travado, entre AcquireNextFrame e
// ReleaseFrame (a API só é válida nessa janela e com um frame adquirido).
//
// IMPORTANTE — não é fatal: qualquer falha aqui é registrada e o capturer segue
// com rectsFrame=nil (frame completo). Perder a otimização é aceitável; derrubar
// a sessão de tela porque o DXGI não quis reportar regiões, não.
func (c *dxgiCapturer) captureDirtyRectsLocked(fi *dxgiOutduplFrameInfo) {
	c.lastHadMetadata = false
	c.rectsFrame = nil
	c.dirtyOnlyFrame = nil
	c.moveRectsFrame = c.moveRectsFrame[:0]

	if fi.TotalMetadataBufferSize == 0 {
		// Sem metadados: o DXGI não rastreou regiões neste frame.
		return
	}

	const rectBytes = int(unsafe.Sizeof(dxgiRect{}))
	const moveBytes = int(unsafe.Sizeof(dxgiOutduplMoveRect{}))

	var raw []DirtyRect

	// 1. Move rects (arrasto de janela / scroll): inclui origem e destino como
	// regiões sujas para o tile-mode atualizar ambas as áreas.
	if len(c.moveBuf) == 0 {
		c.moveBuf = make([]dxgiOutduplMoveRect, 8)
	}
	for attempt := 0; attempt < 4; attempt++ {
		bufBytes := uint32(len(c.moveBuf) * moveBytes)
		var reqBytes uint32
		hr, _, _ := comCall(c.duplication, slotDupGetFrameMoveRects,
			uintptr(bufBytes),
			uintptr(unsafe.Pointer(&c.moveBuf[0])),
			uintptr(unsafe.Pointer(&reqBytes)),
		)
		if uint32(hr) == DXGI_ERROR_MORE_DATA {
			n := (int(reqBytes) + moveBytes - 1) / moveBytes
			if n <= len(c.moveBuf) {
				n = len(c.moveBuf) * 2
			}
			if n > 2048 {
				n = 2048
			}
			c.moveBuf = make([]dxgiOutduplMoveRect, n)
			continue
		}
		if hr == 0 && reqBytes > 0 {
			mCount := int(reqBytes) / moveBytes
			if mCount > len(c.moveBuf) {
				mCount = len(c.moveBuf)
			}
			for i := 0; i < mCount; i++ {
				mv := c.moveBuf[i]
				w := int(mv.DestRect.Right - mv.DestRect.Left)
				h := int(mv.DestRect.Bottom - mv.DestRect.Top)
				if w <= 0 || h <= 0 {
					continue
				}
				srcR := normalizeDXGIRect(int(mv.SourcePoint.X), int(mv.SourcePoint.Y), w, h, c.originX, c.originY, c.width, c.height)
				dstR := normalizeDXGIRect(int(mv.DestRect.Left), int(mv.DestRect.Top), w, h, c.originX, c.originY, c.width, c.height)
				if srcR.X >= 0 && srcR.Y >= 0 && dstR.X >= 0 && dstR.Y >= 0 &&
					srcR.X+w <= c.width && srcR.Y+h <= c.height &&
					dstR.X+w <= c.width && dstR.Y+h <= c.height &&
					(srcR.X != dstR.X || srcR.Y != dstR.Y) {
					c.moveRectsFrame = append(c.moveRectsFrame, MoveRect{
						SrcX:   srcR.X,
						SrcY:   srcR.Y,
						DstX:   dstR.X,
						DstY:   dstR.Y,
						Width:  w,
						Height: h,
					})
				}
				raw = append(raw, srcR, dstR)
			}
		}
		break
	}

	// 2. Dirty rects: API Win32 espera BufferSizeInBytes como 1º parâmetro.
	if len(c.dirtyBuf) == 0 {
		c.dirtyBuf = make([]dxgiRect, 16)
	}
	for attempt := 0; attempt < 4; attempt++ {
		bufBytes := uint32(len(c.dirtyBuf) * rectBytes)
		var requiredBytes uint32
		hr, _, _ := comCall(c.duplication, slotDupGetFrameDirtyRects,
			uintptr(bufBytes),
			uintptr(unsafe.Pointer(&c.dirtyBuf[0])),
			uintptr(unsafe.Pointer(&requiredBytes)),
		)
		if uint32(hr) == DXGI_ERROR_MORE_DATA {
			n := (int(requiredBytes) + rectBytes - 1) / rectBytes
			if n <= len(c.dirtyBuf) {
				n = len(c.dirtyBuf) * 2
			}
			if n > 4096 { // teto de segurança: 4096 RECTs = 64 KB
				n = 4096
			}
			c.dirtyBuf = make([]dxgiRect, n)
			continue
		}
		if hr != 0 {
			// Não fatal — segue com frame completo (ver comentário da função).
			return
		}
		count := int(requiredBytes) / rectBytes
		if count > len(c.dirtyBuf) {
			count = len(c.dirtyBuf)
		}
		var dirtyOnlyRaw []DirtyRect
		for i := 0; i < count; i++ {
			r := c.dirtyBuf[i]
			w := int(r.Right - r.Left)
			h := int(r.Bottom - r.Top)
			if w <= 0 || h <= 0 {
				continue
			}
			nr := normalizeDXGIRect(int(r.Left), int(r.Top), w, h, c.originX, c.originY, c.width, c.height)
			raw = append(raw, nr)
			dirtyOnlyRaw = append(dirtyOnlyRaw, nr)
		}
		if len(dirtyOnlyRaw) > 0 {
			c.dirtyOnlyFrame = CoalesceDirtyRects(dirtyOnlyRaw, c.width, c.height)
		}
		break
	}

	if len(raw) == 0 {
		return
	}

	// Consolida para o que o protocolo do viewer aceita (numRects < 512).
	// Sem isso um arrasto de janela pode gerar centenas de RECTs e o decoder
	// do viewer deixa de reconhecer o payload como tiles.
	c.rectsFrame = CoalesceDirtyRects(raw, c.width, c.height)
	c.lastHadMetadata = len(c.rectsFrame) > 0
}

// normalizeDXGIRect converte um retângulo DXGI para coordenadas locais [0,width)x[0,height).
// A API IDXGIOutputDuplication normalmente já entrega coordenadas locais ao
// output (0..width, 0..height), mesmo em monitores secundários com originX != 0.
// Subtrair originX/originY cegamente descartava todos os rects de monitores
// secundários; só subtraímos quando o retângulo está fora de [0,width)x[0,height)
// e dentro da região do output no desktop virtual.
func normalizeDXGIRect(left, top, w, h, originX, originY, width, height int) DirtyRect {
	if (originX != 0 || originY != 0) &&
		(left < 0 || top < 0 || left+w > width || top+h > height) &&
		left >= originX && top >= originY && left+w <= originX+width && top+h <= originY+height {
		return DirtyRect{
			X:      left - originX,
			Y:      top - originY,
			Width:  w,
			Height: h,
		}
	}
	return DirtyRect{X: left, Y: top, Width: w, Height: h}
}

// HardwareMoveRects retorna as regiões movidas (COPY_RECT) detectadas pelo
// DXGI no último frame adquirido.
func (c *dxgiCapturer) HardwareMoveRects() []MoveRect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.moveRectsFrame) == 0 {
		return nil
	}
	return c.moveRectsFrame
}

// HardwareDirtyRectsWithoutMoves retorna apenas os dirty rects de pixels novos
// (sem duplicar as regiões que já serão copiadas via MoveRects no <canvas>).
func (c *dxgiCapturer) HardwareDirtyRectsWithoutMoves() []DirtyRect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.lastHadMetadata {
		return nil
	}
	return c.dirtyOnlyFrame
}

// captureFirstFrameGDI captura um snapshot completo imediato via GDI quando o
// DXGI retorna WAIT_TIMEOUT antes do primeiro quadro (desktop 100% estático).
func (c *dxgiCapturer) captureFirstFrameGDI() (*Frame, error) {
	gdi, err := NewGDICapturerRegion(c.originX, c.originY, c.width, c.height)
	if err != nil {
		return nil, fmt.Errorf("abrir capturer GDI inicial: %w", err)
	}
	defer gdi.Close()

	src, err := gdi.AcquireNextFrame()
	if err != nil {
		return nil, fmt.Errorf("captura GDI inicial: %w", err)
	}
	gdi.ReleaseFrame()
	if src == nil || src.Width <= 0 || src.Height <= 0 {
		return nil, fmt.Errorf("captura GDI inicial devolveu frame inválido")
	}
	bpp := c.bytesPerPixel
	if bpp <= 0 {
		bpp = 4
	}
	bufSize := src.Width * src.Height * bpp
	if len(src.Data) < bufSize {
		return nil, fmt.Errorf("captura GDI inicial curta (%d < %d)", len(src.Data), bufSize)
	}
	if cap(c.frameBuf) < bufSize {
		c.frameBuf = make([]byte, bufSize)
	}
	dst := c.frameBuf[:bufSize]
	if src.Stride == src.Width*bpp {
		copy(dst, src.Data[:bufSize])
	} else {
		rowBytes := src.Width * bpp
		for y := 0; y < src.Height; y++ {
			copy(dst[y*rowBytes:(y+1)*rowBytes], src.Data[y*src.Stride:y*src.Stride+rowBytes])
		}
	}
	return &Frame{
		Data:    dst,
		Width:   src.Width,
		Height:  src.Height,
		Stride:  src.Width * bpp,
		OriginX: c.originX,
		OriginY: c.originY,
	}, nil
}

// DXGIHealth informa quantos frames DXGI reais foram entregues e quantos
// timeouts consecutivos ocorreram (para auto-fallback em VMs/displays virtuais).
func (c *dxgiCapturer) DXGIHealth() (int64, int) {
	return c.realDxgiFrames.Load(), int(c.consecutiveTimeouts.Load())
}

// ProbeGDIChanged faz uma sonda GDI rápida (~2ms) sem alterar c.frameBuf e
// verifica se houve mudança real de pixels em relação a ref. Evita falso
// positivo em PCs físicos saudáveis cuja tela apenas ficou parada.
func (c *dxgiCapturer) ProbeGDIChanged(ref *Frame) bool {
	c.mu.Lock()
	ox, oy, w, h := c.originX, c.originY, c.width, c.height
	c.mu.Unlock()
	if ref == nil || w <= 0 || h <= 0 || len(ref.Data) == 0 {
		return false
	}
	gdi, err := NewGDICapturerRegion(ox, oy, w, h)
	if err != nil {
		return false
	}
	defer gdi.Close()
	src, err := gdi.AcquireNextFrame()
	if err != nil || src == nil || len(src.Data) == 0 {
		return false
	}
	defer gdi.ReleaseFrame()
	// Se ref foi escalado (downscale ativo), compara apenas contra a última
	// cópia nativa em c.frameBuf; caso contrário compara diretamente com ref.
	c.mu.Lock()
	cmpBuf := c.frameBuf
	c.mu.Unlock()
	if len(cmpBuf) < src.Width*src.Height*4 {
		cmpBuf = ref.Data
	}
	rowBytes := src.Width * 4
	if len(cmpBuf) < rowBytes*src.Height {
		return false
	}
	// Amostra 1 a cada 4 linhas (rápido: <0.5ms em 1080p)
	for y := 0; y < src.Height; y += 4 {
		sOff := y * src.Stride
		cOff := y * rowBytes
		if sOff+rowBytes > len(src.Data) || cOff+rowBytes > len(cmpBuf) {
			break
		}
		for i := 0; i+8 <= rowBytes; i += 8 {
			if *(*uint64)(unsafe.Pointer(&src.Data[sOff+i])) != *(*uint64)(unsafe.Pointer(&cmpBuf[cOff+i])) {
				return true
			}
		}
	}
	return false
}

func (c *dxgiCapturer) Name() string { return "dxgi" }

var _ Capturer = (*dxgiCapturer)(nil)
var _ MoveRectsReporter = (*dxgiCapturer)(nil)
var _ DXGIHealthReporter = (*dxgiCapturer)(nil)
