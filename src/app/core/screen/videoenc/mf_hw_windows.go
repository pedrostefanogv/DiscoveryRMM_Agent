//go:build windows && cgo

package videoenc

/*
#cgo LDFLAGS: -lmfplat -lmfuuid -lmf -ld3d11 -ldxgi -lole32 -loleaut32
#include "mf_hw_windows.h"
#include <stdlib.h>
*/
import "C"

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

func init() {
	osHWFactory = newMFHWEncoder
	probeHook = probeMFHardwareCapabilities
}

var (
	mfCapsOnce sync.Once
	mfCaps     Capabilities
)

func probeMFHardwareCapabilities() Capabilities {
	mfCapsOnce.Do(func() {
		var cCaps C.MFHWCapabilities
		C.mf_hw_probe(&cCaps)
		mfCaps = Capabilities{
			GPUVendor: C.GoString(&cCaps.vendor[0]),
			H264HW:    cCaps.has_h264_hw != 0,
			AV1HW:     cCaps.has_av1_hw != 0,
		}
		if b := C.GoString(&cCaps.backend_name[0]); b != "" {
			mfCaps.HWBackends = append(mfCaps.HWBackends, b)
		}
	})
	return mfCaps
}

type mfHWEncoder struct {
	mu           sync.Mutex
	handle       *C.MFHWEncoder
	name         string
	codec        Codec
	fps          int
	forceKeyNext atomic.Bool
	closed       bool
}

func newMFHWEncoder(cfg Config) (VideoEncoder, error) {
	codecID := C.int(1)
	if cfg.Codec == CodecAV1 {
		codecID = C.int(2)
	}

	var nameBuf [64]C.char
	var errBuf [256]C.char
	h := C.mf_hw_create(
		codecID,
		C.int(cfg.Width),
		C.int(cfg.Height),
		C.int(cfg.FPS),
		C.int(cfg.BitrateKbps),
		C.uintptr_t(cfg.D3D11DevicePtr),
		&nameBuf[0],
		C.int(len(nameBuf)),
		&errBuf[0],
		C.int(len(errBuf)),
	)
	if h == nil {
		return nil, fmt.Errorf("media foundation hw encoder: %s", C.GoString(&errBuf[0]))
	}
	name := C.GoString(&nameBuf[0])
	if name == "" {
		name = "mf-hw"
	}
	return &mfHWEncoder{
		handle: h,
		name:   name,
		codec:  cfg.Codec,
		fps:    cfg.FPS,
	}, nil
}

func (e *mfHWEncoder) Name() string     { return e.name }
func (e *mfHWEncoder) Codec() Codec     { return e.codec }
func (e *mfHWEncoder) IsHardware() bool { return true }

func (e *mfHWEncoder) ForceKeyframe() {
	e.forceKeyNext.Store(true)
}

func (e *mfHWEncoder) SetBitrate(kbps int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.handle == nil {
		return fmt.Errorf("encoder fechado")
	}
	if C.mf_hw_set_bitrate(e.handle, C.int(kbps)) != 0 {
		return fmt.Errorf("falha ao ajustar bitrate MF HW")
	}
	return nil
}

func (e *mfHWEncoder) EncodeBGRA(bgra []byte, stride int, pts time.Duration) (*EncodedSample, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.handle == nil {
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
	pts100ns := C.int64_t(pts.Nanoseconds() / 100)
	rc := C.mf_hw_encode_bgra(
		e.handle,
		(*C.uint8_t)(unsafe.Pointer(&bgra[0])),
		C.int(stride),
		pts100ns,
		fk,
		&outPtr,
		&outLen,
		&outKey,
	)
	if rc != 0 {
		return nil, fmt.Errorf("mf_hw_encode_bgra falhou: %d", int(rc))
	}
	if outLen <= 0 || outPtr == nil {
		return nil, nil
	}
	data := C.GoBytes(unsafe.Pointer(outPtr), outLen)
	return &EncodedSample{
		Data:       data,
		Duration:   time.Second / time.Duration(max(1, e.fps)),
		IsKeyframe: outKey != 0,
	}, nil
}

func (e *mfHWEncoder) EncodeD3D11Texture(texPtr uintptr, pts time.Duration) (*EncodedSample, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.handle == nil {
		return nil, fmt.Errorf("encoder fechado")
	}
	if texPtr == 0 {
		return nil, fmt.Errorf("textura D3D11 nula")
	}

	fk := C.int(0)
	if e.forceKeyNext.Swap(false) {
		fk = 1
	}

	var outPtr *C.uint8_t
	var outLen C.int
	var outKey C.int
	pts100ns := C.int64_t(pts.Nanoseconds() / 100)
	rc := C.mf_hw_encode_d3d11_tex(
		e.handle,
		C.uintptr_t(texPtr),
		pts100ns,
		fk,
		&outPtr,
		&outLen,
		&outKey,
	)
	if rc != 0 {
		return nil, fmt.Errorf("mf_hw_encode_d3d11_tex falhou: %d", int(rc))
	}
	if outLen <= 0 || outPtr == nil {
		return nil, nil
	}
	data := C.GoBytes(unsafe.Pointer(outPtr), outLen)
	return &EncodedSample{
		Data:       data,
		Duration:   time.Second / time.Duration(max(1, e.fps)),
		IsKeyframe: outKey != 0,
	}, nil
}

func (e *mfHWEncoder) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.handle != nil {
		C.mf_hw_destroy(e.handle)
		e.handle = nil
	}
	return nil
}
