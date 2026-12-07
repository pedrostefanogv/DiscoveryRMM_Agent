package screenshot

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"strings"
	"time"

	"discovery/app/core/screen"
)

const (
	DefaultRecordMaxDuration = 120 * time.Second
	MinRecordDuration        = 5 * time.Second
	DefaultRecordFPS         = 2
	DefaultRecordMaxWidth    = 960
	DefaultRecordMaxBytes    = 9 * 1024 * 1024
	DefaultMaxKeyframes      = 6
	keyframeMaxWidth         = 800
	keyframeJPEGQuality      = 75
	maxGIFFrameDelayCs       = 60000
)

// RecordOptions configura a gravação curta de tela para GIF animado.
type RecordOptions struct {
	MonitorIndex     int
	MaxDuration      time.Duration
	FPS              int
	MaxWidth         int
	MaxBytes         int
	ExtractKeyframes bool
	MaxKeyframes     int
	IsPaused         func() bool
	OnTick           func(elapsed, max time.Duration, frames int, estBytes int)
}

// RecordKeyframe representa um frame chave em JPEG para consumo multimodal por LLM.
type RecordKeyframe struct {
	TimestampMs int64  `json:"timestampMs"`
	DataBase64  string `json:"dataBase64"`
	MimeType    string `json:"mimeType"`
}

// RecordResult contém o GIF final e metadados da gravação.
type RecordResult struct {
	FileName       string           `json:"fileName"`
	MimeType       string           `json:"mimeType"`
	GIFBytes       []byte           `json:"-"`
	Width          int              `json:"width"`
	Height         int              `json:"height"`
	DurationMs     int64            `json:"durationMs"`
	FrameCount     int              `json:"frameCount"`
	StoppedByLimit bool             `json:"stoppedByLimit"`
	LimitReason    string           `json:"limitReason,omitempty"`
	Keyframes      []RecordKeyframe `json:"keyframes,omitempty"`
}

type keyframeCandidate struct {
	timestampMs int64
	changedArea int
	img         *image.RGBA
}

func normalizeRecordOptions(opts RecordOptions) RecordOptions {
	if opts.MaxDuration <= 0 {
		opts.MaxDuration = DefaultRecordMaxDuration
	}
	if opts.MaxDuration < MinRecordDuration {
		opts.MaxDuration = MinRecordDuration
	}
	if opts.MaxDuration > DefaultRecordMaxDuration {
		opts.MaxDuration = DefaultRecordMaxDuration
	}
	if opts.FPS <= 0 {
		opts.FPS = DefaultRecordFPS
	}
	if opts.FPS > 5 {
		opts.FPS = 5
	}
	if opts.MaxWidth <= 0 {
		opts.MaxWidth = DefaultRecordMaxWidth
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultRecordMaxBytes
	}
	if opts.MaxKeyframes <= 0 {
		opts.MaxKeyframes = DefaultMaxKeyframes
	}
	return opts
}

