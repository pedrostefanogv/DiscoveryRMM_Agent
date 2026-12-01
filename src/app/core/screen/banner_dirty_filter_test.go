//go:build windows

package screen

import (
	"testing"

	"discovery/app/core/winui"
)

func TestBannerDirtyFilterContained(t *testing.T) {
	banner := winui.Rect{X: 700, Y: 10, W: 400, H: 60}
	if !rectsContainedInBanner([]DirtyRect{{X: 710, Y: 20, Width: 80, Height: 20}}, banner, 1920, 1080) {
		t.Fatal("rect interno ao banner deveria ser suprimido")
	}
	if !rectsContainedInBanner([]DirtyRect{{X: 699, Y: 9, Width: 402, Height: 62}}, banner, 1920, 1080) {
		t.Fatal("rect dentro da margem de 2px deveria ser suprimido")
	}
	if rectsContainedInBanner([]DirtyRect{
		{X: 710, Y: 20, Width: 80, Height: 20},
		{X: 100, Y: 100, Width: 50, Height: 50},
	}, banner, 1920, 1080) {
		t.Fatal("rect fora do banner NÃO deveria ser suprimido")
	}
}

func TestBannerIntersectsRects(t *testing.T) {
	areas := []winui.Rect{{X: 700, Y: 10, W: 400, H: 60}}
	if rectsIntersectAny([]DirtyRect{{X: 50, Y: 200, Width: 100, Height: 100}}, areas) {
		t.Fatal("tile distante não intersecta o banner")
	}
	if !rectsIntersectAny([]DirtyRect{{X: 680, Y: 20, Width: 40, Height: 40}}, areas) {
		t.Fatal("tile sobreposto ao banner deveria intersectar")
	}
}

func TestComReleaseNilSafe(t *testing.T) {
	comRelease(nil)
}

func TestWGCCapturerInitOrFallbackNoPanic(t *testing.T) {
	c, err := NewWGCCapturer(0, false)
	if err != nil {
		t.Logf("WGC indisponível nesta sessão (esperado em ambiente headless/lock): %v", err)
		return
	}
	defer func() { _ = c.Close() }()
	if c.Name() != "wgc" {
		t.Fatalf("Name() = %q, want wgc", c.Name())
	}
}
