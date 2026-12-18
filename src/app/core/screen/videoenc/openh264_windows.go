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
	mu           sync.Mutex
	ctx          *C.DiscOpenH264
	fps          int
	forceKeyNext atomic.Bool
	closed       bool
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
		ctx: h,
		fps: max(1, cfg.FPS),
	}, nil
}

func (e *openH264Encoder) Name() string     { return "openh264" }
func (e *openH264Encoder) Codec() Codec     { return CodecH264 }
func (e *openH264Encoder) IsHardware() bool { return false }

func (e *openH264Encoder) ForceKeyframe() {
	e.forceKeyNext.Store(true)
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
	if len(bgra) == 0 {
		return nil, fmt.Errorf("buffer BGRA vazio")
	}

	fk := C.int(0)
	if e.forceKeyNext.Swap(false) {
		fk = 1
	}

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
		return nil, fmt.Errorf("oh264_encode_bgra falhou: %d", int(rc))
	}
	if outLen <= 0 || outPtr == nil {
		return nil, nil
	}
	data := C.GoBytes(unsafe.Pointer(outPtr), outLen)
	return &EncodedSample{
		Data:       data,
		Duration:   time.Second / time.Duration(e.fps),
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
