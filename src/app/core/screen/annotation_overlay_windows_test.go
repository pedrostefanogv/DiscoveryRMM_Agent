//go:build windows

package screen

import (
	"image"
	"testing"
	"time"
	"unsafe"

	"discovery/app/core/winui"
)

func TestAnnotationOverlay_ClickThroughAndVisibilityLifecycle(t *testing.T) {
	ov := NewAnnotationOverlay(image.Rect(0, 0, 320, 240))
	defer ov.Close()

	ov.mu.Lock()
	hwnd := ov.hwnd
	ov.mu.Unlock()
	if hwnd == 0 {
		t.Fatalf("esperava hwnd criado")
	}

	const gwlExStyle = ^uintptr(19) // -20
	getWindowLongPtr := annoUser32.NewProc("GetWindowLongPtrW")
	isWindowVisible := annoUser32.NewProc("IsWindowVisible")

	exStyle, _, _ := getWindowLongPtr.Call(hwnd, gwlExStyle)
	required := uintptr(winui.ExStyleLayered | winui.ExStyleTransparent | winui.ExStyleTopmost | winui.ExStyleNoActivate | winui.ExStyleToolWindow)
	if exStyle&required != required {
		t.Fatalf("exStyle=%#x não contém todas as flags click-through/topmost requeridas (%#x)", exStyle, required)
	}

	vis, _, _ := isWindowVisible.Call(hwnd)
	if vis != 0 {
		t.Fatalf("overlay deveria iniciar oculto")
	}

	if err := ov.HandleCommand([]byte(`{"op":"add","id":"s1","tool":"arrow","color":"#FF3B30","width":5,"points":[{"x":0.1,"y":0.1},{"x":0.8,"y":0.8}]}`)); err != nil {
		t.Fatalf("HandleCommand(add) falhou: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		vis, _, _ = isWindowVisible.Call(hwnd)
		if vis != 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if vis == 0 {
		t.Fatalf("overlay deveria ficar visível após adicionar anotação")
	}

	ov.Clear()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		vis, _, _ = isWindowVisible.Call(hwnd)
		if vis == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if vis != 0 {
		t.Fatalf("overlay deveria voltar a ocultar após Clear()")
	}

	ov.SetBounds(image.Rect(100, 100, 500, 400))
	ov.Close()
	ov.Close() // idempotente
}

func TestAnnotationOverlay_PARGBPixelsAndWinding(t *testing.T) {
	const w, h = 320, 240
	buf := make([]byte, w*h*4)

	canvas := winui.NewPARGBCanvas(unsafe.Pointer(&buf[0]), w, h)
	if canvas == nil {
		t.Fatalf("NewPARGBCanvas retornou nil")
	}
	defer canvas.Close()

	shapes := []AnnotationShape{
		{
			Tool:     AnnotationToolArrow,
			ColorRGB: 0xFF3B30,
			Width:    6,
			Alpha:    0.75,
			Points:   []AnnotationPoint{{X: 0.1, Y: 0.2}, {X: 0.4, Y: 0.2}},
		},
		{
			Tool:     AnnotationToolRect,
			ColorRGB: 0x34C759,
			Width:    5,
			Alpha:    1.0,
			Points:   []AnnotationPoint{{X: 0.5, Y: 0.1}, {X: 0.8, Y: 0.4}},
		},
		{
			Tool:     AnnotationToolEllipse,
			ColorRGB: 0x0A84FF,
			Width:    5,
			Alpha:    1.0,
			Points:   []AnnotationPoint{{X: 0.1, Y: 0.5}, {X: 0.4, Y: 0.9}},
		},
		{
			Tool:     AnnotationToolFreehand,
			ColorRGB: 0xFFCC00,
			Width:    10,
			Alpha:    1.0,
			Points: []AnnotationPoint{
				{X: 0.5, Y: 0.7},
				{X: 0.7, Y: 0.7},
				{X: 0.6, Y: 0.6},
				{X: 0.6, Y: 0.8},
			},
		},
		{
			Tool:     AnnotationToolLaser,
			ColorRGB: 0xFF3B30,
			Width:    6,
			Alpha:    0.85,
			Points: []AnnotationPoint{
				{X: 0.2, Y: 0.35},
				{X: 0.45, Y: 0.35},
			},
		},
	}

	for _, sh := range shapes {
		drawAnnotationShapeGDIPlus(canvas, w, h, sh)
	}

	nonZeroAlpha := 0
	for i := 0; i < len(buf); i += 4 {
		b, g, r, a := buf[i], buf[i+1], buf[i+2], buf[i+3]
		if a > 0 {
			nonZeroAlpha++
		}
		if b > a || g > a || r > a {
			t.Fatalf("pixel %d viola premultiplied alpha: BGRA=(%d,%d,%d,%d)", i/4, b, g, r, a)
		}
	}
	if nonZeroAlpha == 0 {
		t.Fatalf("nenhum pixel desenhado no buffer PARGB")
	}

	// Verifica que o vértice de junção do freehand (0.7, 0.7) não ficou com buraco (FillModeWinding).
	jx := int(0.7 * w)
	jy := int(0.7 * h)
	idx := (jy*w + jx) * 4
	if buf[idx+3] < 200 {
		t.Fatalf("junção do freehand com alpha baixo (%d) — possível buraco de FillModeAlternate", buf[idx+3])
	}
}

func TestDrawMagnifierLens_MagnifiesAndPreservesPARGB(t *testing.T) {
	const w, h = 160, 120
	snap := make([]byte, w*h*4)
	dst := make([]byte, w*h*4)

	// Metade esquerda vermelha (BGRA: 0,0,255,255), metade direita azul (255,0,0,255)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := (y*w + x) * 4
			if x < w/2 {
				snap[idx], snap[idx+1], snap[idx+2], snap[idx+3] = 0, 0, 255, 255
			} else {
				snap[idx], snap[idx+1], snap[idx+2], snap[idx+3] = 255, 0, 0, 255
			}
		}
	}

	drawMagnifierLens(dst, snap, w, h, 80, 60, 30, 2.0)

	// Fora da lente e da sombra (canto 0,0) deve permanecer transparente
	if dst[3] != 0 {
		t.Fatalf("pixel fora da lente deveria ser transparente, alpha=%d", dst[3])
	}

	// Lado esquerdo dentro da lente (x=70, y=60) deve ser vermelho opaco
	leftIdx := (60*w + 70) * 4
	if dst[leftIdx+3] != 255 || dst[leftIdx+2] < 200 || dst[leftIdx] > 50 {
		t.Fatalf("pixel esquerdo na lente inesperado: BGRA=(%d,%d,%d,%d)", dst[leftIdx], dst[leftIdx+1], dst[leftIdx+2], dst[leftIdx+3])
	}

	// Lado direito dentro da lente (x=90, y=60) deve ser azul opaco
	rightIdx := (60*w + 90) * 4
	if dst[rightIdx+3] != 255 || dst[rightIdx] < 200 || dst[rightIdx+2] > 50 {
		t.Fatalf("pixel direito na lente inesperado: BGRA=(%d,%d,%d,%d)", dst[rightIdx], dst[rightIdx+1], dst[rightIdx+2], dst[rightIdx+3])
	}

	// Invariante premultiplied alpha em todo o buffer
	for i := 0; i < len(dst); i += 4 {
		b, g, r, a := dst[i], dst[i+1], dst[i+2], dst[i+3]
		if b > a || g > a || r > a {
			t.Fatalf("pixel %d viola premultiplied alpha: BGRA=(%d,%d,%d,%d)", i/4, b, g, r, a)
		}
	}
}

