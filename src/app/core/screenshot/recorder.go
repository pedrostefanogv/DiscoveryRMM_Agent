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
	"os"
	"strings"
	"time"

	"discovery/app/core/screen"
)

const (
	DefaultRecordMaxDuration = 0 // 0 = sem limite de tempo
	MinRecordDuration        = 5 * time.Second
	DefaultRecordFPS         = 4
	DefaultRecordBitrate     = 600_000
	DefaultRecordMaxWidth    = 0 // 0 = resolucao nativa para video MP4
	defaultGIFMaxWidth       = 960
	DefaultRecordMaxBytes    = 100 * 1024 * 1024 // 100 MB teto de seguranca
	DefaultMaxKeyframes      = 6
	keyframeMaxWidth         = 800
	keyframeJPEGQuality      = 75
	thumbMaxWidth            = 320
	thumbJPEGQuality         = 72
	maxGIFFrameDelayCs       = 60000
)

// RecordOptions configura a gravação de tela (MP4 H.264 ou GIF fallback).
type RecordOptions struct {
	MonitorIndex     int
	MaxDuration      time.Duration
	FPS              int
	Bitrate          int
	MaxWidth         int
	MaxBytes         int
	KeepFile         bool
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

// RecordResult contém o vídeo/GIF final e metadados da gravação.
type RecordResult struct {
	FileName        string           `json:"fileName"`
	MimeType        string           `json:"mimeType"`
	FilePath        string           `json:"-"`
	SizeBytes       int64            `json:"sizeBytes"`
	ThumbnailBase64 string           `json:"thumbnailBase64,omitempty"`
	DataBytes       []byte           `json:"-"`
	GIFBytes        []byte           `json:"-"`
	Width           int              `json:"width"`
	Height          int              `json:"height"`
	DurationMs      int64            `json:"durationMs"`
	FrameCount      int              `json:"frameCount"`
	StoppedByLimit  bool             `json:"stoppedByLimit"`
	LimitReason     string           `json:"limitReason,omitempty"`
	Keyframes       []RecordKeyframe `json:"keyframes,omitempty"`
}

type keyframeCandidate struct {
	timestampMs int64
	changedArea int
	img         *image.RGBA
}

func normalizeRecordOptions(opts RecordOptions) RecordOptions {
	if opts.MaxDuration < 0 {
		opts.MaxDuration = 0
	}
	if opts.MaxDuration > 0 && opts.MaxDuration < MinRecordDuration {
		opts.MaxDuration = MinRecordDuration
	}
	if opts.FPS <= 0 {
		opts.FPS = DefaultRecordFPS
	}
	if opts.FPS > 15 {
		opts.FPS = 15
	}
	if opts.Bitrate <= 0 {
		opts.Bitrate = DefaultRecordBitrate
	}
	if opts.Bitrate < 200_000 {
		opts.Bitrate = 200_000
	}
	if opts.Bitrate > 4_000_000 {
		opts.Bitrate = 4_000_000
	}
	if opts.MaxWidth < 0 {
		opts.MaxWidth = 0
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
// No Windows gera MP4 H.264 em resolução nativa com bitrate baixo; em outras
// plataformas faz fallback automático para GIF animado.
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

	captureBGRAFn := func() (*screen.Frame, error) {
		frame, acqErr := capturer.AcquireNextFrame()
		if acqErr != nil {
			// DXGI retorna timeout quando não houve mudança na tela.
			msg := strings.ToLower(acqErr.Error())
			if strings.Contains(msg, "timeout") || strings.Contains(msg, "no new frame") {
				if !capturedFirst {
					if gdiFrame, gdiErr := CaptureDesktopFrame(mon.X, mon.Y, mon.Width, mon.Height); gdiErr == nil && gdiFrame != nil {
						capturedFirst = true
						return gdiFrame, nil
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
			Data:          append([]byte(nil), frame.Data...),
			Width:         frame.Width,
			Height:        frame.Height,
			Stride:        frame.Stride,
			OriginX:       frame.OriginX,
			OriginY:       frame.OriginY,
			ColorSpace:    frame.ColorSpace,
			SDRWhiteLevel: frame.SDRWhiteLevel,
		}
		if copyFrame.Stride <= 0 {
			copyFrame.Stride = copyFrame.Width * 4
		}
		capturer.ReleaseFrame()
		screen.PatchFrameBannerIfNeeded(capturer, copyFrame)
		copyFrame = toneMapIfHDR(copyFrame)
		return copyFrame, nil
	}

	res, err := recordFramesToMP4(ctx, captureBGRAFn, opts)
	if err == nil {
		return res, nil
	}
	// Fallback para GIF apenas se o encoder MP4 nativo não estiver disponível
	// (ex.: plataforma não-Windows ou contexto ainda não cancelado antes da 1ª captura).
	if ctx.Err() != nil {
		return nil, err
	}

	gifOpts := opts
	if gifOpts.MaxWidth <= 0 {
		gifOpts.MaxWidth = defaultGIFMaxWidth
	}
	captureRGBAFn := func() (*image.RGBA, error) {
		f, capErr := captureBGRAFn()
		if capErr != nil || f == nil {
			return nil, capErr
		}
		if f.Width > gifOpts.MaxWidth || f.Height > gifOpts.MaxWidth {
			f = Downscale(f, gifOpts.MaxWidth)
		}
		rgba := bgraToRGBA(f)
		if rgba == nil {
			return nil, fmt.Errorf("conversao de frame vazia")
		}
		return rgba, nil
	}
	return RecordFramesToGIF(ctx, captureRGBAFn, gifOpts)
}

func recordFramesToMP4(ctx context.Context, captureBGRA func() (*screen.Frame, error), opts RecordOptions) (*RecordResult, error) {
	if captureBGRA == nil {
		return nil, fmt.Errorf("captureBGRA obrigatoria")
	}
	opts = normalizeRecordOptions(opts)

	firstFrame, err := captureBGRA()
	if err != nil {
		return nil, err
	}
	if firstFrame == nil || firstFrame.Width <= 0 || firstFrame.Height <= 0 {
		return nil, fmt.Errorf("primeiro frame vazio")
	}
	if opts.MaxWidth > 0 && (firstFrame.Width > opts.MaxWidth || firstFrame.Height > opts.MaxWidth) {
		firstFrame = Downscale(firstFrame, opts.MaxWidth)
	}

	evenW := firstFrame.Width &^ 1
	evenH := firstFrame.Height &^ 1
	writer, err := newMP4VideoWriter(evenW, evenH, opts.FPS, opts.Bitrate)
	if err != nil {
		return nil, err
	}
	aborted := true
	defer func() {
		if aborted {
			writer.Abort()
		}
	}()

	interval := time.Second / time.Duration(opts.FPS)
	startedAt := time.Now()
	lastFrame := firstFrame
	frameCount := 0
	stoppedByLimit := false
	limitReason := ""

	var keyframes []keyframeCandidate
	var lastKeyRGBA *image.RGBA
	var lastTimestampMs int64

	addKeyframeIfNeeded := func(f *screen.Frame, tsMs int64, force bool) {
		if !opts.ExtractKeyframes || f == nil {
			return
		}
		scaled := f
		if scaled.Width > keyframeMaxWidth || scaled.Height > keyframeMaxWidth {
			scaled = Downscale(scaled, keyframeMaxWidth)
		}
		rgba := bgraToRGBA(scaled)
		if rgba == nil {
			return
		}
		area := rgba.Bounds().Dx() * rgba.Bounds().Dy()
		if !force && lastKeyRGBA != nil {
			dirty := computeDirtyRect(lastKeyRGBA, rgba)
			if dirty.Empty() {
				lastTimestampMs = tsMs
				return
			}
			area = dirty.Dx() * dirty.Dy()
		}
		keyframes = append(keyframes, keyframeCandidate{
			timestampMs: tsMs,
			changedArea: area,
			img:         rgba,
		})
		lastKeyRGBA = rgba
		lastTimestampMs = tsMs
	}

	if err := writer.WriteBGRA(firstFrame.Data, firstFrame.Stride, 0, interval); err != nil {
		return nil, err
	}
	frameCount = 1
	addKeyframeIfNeeded(firstFrame, 0, true)
	if opts.OnTick != nil {
		opts.OnTick(0, opts.MaxDuration, frameCount, int(writer.CurrentSizeBytes()))
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	lastTick := time.Now()
	var activeElapsed time.Duration
	sizeLimitThreshold := int64(opts.MaxBytes) - 256*1024
	if sizeLimitThreshold < int64(opts.MaxBytes)/2 {
		sizeLimitThreshold = int64(opts.MaxBytes)
	}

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
			if opts.MaxDuration > 0 && activeElapsed >= opts.MaxDuration {
				stoppedByLimit = true
				limitReason = "duration"
				break loop
			}

			f, capErr := captureBGRA()
			if capErr == nil && f != nil {
				if opts.MaxWidth > 0 && (f.Width > opts.MaxWidth || f.Height > opts.MaxWidth) {
					f = Downscale(f, opts.MaxWidth)
				}
				if f.Width >= evenW && f.Height >= evenH {
					lastFrame = f
				}
			}

			if writeErr := writer.WriteBGRA(lastFrame.Data, lastFrame.Stride, activeElapsed, interval); writeErr != nil {
				return nil, writeErr
			}
			frameCount++
			addKeyframeIfNeeded(lastFrame, activeElapsed.Milliseconds(), false)

			curSize := int(writer.CurrentSizeBytes())
			if opts.OnTick != nil {
				opts.OnTick(activeElapsed, opts.MaxDuration, frameCount, curSize)
			}
			if frameCount%4 == 0 && int64(curSize) >= sizeLimitThreshold {
				stoppedByLimit = true
				limitReason = "size"
				break loop
			}
		}
	}

	var filePath string
	var mp4Bytes []byte
	var sizeBytes int64
	if opts.KeepFile {
		filePath, sizeBytes, err = writer.FinalizeToFile()
	} else {
		mp4Bytes, err = writer.Finalize()
		sizeBytes = int64(len(mp4Bytes))
	}
	aborted = false
	if err != nil {
		return nil, err
	}

	thumbB64 := encodeFrameThumbnailBase64(firstFrame)

	var outKeyframes []RecordKeyframe
	if opts.ExtractKeyframes {
		if lastKeyRGBA != nil && len(keyframes) > 0 && keyframes[len(keyframes)-1].timestampMs != lastTimestampMs {
			keyframes = append(keyframes, keyframeCandidate{
				timestampMs: lastTimestampMs,
				changedArea: 1,
				img:         lastKeyRGBA,
			})
		}
		outKeyframes = selectAndEncodeKeyframes(keyframes, opts.MaxKeyframes)
	}

	totalDurationMs := activeElapsed.Milliseconds()
	if totalDurationMs <= 0 {
		totalDurationMs = int64(frameCount) * interval.Milliseconds()
	}

	fileName := fmt.Sprintf("gravacao-%s.mp4", startedAt.Format("20060102-150405"))
	return &RecordResult{
		FileName:        fileName,
		MimeType:        "video/mp4",
		FilePath:        filePath,
		SizeBytes:       sizeBytes,
		ThumbnailBase64: thumbB64,
		DataBytes:       mp4Bytes,
		GIFBytes:        mp4Bytes,
		Width:           evenW,
		Height:          evenH,
		DurationMs:      totalDurationMs,
		FrameCount:      frameCount,
		StoppedByLimit:  stoppedByLimit,
		LimitReason:     limitReason,
		Keyframes:       outKeyframes,
	}, nil
}

func encodeFrameThumbnailBase64(f *screen.Frame) string {
	if f == nil {
		return ""
	}
	scaled := f
	if scaled.Width > thumbMaxWidth || scaled.Height > thumbMaxWidth {
		scaled = Downscale(scaled, thumbMaxWidth)
	}
	rgba := bgraToRGBA(scaled)
	if rgba == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: thumbJPEGQuality}); err != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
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
			if opts.MaxDuration > 0 && activeElapsed >= opts.MaxDuration {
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

	gifBytes := buf.Bytes()
	fileName := fmt.Sprintf("gravacao-%s.gif", startedAt.Format("20060102-150405"))
	res := &RecordResult{
		FileName:       fileName,
		MimeType:       "image/gif",
		SizeBytes:      int64(len(gifBytes)),
		Width:          canvasW,
		Height:         canvasH,
		DurationMs:     totalDurationMs,
		FrameCount:     len(g.Image),
		StoppedByLimit: stoppedByLimit,
		LimitReason:    limitReason,
		Keyframes:      outKeyframes,
	}
	if opts.KeepFile {
		if tmp, tmpErr := os.CreateTemp("", "discovery-rec-*.gif"); tmpErr == nil {
			tmpPath := tmp.Name()
			_, writeErr := tmp.Write(gifBytes)
			_ = tmp.Close()
			if writeErr == nil {
				res.FilePath = tmpPath
			} else {
				_ = os.Remove(tmpPath)
				res.DataBytes = gifBytes
				res.GIFBytes = gifBytes
			}
		} else {
			res.DataBytes = gifBytes
			res.GIFBytes = gifBytes
		}
	} else {
		res.DataBytes = gifBytes
		res.GIFBytes = gifBytes
	}
	return res, nil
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
