//go:build windows

package screen

import (
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"discovery/app/core/winui"
)

const (
	annotationOverlayClass = "DiscoveryRmmAnnotationOverlay"

	msgAnnotationRedraw = 0x8000 + 1 // WM_APP + 1
	msgAnnotationClose  = 0x8000 + 2 // WM_APP + 2

	timerAnnotationFade       = 1
	timerAnnotationTopmost    = 2
	timerAnnotationMagRefresh = 3
	annotationFadeTickMS      = 33
	annotationTopmostMS       = 1000
	annotationMagRefreshMS    = 250

	annoSrcCopy = 0x00CC0020

	maNoActivate = 3
	swHide       = 0
	swShowNA     = 8 // SW_SHOWNOACTIVATE

	ulwAlpha   = 0x00000002
	acSrcOver  = 0x00
	acSrcAlpha = 0x01

	annoSwpNoSize        = 0x0001
	annoSwpNoMove        = 0x0002
	annoSwpNoActivate    = 0x0010
	annoSwpNoOwnerZOrder = 0x0200
)

var (
	annoUser32   = windows.NewLazySystemDLL("user32.dll")
	annoGdi32    = windows.NewLazySystemDLL("gdi32.dll")
	annoKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procAnnoRegisterClassExW    = annoUser32.NewProc("RegisterClassExW")
	procAnnoCreateWindowExW     = annoUser32.NewProc("CreateWindowExW")
	procAnnoDefWindowProcW      = annoUser32.NewProc("DefWindowProcW")
	procAnnoDestroyWindow       = annoUser32.NewProc("DestroyWindow")
	procAnnoShowWindow          = annoUser32.NewProc("ShowWindow")
	procAnnoSetWindowPos        = annoUser32.NewProc("SetWindowPos")
	procAnnoSetTimer            = annoUser32.NewProc("SetTimer")
	procAnnoKillTimer           = annoUser32.NewProc("KillTimer")
	procAnnoGetMessageW         = annoUser32.NewProc("GetMessageW")
	procAnnoTranslateMessage    = annoUser32.NewProc("TranslateMessage")
	procAnnoDispatchMessageW    = annoUser32.NewProc("DispatchMessageW")
	procAnnoPostQuitMessage     = annoUser32.NewProc("PostQuitMessage")
	procAnnoPostMessageW        = annoUser32.NewProc("PostMessageW")
	procAnnoUpdateLayeredWindow = annoUser32.NewProc("UpdateLayeredWindow")
	procAnnoGetDC               = annoUser32.NewProc("GetDC")
	procAnnoReleaseDC           = annoUser32.NewProc("ReleaseDC")
	procAnnoCreateCompatibleDC  = annoGdi32.NewProc("CreateCompatibleDC")
	procAnnoDeleteDC            = annoGdi32.NewProc("DeleteDC")
	procAnnoCreateDIBSection    = annoGdi32.NewProc("CreateDIBSection")
	procAnnoSelectObject        = annoGdi32.NewProc("SelectObject")
	procAnnoDeleteObject        = annoGdi32.NewProc("DeleteObject")
	procAnnoBitBlt              = annoGdi32.NewProc("BitBlt")
	procAnnoGdiFlush            = annoGdi32.NewProc("GdiFlush")
	procAnnoGetModuleHandleW    = annoKernel32.NewProc("GetModuleHandleW")
)

type annoWndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSmall  uintptr
}

type annoPoint struct {
	X int32
	Y int32
}

type annoSize struct {
	CX int32
	CY int32
}

type annoBlendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

type annoBitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

var (
	annoInstancesMu sync.Mutex
	annoInstances   = make(map[uintptr]*AnnotationOverlay)
	annoClassOnce   sync.Once
	annoWndProcPtr  = syscall.NewCallback(annotationWndProc)
)

// AnnotationOverlay exibe anotações vetoriais click-through sobre o monitor
// compartilhado usando janela Win32 layered com per-pixel alpha.
// Não aplica WDA_EXCLUDEFROMCAPTURE para que as anotações apareçam no vídeo
// capturado e na gravação da sessão.
type AnnotationOverlay struct {
	store *AnnotationStore

	mu             sync.Mutex
	bounds         image.Rectangle
	hwnd           uintptr
	visible        bool
	fadeIntervalMS uint32

	dibDC        uintptr
	dibBitmap    uintptr
	dibOldBitmap uintptr
	dibBits      unsafe.Pointer
	dibW         int
	dibH         int

	magSnapDC        uintptr
	magSnapBitmap    uintptr
	magSnapOldBitmap uintptr
	magSnapBits      unsafe.Pointer
	magSnapW         int
	magSnapH         int
	magSnapValid     bool
	magPrevRect      image.Rectangle
	magRefreshActive bool

	closed  atomic.Bool
	readyCh chan struct{}
	doneCh  chan struct{}
}