func TestDrawMagnifierLens_ComposesOverExistingShapesAndWhiteBorder(t *testing.T) {
	const w, h = 160, 120
	snap := make([]byte, w*h*4)
	dst := make([]byte, w*h*4)

	// Snapshot todo branco (255,255,255,255) para testar borda AA sem overflow PARGB
	for i := 0; i < len(snap); i += 4 {
		snap[i], snap[i+1], snap[i+2], snap[i+3] = 255, 255, 255, 255
	}

	// Preenche dst com forma verde semitransparente (PARGB: B=0, G=128, R=0, A=128)
	for i := 0; i < len(dst); i += 4 {
		dst[i], dst[i+1], dst[i+2], dst[i+3] = 0, 128, 0, 128
	}

	drawMagnifierLens(dst, snap, w, h, 80, 60, 30, 2.5)

	// Na região da sombra (logo abaixo da lente: x=80, y=95), o canal verde da forma
	// anterior deve ser preservado (atenuado pela sombra), nunca zerado.
	shadowIdx := (95*w + 80) * 4
	if dst[shadowIdx+1] == 0 {
		t.Fatalf("sombra apagou o conteúdo verde anterior: BGRA=(%d,%d,%d,%d)", dst[shadowIdx], dst[shadowIdx+1], dst[shadowIdx+2], dst[shadowIdx+3])
	}

	// Invariante premultiplied alpha em todo o buffer
	for i := 0; i < len(dst); i += 4 {
		b, g, r, a := dst[i], dst[i+1], dst[i+2], dst[i+3]
		if b > a || g > a || r > a {
			t.Fatalf("pixel %d viola premultiplied alpha: BGRA=(%d,%d,%d,%d)", i/4, b, g, r, a)
		}
	}
}

