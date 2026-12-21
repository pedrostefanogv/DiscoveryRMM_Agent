//go:build windows

package screen

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ── Windows Graphics Capture (WGC) Backend ──
//
// Captura via WinRT GraphicsCaptureItem + Direct3D11CaptureFramePool sobre GPU
// D3D11, respeitando nativamente WDA_EXCLUDEFROMCAPTURE (Win10 2004+/Win11) sem
// precisar de máscara de pixels em software.

var (
	modCombase              = syscall.NewLazyDLL("combase.dll")
	procRoInitialize        = modCombase.NewProc("RoInitialize")
	procRoUninitialize      = modCombase.NewProc("RoUninitialize")
	procWindowsCreateString = modCombase.NewProc("WindowsCreateString")
	procWindowsDeleteString = modCombase.NewProc("WindowsDeleteString")
	procRoGetActivationFact = modCombase.NewProc("RoGetActivationFactory")
	procCreateD3D11FromDXGI = syscall.NewLazyDLL("d3d11.dll").NewProc("CreateDirect3D11DeviceFromDXGIDevice")
)

var (
	IID_IGraphicsCaptureItemInterop = windowsGUID{0x3628e81b, 0x3cac, 0x4c60, [8]byte{0xb7, 0xf4, 0x23, 0xce, 0x0e, 0x0c, 0x33, 0x56}}
	IID_IGraphicsCaptureItem        = windowsGUID{0x79c3f95b, 0x31f7, 0x4ec2, [8]byte{0xa4, 0x64, 0x63, 0x2e, 0xf5, 0xd3, 0x07, 0x60}}
	IID_ID3D11CaptureFramePoolStat2 = windowsGUID{0x589b103f, 0x6bbc, 0x5df5, [8]byte{0xa9, 0x91, 0x02, 0xe2, 0x8b, 0x3b, 0x66, 0xd5}}
	IID_ID3D11Device                = windowsGUID{0xdb6f6ddb, 0xac77, 0x4e88, [8]byte{0x82, 0x53, 0x81, 0x9d, 0xf9, 0xbb, 0xf1, 0x40}}
	IID_IDXGIDevice                 = windowsGUID{0x54ec77fa, 0x1377, 0x44e6, [8]byte{0x8c, 0x32, 0x88, 0xfd, 0x5f, 0x44, 0xc8, 0x4c}}
	IID_IDirect3DDevice             = windowsGUID{0xa37624ab, 0x8d5f, 0x4650, [8]byte{0x9d, 0x3e, 0x9e, 0xae, 0x3d, 0x9b, 0xc6, 0x70}}
	IID_IDirect3DDxgiInterfaceAcc   = windowsGUID{0xa9b3d012, 0x3df2, 0x4ee3, [8]byte{0xb8, 0xd1, 0x86, 0x95, 0xf4, 0x57, 0xd3, 0xc1}}
	IID_ID3D11Texture2D             = windowsGUID{0x6f15aaf2, 0xd208, 0x4e89, [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	IID_IGraphicsCaptureSession2    = windowsGUID{0x2c39ae40, 0x7d2e, 0x5044, [8]byte{0x80, 0x4e, 0x8b, 0x67, 0x99, 0xd4, 0xcf, 0x9e}}
	IID_IGraphicsCaptureSession3    = windowsGUID{0xf2cdd966, 0x22ae, 0x5ea1, [8]byte{0x95, 0x96, 0x3a, 0x28, 0x93, 0x44, 0xc3, 0xbe}}
	IID_IClosable                   = windowsGUID{0x30d5a829, 0x7fa4, 0x4026, [8]byte{0x83, 0xbb, 0xd7, 0x5b, 0xae, 0x4e, 0xa9, 0x9e}}
)

const (
	wgcD3D11CreateDeviceBgraSupport = 0x20
	wgcRoInitMultithreaded          = 1
	wgcRpcEChangedMode              = 0x80010106
	wgcSlotItemInteropCreateMonitor = 4
	wgcSlotItemGetSize              = 7
	wgcSlotPoolStat2CreateFree      = 6
	wgcSlotPoolTryGetNextFrame      = 7
	wgcSlotPoolCreateSession        = 10
	wgcSlotFrameGetSurface          = 6
	wgcSlotFrameGetContentSize      = 8
	wgcSlotDxgiAccGetInterface      = 3
	wgcSlotSessionStartCapture      = 6
	wgcSlotSession2PutCursor        = 7
	wgcSlotSession3PutBorder        = 7
	wgcSlotClosableClose            = 6
)

type wgcSizeInt32 struct {
	Width  int32
	Height int32
}

type wgcCapturer struct {
	monitorIndex int
	originX      int
	originY      int
	width        int
	height       int

	d3dDevice   unsafe.Pointer
	d3dContext  unsafe.Pointer
	winrtDevice unsafe.Pointer
	captureItem unsafe.Pointer
	framePool   unsafe.Pointer
	session     unsafe.Pointer
	stagingTex  unsafe.Pointer

	frameBuf      []byte
	mu            sync.Mutex
	closed        bool
	roInitialized bool
}

func makeHString(s string) (uintptr, error) {
	u16, err := windows.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var hs uintptr
	hr, _, _ := procWindowsCreateString.Call(
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		uintptr(unsafe.Pointer(&hs)),
	)
	if hr != 0 {
		return 0, fmt.Errorf("WindowsCreateString(%s): HRESULT 0x%X", s, uint64(hr))
	}
	return hs, nil
}

func deleteHString(hs uintptr) {
	if hs != 0 {
		_, _, _ = procWindowsDeleteString.Call(hs)
	}
}

func winrtActivationFactory(className string, iid *windowsGUID) (unsafe.Pointer, error) {
	hs, err := makeHString(className)
	if err != nil {
		return nil, err
	}
	defer deleteHString(hs)

	var factory unsafe.Pointer
	hr, _, _ := procRoGetActivationFact.Call(
		hs,
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if hr != 0 || factory == nil {
		return nil, fmt.Errorf("RoGetActivationFactory(%s): HRESULT 0x%X", className, uint64(hr))
	}
	return factory, nil
}

func closeWinRTObject(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	var closable unsafe.Pointer
	hr, _, _ := comCall(ptr, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IClosable)), uintptr(unsafe.Pointer(&closable)))
	if hr == 0 && closable != nil {
		_, _, _ = comCall(closable, wgcSlotClosableClose)
		comRelease(closable)
	}
}

type wgcMonitorTarget struct {
	hmon      uintptr
	rect      rect
	isPrimary bool
}

var (
	wgcMonMu     sync.Mutex
	wgcMonAccum  []wgcMonitorTarget
	wgcMonEnumCB = syscall.NewCallback(func(hMonitor, hdcMonitor uintptr, lprcMonitor *rect, dwData uintptr) uintptr {
		if lprcMonitor == nil {
			return 1
		}
		var mi monitorInfo
		mi.cbSize = uint32(unsafe.Sizeof(mi))
		isPrim := false
		if r, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi))); r != 0 {
			isPrim = (mi.dwFlags & 1) != 0 // MONITORINFOF_PRIMARY
		}
		wgcMonAccum = append(wgcMonAccum, wgcMonitorTarget{hmon: hMonitor, rect: *lprcMonitor, isPrimary: isPrim})
		return 1
	})
)