// NewAnnotationOverlay cria o overlay de anotações para a geometria informada
// e inicia sua thread Win32 dedicada em estado oculto.
func NewAnnotationOverlay(bounds image.Rectangle) *AnnotationOverlay {
	o := &AnnotationOverlay{
		store:   NewAnnotationStore(),
		bounds:  bounds,
		readyCh: make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	go o.runLoop()
	<-o.readyCh
	return o
}

// HandleCommand valida e aplica um comando JSON do subject .annotate e agenda
// redesenho imediato no overlay.
func (o *AnnotationOverlay) HandleCommand(raw []byte) error {
	if o == nil || o.closed.Load() {
		return nil
	}
	changed, err := o.store.Apply(raw, time.Now())
	if err != nil {
		return err
	}
	if changed {
		o.postRedraw()
	}
	return nil
}

// SetBounds atualiza a geometria do monitor coberto (ex.: troca de monitor) e
// limpa anotações anteriores que pertenciam à geometria antiga.
func (o *AnnotationOverlay) SetBounds(bounds image.Rectangle) {
	if o == nil || o.closed.Load() {
		return
	}
	o.mu.Lock()
	o.bounds = bounds
	o.mu.Unlock()
	o.store.Clear()
	o.postRedraw()
}

// Clear remove todas as anotações da tela e oculta o overlay.
func (o *AnnotationOverlay) Clear() {
	if o == nil || o.closed.Load() {
		return
	}
	if o.store.Clear() {
		o.postRedraw()
	}
}

// Close encerra a janela overlay e libera todos os recursos GDI/Win32. Idempotente.
func (o *AnnotationOverlay) Close() {
	if o == nil || !o.closed.CompareAndSwap(false, true) {
		return
	}
	o.mu.Lock()
	hwnd := o.hwnd
	o.mu.Unlock()
	if hwnd != 0 {
		procAnnoPostMessageW.Call(hwnd, msgAnnotationClose, 0, 0)
	}
	select {
	case <-o.doneCh:
	case <-time.After(2 * time.Second):
	}
}

func (o *AnnotationOverlay) postRedraw() {
	o.mu.Lock()
	hwnd := o.hwnd
	o.mu.Unlock()
	if hwnd != 0 && !o.closed.Load() {
		procAnnoPostMessageW.Call(hwnd, msgAnnotationRedraw, 0, 0)
	}
}

func (o *AnnotationOverlay) runLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(o.doneCh)

	hInst, _, _ := procAnnoGetModuleHandleW.Call(0)
	classNamePtr, _ := windows.UTF16PtrFromString(annotationOverlayClass)

	annoClassOnce.Do(func() {
		wc := annoWndClassExW{
			Size:      uint32(unsafe.Sizeof(annoWndClassExW{})),
			WndProc:   annoWndProcPtr,
			Instance:  hInst,
			ClassName: classNamePtr,
		}
		procAnnoRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	})

	o.mu.Lock()
	b := o.bounds
	o.mu.Unlock()

	exStyle := uintptr(winui.ExStyleLayered | winui.ExStyleTransparent | winui.ExStyleTopmost | winui.ExStyleNoActivate | winui.ExStyleToolWindow)
	style := uintptr(winui.WinStylePopup)

	w := b.Dx()
	h := b.Dy()
	if w <= 0 {
		w = 1
	}
	if h <= 0 {
		h = 1
	}

	hwnd, _, _ := procAnnoCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(classNamePtr)),
		0,
		style,
		uintptr(b.Min.X),
		uintptr(b.Min.Y),
		uintptr(w),
		uintptr(h),
		0,
		0,
		hInst,
		0,
	)

	if hwnd != 0 {
		annoInstancesMu.Lock()
		annoInstances[hwnd] = o
		annoInstancesMu.Unlock()

		o.mu.Lock()
		o.hwnd = hwnd
		o.mu.Unlock()
	}

	close(o.readyCh)

	if hwnd == 0 {
		return
	}

	var msg winui.Msg
	for {
		ret, _, _ := procAnnoGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procAnnoTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procAnnoDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	o.releaseDIB()
	o.releaseMagSnap()
	annoInstancesMu.Lock()
	delete(annoInstances, hwnd)
	annoInstancesMu.Unlock()

	o.mu.Lock()
	o.hwnd = 0
	o.mu.Unlock()
}

func annotationWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case winui.MsgNCHitTest:
		return winui.HtTransparent
	case winui.MsgMouseActivate:
		return maNoActivate
	case msgAnnotationRedraw:
		annoInstancesMu.Lock()
		o := annoInstances[hwnd]
		annoInstancesMu.Unlock()
		if o != nil {
			o.redraw()
		}
		return 0
	case winui.MsgTimer:
		annoInstancesMu.Lock()
		o := annoInstances[hwnd]
		annoInstancesMu.Unlock()
		if o != nil {
			switch wParam {
			case timerAnnotationFade:
				o.redraw()
			case timerAnnotationTopmost:
				o.reassertTopmost()
			case timerAnnotationMagRefresh:
				o.mu.Lock()
				b := o.bounds
				o.mu.Unlock()
				o.refreshMagSnapOutside(b, o.magPrevRect)
			}
		}
		return 0
	case msgAnnotationClose:
		procAnnoKillTimer.Call(hwnd, timerAnnotationFade)
		procAnnoKillTimer.Call(hwnd, timerAnnotationTopmost)
		procAnnoKillTimer.Call(hwnd, timerAnnotationMagRefresh)
		procAnnoDestroyWindow.Call(hwnd)
		return 0
	case winui.MsgDestroy:
		procAnnoKillTimer.Call(hwnd, timerAnnotationFade)
		procAnnoKillTimer.Call(hwnd, timerAnnotationTopmost)
		procAnnoKillTimer.Call(hwnd, timerAnnotationMagRefresh)
		procAnnoPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procAnnoDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (o *AnnotationOverlay) reassertTopmost() {
	o.mu.Lock()
	hwnd := o.hwnd
	visible := o.visible
	o.mu.Unlock()
	if hwnd == 0 || !visible {
		return
	}
	hwndTopmost := ^uintptr(0) // HWND_TOPMOST = (HWND)-1
	procAnnoSetWindowPos.Call(
		hwnd,
		hwndTopmost,
		0, 0, 0, 0,
		annoSwpNoActivate|annoSwpNoMove|annoSwpNoSize|annoSwpNoOwnerZOrder,
	)
}