func TestDrawLaserPointerGDIPlus_HeadTrailAndPARGB(t *testing.T) {
	const w, h = 240, 160
	buf := make([]byte, w*h*4)
	canvas := winui.NewPARGBCanvas(unsafe.Pointer(&buf[0]), w, h)
	if canvas == nil {
		t.Fatalf("NewPARGBCanvas retornou nil")
	}
	defer canvas.Close()

	now := time.Unix(4000, 0)
	laser := &AnnotationLaser{
		ColorRGB: 0xFF3B30,
		Width:    5,
		Points: []AnnotationLaserPoint{
			{X: 0.2, Y: 0.5, At: now.Add(-200 * time.Millisecond)},
			{X: 0.6, Y: 0.5, At: now},
		},
	}

	drawLaserPointerGDIPlus(canvas, w, h, laser, now)

	headX, headY := int(0.6*w), int(0.5*h)
	headIdx := (headY*w + headX) * 4
	if buf[headIdx+3] < 240 || buf[headIdx] < 200 || buf[headIdx+1] < 200 || buf[headIdx+2] < 200 {
		t.Fatalf("centro da cabeça do laser deveria ser branco opaco, BGRA=(%d,%d,%d,%d)", buf[headIdx], buf[headIdx+1], buf[headIdx+2], buf[headIdx+3])
	}

	trailX, trailY := int(0.4*w), int(0.5*h)
	trailIdx := (trailY*w + trailX) * 4
	if buf[trailIdx+3] == 0 {
		t.Fatalf("rastro do laser deveria ter alpha > 0 no ponto médio")
	}

	for i := 0; i < len(buf); i += 4 {
		b, g, r, a := buf[i], buf[i+1], buf[i+2], buf[i+3]
		if b > a || g > a || r > a {
			t.Fatalf("pixel %d viola premultiplied alpha: BGRA=(%d,%d,%d,%d)", i/4, b, g, r, a)
		}
	}
}

func TestAnnotationOverlay_MagnifierVisibilityLifecycle(t *testing.T) {
	ov := NewAnnotationOverlay(image.Rect(0, 0, 320, 240))
	defer ov.Close()

	ov.mu.Lock()
	hwnd := ov.hwnd
	ov.mu.Unlock()
	if hwnd == 0 {
		t.Fatalf("esperava hwnd criado")
	}

	isWindowVisible := annoUser32.NewProc("IsWindowVisible")

	if err := ov.HandleCommand([]byte(`{"op":"magnifier","active":true,"x":0.5,"y":0.5,"zoom":2,"radius":0.2,"pinned":false}`)); err != nil {
		t.Fatalf("HandleCommand(magnifier active) falhou: %v", err)
	}

	var vis uintptr
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		vis, _, _ = isWindowVisible.Call(hwnd)
		if vis != 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if vis == 0 {
		t.Fatalf("overlay deveria ficar visível com lupa ativa")
	}

	if err := ov.HandleCommand([]byte(`{"op":"magnifier","active":false}`)); err != nil {
		t.Fatalf("HandleCommand(magnifier inactive) falhou: %v", err)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		vis, _, _ = isWindowVisible.Call(hwnd)
		if vis == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if vis != 0 {
		t.Fatalf("overlay deveria ocultar quando lupa é desativada")
	}
}