// RecordScreen captura a tela do monitor indicado até ctx ser cancelado,
// atingir MaxDuration (máx. 120s) ou aproximar-se de MaxBytes (máx. 9 MB).
func RecordScreen(ctx context.Context, opts RecordOptions) (*RecordResult, error) {
	opts = normalizeRecordOptions(opts)

	mons := ListMonitors()
	if len(mons) == 0 {
		return nil, fmt.Errorf("nenhum monitor detectado")
	}
	monitorIndex := opts.MonitorIndex
	if monitorIndex < 0 || monitorIndex >= len(mons) {
		monitorIndex = 0
	}

	capturer, err := screen.NewCapturerMode(monitorIndex, true)
	if err != nil {
		return nil, fmt.Errorf("iniciar captura do monitor %d: %w", monitorIndex, err)
	}
	defer capturer.Close()

	mon := mons[monitorIndex]
	capturedFirst := false

	captureFn := func() (*image.RGBA, error) {
		frame, acqErr := capturer.AcquireNextFrame()
		if acqErr != nil {
			// DXGI retorna timeout quando não houve mudança na tela: tratamos como
			// frame estático para incrementar apenas o delay do frame anterior.
			msg := strings.ToLower(acqErr.Error())
			if strings.Contains(msg, "timeout") || strings.Contains(msg, "no new frame") {
				if !capturedFirst {
					if gdiFrame, gdiErr := CaptureDesktopFrame(mon.X, mon.Y, mon.Width, mon.Height); gdiErr == nil && gdiFrame != nil {
						capturedFirst = true
						if gdiFrame.Width > opts.MaxWidth || gdiFrame.Height > opts.MaxWidth {
							gdiFrame = Downscale(gdiFrame, opts.MaxWidth)
						}
						if rgba := bgraToRGBA(gdiFrame); rgba != nil {
							return rgba, nil
						}
					}
				}
				return nil, nil
			}
			return nil, acqErr
		}
		if frame == nil || frame.Width <= 0 || frame.Height <= 0 {
			capturer.ReleaseFrame()
			return nil, nil
		}
		capturedFirst = true
		copyFrame := &screen.Frame{
			Data:       append([]byte(nil), frame.Data...),
			Width:      frame.Width,
			Height:     frame.Height,
			Stride:     frame.Stride,
			OriginX:    frame.OriginX,
			OriginY:    frame.OriginY,
			ColorSpace: frame.ColorSpace,
		}
		if copyFrame.Stride <= 0 {
			copyFrame.Stride = copyFrame.Width * 4
		}
		capturer.ReleaseFrame()
		screen.PatchFrameBannerIfNeeded(capturer, copyFrame)
		copyFrame = toneMapIfHDR(copyFrame)
		if copyFrame.Width > opts.MaxWidth || copyFrame.Height > opts.MaxWidth {
			copyFrame = Downscale(copyFrame, opts.MaxWidth)
		}
		rgba := bgraToRGBA(copyFrame)
		if rgba == nil {
			return nil, fmt.Errorf("conversao de frame vazia")
		}
		return rgba, nil
	}

	return RecordFramesToGIF(ctx, captureFn, opts)
}