func (o *AnnotationOverlay) redraw() {
	o.mu.Lock()
	hwnd := o.hwnd
	bounds := o.bounds
	wasVisible := o.visible
	prevFadeMS := o.fadeIntervalMS
	o.mu.Unlock()

	if hwnd == 0 {
		return
	}

	now := time.Now()
	shapes, nextWake := o.store.Snapshot(now)
	mag := o.store.Magnifier()
	laser, laserWake := o.store.LaserSnapshot(now)
	if laserWake > 0 && (nextWake == 0 || laserWake < nextWake) {
		nextWake = laserWake
	}
	if (len(shapes) == 0 && mag == nil && laser == nil) || bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		if o.magRefreshActive {
			procAnnoKillTimer.Call(hwnd, timerAnnotationMagRefresh)
			o.magRefreshActive = false
		}
		o.releaseMagSnap()
		o.magPrevRect = image.Rectangle{}
		if wasVisible {
			procAnnoShowWindow.Call(hwnd, swHide)
			procAnnoKillTimer.Call(hwnd, timerAnnotationTopmost)
			o.mu.Lock()
			o.visible = false
			o.mu.Unlock()
		}
		if prevFadeMS != 0 {
			procAnnoKillTimer.Call(hwnd, timerAnnotationFade)
			o.mu.Lock()
			o.fadeIntervalMS = 0
			o.mu.Unlock()
		}
		return
	}

	w, h := bounds.Dx(), bounds.Dy()
	if !o.ensureDIB(w, h) {
		return
	}

	if mag == nil {
		if o.magRefreshActive {
			procAnnoKillTimer.Call(hwnd, timerAnnotationMagRefresh)
			o.magRefreshActive = false
		}
		o.releaseMagSnap()
		o.magPrevRect = image.Rectangle{}
	} else {
		if !o.magSnapValid || o.magSnapW != w || o.magSnapH != h {
			o.captureFullMagSnap(bounds)
		}
		if o.magSnapValid && !o.magRefreshActive {
			procAnnoSetTimer.Call(hwnd, timerAnnotationMagRefresh, annotationMagRefreshMS, 0)
			o.magRefreshActive = true
		}
	}

	// Zera todos os pixels para ARGB = 0x00000000 (100% transparente).
	byteLen := w * h * 4
	dstSlice := unsafe.Slice((*byte)(o.dibBits), byteLen)
	clear(dstSlice)

	if len(shapes) > 0 {
		if canvas := winui.NewPARGBCanvas(o.dibBits, w, h); canvas != nil {
			for _, sh := range shapes {
				drawAnnotationShapeGDIPlus(canvas, w, h, sh)
			}
			canvas.Close()
		}
	}

	if mag != nil && o.magSnapValid && o.magSnapBits != nil && o.magSnapW == w && o.magSnapH == h {
		minDim := float64(w)
		if float64(h) < minDim {
			minDim = float64(h)
		}
		radiusPx := mag.Radius * minDim
		if radiusPx < 24 {
			radiusPx = 24
		}
		if maxR := minDim * 0.45; radiusPx > maxR {
			radiusPx = maxR
		}
		cx := mag.X * float64(w)
		cy := mag.Y * float64(h)
		snapSlice := unsafe.Slice((*byte)(o.magSnapBits), byteLen)
		drawMagnifierLens(dstSlice, snapSlice, w, h, cx, cy, radiusPx, mag.Zoom)
		if canvas := winui.NewPARGBCanvas(o.dibBits, w, h); canvas != nil {
			drawMagnifierChromeGDIPlus(canvas, cx, cy, radiusPx, mag.Pinned)
			canvas.Close()
		}
		pad := int(math.Ceil(radiusPx)) + 20
		o.magPrevRect = image.Rect(int(cx)-pad, int(cy)-pad, int(cx)+pad, int(cy)+pad).Intersect(image.Rect(0, 0, w, h))
	}

	if laser != nil && len(laser.Points) > 0 {
		if canvas := winui.NewPARGBCanvas(o.dibBits, w, h); canvas != nil {
			drawLaserPointerGDIPlus(canvas, w, h, laser, now)
			canvas.Close()
		}
	}

	ptDst := annoPoint{X: int32(bounds.Min.X), Y: int32(bounds.Min.Y)}
	ptSrc := annoPoint{X: 0, Y: 0}
	sz := annoSize{CX: int32(w), CY: int32(h)}
	blend := annoBlendFunction{
		BlendOp:             acSrcOver,
		BlendFlags:          0,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}

	procAnnoUpdateLayeredWindow.Call(
		hwnd,
		0,
		uintptr(unsafe.Pointer(&ptDst)),
		uintptr(unsafe.Pointer(&sz)),
		o.dibDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)

	if !wasVisible {
		procAnnoShowWindow.Call(hwnd, swShowNA)
		procAnnoSetTimer.Call(hwnd, timerAnnotationTopmost, annotationTopmostMS, 0)
		o.mu.Lock()
		o.visible = true
		o.mu.Unlock()
		o.reassertTopmost()
	}

	var nextFadeMS uint32
	if nextWake > 0 {
		ms := uint32(nextWake.Milliseconds())
		if ms < annotationFadeTickMS {
			ms = annotationFadeTickMS
		}
		nextFadeMS = ms
	}
	if nextFadeMS == 0 && prevFadeMS != 0 {
		procAnnoKillTimer.Call(hwnd, timerAnnotationFade)
		o.mu.Lock()
		o.fadeIntervalMS = 0
		o.mu.Unlock()
	} else if nextFadeMS != 0 && nextFadeMS != prevFadeMS {
		procAnnoSetTimer.Call(hwnd, timerAnnotationFade, uintptr(nextFadeMS), 0)
		o.mu.Lock()
		o.fadeIntervalMS = nextFadeMS
		o.mu.Unlock()
	}
}

func (o *AnnotationOverlay) ensureDIB(w, h int) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	if o.dibDC != 0 && o.dibW == w && o.dibH == h && o.dibBits != nil {
		return true
	}
	o.releaseDIB()

	screenDC, _, _ := procAnnoGetDC.Call(0)
	if screenDC == 0 {
		return false
	}
	defer procAnnoReleaseDC.Call(0, screenDC)

	dc, _, _ := procAnnoCreateCompatibleDC.Call(screenDC)
	if dc == 0 {
		return false
	}

	bmi := annoBitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(annoBitmapInfoHeader{})),
		Width:       int32(w),
		Height:      -int32(h), // top-down
		Planes:      1,
		BitCount:    32,
		Compression: 0, // BI_RGB
	}

	var bits unsafe.Pointer
	bmp, _, _ := procAnnoCreateDIBSection.Call(
		dc,
		uintptr(unsafe.Pointer(&bmi)),
		0, // DIB_RGB_COLORS
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if bmp == 0 || bits == nil {
		procAnnoDeleteDC.Call(dc)
		return false
	}

	oldBmp, _, _ := procAnnoSelectObject.Call(dc, bmp)
	o.dibDC = dc
	o.dibBitmap = bmp
	o.dibOldBitmap = oldBmp
	o.dibBits = bits
	o.dibW = w
	o.dibH = h
	return true
}