func findMonitorHandle(monitorIndex int) (uintptr, rect, error) {
	wgcMonMu.Lock()
	defer wgcMonMu.Unlock()
	wgcMonAccum = wgcMonAccum[:0]
	ret, _, _ := procEnumDisplayMonitors.Call(0, 0, wgcMonEnumCB, 0)
	if ret == 0 || len(wgcMonAccum) == 0 {
		return 0, rect{}, fmt.Errorf("EnumDisplayMonitors sem monitores")
	}
	// Ordena o monitor primário no índice 0 (mesmo contrato de GetMonitors).
	for i := 1; i < len(wgcMonAccum); i++ {
		if wgcMonAccum[i].isPrimary {
			wgcMonAccum[0], wgcMonAccum[i] = wgcMonAccum[i], wgcMonAccum[0]
			break
		}
	}
	idx := monitorIndex
	if idx < 0 || idx >= len(wgcMonAccum) {
		idx = 0
	}
	target := wgcMonAccum[idx]
	return target.hmon, target.rect, nil
}

// NewWGCCapturer cria um capturador baseado em Windows Graphics Capture (Win10 2004+).
// Retorna erro caso o SO não suporte captura sem borda amarela ou WinRT falhe.
func NewWGCCapturer(monitorIndex int, drawCursor bool) (Capturer, error) {
	hmon, mrect, err := findMonitorHandle(monitorIndex)
	if err != nil {
		return nil, err
	}

	runtime.LockOSThread()
	hr, _, _ := procRoInitialize.Call(wgcRoInitMultithreaded)
	roInit := hr == 0 || uint32(hr) == 1 // S_OK (0) ou S_FALSE (1)
	if !roInit && uint32(hr) != wgcRpcEChangedMode {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("RoInitialize: HRESULT 0x%X", uint32(hr))
	}

	c := &wgcCapturer{
		monitorIndex:  monitorIndex,
		originX:       int(mrect.Left),
		originY:       int(mrect.Top),
		width:         int(mrect.Right - mrect.Left),
		height:        int(mrect.Bottom - mrect.Top),
		roInitialized: roInit,
	}

	cleanup := func() {
		closeWinRTObject(c.session)
		closeWinRTObject(c.framePool)
		comRelease(c.session)
		comRelease(c.framePool)
		comRelease(c.captureItem)
		comRelease(c.winrtDevice)
		comRelease(c.stagingTex)
		comRelease(c.d3dContext)
		comRelease(c.d3dDevice)
		if c.roInitialized {
			_, _, _ = procRoUninitialize.Call()
			c.roInitialized = false
		}
		runtime.UnlockOSThread()
	}

	var featureLevel uint32
	hr, _, _ = procD3D11CreateDevice.Call(
		0,
		uintptr(D3D_DRIVER_TYPE_HARDWARE),
		0,
		uintptr(wgcD3D11CreateDeviceBgraSupport),
		0, 0,
		uintptr(D3D11_SDK_VERSION),
		uintptr(unsafe.Pointer(&c.d3dDevice)),
		uintptr(unsafe.Pointer(&featureLevel)),
		uintptr(unsafe.Pointer(&c.d3dContext)),
	)
	if hr != 0 || c.d3dDevice == nil {
		cleanup()
		return nil, fmt.Errorf("D3D11CreateDevice(WGC): HRESULT 0x%X", uint64(hr))
	}

	var dxgiDevice unsafe.Pointer
	hr, _, _ = comCall(c.d3dDevice, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IDXGIDevice)), uintptr(unsafe.Pointer(&dxgiDevice)))
	if hr != 0 || dxgiDevice == nil {
		cleanup()
		return nil, fmt.Errorf("QI IDXGIDevice: HRESULT 0x%X", uint64(hr))
	}
	var inspectableDev unsafe.Pointer
	hr, _, _ = procCreateD3D11FromDXGI.Call(uintptr(dxgiDevice), uintptr(unsafe.Pointer(&inspectableDev)))
	comRelease(dxgiDevice)
	if hr != 0 || inspectableDev == nil {
		cleanup()
		return nil, fmt.Errorf("CreateDirect3D11DeviceFromDXGIDevice: HRESULT 0x%X", uint64(hr))
	}
	hr, _, _ = comCall(inspectableDev, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IDirect3DDevice)), uintptr(unsafe.Pointer(&c.winrtDevice)))
	comRelease(inspectableDev)
	if hr != 0 || c.winrtDevice == nil {
		cleanup()
		return nil, fmt.Errorf("QI IDirect3DDevice: HRESULT 0x%X", uint64(hr))
	}

	interop, err := winrtActivationFactory("Windows.Graphics.Capture.GraphicsCaptureItem", &IID_IGraphicsCaptureItemInterop)
	if err != nil {
		cleanup()
		return nil, err
	}
	hr, _, _ = comCall(interop, wgcSlotItemInteropCreateMonitor,
		hmon,
		uintptr(unsafe.Pointer(&IID_IGraphicsCaptureItem)),
		uintptr(unsafe.Pointer(&c.captureItem)),
	)
	comRelease(interop)
	if hr != 0 || c.captureItem == nil {
		cleanup()
		return nil, fmt.Errorf("CreateForMonitor: HRESULT 0x%X", uint64(hr))
	}

	var sz wgcSizeInt32
	hr, _, _ = comCall(c.captureItem, wgcSlotItemGetSize, uintptr(unsafe.Pointer(&sz)))
	if hr == 0 && sz.Width > 0 && sz.Height > 0 {
		c.width = int(sz.Width)
		c.height = int(sz.Height)
	}
	if c.width <= 0 || c.height <= 0 {
		cleanup()
		return nil, fmt.Errorf("dimensões inválidas no GraphicsCaptureItem: %dx%d", c.width, c.height)
	}

	poolFactory, err := winrtActivationFactory("Windows.Graphics.Capture.Direct3D11CaptureFramePool", &IID_ID3D11CaptureFramePoolStat2)
	if err != nil {
		cleanup()
		return nil, err
	}
	packedSize := uintptr(uint64(uint32(c.width)) | (uint64(uint32(c.height)) << 32))
	hr, _, _ = comCall(poolFactory, wgcSlotPoolStat2CreateFree,
		uintptr(c.winrtDevice),
		uintptr(DXGI_FORMAT_B8G8R8A8_UNORM),
		uintptr(2),
		packedSize,
		uintptr(unsafe.Pointer(&c.framePool)),
	)
	comRelease(poolFactory)
	if hr != 0 || c.framePool == nil {
		cleanup()
		return nil, fmt.Errorf("CreateFreeThreaded: HRESULT 0x%X", uint64(hr))
	}

	hr, _, _ = comCall(c.framePool, wgcSlotPoolCreateSession,
		uintptr(c.captureItem),
		uintptr(unsafe.Pointer(&c.session)),
	)
	if hr != 0 || c.session == nil {
		cleanup()
		return nil, fmt.Errorf("CreateCaptureSession: HRESULT 0x%X", uint64(hr))
	}

	var sess2 unsafe.Pointer
	if hr2, _, _ := comCall(c.session, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IGraphicsCaptureSession2)), uintptr(unsafe.Pointer(&sess2))); hr2 == 0 && sess2 != nil {
		var cursorFlag uintptr
		if drawCursor {
			cursorFlag = 1
		}
		_, _, _ = comCall(sess2, wgcSlotSession2PutCursor, cursorFlag)
		comRelease(sess2)
	}

	// Exige suporte a remoção de borda amarela (Win11 / Win10 2104+); sem isso
	// cai para o capturer seguinte para não exibir borda amarela ao usuário.
	var sess3 unsafe.Pointer
	hr3, _, _ := comCall(c.session, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IGraphicsCaptureSession3)), uintptr(unsafe.Pointer(&sess3)))
	if hr3 != 0 || sess3 == nil {
		cleanup()
		return nil, fmt.Errorf("IGraphicsCaptureSession3 indisponível (borda amarela): HRESULT 0x%X", uint64(hr3))
	}
	hrBorder, _, _ := comCall(sess3, wgcSlotSession3PutBorder, uintptr(0))
	comRelease(sess3)
	if hrBorder != 0 {
		cleanup()
		return nil, fmt.Errorf("put_IsBorderRequired(false) falhou: HRESULT 0x%X", uint64(hrBorder))
	}

	sd := d3d11Texture2DDesc{
		Width: uint32(c.width), Height: uint32(c.height),
		MipLevels: 1, ArraySize: 1,
		Format:      DXGI_FORMAT_B8G8R8A8_UNORM,
		SampleCount: 1, SampleQuality: 0,
		Usage:          D3D11_USAGE_STAGING,
		BindFlags:      0,
		CPUAccessFlags: D3D11_CPU_ACCESS_READ,
		MiscFlags:      0,
	}
	hr, _, _ = comCall(c.d3dDevice, slotDevCreateTexture2D, uintptr(unsafe.Pointer(&sd)), 0, uintptr(unsafe.Pointer(&c.stagingTex)))
	if hr != 0 || c.stagingTex == nil {
		cleanup()
		return nil, fmt.Errorf("CreateTexture2D staging(WGC): HRESULT 0x%X", uint64(hr))
	}

	hr, _, _ = comCall(c.session, wgcSlotSessionStartCapture)
	if hr != 0 {
		cleanup()
		return nil, fmt.Errorf("StartCapture: HRESULT 0x%X", uint64(hr))
	}

	return c, nil
}

