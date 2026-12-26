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
	"log"
	"runtime"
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
	mfCapsMu       sync.Mutex
	mfCapsProbed   bool
	mfCapsProbedAt time.Time
	mfCaps         Capabilities
)

const mfCapsRetryAfter = 30 * time.Second

func probeMFHardwareCapabilities() Capabilities {
	mfCapsMu.Lock()
	if mfCapsProbed && (mfCaps.H264HW || mfCaps.AV1HW || time.Since(mfCapsProbedAt) < mfCapsRetryAfter) {
		caps := mfCaps
		mfCapsMu.Unlock()
		return caps
	}
	mfCapsMu.Unlock()

	var cCaps C.MFHWCapabilities
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		C.mf_hw_probe(&cCaps)
	}()
	<-done
	probed := Capabilities{
		GPUVendor: C.GoString(&cCaps.vendor[0]),
		H264HW:    cCaps.has_h264_hw != 0,
		AV1HW:     cCaps.has_av1_hw != 0,
	}
	if b := C.GoString(&cCaps.backend_name[0]); b != "" {
		probed.HWBackends = append(probed.HWBackends, b)
	}

	mfCapsMu.Lock()
	mfCaps = probed
	mfCapsProbed = true
	mfCapsProbedAt = time.Now()
	mfCapsMu.Unlock()
	return probed
}

type mfHWEncoder struct {
	mu           sync.Mutex
	tasks        chan func()
	workerDone   chan struct{}
	handle       *C.MFHWEncoder
	name         string
	codec        Codec
	width        int
	height       int
	fps          int
	lastPTS      time.Duration
	hasLastPTS   bool
	forceKeyNext atomic.Bool
	closed       bool
	// flags de log unico dos diagnosticos Annex-B / sequence header
	seqHeaderLogged bool
	nonAnnexBWarned bool
	prependLogged   bool
	// sharedDevice: true quando o MF usa o MESMO ID3D11Device do capturer. Se o
	// MF criou device próprio com VIDEO_SUPPORT (capturer sem VIDEO_SUPPORT),
	// texturas do capturer NÃO podem ser passadas a este encoder.
	sharedDevice bool
}

// runOnCOMThread executa fn na goroutine OS-locked dedicada à instância COM/MF,
// garantindo que CoInitializeEx, todas as chamadas D3D11/MFT e CoUninitialize
// ocorram sempre na mesma thread MTA.
func (e *mfHWEncoder) runOnCOMThread(fn func()) {
	done := make(chan struct{})
	e.tasks <- func() {
		defer close(done)
		fn()
	}
	<-done
}

func newMFHWEncoder(cfg Config) (VideoEncoder, error) {
	codecID := C.int(1)
	if cfg.Codec == CodecAV1 {
		codecID = C.int(2)
	}

	tasks := make(chan func())
	workerDone := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(workerDone)
		for fn := range tasks {
			fn()
		}
	}()

	var h *C.MFHWEncoder
	var nameBuf [64]C.char
	var errBuf [256]C.char
	var shared bool

	initDone := make(chan struct{})
	tasks <- func() {
		defer close(initDone)
		h = C.mf_hw_create(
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
		if h != nil {
			shared = C.mf_hw_device_shared(h) != 0
		}
	}
	<-initDone

	if h == nil {
		close(tasks)
		<-workerDone
		return nil, fmt.Errorf("media foundation hw encoder: %s", C.GoString(&errBuf[0]))
	}
	name := C.GoString(&nameBuf[0])
	if name == "" {
		name = "mf-hw"
	}
	deviceKind := "próprio com VIDEO_SUPPORT"
	if shared {
		deviceKind = "compartilhado com o capturer"
	}
	log.Printf("videoenc/mf-hw(%s): device=%s", name, deviceKind)
	return &mfHWEncoder{
		tasks:        tasks,
		workerDone:   workerDone,
		handle:       h,
		name:         name,
		codec:        cfg.Codec,
		width:        cfg.Width,
		height:       cfg.Height,
		fps:          max(1, cfg.FPS),
		sharedDevice: shared,
	}, nil
}

func (e *mfHWEncoder) Name() string     { return e.name }
func (e *mfHWEncoder) Codec() Codec     { return e.codec }
func (e *mfHWEncoder) IsHardware() bool { return true }

// SharesCapturerDevice informa se o encoder usa o MESMO device D3D11 do
// capturer (necessário para zero-copy de textura). Quando o MF precisou criar
// um device próprio com VIDEO_SUPPORT, uma textura do capturer pertenceria a
// outro device e o EncodeD3D11Texture falharia — o pipeline deve usar BGRA.
func (e *mfHWEncoder) SharesCapturerDevice() bool { return e.sharedDevice }

func (e *mfHWEncoder) ForceKeyframe() {
	e.forceKeyNext.Store(true)
}