func (o *AnnotationOverlay) releaseDIB() {
	if o.dibDC == 0 {
		return
	}
	if o.dibOldBitmap != 0 {
		procAnnoSelectObject.Call(o.dibDC, o.dibOldBitmap)
	}
	if o.dibBitmap != 0 {
		procAnnoDeleteObject.Call(o.dibBitmap)
	}
	procAnnoDeleteDC.Call(o.dibDC)
	o.dibDC = 0
	o.dibBitmap = 0
	o.dibOldBitmap = 0
	o.dibBits = nil
	o.dibW = 0
	o.dibH = 0
}

func (o *AnnotationOverlay) ensureMagSnap(w, h int) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	if o.magSnapDC != 0 && o.magSnapW == w && o.magSnapH == h && o.magSnapBits != nil {
		return true
	}
	o.releaseMagSnap()

	screenDC, _, _ := procAnnoGetDC.Call(0)
	if screenDC == 0 {
		return false
	}
	defer procAnnoReleaseDC.Call(0, screenDC)

	dc, _, _ := procAnnoCreateCompatibleDC.Call(screenDC)
	if dc == 0 {
		return false
	}

	bmi := annoBitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(annoBitmapInfoHeader{})),
		Width:       int32(w),
		Height:      -int32(h),
		Planes:      1,
		BitCount:    32,
		Compression: 0,
	}

	var bits unsafe.Pointer
	bmp, _, _ := procAnnoCreateDIBSection.Call(
		dc,
		uintptr(unsafe.Pointer(&bmi)),
		0,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if bmp == 0 || bits == nil {
		procAnnoDeleteDC.Call(dc)
		return false
	}

	oldBmp, _, _ := procAnnoSelectObject.Call(dc, bmp)
	o.magSnapDC = dc
	o.magSnapBitmap = bmp
	o.magSnapOldBitmap = oldBmp
	o.magSnapBits = bits
	o.magSnapW = w
	o.magSnapH = h
	return true
}

func (o *AnnotationOverlay) releaseMagSnap() {
	o.magSnapValid = false
	if o.magSnapDC == 0 {
		return
	}
	if o.magSnapOldBitmap != 0 {
		procAnnoSelectObject.Call(o.magSnapDC, o.magSnapOldBitmap)
	}
	if o.magSnapBitmap != 0 {
		procAnnoDeleteObject.Call(o.magSnapBitmap)
	}
	procAnnoDeleteDC.Call(o.magSnapDC)
	o.magSnapDC = 0
	o.magSnapBitmap = 0
	o.magSnapOldBitmap = 0
	o.magSnapBits = nil
	o.magSnapW = 0
	o.magSnapH = 0
}

func (o *AnnotationOverlay) captureFullMagSnap(bounds image.Rectangle) bool {
	w, h := bounds.Dx(), bounds.Dy()
	if !o.ensureMagSnap(w, h) {
		return false
	}
	screenDC, _, _ := procAnnoGetDC.Call(0)
	if screenDC == 0 {
		return false
	}
	defer procAnnoReleaseDC.Call(0, screenDC)

	ret, _, _ := procAnnoBitBlt.Call(
		o.magSnapDC,
		0, 0,
		uintptr(w), uintptr(h),
		screenDC,
		uintptr(bounds.Min.X), uintptr(bounds.Min.Y),
		annoSrcCopy,
	)
	if ret == 0 {
		return false
	}
	procAnnoGdiFlush.Call()
	o.magSnapValid = true
	return true
}

func (o *AnnotationOverlay) refreshMagSnapOutside(bounds image.Rectangle, exclude image.Rectangle) {
	w, h := bounds.Dx(), bounds.Dy()
	if !o.magSnapValid || o.magSnapDC == 0 || o.magSnapW != w || o.magSnapH != h {
		return
	}
	screenDC, _, _ := procAnnoGetDC.Call(0)
	if screenDC == 0 {
		return
	}
	defer procAnnoReleaseDC.Call(0, screenDC)

	full := image.Rect(0, 0, w, h)
	ex := exclude.Intersect(full)
	var strips [4]image.Rectangle
	n := 0
	if ex.Empty() {
		strips[0] = full
		n = 1
	} else {
		if ex.Min.Y > 0 {
			strips[n] = image.Rect(0, 0, w, ex.Min.Y)
			n++
		}
		if ex.Max.Y < h {
			strips[n] = image.Rect(0, ex.Max.Y, w, h)
			n++
		}
		if ex.Min.X > 0 {
			strips[n] = image.Rect(0, ex.Min.Y, ex.Min.X, ex.Max.Y)
			n++
		}
		if ex.Max.X < w {
			strips[n] = image.Rect(ex.Max.X, ex.Min.Y, w, ex.Max.Y)
			n++
		}
	}

	for i := 0; i < n; i++ {
		r := strips[i]
		if r.Empty() {
			continue
		}
		procAnnoBitBlt.Call(
			o.magSnapDC,
			uintptr(r.Min.X), uintptr(r.Min.Y),
			uintptr(r.Dx()), uintptr(r.Dy()),
			screenDC,
			uintptr(bounds.Min.X+r.Min.X), uintptr(bounds.Min.Y+r.Min.Y),
			annoSrcCopy,
		)
	}
	procAnnoGdiFlush.Call()
}

