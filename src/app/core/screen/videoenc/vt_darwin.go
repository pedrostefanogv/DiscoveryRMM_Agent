//go:build darwin && cgo

package videoenc

/*
#cgo LDFLAGS: -framework VideoToolbox -framework CoreMedia -framework CoreVideo -framework CoreFoundation
#include <VideoToolbox/VideoToolbox.h>
#include <CoreMedia/CoreMedia.h>
#include <CoreVideo/CoreVideo.h>
*/
import "C"

import (
	"fmt"
	"time"
)

func init() {
	osHWFactory = newVideoToolboxEncoder
	probeHook = func() Capabilities {
		return Capabilities{
			GPUVendor:  "Apple",
			H264HW:     true,
			AV1HW:      false,
			HWBackends: []string{"videotoolbox"},
		}
	}
}

type vtEncoder struct {
	codec Codec
}

func newVideoToolboxEncoder(cfg Config) (VideoEncoder, error) {
	if cfg.Codec != "" && cfg.Codec != CodecH264 {
		return nil, fmt.Errorf("videotoolbox: codec %s não suportado para encode HW", cfg.Codec)
	}
	// Stub estrutural pronto para macOS quando o capturer darwin estiver ativo.
	return &vtEncoder{codec: CodecH264}, nil
}

func (e *vtEncoder) Name() string     { return "videotoolbox" }
func (e *vtEncoder) Codec() Codec     { return e.codec }
func (e *vtEncoder) IsHardware() bool { return true }
func (e *vtEncoder) EncodeBGRA(_ []byte, _ int, _ time.Duration) (*EncodedSample, error) {
	return nil, fmt.Errorf("videotoolbox encode requer captura macOS ativa")
}
func (e *vtEncoder) EncodeD3D11Texture(_ uintptr, _ time.Duration) (*EncodedSample, error) {
	return nil, fmt.Errorf("D3D11 não suportado no macOS")
}
func (e *vtEncoder) SetBitrate(_ int) error { return nil }
func (e *vtEncoder) ForceKeyframe()         {}
func (e *vtEncoder) Close() error           { return nil }