// RecordFramesToGIF executa o loop de gravação usando captureFn (injetável para testes).
// Retorno (nil, nil) em captureFn significa "frame idêntico ao anterior (sem alteração)".
func RecordFramesToGIF(ctx context.Context, captureFn func() (*image.RGBA, error), opts RecordOptions) (*RecordResult, error) {
	if captureFn == nil {
		return nil, fmt.Errorf("captureFn obrigatoria")
	}
	opts = normalizeRecordOptions(opts)

	interval := time.Second / time.Duration(opts.FPS)
	delayCs := int(interval.Milliseconds() / 10)
	if delayCs < 5 {
		delayCs = 5
	}

	g := &gif.GIF{LoopCount: 0}
	var prevRGBA *image.RGBA
	var canvasW, canvasH int
	var estBytes int = 1024 // header + global color table overhead

	var keyframes []keyframeCandidate
	var lastFrameRGBA *image.RGBA
	var lastTimestampMs int64

	startedAt := time.Now()
	stoppedByLimit := false
	limitReason := ""

	processSample := func(img *image.RGBA, elapsed time.Duration) (stop bool, err error) {
		if img == nil {
			// Frame estático: apenas soma delay no último frame se já existir um.
			if len(g.Delay) > 0 {
				if g.Delay[len(g.Delay)-1]+delayCs <= maxGIFFrameDelayCs {
					g.Delay[len(g.Delay)-1] += delayCs
				}
			}
			return false, nil
		}

		scaled := downscaleRGBAIfNeeded(img, opts.MaxWidth)
		if prevRGBA == nil {
			canvasW = scaled.Bounds().Dx()
			canvasH = scaled.Bounds().Dy()
			g.Config = image.Config{
				ColorModel: color.Palette(palette.Plan9),
				Width:      canvasW,
				Height:     canvasH,
			}
			pal := quantizeToPaletted(scaled, scaled.Bounds())
			frameBytes := estimateGIFFrameBytes(pal)
			if estBytes+frameBytes > opts.MaxBytes && len(g.Image) > 0 {
				stoppedByLimit = true
				limitReason = "size"
				return true, nil
			}
			g.Image = append(g.Image, pal)
			g.Delay = append(g.Delay, delayCs)
			g.Disposal = append(g.Disposal, gif.DisposalNone)
			estBytes += frameBytes
			prevRGBA = scaled
			lastFrameRGBA = scaled
			lastTimestampMs = elapsed.Milliseconds()
			if opts.ExtractKeyframes {
				keyframes = append(keyframes, keyframeCandidate{
					timestampMs: lastTimestampMs,
					changedArea: canvasW * canvasH,
					img:         scaled,
				})
			}
			return false, nil
		}

		// Garante mesmas dimensões do canvas inicial
		if scaled.Bounds().Dx() != canvasW || scaled.Bounds().Dy() != canvasH {
			scaled = resizeRGBATo(scaled, canvasW, canvasH)
		}

		dirty := computeDirtyRect(prevRGBA, scaled)
		if dirty.Empty() {
			if len(g.Delay) > 0 && g.Delay[len(g.Delay)-1]+delayCs <= maxGIFFrameDelayCs {
				g.Delay[len(g.Delay)-1] += delayCs
			}
			lastTimestampMs = elapsed.Milliseconds()
			return false, nil
		}

		pal := quantizeToPaletted(scaled, dirty)
		frameBytes := estimateGIFFrameBytes(pal)
		if estBytes+frameBytes > opts.MaxBytes {
			stoppedByLimit = true
			limitReason = "size"
			return true, nil
		}

		g.Image = append(g.Image, pal)
		g.Delay = append(g.Delay, delayCs)
		g.Disposal = append(g.Disposal, gif.DisposalNone)
		estBytes += frameBytes
		prevRGBA = scaled
		lastFrameRGBA = scaled
		lastTimestampMs = elapsed.Milliseconds()

		if opts.ExtractKeyframes {
			area := dirty.Dx() * dirty.Dy()
			keyframes = append(keyframes, keyframeCandidate{
				timestampMs: lastTimestampMs,
				changedArea: area,
				img:         scaled,
			})
		}
		return false, nil
	}

	// Primeiro frame imediato
	firstImg, err := captureFn()
	if err != nil {
		return nil, err
	}
	if _, err := processSample(firstImg, 0); err != nil {
		return nil, err
	}
	if opts.OnTick != nil {
		opts.OnTick(0, opts.MaxDuration, len(g.Image), estBytes)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	lastTick := time.Now()
	var activeElapsed time.Duration

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-ticker.C:
			now := time.Now()
			delta := now.Sub(lastTick)
			lastTick = now
			if opts.IsPaused != nil && opts.IsPaused() {
				continue
			}
			activeElapsed += delta
			if activeElapsed >= opts.MaxDuration {
				stoppedByLimit = true
				limitReason = "duration"
				break loop
			}
			img, capErr := captureFn()
			if capErr != nil {
				continue
			}
			stop, procErr := processSample(img, activeElapsed)
			if procErr != nil {
				return nil, procErr
			}
			if opts.OnTick != nil {
				opts.OnTick(activeElapsed, opts.MaxDuration, len(g.Image), estBytes)
			}
			if stop {
				break loop
			}
		}
	}

	if len(g.Image) == 0 {
		return nil, fmt.Errorf("nenhum frame capturado durante a gravacao")
	}

	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		return nil, fmt.Errorf("codificar gif: %w", err)
	}

	// Garantia rígida de orçamento de bytes: remove frames finais se exceder MaxBytes.
	for buf.Len() > opts.MaxBytes && len(g.Image) > 1 {
		g.Image = g.Image[:len(g.Image)-1]
		g.Delay = g.Delay[:len(g.Delay)-1]
		g.Disposal = g.Disposal[:len(g.Disposal)-1]
		stoppedByLimit = true
		limitReason = "size"
		buf.Reset()
		if err := gif.EncodeAll(&buf, g); err != nil {
			return nil, fmt.Errorf("recodificar gif dentro do limite: %w", err)
		}
	}

	var outKeyframes []RecordKeyframe
	if opts.ExtractKeyframes {
		if lastFrameRGBA != nil && len(keyframes) > 0 && keyframes[len(keyframes)-1].timestampMs != lastTimestampMs {
			keyframes = append(keyframes, keyframeCandidate{
				timestampMs: lastTimestampMs,
				changedArea: 1,
				img:         lastFrameRGBA,
			})
		}
		outKeyframes = selectAndEncodeKeyframes(keyframes, opts.MaxKeyframes)
	}

	totalDurationMs := activeElapsed.Milliseconds()
	if totalDurationMs <= 0 {
		totalDurationMs = int64(len(g.Delay)) * int64(delayCs) * 10
	}

	fileName := fmt.Sprintf("gravacao-%s.gif", startedAt.Format("20060102-150405"))
	return &RecordResult{
		FileName:       fileName,
		MimeType:       "image/gif",
		GIFBytes:       buf.Bytes(),
		Width:          canvasW,
		Height:         canvasH,
		DurationMs:     totalDurationMs,
		FrameCount:     len(g.Image),
		StoppedByLimit: stoppedByLimit,
		LimitReason:    limitReason,
		Keyframes:      outKeyframes,
	}, nil
}