// drawMagnifierLens renderiza a lente circular ampliada (com sombra externa e
// amostragem bilinear) de snap para dst em formato 32bpp PARGB (BGRA).
func drawMagnifierLens(dst, snap []byte, w, h int, cx, cy, radius, zoom float64) {
	if w <= 0 || h <= 0 || radius <= 1 || zoom <= 0 {
		return
	}
	need := w * h * 4
	if len(dst) < need || len(snap) < need {
		return
	}

	const shadowPad = 12.0
	const shadowOffY = 3.0
	outerR := radius + shadowPad

	minX := int(math.Floor(cx - outerR - 1))
	maxX := int(math.Ceil(cx + outerR + 1))
	minY := int(math.Floor(cy - outerR - 1 + shadowOffY))
	if int(math.Floor(cy-outerR-1)) < minY {
		minY = int(math.Floor(cy - outerR - 1))
	}
	maxY := int(math.Ceil(cy + outerR + 1 + shadowOffY))
	if minX < 0 {
		minX = 0
	}
	if minY < 0 {
		minY = 0
	}
	if maxX >= w {
		maxX = w - 1
	}
	if maxY >= h {
		maxY = h - 1
	}

	invZoom := 1.0 / zoom
	stride := w * 4
	lensOuter := radius + 0.5
	lensOuterSq := lensOuter * lensOuter
	outerRSq := outerR * outerR

	for y := minY; y <= maxY; y++ {
		dy := float64(y) + 0.5 - cy
		dy2 := dy * dy
		dyShadow := dy - shadowOffY
		dyShadow2 := dyShadow * dyShadow
		rowOff := y * stride
		for x := minX; x <= maxX; x++ {
			dx := float64(x) + 0.5 - cx
			dx2 := dx * dx
			distSq := dx2 + dy2

			if distSq > lensOuterSq {
				shadowDistSq := dx2 + dyShadow2
				if shadowDistSq >= outerRSq {
					continue
				}
				distShadow := math.Sqrt(shadowDistSq)
				if distShadow > radius-0.5 {
					t := 1.0 - (distShadow-radius)/shadowPad
					if t > 0 {
						if t > 1 {
							t = 1
						}
						sa := uint8(math.Round(t * t * 110))
						if sa > 0 {
							idx := rowOff + x*4
							// SrcOver PARGB para sombra preta (0,0,0,sa) sobre dst
							invSa := 1.0 - float64(sa)/255.0
							outB := uint8(math.Round(float64(dst[idx]) * invSa))
							outG := uint8(math.Round(float64(dst[idx+1]) * invSa))
							outR := uint8(math.Round(float64(dst[idx+2]) * invSa))
							outA := uint8(math.Round(float64(sa) + float64(dst[idx+3])*invSa))
							dst[idx] = clampUint8(outB, outA)
							dst[idx+1] = clampUint8(outG, outA)
							dst[idx+2] = clampUint8(outR, outA)
							dst[idx+3] = outA
						}
					}
				}
				continue
			}

			dist := math.Sqrt(distSq)
			idx := rowOff + x*4

			// Antialiasing de 1px na borda da lente
			cov := 1.0
			if dist > radius-0.5 {
				cov = (radius + 0.5) - dist
				if cov < 0 {
					cov = 0
				} else if cov > 1 {
					cov = 1
				}
			}

			sx := cx + dx*invZoom - 0.5
			sy := cy + dy*invZoom - 0.5

			var b, g, r float64
			if sx < 0 || sy < 0 || sx >= float64(w-1) || sy >= float64(h-1) {
				if sx >= -0.5 && sy >= -0.5 && sx <= float64(w)-0.5 && sy <= float64(h)-0.5 {
					ix := int(math.Round(sx))
					iy := int(math.Round(sy))
					if ix < 0 {
						ix = 0
					} else if ix >= w {
						ix = w - 1
					}
					if iy < 0 {
						iy = 0
					} else if iy >= h {
						iy = h - 1
					}
					sIdx := iy*stride + ix*4
					b = float64(snap[sIdx])
					g = float64(snap[sIdx+1])
					r = float64(snap[sIdx+2])
				} else {
					// Cor de fundo #020617 (BGRA: 0x17, 0x06, 0x02)
					b = 0x17
					g = 0x06
					r = 0x02
				}
			} else {
				x0 := int(sx)
				y0 := int(sy)
				fx := sx - float64(x0)
				fy := sy - float64(y0)
				w00 := (1 - fx) * (1 - fy)
				w10 := fx * (1 - fy)
				w01 := (1 - fx) * fy
				w11 := fx * fy

				i00 := y0*stride + x0*4
				i10 := i00 + 4
				i01 := i00 + stride
				i11 := i01 + 4

				b = float64(snap[i00])*w00 + float64(snap[i10])*w10 + float64(snap[i01])*w01 + float64(snap[i11])*w11
				g = float64(snap[i00+1])*w00 + float64(snap[i10+1])*w10 + float64(snap[i01+1])*w01 + float64(snap[i11+1])*w11
				r = float64(snap[i00+2])*w00 + float64(snap[i10+2])*w10 + float64(snap[i01+2])*w01 + float64(snap[i11+2])*w11
			}

			alpha := uint8(math.Round(cov * 255))
			scale := float64(alpha) / 255.0
			srcB := clampUint8(uint8(math.Round(clampFloat(b, 0, 255)*scale)), alpha)
			srcG := clampUint8(uint8(math.Round(clampFloat(g, 0, 255)*scale)), alpha)
			srcR := clampUint8(uint8(math.Round(clampFloat(r, 0, 255)*scale)), alpha)

			if alpha == 255 || dst[idx+3] == 0 {
				dst[idx] = srcB
				dst[idx+1] = srcG
				dst[idx+2] = srcR
				dst[idx+3] = alpha
			} else {
				// SrcOver PARGB na borda antialiased preservando formas/sombra atrás
				invA := 1.0 - float64(alpha)/255.0
				outA := uint8(math.Round(float64(alpha) + float64(dst[idx+3])*invA))
				outB := uint8(math.Round(float64(srcB) + float64(dst[idx])*invA))
				outG := uint8(math.Round(float64(srcG) + float64(dst[idx+1])*invA))
				outR := uint8(math.Round(float64(srcR) + float64(dst[idx+2])*invA))
				dst[idx] = clampUint8(outB, outA)
				dst[idx+1] = clampUint8(outG, outA)
				dst[idx+2] = clampUint8(outR, outA)
				dst[idx+3] = outA
			}
		}
	}
}

func clampUint8(v, maxVal uint8) uint8 {
	if v > maxVal {
		return maxVal
	}
	return v
}

