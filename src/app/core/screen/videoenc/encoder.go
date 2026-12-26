package videoenc

import (
	"errors"
	"fmt"
	"log"
	"time"
)

// Codec identifica o codec de vídeo suportado pelo pipeline de streaming.
type Codec string

const (
	CodecH264 Codec = "h264"
	CodecAV1  Codec = "av1"
)

// ErrNoVideoEncoder é retornado quando nenhum encoder de vídeo (HW ou OpenH264)
// pôde ser inicializado; o chamador deve cair para Dirty-Rect WebP/JPEG.
var ErrNoVideoEncoder = errors.New("nenhum encoder de vídeo disponível")

// Config define os parâmetros de inicialização do encoder.
type Config struct {
	Codec       Codec
	Width       int
	Height      int
	FPS         int
	BitrateKbps int
	LowLatency  bool
	// HDMode ativa parâmetros de alta nitidez (Capped VBR 2x alvo, QP 10..28,
	// perfil High/Main CABAC) em vez do perfil equilibrado do modo Auto (QP 14..36).
	HDMode bool
	// D3D11DevicePtr opcional (*ID3D11Device) para zero-copy GPU no Windows.
	D3D11DevicePtr uintptr
}

// SelectOptions controla a cascata de seleção de encoder.
type SelectOptions struct {
	Mode                    string // "auto" | "h264" | "av1" | "tiles"
	HardwareEncodeEnabled   bool
	OpenH264FallbackEnabled bool
}

// Capabilities descreve os encoders disponíveis na máquina.
type Capabilities struct {
	GPUVendor  string
	H264HW     bool
	AV1HW      bool
	HWBackends []string
}

// EncodedSample representa um quadro codificado pronto para RTP ou "HVID".
type EncodedSample struct {
	Data       []byte
	Duration   time.Duration
	IsKeyframe bool
}

// VideoEncoder abstrai encoders de hardware (NVENC/AMF/QSV/MF/VideoToolbox) e
// fallback CPU (OpenH264).
type VideoEncoder interface {
	Name() string
	Codec() Codec
	IsHardware() bool
	EncodeBGRA(bgra []byte, stride int, pts time.Duration) (*EncodedSample, error)
	EncodeD3D11Texture(texPtr uintptr, pts time.Duration) (*EncodedSample, error)
	SetBitrate(kbps int) error
	ForceKeyframe()
	Close() error
}

// AlignEvenDimensions garante dimensões pares (exigência do formato NV12/I420).
func AlignEvenDimensions(w, h int) (int, int) {
	w = w &^ 1
	h = h &^ 1
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	return w, h
}

// validateBGRABuffer garante que stride e tamanho do slice BGRA cobrem toda a
// imagem width x height antes de passar o ponteiro para CGO (evita over-read/SIGSEGV).
func validateBGRABuffer(bgra []byte, stride, width, height int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("dimensões inválidas (%dx%d)", width, height)
	}
	minRow := width * 4
	if stride < minRow {
		return fmt.Errorf("stride BGRA inválido: %d < %d (width=%d)", stride, minRow, width)
	}
	need := (height-1)*stride + minRow
	if len(bgra) < need {
		return fmt.Errorf("buffer BGRA curto: len=%d < %d (%dx%d stride=%d)", len(bgra), need, width, height, stride)
	}
	return nil
}

// computeFrameDuration calcula a duração real do quadro a partir de pts - lastPTS,
// limitada ao intervalo [1ms, 1s], com fallback para 1s/fps no primeiro quadro
// ou quando pts não for estritamente crescente.
func computeFrameDuration(pts, lastPTS time.Duration, hasLastPTS bool, fps int) time.Duration {
	fallback := time.Second / time.Duration(max(1, fps))
	if !hasLastPTS {
		return fallback
	}
	delta := pts - lastPTS
	if delta <= 0 {
		return fallback
	}
	if delta < time.Millisecond {
		return time.Millisecond
	}
	if delta > time.Second {
		return time.Second
	}
	return delta
}

type backendConstructor func(cfg Config) (VideoEncoder, error)

var (
	directHWFactory func(cfg Config) (VideoEncoder, error)
	osHWFactory     func(cfg Config) (VideoEncoder, error)
	openh264Factory func(cfg Config) (VideoEncoder, error)
	probeHook       func() Capabilities
)

// ProbeCapabilities retorna as capacidades de codificação por hardware do host.
func ProbeCapabilities() Capabilities {
	if probeHook != nil {
		return probeHook()
	}
	return Capabilities{}
}

// NewEncoder seleciona o melhor encoder disponível conforme a política e o hardware.
func NewEncoder(cfg Config, opts SelectOptions) (VideoEncoder, error) {
	if opts.Mode == "tiles" {
		return nil, ErrNoVideoEncoder
	}
	cfg.Width, cfg.Height = AlignEvenDimensions(cfg.Width, cfg.Height)
	if cfg.FPS <= 0 {
		cfg.FPS = 30
	}
	if cfg.BitrateKbps <= 0 {
		cfg.BitrateKbps = 4000
	}

	var order []Codec
	switch cfg.Codec {
	case CodecAV1:
		order = []Codec{CodecAV1}
	case CodecH264:
		order = []Codec{CodecH264}
	default:
		switch opts.Mode {
		case "av1":
			order = []Codec{CodecAV1}
		case "h264":
			order = []Codec{CodecH264}
		default: // "auto": prefere AV1 HW se disponível, depois H.264 HW
			caps := ProbeCapabilities()
			if caps.AV1HW {
				order = []Codec{CodecAV1, CodecH264}
			} else {
				order = []Codec{CodecH264}
			}
		}
	}

	var lastErr error
	if opts.HardwareEncodeEnabled {
		for _, codec := range order {
			c := cfg
			c.Codec = codec
			if directHWFactory != nil {
				if enc, err := directHWFactory(c); err == nil && enc != nil {
					return enc, nil
				} else if err != nil {
					log.Printf("videoenc: backend direct-hw codec=%s falhou: %v", codec, err)
					lastErr = err
				}
			}
			if osHWFactory != nil {
				if enc, err := osHWFactory(c); err == nil && enc != nil {
					return enc, nil
				} else if err != nil {
					log.Printf("videoenc: backend os-hw (MF/VideoToolbox) codec=%s falhou: %v", codec, err)
					lastErr = err
				}
			}
		}
	}

	// Fallback CPU Cisco OpenH264 (apenas H.264).
	allowsH264 := cfg.Codec == CodecH264 || (cfg.Codec == "" && opts.Mode != "av1")
	if opts.OpenH264FallbackEnabled && allowsH264 && openh264Factory != nil {
		c := cfg
		c.Codec = CodecH264
		if enc, err := openh264Factory(c); err == nil && enc != nil {
			return enc, nil
		} else if err != nil {
			log.Printf("videoenc: fallback openh264 falhou: %v", err)
			lastErr = err
		}
	}

	if lastErr != nil {
		return nil, fmt.Errorf("%w (mode=%q): %v", ErrNoVideoEncoder, opts.Mode, lastErr)
	}
	return nil, fmt.Errorf("%w (mode=%q)", ErrNoVideoEncoder, opts.Mode)
}
