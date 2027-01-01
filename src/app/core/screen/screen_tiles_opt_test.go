package screen

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestResizeBGRABoxParallelAndDirtyRectsInto(t *testing.T) {
	w, h := 640, 360
	src := &Frame{
		Data:   make([]byte, w*h*4),
		Width:  w,
		Height: h,
		Stride: w * 4,
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			src.Data[off] = byte((x + y) % 256)
			src.Data[off+1] = byte((x * 2) % 256)
			src.Data[off+2] = byte((y * 2) % 256)
			src.Data[off+3] = 255
		}
	}
	dst := ResizeBGRABox(src, 0.5)
	if dst.Width != 320 || dst.Height != 180 {
		t.Fatalf("dimensões inesperadas: %dx%d", dst.Width, dst.Height)
	}
	// Atualiza uma região pequena e verifica atualização parcial in-place
	for y := 40; y < 80; y++ {
		for x := 40; x < 80; x++ {
			off := (y*w + x) * 4
			src.Data[off] = 250
			src.Data[off+1] = 10
			src.Data[off+2] = 200
			src.Data[off+3] = 255
		}
	}
	out := ResizeBGRABoxDirtyRectsInto(dst, src, 0.5, []DirtyRect{{X: 20, Y: 20, Width: 20, Height: 20}})
	if out != dst {
		t.Fatalf("esperava reutilizar dst sem nova alocação")
	}
	o := (25*dst.Width + 25) * 4
	if out.Data[o] != 250 || out.Data[o+1] != 10 || out.Data[o+2] != 200 {
		t.Fatalf("pixel parcial não atualizado: B=%d G=%d R=%d", out.Data[o], out.Data[o+1], out.Data[o+2])
	}
}

func TestMoveRectsWireEncodeDecode(t *testing.T) {
	frame := &Frame{
		Data:   bytes.Repeat([]byte{10, 20, 30, 255}, 64*64),
		Width:  64,
		Height: 64,
		Stride: 64 * 4,
	}
	moves := []MoveRect{{SrcX: 0, SrcY: 16, DstX: 0, DstY: 0, Width: 64, Height: 48}}
	rects := []DirtyRect{{X: 0, Y: 48, Width: 64, Height: 16}}
	payload, err := EncodeTilesWithMovesCodecScratch(frame, moves, rects, 80, "jpeg", &TileScratch{}, false)
	if err != nil {
		t.Fatalf("EncodeTilesWithMovesCodecScratch falhou: %v", err)
	}
	numRects := binary.BigEndian.Uint16(payload[0:2])
	flags := binary.BigEndian.Uint16(payload[2:4])
	if numRects != 1 {
		t.Fatalf("numRects esperado 1, obtido %d", numRects)
	}
	if flags&FlagTileHasMoves == 0 {
		t.Fatalf("flag FlagTileHasMoves não definida: 0x%x", flags)
	}
	numMoves := binary.BigEndian.Uint16(payload[4:6])
	if numMoves != 1 {
		t.Fatalf("numMoves esperado 1, obtido %d", numMoves)
	}
	srcY := binary.BigEndian.Uint16(payload[8:10])
	if srcY != 16 {
		t.Fatalf("srcY esperado 16, obtido %d", srcY)
	}
}

func TestBuildKeyframeSlices(t *testing.T) {
	slices := BuildKeyframeSlices(3440, 1440, 8)
	if len(slices) < 2 {
		t.Fatalf("esperava múltiplas faixas, obtido %d", len(slices))
	}
	covered := 0
	for _, s := range slices {
		if s.X != 0 || s.Width != 3440 || s.Height <= 0 {
			t.Fatalf("faixa inválida: %+v", s)
		}
		covered += s.Height
	}
	if covered != 1440 {
		t.Fatalf("cobertura vertical esperada 1440, obtido %d", covered)
	}
}