func clampFloat(v, minVal, maxVal float64) float64 {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func drawMagnifierChromeGDIPlus(canvas *winui.PARGBCanvas, cx, cy, radius float64, pinned bool) {
	if canvas == nil || radius <= 4 {
		return
	}
	// Retículo central sutil com vão no centro
	reticleARGB := uint32(0x80FFFFFF)
	reticlePolys := make([][]winui.PointF, 0, 4)
	reticlePolys = append(reticlePolys, buildPolylinePolygons([]winui.PointF{
		{X: float32(cx - 10), Y: float32(cy)},
		{X: float32(cx - 4), Y: float32(cy)},
	}, 1.2)...)
	reticlePolys = append(reticlePolys, buildPolylinePolygons([]winui.PointF{
		{X: float32(cx + 4), Y: float32(cy)},
		{X: float32(cx + 10), Y: float32(cy)},
	}, 1.2)...)
	reticlePolys = append(reticlePolys, buildPolylinePolygons([]winui.PointF{
		{X: float32(cx), Y: float32(cy - 10)},
		{X: float32(cx), Y: float32(cy - 4)},
	}, 1.2)...)
	reticlePolys = append(reticlePolys, buildPolylinePolygons([]winui.PointF{
		{X: float32(cx), Y: float32(cy + 4)},
		{X: float32(cx), Y: float32(cy + 10)},
	}, 1.2)...)
	canvas.FillPolygons(reticlePolys, reticleARGB, true)

	// Anel externo escuro + anel principal (azul se fixada, branco se livre)
	ringStroke := 2.0
	ringARGB := uint32(0xE6FFFFFF)
	if pinned {
		ringStroke = 3.0
		ringARGB = uint32(0xFF3B82F6)
	}
	outerPolys := buildEllipseRingPolygons(
		cx-(radius+1.5), cy-(radius+1.5),
		cx+(radius+1.5), cy+(radius+1.5),
		1.2,
	)
	canvas.FillPolygons(outerPolys, 0x73000000, false)

	mainPolys := buildEllipseRingPolygons(
		cx-radius, cy-radius,
		cx+radius, cy+radius,
		ringStroke,
	)
	canvas.FillPolygons(mainPolys, ringARGB, false)
}

func drawLaserPointerGDIPlus(canvas *winui.PARGBCanvas, w, h int, laser *AnnotationLaser, now time.Time) {
	if canvas == nil || laser == nil || len(laser.Points) == 0 || w <= 0 || h <= 0 {
		return
	}
	stroke := laser.Width
	if stroke < 1 {
		stroke = 1
	}
	rgb := laser.ColorRGB & 0x00FFFFFF

	// Rastro luminoso com decaimento quadrático por idade
	for i := 0; i+1 < len(laser.Points); i++ {
		p0 := laser.Points[i]
		p1 := laser.Points[i+1]
		age := now.Sub(p0.At)
		if age < 0 {
			age = 0
		}
		t := 1.0 - float64(age)/float64(LaserTrailTTL)
		if t <= 0 {
			continue
		}
		if t > 1 {
			t = 1
		}
		fade := t * t
		segPts := []winui.PointF{
			{X: float32(p0.X * float64(w)), Y: float32(p0.Y * float64(h))},
			{X: float32(p1.X * float64(w)), Y: float32(p1.Y * float64(h))},
		}
		segWidth := math.Max(1.5, stroke*(0.35+0.65*t))

		if glowAlpha := uint32(math.Round(fade * 80)); glowAlpha > 0 {
			canvas.FillPolygons(buildPolylinePolygons(segPts, segWidth+10*t), (glowAlpha<<24)|rgb, true)
		}
		if mainAlpha := uint32(math.Round(fade * 220)); mainAlpha > 0 {
			canvas.FillPolygons(buildPolylinePolygons(segPts, segWidth), (mainAlpha<<24)|rgb, true)
		}
		if coreAlpha := uint32(math.Round(fade * 230)); coreAlpha > 0 {
			canvas.FillPolygons(buildPolylinePolygons(segPts, math.Max(1.2, segWidth*0.42)), (coreAlpha<<24)|0x00FFFFFF, true)
		}
	}

	// Cabeça luminosa do apontador laser no último ponto
	head := laser.Points[len(laser.Points)-1]
	hx := head.X * float64(w)
	hy := head.Y * float64(h)
	headRadius := math.Max(6.0, stroke*1.3)

	canvas.FillPolygons([][]winui.PointF{buildCirclePolygon(hx, hy, headRadius+8, 24)}, 0x40000000|rgb, true)
	canvas.FillPolygons([][]winui.PointF{buildCirclePolygon(hx, hy, headRadius+3, 24)}, 0x80000000|rgb, true)
	canvas.FillPolygons([][]winui.PointF{buildCirclePolygon(hx, hy, headRadius, 24)}, 0xFF000000|rgb, true)
	canvas.FillPolygons([][]winui.PointF{buildCirclePolygon(hx, hy, math.Max(2.5, headRadius*0.45), 16)}, 0xFFFFFFFF, true)
}

func drawAnnotationShapeGDIPlus(canvas *winui.PARGBCanvas, w, h int, sh AnnotationShape) {
	minPts := 2
	if sh.Tool == AnnotationToolNumber {
		minPts = 1
	}
	if canvas == nil || len(sh.Points) < minPts || sh.Alpha <= 0 {
		return
	}
	alphaByte := uint32(math.Round(clamp01(sh.Alpha) * 255))
	if alphaByte == 0 {
		return
	}
	haloAlpha := uint32(math.Round(clamp01(sh.Alpha) * 115))
	haloARGB := (haloAlpha << 24) | 0x000000
	mainARGB := (alphaByte << 24) | (sh.ColorRGB & 0x00FFFFFF)

	stroke := sh.Width
	if stroke < 1 {
		stroke = 1
	}

	switch sh.Tool {
	case AnnotationToolArrow:
		p0 := winui.PointF{X: float32(sh.Points[0].X * float64(w)), Y: float32(sh.Points[0].Y * float64(h))}
		p1 := winui.PointF{X: float32(sh.Points[len(sh.Points)-1].X * float64(w)), Y: float32(sh.Points[len(sh.Points)-1].Y * float64(h))}
		if haloAlpha > 0 {
			canvas.FillPolygons(buildArrowPolygons(p0, p1, stroke+3), haloARGB, true)
		}
		canvas.FillPolygons(buildArrowPolygons(p0, p1, stroke), mainARGB, true)

	case AnnotationToolRect:
		p0 := sh.Points[0]
		p1 := sh.Points[len(sh.Points)-1]
		x0, x1 := math.Min(p0.X, p1.X)*float64(w), math.Max(p0.X, p1.X)*float64(w)
		y0, y1 := math.Min(p0.Y, p1.Y)*float64(h), math.Max(p0.Y, p1.Y)*float64(h)
		if haloAlpha > 0 {
			canvas.FillPolygons(buildRectRingPolygons(x0, y0, x1, y1, stroke+3), haloARGB, false)
		}
		canvas.FillPolygons(buildRectRingPolygons(x0, y0, x1, y1, stroke), mainARGB, false)

	case AnnotationToolEllipse:
		p0 := sh.Points[0]
		p1 := sh.Points[len(sh.Points)-1]
		x0, x1 := math.Min(p0.X, p1.X)*float64(w), math.Max(p0.X, p1.X)*float64(w)
		y0, y1 := math.Min(p0.Y, p1.Y)*float64(h), math.Max(p0.Y, p1.Y)*float64(h)
		if haloAlpha > 0 {
			canvas.FillPolygons(buildEllipseRingPolygons(x0, y0, x1, y1, stroke+3), haloARGB, false)
		}
		canvas.FillPolygons(buildEllipseRingPolygons(x0, y0, x1, y1, stroke), mainARGB, false)

	case AnnotationToolFreehand:
		pts := make([]winui.PointF, len(sh.Points))
		for i, pt := range sh.Points {
			pts[i] = winui.PointF{
				X: float32(pt.X * float64(w)),
				Y: float32(pt.Y * float64(h)),
			}
		}
		if haloAlpha > 0 {
			canvas.FillPolygons(buildPolylinePolygons(pts, stroke+3), haloARGB, true)
		}
		canvas.FillPolygons(buildPolylinePolygons(pts, stroke), mainARGB, true)

	case AnnotationToolLaser:
		pts := make([]winui.PointF, len(sh.Points))
		for i, pt := range sh.Points {
			pts[i] = winui.PointF{
				X: float32(pt.X * float64(w)),
				Y: float32(pt.Y * float64(h)),
			}
		}
		glowAlpha := uint32(math.Round(clamp01(sh.Alpha) * 72))
		if glowAlpha > 0 {
			glowARGB := (glowAlpha << 24) | (sh.ColorRGB & 0x00FFFFFF)
			canvas.FillPolygons(buildPolylinePolygons(pts, stroke+10), glowARGB, true)
		}
		if haloAlpha > 0 {
			canvas.FillPolygons(buildPolylinePolygons(pts, stroke+3), haloARGB, true)
		}
		canvas.FillPolygons(buildPolylinePolygons(pts, stroke), mainARGB, true)
		coreAlpha := uint32(math.Round(clamp01(sh.Alpha) * 215))
		if coreAlpha > 0 {
			coreARGB := (coreAlpha << 24) | 0x00FFFFFF
			canvas.FillPolygons(buildPolylinePolygons(pts, math.Max(1.5, stroke*0.42)), coreARGB, true)
		}

	case AnnotationToolNumber:
		// Selo circular da etiqueta numerada, centrado no ponto clicado.
		if len(sh.Points) < 1 {
			return
		}
		cx := sh.Points[0].X * float64(w)
		cy := sh.Points[0].Y * float64(h)
		r := math.Max(16, math.Min(float64(w), float64(h))*0.02)
		if haloAlpha > 0 {
			canvas.FillPolygons([][]winui.PointF{buildCirclePolygon(cx, cy, r+3, 32)}, haloARGB, true)
		}
		canvas.FillPolygons([][]winui.PointF{buildCirclePolygon(cx, cy, r, 32)}, mainARGB, true)
		drawAnnotationNumberGlyphs(canvas, cx, cy, r, sh.Text, alphaByte)
	}
}

// drawAnnotationNumberGlyphs desenha os dígitos da etiqueta em 7-segmentos
// (traços grossos brancos) dentro do selo. O PARGBCanvas só oferece
// FillPolygons (não há GDI+ text), então os dígitos são vetoriais.
func drawAnnotationNumberGlyphs(canvas *winui.PARGBCanvas, cx, cy, r float64, text string, alphaByte uint32) {
	if canvas == nil || text == "" {
		return
	}
	// bits: A=1, B=2, C=4, D=8, E=16, F=32, G=64
	segTable := [10]uint8{63, 6, 91, 79, 102, 109, 125, 7, 127, 111}
	digits := make([]uint8, 0, len(text))
	for _, ch := range text {
		if ch >= '0' && ch <= '9' {
			digits = append(digits, segTable[ch-'0'])
		}
	}
	if len(digits) == 0 {
		return
	}

	boxW := r * 0.62
	boxH := r * 1.25
	gap := r * 0.12
	totalW := float64(len(digits))*boxW + float64(len(digits)-1)*gap
	x0 := cx - totalW/2
	y0 := cy - boxH/2
	thick := math.Max(2, r*0.16)
	argb := (alphaByte << 24) | 0x00FFFFFF

	// Um segmento é um par de pontos normalizados (0..1) na caixa do dígito.
	type seg struct {
		x1, y1, x2, y2 float64
	}
	segs := [7]seg{
		{0.16, 0.12, 0.84, 0.12}, // A topo
		{0.88, 0.20, 0.88, 0.48}, // B dir. cima
		{0.88, 0.55, 0.88, 0.82}, // C dir. baixo
		{0.16, 0.88, 0.84, 0.88}, // D base
		{0.12, 0.55, 0.12, 0.82}, // E esq. baixo
		{0.12, 0.20, 0.12, 0.48}, // F esq. cima
		{0.16, 0.50, 0.84, 0.50}, // G meio
	}
	for i, bits := range digits {
		dx := x0 + float64(i)*(boxW+gap)
		for b := 0; b < 7; b++ {
			if bits&(1<<uint(b)) == 0 {
				continue
			}
			s := segs[b]
			pts := []winui.PointF{
				{X: float32(dx + s.x1*boxW), Y: float32(y0 + s.y1*boxH)},
				{X: float32(dx + s.x2*boxW), Y: float32(y0 + s.y2*boxH)},
			}
			canvas.FillPolygons(buildPolylinePolygons(pts, thick), argb, true)
		}
	}
}

func buildArrowPolygons(p0, p1 winui.PointF, stroke float64) [][]winui.PointF {
	dx := float64(p1.X - p0.X)
	dy := float64(p1.Y - p0.Y)
	dist := math.Hypot(dx, dy)
	if dist < 2 {
		return [][]winui.PointF{buildCirclePolygon(float64(p0.X), float64(p0.Y), stroke/2, 12)}
	}

	ux, uy := dx/dist, dy/dist
	px, py := -uy, ux

	headLen := math.Max(16, stroke*4.2)
	if headLen > dist*0.75 {
		headLen = dist * 0.75
	}
	headHalfW := math.Max(9, stroke*2.1)
	halfW := stroke / 2

	baseX := float64(p1.X) - ux*headLen
	baseY := float64(p1.Y) - uy*headLen

	shaft := []winui.PointF{
		{X: float32(float64(p0.X) + px*halfW), Y: float32(float64(p0.Y) + py*halfW)},
		{X: float32(baseX + px*halfW), Y: float32(baseY + py*halfW)},
		{X: float32(baseX - px*halfW), Y: float32(baseY - py*halfW)},
		{X: float32(float64(p0.X) - px*halfW), Y: float32(float64(p0.Y) - py*halfW)},
	}
	head := []winui.PointF{
		p1,
		{X: float32(baseX + px*headHalfW), Y: float32(baseY + py*headHalfW)},
		{X: float32(baseX - px*headHalfW), Y: float32(baseY - py*headHalfW)},
	}
	return [][]winui.PointF{shaft, head}
}

func buildRectRingPolygons(x0, y0, x1, y1, stroke float64) [][]winui.PointF {
	half := stroke / 2
	ox0, oy0, ox1, oy1 := x0-half, y0-half, x1+half, y1+half
	ix0, iy0, ix1, iy1 := x0+half, y0+half, x1-half, y1-half

	outer := []winui.PointF{
		{X: float32(ox0), Y: float32(oy0)},
		{X: float32(ox1), Y: float32(oy0)},
		{X: float32(ox1), Y: float32(oy1)},
		{X: float32(ox0), Y: float32(oy1)},
	}
	if ix1 <= ix0 || iy1 <= iy0 {
		return [][]winui.PointF{outer}
	}
	inner := []winui.PointF{
		{X: float32(ix0), Y: float32(iy0)},
		{X: float32(ix1), Y: float32(iy0)},
		{X: float32(ix1), Y: float32(iy1)},
		{X: float32(ix0), Y: float32(iy1)},
	}
	return [][]winui.PointF{outer, inner}
}

func buildEllipseRingPolygons(x0, y0, x1, y1, stroke float64) [][]winui.PointF {
	const segments = 56
	cx := (x0 + x1) / 2
	cy := (y0 + y1) / 2
	rx := math.Max(1, (x1-x0)/2)
	ry := math.Max(1, (y1-y0)/2)
	half := stroke / 2

	outer := make([]winui.PointF, segments)
	for i := 0; i < segments; i++ {
		ang := 2 * math.Pi * float64(i) / segments
		outer[i] = winui.PointF{
			X: float32(cx + (rx+half)*math.Cos(ang)),
			Y: float32(cy + (ry+half)*math.Sin(ang)),
		}
	}
	irx, iry := rx-half, ry-half
	if irx <= 1 || iry <= 1 {
		return [][]winui.PointF{outer}
	}
	inner := make([]winui.PointF, segments)
	for i := 0; i < segments; i++ {
		ang := 2 * math.Pi * float64(i) / segments
		inner[i] = winui.PointF{
			X: float32(cx + irx*math.Cos(ang)),
			Y: float32(cy + iry*math.Sin(ang)),
		}
	}
	return [][]winui.PointF{outer, inner}
}

func buildPolylinePolygons(pts []winui.PointF, stroke float64) [][]winui.PointF {
	half := stroke / 2
	polys := make([][]winui.PointF, 0, len(pts)*2)
	for i := 0; i < len(pts); i++ {
		polys = append(polys, buildCirclePolygon(float64(pts[i].X), float64(pts[i].Y), half, 10))
		if i+1 >= len(pts) {
			break
		}
		p0, p1 := pts[i], pts[i+1]
		dx := float64(p1.X - p0.X)
		dy := float64(p1.Y - p0.Y)
		dist := math.Hypot(dx, dy)
		if dist < 0.5 {
			continue
		}
		px := (-dy / dist) * half
		py := (dx / dist) * half
		polys = append(polys, []winui.PointF{
			{X: float32(float64(p0.X) + px), Y: float32(float64(p0.Y) + py)},
			{X: float32(float64(p1.X) + px), Y: float32(float64(p1.Y) + py)},
			{X: float32(float64(p1.X) - px), Y: float32(float64(p1.Y) - py)},
			{X: float32(float64(p0.X) - px), Y: float32(float64(p0.Y) - py)},
		})
	}
	return polys
}

func buildCirclePolygon(cx, cy, r float64, segments int) []winui.PointF {
	if r < 0.5 {
		r = 0.5
	}
	poly := make([]winui.PointF, segments)
	for i := 0; i < segments; i++ {
		ang := 2 * math.Pi * float64(i) / float64(segments)
		poly[i] = winui.PointF{
			X: float32(cx + r*math.Cos(ang)),
			Y: float32(cy + r*math.Sin(ang)),
		}
	}
	return poly
}
