//go:build windows && cgo

package videoenc

/*
#include "openh264_cgo_windows.c"
*/
import "C"

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

func init() {
	openh264Factory = newOpenH264Encoder
}

type openH264Encoder struct {
	mu             sync.Mutex
	ctx            *C.DiscOpenH264
	width          int
	height         int
	fps            int
	lastPTS        time.Duration
	hasLastPTS     bool
	forceKeyNext   atomic.Bool
	framesSinceKey int  // frames enviados desde o ultimo IDR
	encodedOnce    bool // ja houve algum frame codificado?
	closed         bool
}

func newOpenH264Encoder(cfg Config) (VideoEncoder, error) {
	if cfg.Codec != "" && cfg.Codec != CodecH264 {
		return nil, fmt.Errorf("openh264 suporta apenas H.264")
	}

	dllPath, err := EnsureOpenH264DLL(context.Background())
	if err != nil {
		return nil, err
	}
	wpath, err := syscall.UTF16PtrFromString(dllPath)
	if err != nil {
		return nil, err
	}

	h := C.oh264_create(
		(*C.wchar_t)(unsafe.Pointer(wpath)),
		C.int(cfg.Width),
		C.int(cfg.Height),
		C.int(cfg.FPS),
		C.int(cfg.BitrateKbps),
	)
	if h == nil {
		return nil, fmt.Errorf("falha ao inicializar OpenH264 a partir de %s", dllPath)
	}

	return &openH264Encoder{
		ctx:    h,
		width:  cfg.Width,
		height: cfg.Height,
		fps:    max(1, cfg.FPS),
	}, nil
}

func (e *openH264Encoder) Name() string     { return "openh264" }
func (e *openH264Encoder) Codec() Codec     { return CodecH264 }
func (e *openH264Encoder) IsHardware() bool { return false }

func (e *openH264Encoder) ForceKeyframe() {
	e.forceKeyNext.Store(true)
}

// gopFrames retorna o periodo de IDR em frames (~2 segundos).
func (e *openH264Encoder) gopFrames() int { return max(1, 2*e.fps) }

// beginFrameForceIDR decide se o frame atual deve ser IDR: (a) primeiro frame,
// (b) pedido explicito do viewer (prioridade) ou (c) contador de frames sem
// keyframe atingindo o GOP. Não zera framesSinceKey antecipadamente — o reset
// ocorre apenas em finishFrame(true) quando um keyframe é de fato emitido.
func (e *openH264Encoder) beginFrameForceIDR() int {
	if e.forceKeyNext.Swap(false) {
		return 1
	}
	if !e.encodedOnce || e.framesSinceKey >= e.gopFrames() {
		return 1
	}
	return 0
}

// finishFrame atualiza o contador: keyframe emitido zera, frame nao-keyframe
// incrementa.
func (e *openH264Encoder) finishFrame(isKeyframe bool) {
	e.encodedOnce = true
	if isKeyframe {
		e.framesSinceKey = 0
		return
	}
	e.framesSinceKey++
}

func (e *openH264Encoder) SetBitrate(kbps int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.ctx == nil {
		return fmt.Errorf("encoder fechado")
	}
	if C.oh264_set_bitrate(e.ctx, C.int(kbps)) != 0 {
		return fmt.Errorf("oh264 SetOption bitrate falhou")
	}
	return nil
}

func (e *openH264Encoder) EncodeBGRA(bgra []byte, stride int, pts time.Duration) (*EncodedSample, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.ctx == nil {
		return nil, fmt.Errorf("encoder fechado")
	}
	if err := validateBGRABuffer(bgra, stride, e.width, e.height); err != nil {
		return nil, err
	}

	// Um unico IDR por sessao e insuficiente: se o decoder perde esse IDR
	// (viewer conecta depois, perda de pacotes) ele nunca ressincroniza e o
	// stream congela em 0 FPS para sempre. Por isso: primeiro frame sempre
	// IDR, pedido explicito do viewer com prioridade, e IDR forcado a cada
	// GOP (~2s) contando os frames desde o ultimo keyframe emitido.
	fk := C.int(e.beginFrameForceIDR())

	var outPtr *C.uint8_t
	var outLen C.int
	var outKey C.int
	rc := C.oh264_encode_bgra(
		e.ctx,
		(*C.uint8_t)(unsafe.Pointer(&bgra[0])),
		C.int(stride),
		C.int64_t(pts.Milliseconds()),
		fk,
		&outPtr,
		&outLen,
		&outKey,
	)
	if rc != 0 {
		if fk != 0 {
			e.forceKeyNext.Store(true)
		}
		return nil, fmt.Errorf("oh264_encode_bgra falhou: %d", int(rc))
	}
	if outLen <= 0 || outPtr == nil {
		if fk != 0 {
			e.forceKeyNext.Store(true)
		}
		return nil, nil
	}
	e.finishFrame(outKey != 0)
	dur := computeFrameDuration(pts, e.lastPTS, e.hasLastPTS, e.fps)
	e.lastPTS = pts
	e.hasLastPTS = true
	data := C.GoBytes(unsafe.Pointer(outPtr), outLen)
	return &EncodedSample{
		Data:       data,
		Duration:   dur,
		IsKeyframe: outKey != 0,
	}, nil
}

func (e *openH264Encoder) EncodeD3D11Texture(_ uintptr, _ time.Duration) (*EncodedSample, error) {
	return nil, fmt.Errorf("openh264 não suporta textura D3D11 direta")
}

func (e *openH264Encoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.ctx != nil {
		C.oh264_destroy(e.ctx)
		e.ctx = nil
	}
	return nil
}
