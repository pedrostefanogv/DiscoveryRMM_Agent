package screen

import (
	"runtime"
	"sync"
)

// ResizeBGRABox reduz um frame BGRA 8-bit com filtro de ÁREA (box filter) em
// paralelo por faixas horizontais quando o frame é grande.
func ResizeBGRABox(src *Frame, scaleFactor float64) *Frame {
	return ResizeBGRABoxInto(nil, src, scaleFactor)
}

// ResizeBGRABoxInto é igual a ResizeBGRABox, mas reutiliza dst quando cabe
// (zero alocação de heap por frame).
func ResizeBGRABoxInto(dst *Frame, src *Frame, scaleFactor float64) *Frame {
	if src == nil || scaleFactor >= 1.0 {
		return src
	}
	// HDR (scRGB float, 8 bytes/px) ou frame inválido: mantém o caminho antigo.
	if src.ColorSpace != 0 || src.Width <= 0 || src.Height <= 0 {
		return ResizeBGRA(src, scaleFactor)
	}

	newW := int(float64(src.Width) * scaleFactor)
	newH := int(float64(src.Height) * scaleFactor)
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	newStride := newW * 4
	need := newStride * newH
	if dst == nil || cap(dst.Data) < need {
		dst = &Frame{
			Data: make([]byte, need),
		}
	} else {
		dst.Data = dst.Data[:need]
	}
	dst.Width = newW
	dst.Height = newH
	dst.Stride = newStride
	dst.OriginX = src.OriginX
	dst.OriginY = src.OriginY
	dst.ColorSpace = src.ColorSpace
	dst.SDRWhiteLevel = src.SDRWhiteLevel

	srcStride := src.Stride
	if srcStride <= 0 {
		srcStride = src.Width * 4
	}

	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 2 || newH < 128 {
		resizeBoxBand(dst, src, srcStride, 0, newH, 0, newW)
		return dst
	}

	if workers > newH {
		workers = newH
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	rowsPer := (newH + workers - 1) / workers
	for i := 0; i < workers; i++ {
		yStart := i * rowsPer
		yEnd := yStart + rowsPer
		if yStart >= newH {
			wg.Done()
			continue
		}
		if yEnd > newH {
			yEnd = newH
		}
		go func(ys, ye int) {
			defer wg.Done()
			resizeBoxBand(dst, src, srcStride, ys, ye, 0, newW)
		}(yStart, yEnd)
	}
	wg.Wait()
	return dst
}

// ResizeBGRABoxDirtyRectsInto redimensiona APENAS os dirty rects (em coordenadas
// já escaladas no espaço dst) dentro de dst, reaproveitando o buffer existente.
// Em deltas pequenos (2-10% da tela), reduz o custo de CPU em 10x-30x.
func ResizeBGRABoxDirtyRectsInto(dst, src *Frame, scaleFactor float64, scaledRects []DirtyRect) *Frame {
	if dst == nil || src == nil || len(scaledRects) == 0 ||
		dst.Width <= 0 || dst.Height <= 0 || len(dst.Data) < dst.Stride*dst.Height ||
		src.ColorSpace != 0 {
		return ResizeBGRABoxInto(dst, src, scaleFactor)
	}
	expectedW := int(float64(src.Width) * scaleFactor)
	expectedH := int(float64(src.Height) * scaleFactor)
	if expectedW < 1 {
		expectedW = 1
	}
	if expectedH < 1 {
		expectedH = 1
	}
	if dst.Width != expectedW || dst.Height != expectedH {
		return ResizeBGRABoxInto(dst, src, scaleFactor)
	}

	srcStride := src.Stride
	if srcStride <= 0 {
		srcStride = src.Width * 4
	}
	for _, r := range scaledRects {
		x0 := max(0, r.X)
		y0 := max(0, r.Y)
		x1 := min(dst.Width, r.X+r.Width)
		y1 := min(dst.Height, r.Y+r.Height)
		if x1 <= x0 || y1 <= y0 {
			continue
		}
		resizeBoxBand(dst, src, srcStride, y0, y1, x0, x1)
	}
	return dst
}

func resizeBoxBand(dst, src *Frame, srcStride, yStart, yEnd, xStart, xEnd int) {
	newW := dst.Width
	newH := dst.Height
	newStride := dst.Stride
	srcW := src.Width
	srcH := src.Height

	for y := yStart; y < yEnd; y++ {
		y0 := y * srcH / newH
		y1 := (y + 1) * srcH / newH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > srcH {
			y1 = srcH
		}
		dstRow := y * newStride
		for x := xStart; x < xEnd; x++ {
			x0 := x * srcW / newW
			x1 := (x + 1) * srcW / newW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > srcW {
				x1 = srcW
			}

			var sumB, sumG, sumR, sumA uint64
			for sy := y0; sy < y1; sy++ {
				off := sy*srcStride + x0*4
				for sx := x0; sx < x1; sx++ {
					sumB += uint64(src.Data[off])
					sumG += uint64(src.Data[off+1])
					sumR += uint64(src.Data[off+2])
					sumA += uint64(src.Data[off+3])
					off += 4
				}
			}
			count := uint64((y1 - y0) * (x1 - x0))
			if count == 0 {
				continue
			}
			o := dstRow + x*4
			half := count / 2
			dst.Data[o] = byte((sumB + half) / count)
			dst.Data[o+1] = byte((sumG + half) / count)
			dst.Data[o+2] = byte((sumR + half) / count)
			dst.Data[o+3] = byte((sumA + half) / count)
		}
	}
}
