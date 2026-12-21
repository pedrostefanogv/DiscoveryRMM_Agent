//go:build windows

package screen

import (
	"runtime"
	"sync"
	"syscall"
	"testing"
	"unsafe"
)

func TestDXGIStagingFormatHDRFallback(t *testing.T) {
	if got := selectDXGIStagingFormat(true); got != DXGI_FORMAT_R16G16B16A16_FLOAT {
		t.Fatalf("selectDXGIStagingFormat(true) = %d, want %d", got, DXGI_FORMAT_R16G16B16A16_FLOAT)
	}
	if got := selectDXGIStagingFormat(false); got != DXGI_FORMAT_B8G8R8A8_UNORM {
		t.Fatalf("selectDXGIStagingFormat(false) = %d, want %d", got, DXGI_FORMAT_B8G8R8A8_UNORM)
	}
}

func TestDXGIAccessLostHRESULTClassification(t *testing.T) {
	for _, hr := range []uintptr{DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_DEVICE_REMOVED, DXGI_ERROR_DEVICE_RESET} {
		if !isDXGIAccessLostHR(hr) {
			t.Fatalf("expected isDXGIAccessLostHR(0x%X) = true", uint32(hr))
		}
	}
	for _, hr := range []uintptr{0, DXGI_ERROR_WAIT_TIMEOUT, DXGI_ERROR_MORE_DATA, DXGI_ERROR_NOT_FOUND} {
		if isDXGIAccessLostHR(hr) {
			t.Fatalf("expected isDXGIAccessLostHR(0x%X) = false", uint32(hr))
		}
	}
}

func TestDXGICapturerCloseAndD3D11DeviceSafety(t *testing.T) {
	// LockOSThread balances Close()'s UnlockOSThread on this test goroutine.
	runtime.LockOSThread()
	c := &dxgiCapturer{
		width:         1920,
		height:        1080,
		gpuFrameValid: true,
	}
	if c.D3D11Device() != 0 {
		t.Fatal("expected D3D11Device() == 0 when d3dDevice is nil")
	}
	if _, _, _, _, _, ok := c.LastGPUFrame(); ok {
		t.Fatal("expected LastGPUFrame() ok == false when gpuTex is nil")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close() returned error: %v", err)
	}
	// Second Close() must be a safe no-op (no double UnlockOSThread).
	if err := c.Close(); err != nil {
		t.Fatalf("second Close() returned error: %v", err)
	}
	if c.D3D11Device() != 0 {
		t.Fatal("expected D3D11Device() == 0 after Close()")
	}
	if _, _, _, _, _, ok := c.LastGPUFrame(); ok {
		t.Fatal("expected LastGPUFrame() ok == false after Close()")
	}
	if _, err := c.AcquireNextFrame(); err == nil {
		t.Fatal("expected AcquireNextFrame() to fail after Close()")
	}
	if _, _, _, _, _, err := c.AcquireNextGPUFrame(); err == nil {
		t.Fatal("expected AcquireNextGPUFrame() to fail after Close()")
	}
}

func TestComCallStackAllocationFree(t *testing.T) {
	cb := syscall.NewCallback(func(this, a, b, c uintptr) uintptr {
		return a + b + c
	})
	vtable := [4]uintptr{0, 0, 0, cb}
	obj := unsafe.Pointer(&vtable[0])
	objPtr := unsafe.Pointer(&obj)

	r1, _, _ := comCall(objPtr, 3, 10, 20, 12)
	if r1 != 42 {
		t.Fatalf("comCall returned %d, want 42", r1)
	}

	allocs := testing.AllocsPerRun(100, func() {
		r, _, _ := comCall(objPtr, 3, 1, 2, 3)
		if r != 6 {
			t.Fatalf("unexpected result %d", r)
		}
	})
	if allocs > 0 {
		t.Fatalf("comCall allocated %.1f times per call, want 0 (stack array)", allocs)
	}
}

func TestDXGIGoD3dResolveOriginIdenticalMonitors(t *testing.T) {
	mons := []Monitor{
		{Index: 0, X: 0, Y: 0, Width: 1920, Height: 1080, IsPrimary: true},
		{Index: 1, X: 1920, Y: 0, Width: 1920, Height: 1080, IsPrimary: false},
		{Index: 2, X: -1920, Y: 0, Width: 1920, Height: 1080, IsPrimary: false},
	}

	x0, y0 := resolveGoD3dOrigin(mons, 0, 1920, 1080)
	if x0 != 0 || y0 != 0 {
		t.Fatalf("monitor 0 origin = (%d,%d), want (0,0)", x0, y0)
	}
	x1, y1 := resolveGoD3dOrigin(mons, 1, 1920, 1080)
	if x1 != 1920 || y1 != 0 {
		t.Fatalf("monitor 1 origin = (%d,%d), want (1920,0)", x1, y1)
	}
	x2, y2 := resolveGoD3dOrigin(mons, 2, 1920, 1080)
	if x2 != -1920 || y2 != 0 {
		t.Fatalf("monitor 2 origin = (%d,%d), want (-1920,0)", x2, y2)
	}

	// Fallback by resolution when monitorIndex is out of range or mismatched.
	mixed := []Monitor{
		{Index: 0, X: 0, Y: 0, Width: 2560, Height: 1440},
		{Index: 1, X: 2560, Y: 0, Width: 1920, Height: 1080},
	}
	xm, ym := resolveGoD3dOrigin(mixed, 0, 1920, 1080)
	if xm != 2560 || ym != 0 {
		t.Fatalf("fallback origin = (%d,%d), want (2560,0)", xm, ym)
	}
}

func TestDXGIGoD3dCloseGuardAndNoNilDeref(t *testing.T) {
	runtime.LockOSThread()
	c := &dxgiGoD3dCapturer{
		width:          1920,
		height:         1080,
		originX:        1920,
		originY:        0,
		firstFrameDone: true,
	}
	// dup is nil: must return error, never panic.
	if _, err := c.AcquireNextFrame(); err == nil {
		t.Fatal("expected error when dup is nil")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	// Idempotent second Close().
	if err := c.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	if c.D3D11Device() != 0 {
		t.Fatal("expected D3D11Device() == 0 after Close()")
	}
	if _, err := c.AcquireNextFrame(); err == nil {
		t.Fatal("expected error on AcquireNextFrame after Close()")
	}
	x, y, w, h := c.Geometry()
	if x != 1920 || y != 0 || w != 1920 || h != 1080 {
		t.Fatalf("unexpected Geometry: (%d,%d,%d,%d)", x, y, w, h)
	}
}

func TestGDICapturerConcurrentGeometryAndClose(t *testing.T) {
	runtime.LockOSThread()
	c := &gdiCapturer{
		width:   1280,
		height:  720,
		offsetX: 100,
		offsetY: 50,
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_, _, _, _ = c.Geometry()
		}
	}()

	if err := c.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	wg.Wait()

	if _, err := c.AcquireNextFrame(); err == nil {
		t.Fatal("expected AcquireNextFrame() to fail after Close()")
	}
}

func TestWGCCapturerClosedSafety(t *testing.T) {
	runtime.LockOSThread()
	c := &wgcCapturer{
		width:  1920,
		height: 1080,
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	if _, err := c.AcquireNextFrame(); err == nil {
		t.Fatal("expected AcquireNextFrame() to fail after Close()")
	}
}