func (c *wgcCapturer) Name() string                        { return "wgc" }
func (c *wgcCapturer) RespectsWindowDisplayAffinity() bool { return true }
func (c *wgcCapturer) ReleaseFrame()                       {}

func (c *wgcCapturer) Geometry() (x, y, w, h int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.originX, c.originY, c.width, c.height
}

func (c *wgcCapturer) AcquireNextFrame() (*Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, fmt.Errorf("capturador wgc fechado")
	}

	var capFrame unsafe.Pointer
	deadline := time.Now().Add(200 * time.Millisecond)
	for {
		if c.closed || c.framePool == nil {
			return nil, fmt.Errorf("capturador wgc fechado")
		}
		var f unsafe.Pointer
		hr, _, _ := comCall(c.framePool, wgcSlotPoolTryGetNextFrame, uintptr(unsafe.Pointer(&f)))
		if hr != 0 {
			return nil, fmt.Errorf("TryGetNextFrame(WGC): HRESULT 0x%X", uint32(hr))
		}
		if f != nil {
			capFrame = f
			break
		}
		if time.Now().After(deadline) {
			return nil, ErrNoNewFrame
		}
		// Libera c.mu durante a espera para não bloquear Geometry() (60 Hz) nem Close().
		c.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		c.mu.Lock()
	}
	defer func() {
		closeWinRTObject(capFrame)
		comRelease(capFrame)
	}()

	var contentSz wgcSizeInt32
	if hrSz, _, _ := comCall(capFrame, wgcSlotFrameGetContentSize, uintptr(unsafe.Pointer(&contentSz))); hrSz == 0 &&
		contentSz.Width > 0 && contentSz.Height > 0 &&
		(int(contentSz.Width) != c.width || int(contentSz.Height) != c.height) {
		return nil, fmt.Errorf("wgc resolução mudou: %dx%d -> %dx%d", c.width, c.height, contentSz.Width, contentSz.Height)
	}

	var surface unsafe.Pointer
	hr, _, _ := comCall(capFrame, wgcSlotFrameGetSurface, uintptr(unsafe.Pointer(&surface)))
	if hr != 0 || surface == nil {
		return nil, fmt.Errorf("get_Surface: HRESULT 0x%X", uint64(hr))
	}
	defer comRelease(surface)

	var dxgiAccess unsafe.Pointer
	hr, _, _ = comCall(surface, slotQueryInterface, uintptr(unsafe.Pointer(&IID_IDirect3DDxgiInterfaceAcc)), uintptr(unsafe.Pointer(&dxgiAccess)))
	if hr != 0 || dxgiAccess == nil {
		return nil, fmt.Errorf("QI IDirect3DDxgiInterfaceAccess: HRESULT 0x%X", uint64(hr))
	}
	defer comRelease(dxgiAccess)

	var srcTex unsafe.Pointer
	hr, _, _ = comCall(dxgiAccess, wgcSlotDxgiAccGetInterface, uintptr(unsafe.Pointer(&IID_ID3D11Texture2D)), uintptr(unsafe.Pointer(&srcTex)))
	if hr != 0 || srcTex == nil {
		return nil, fmt.Errorf("GetInterface(ID3D11Texture2D): HRESULT 0x%X", uint64(hr))
	}
	defer comRelease(srcTex)

	_, _, _ = comCall(c.d3dContext, slotCtxCopyResource, uintptr(c.stagingTex), uintptr(srcTex))

	var mapped d3d11MappedSubresource
	hr, _, _ = comCall(c.d3dContext, slotCtxMap,
		uintptr(c.stagingTex),
		uintptr(0),
		uintptr(D3D11_MAP_READ),
		uintptr(0),
		uintptr(unsafe.Pointer(&mapped)),
	)
	if hr != 0 {
		return nil, fmt.Errorf("Map(WGC): HRESULT 0x%X", uint64(hr))
	}
	defer comCall(c.d3dContext, slotCtxUnmap, uintptr(c.stagingTex), uintptr(0))

	stride := c.width * 4
	bufSize := stride * c.height
	if cap(c.frameBuf) < bufSize {
		c.frameBuf = make([]byte, bufSize)
	}
	frameData := c.frameBuf[:bufSize]

	if mapped.Data != nil && mapped.RowPitch > 0 {
		rowPitch := int(mapped.RowPitch)
		if rowPitch == stride {
			copy(frameData, unsafe.Slice((*byte)(mapped.Data), bufSize))
		} else {
			for y := 0; y < c.height; y++ {
				row := unsafe.Add(mapped.Data, uintptr(y*rowPitch))
				copy(frameData[y*stride:], unsafe.Slice((*byte)(row), stride))
			}
		}
	}

	return &Frame{
		Data:    frameData,
		Width:   c.width,
		Height:  c.height,
		Stride:  stride,
		OriginX: c.originX,
		OriginY: c.originY,
	}, nil
}

func (c *wgcCapturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	closeWinRTObject(c.session)
	closeWinRTObject(c.framePool)
	comRelease(c.session)
	comRelease(c.framePool)
	comRelease(c.captureItem)
	comRelease(c.winrtDevice)
	comRelease(c.stagingTex)
	comRelease(c.d3dContext)
	comRelease(c.d3dDevice)
	c.session = nil
	c.framePool = nil
	c.captureItem = nil
	c.winrtDevice = nil
	c.stagingTex = nil
	c.d3dContext = nil
	c.d3dDevice = nil
	if c.roInitialized {
		_, _, _ = procRoUninitialize.Call()
		c.roInitialized = false
	}
	runtime.UnlockOSThread()
	return nil
}

var _ Capturer = (*wgcCapturer)(nil)
var _ NativeAffinityExcluder = (*wgcCapturer)(nil)