// logSampleDiag expoe no log o resultado da validacao feita no C: sequence
// header capturado, sample nao-Annex-B (config errada do MFT) e prefixacao do
// sequence header num IDR sem SPS/PPS in-band.
// Deve ser chamado sob e.mu e na thread COM (ou com diag ja copiado).
func (e *mfHWEncoder) logSampleDiag(diag *C.MFHWLastSampleInfo) {
	if diag == nil || diag.valid == 0 {
		return
	}
	if diag.seq_header_len > 0 && !e.seqHeaderLogged {
		e.seqHeaderLogged = true
		log.Printf("videoenc/mf-hw(%s): MF_MT_MPEG_SEQUENCE_HEADER capturado (%d bytes)", e.name, int(diag.seq_header_len))
	}
	if diag.is_annexb == 0 {
		if !e.nonAnnexBWarned {
			e.nonAnnexBWarned = true
			log.Printf("videoenc/mf-hw(%s): %s", e.name, C.GoString(&diag.msg[0]))
		}
		return
	}
	if diag.prepended_seq_header != 0 && !e.prependLogged {
		e.prependLogged = true
		log.Printf("videoenc/mf-hw(%s): sequence header prefixado em IDR sem SPS/PPS in-band", e.name)
	}
}

func (e *mfHWEncoder) SetBitrate(kbps int) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.handle == nil {
		return fmt.Errorf("encoder fechado")
	}
	var rc C.int
	e.runOnCOMThread(func() {
		rc = C.mf_hw_set_bitrate(e.handle, C.int(kbps))
	})
	if rc != 0 {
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
	if err := validateBGRABuffer(bgra, stride, e.width, e.height); err != nil {
		return nil, err
	}

	wantKey := e.forceKeyNext.Swap(false)
	fk := C.int(0)
	if wantKey {
		fk = 1
	}

	var rc C.int
	var data []byte
	var outKey C.int
	var outLen C.int
	var diag C.MFHWLastSampleInfo
	pts100ns := C.int64_t(pts.Nanoseconds() / 100)

	e.runOnCOMThread(func() {
		var outPtr *C.uint8_t
		rc = C.mf_hw_encode_bgra(
			e.handle,
			(*C.uint8_t)(unsafe.Pointer(&bgra[0])),
			C.int(stride),
			pts100ns,
			fk,
			&outPtr,
			&outLen,
			&outKey,
		)
		C.mf_hw_last_sample_info(e.handle, &diag)
		if rc == 0 {
			if outLen > 0 && outPtr != nil {
				data = C.GoBytes(unsafe.Pointer(outPtr), outLen)
			}
		}
	})
	if rc != 0 {
		if wantKey {
			e.forceKeyNext.Store(true)
		}
		if diag.valid != 0 && diag.msg[0] != 0 {
			return nil, fmt.Errorf("mf_hw_encode_bgra falhou: %d (%s)", int(rc), C.GoString(&diag.msg[0]))
		}
		return nil, fmt.Errorf("mf_hw_encode_bgra falhou: %d", int(rc))
	}
	e.logSampleDiag(&diag)
	if outLen <= 0 || len(data) == 0 {
		if wantKey {
			e.forceKeyNext.Store(true)
		}
		return nil, nil
	}
	dur := computeFrameDuration(pts, e.lastPTS, e.hasLastPTS, e.fps)
	e.lastPTS = pts
	e.hasLastPTS = true
	return &EncodedSample{
		Data:       data,
		Duration:   dur,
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

	wantKey := e.forceKeyNext.Swap(false)
	fk := C.int(0)
	if wantKey {
		fk = 1
	}

	var rc C.int
	var data []byte
	var outKey C.int
	var outLen C.int
	var diag C.MFHWLastSampleInfo
	pts100ns := C.int64_t(pts.Nanoseconds() / 100)

	e.runOnCOMThread(func() {
		var outPtr *C.uint8_t
		rc = C.mf_hw_encode_d3d11_tex(
			e.handle,
			C.uintptr_t(texPtr),
			pts100ns,
			fk,
			&outPtr,
			&outLen,
			&outKey,
		)
		if rc == 0 {
			C.mf_hw_last_sample_info(e.handle, &diag)
			if outLen > 0 && outPtr != nil {
				data = C.GoBytes(unsafe.Pointer(outPtr), outLen)
			}
		}
	})
	if rc != 0 {
		if wantKey {
			e.forceKeyNext.Store(true)
		}
		return nil, fmt.Errorf("mf_hw_encode_d3d11_tex falhou: %d", int(rc))
	}
	e.logSampleDiag(&diag)
	if outLen <= 0 || len(data) == 0 {
		if wantKey {
			e.forceKeyNext.Store(true)
		}
		return nil, nil
	}
	dur := computeFrameDuration(pts, e.lastPTS, e.hasLastPTS, e.fps)
	e.lastPTS = pts
	e.hasLastPTS = true
	return &EncodedSample{
		Data:       data,
		Duration:   dur,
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
		e.runOnCOMThread(func() {
			C.mf_hw_destroy(e.handle)
		})
		e.handle = nil
	}
	if e.tasks != nil {
		close(e.tasks)
		<-e.workerDone
		e.tasks = nil
	}
	return nil
}