func downscaleRGBAIfNeeded(src *image.RGBA, maxWidth int) *image.RGBA {
	if src == nil {
		return nil
	}
	w := src.Bounds().Dx()
	h := src.Bounds().Dy()
	if maxWidth <= 0 || w <= maxWidth {
		return src
	}
	newW := maxWidth
	newH := (h * newW) / w
	if newH < 1 {
		newH = 1
	}
	return resizeRGBATo(src, newW, newH)
}

func resizeRGBATo(src *image.RGBA, dstW, dstH int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	srcB := src.Bounds()
	srcW := srcB.Dx()
	srcH := srcB.Dy()
	for y := 0; y < dstH; y++ {
		sy := srcB.Min.Y + (y*srcH)/dstH
		for x := 0; x < dstW; x++ {
			sx := srcB.Min.X + (x*srcW)/dstW
			so := src.PixOffset(sx, sy)
			do := dst.PixOffset(x, y)
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

func computeDirtyRect(prev, curr *image.RGBA) image.Rectangle {
	b := curr.Bounds()
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X, b.Min.Y
	changed := false

	for y := b.Min.Y; y < b.Max.Y; y++ {
		pRow := prev.PixOffset(b.Min.X, y)
		cRow := curr.PixOffset(b.Min.X, y)
		for x := b.Min.X; x < b.Max.X; x++ {
			po := pRow + (x-b.Min.X)*4
			co := cRow + (x-b.Min.X)*4
			if prev.Pix[po] != curr.Pix[co] ||
				prev.Pix[po+1] != curr.Pix[co+1] ||
				prev.Pix[po+2] != curr.Pix[co+2] {
				changed = true
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if !changed {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

func quantizeToPaletted(src *image.RGBA, region image.Rectangle) *image.Paletted {
	pal := image.NewPaletted(region, palette.Plan9)
	draw.Draw(pal, region, src, region.Min, draw.Src)
	return pal
}

func estimateGIFFrameBytes(pal *image.Paletted) int {
	// LZW típico comprime desktop/UI em ~4:1 a ~8:1; usar divisão conservadora /3
	// evita estourar MaxBytes mesmo em telas fotográficas ruidosas.
	raw := len(pal.Pix) / 3
	if raw < 64 {
		raw = 64
	}
	return raw + 32
}

func selectAndEncodeKeyframes(candidates []keyframeCandidate, maxCount int) []RecordKeyframe {
	if len(candidates) == 0 || maxCount <= 0 {
		return nil
	}
	chosen := make([]keyframeCandidate, 0, maxCount)
	if len(candidates) <= maxCount {
		chosen = append(chosen, candidates...)
	} else {
		// Amostragem uniforme incluindo primeiro e último frame
		for i := 0; i < maxCount; i++ {
			idx := (i * (len(candidates) - 1)) / (maxCount - 1)
			chosen = append(chosen, candidates[idx])
		}
	}

	out := make([]RecordKeyframe, 0, len(chosen))
	for _, c := range chosen {
		img := downscaleRGBAIfNeeded(c.img, keyframeMaxWidth)
		var jb bytes.Buffer
		if err := jpeg.Encode(&jb, img, &jpeg.Options{Quality: keyframeJPEGQuality}); err != nil {
			continue
		}
		out = append(out, RecordKeyframe{
			TimestampMs: c.timestampMs,
			DataBase64:  base64.StdEncoding.EncodeToString(jb.Bytes()),
			MimeType:    "image/jpeg",
		})
	}
	return out
}
