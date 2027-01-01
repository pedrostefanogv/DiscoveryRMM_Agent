//go:build windows

package screen

import (
	"errors"
	"log"
	"os"
	"strings"
)

// ErrNoNewFrame indica que não há novo frame disponível no momento (ex.:
// DXGI_ERROR_WAIT_TIMEOUT em tela estática ou atualização exclusiva de cursor).
// Mantém a string "timeout" por compatibilidade com checagens legadas.
var ErrNoNewFrame = errors.New("timeout")

// ErrDXGIAccessLost indica que a duplicação DXGI perdeu acesso ao desktop ou
// dispositivo D3D11 (DXGI_ERROR_ACCESS_LOST / DEVICE_REMOVED / DEVICE_RESET)
// e precisa ser recriada imediatamente.
var ErrDXGIAccessLost = errors.New("dxgi access lost")

// Capturer captura frames da tela do Windows.
type Capturer interface {
	// AcquireNextFrame captura o proximo frame. Retorna os bytes raw BGRA e as dimensoes.
	AcquireNextFrame() (*Frame, error)
	// ReleaseFrame libera o frame (obrigatorio apos uso).
	ReleaseFrame()
	// Close encerra o capturador e libera recursos GPU.
	Close() error
	// Name retorna o nome do capturador (dxgi, gdi).
	Name() string
	// Geometry retorna a origem (x,y) da região capturada no desktop virtual
	// FÍSICO (pixels) e as dimensões (w,h) físicas da região. A origem é
	// (0,0) quando a captura começa no canto do desktop virtual (monitor
	// primário único). O InputController usa esse valor para mapear o mouse
	// do viewer para o desktop virtual — sem ele, cliques caem no lugar
	// errado quando a captura não cobre o desktop inteiro (multi-monitor) ou
	// não começa em (0,0), cenário típico de monitores com DPI scaling 125%.
	Geometry() (x, y, w, h int)
}

// Frame representa um frame capturado da tela.
type Frame struct {
	Data   []byte // dados raw BGRA (width * height * 4)
	Width  int
	Height int
	Stride int // bytes por linha (width * 4 + padding)

	// OriginX/OriginY: posição do canto superior esquerdo do frame no desktop
	// virtual FÍSICO (pixels). 0,0 quando a captura começa na origem. É
	// copiado por todos os capturers e consumido pelo InputController para o
	// mapeamento frame → desktop virtual → 0..65535 do mouse.
	OriginX int
	OriginY int

	// ColorSpace indica o color space do frame. 0 = SDR (BGRA 8-bit, padrão).
	// Quando HDR (scRGB float), o frame.Data é R16G16B16A16_FLOAT (8 bytes/px)
	// e precisa de tone mapping antes do encode. Valores: DXGI_COLOR_SPACE_*.
	ColorSpace uint32

	// SDRWhiteLevel é o DISPLAYCONFIG_SDR_WHITE_LEVEL do monitor no momento da
	// captura (multiplicador de 80 nits × 1000; 2000 = 160 nits = scRGB 2.0).
	// Zero = indisponível/desconhecido → o tone mapper assume 80 nits.
	SDRWhiteLevel uint32
}

// FullFrameForcer permite solicitar que o próximo AcquireNextFrame copie o
// framebuffer completo da GPU para a RAM (ignorando partialCopy por dirty rects),
// garantindo que pedidos de keyframe do viewer recebam a tela inteira íntegra.
type FullFrameForcer interface {
	ForceFullFrame()
}

// GPUFrameCapturer permite capturar diretamente para uma ID3D11Texture2D na VRAM
// sem readback para staging/CPU, alimentando encoders HW (MF/NVENC/AMF/QSV)
// em zero-copy integral.
type GPUFrameCapturer interface {
	D3D11Device() uintptr
	CanZeroCopyGPU() bool
	AcquireNextGPUFrame() (texPtr uintptr, width, height, originX, originY int, err error)
	ReleaseGPUFrame()
}

// NativeAffinityExcluder indica que o capturer respeita nativamente
// SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE) no compositor DWM (ex.: WGC,
// GDI), dispensando a máscara de pixels em software quando WDA_EXCLUDEFROMCAPTURE
// está ativo.
type NativeAffinityExcluder interface {
	RespectsWindowDisplayAffinity() bool
}

// ChannelOrderReporter é implementado por capturers que normalizam a ordem dos
// canais de cor (R↔B) em tempo de execução. O loop de captura usa
// ChannelOrderPending para segurar a PUBLICAÇÃO de frames enquanto a ordem não
// está decidida — publicar antes disso entrega ao viewer uma tela com as cores
// invertidas (incidente de 2026-10-29, ver channel_order.go).
type ChannelOrderReporter interface {
	// ChannelOrderPending informa se a ordem de canais ainda não foi decidida.
	ChannelOrderPending() bool
	// ChannelOrderName devolve a ordem efetiva atual ("BGRA"/"RGBA"/"desconhecida")
	// — usado em log de diagnóstico do loop de captura.
	ChannelOrderName() string
}

// HardwareDirtyRectsReporter é implementado por capturers que JÁ sabem, pelo
// hardware, se a tela mudou desde o último frame — e que BLOQUEIAM esperando
// uma mudança quando ela não existe.
//
// Por que esta interface existe (Fase 1 da otimização do acesso remoto,
// 2026-11-19): o DXGI (go-d3d e manual) usa AcquireNextFrame/Snapshot com
// timeout; quando nada mudou ele devolve "sem imagem" e o loop de captura
// simplesmente tenta de novo. Ou seja: o hardware JÁ respondeu "tela ociosa"
// de graça. Ainda assim o pipeline chamava o dirty detector em SOFTWARE a cada
// frame (dirty_rects.go) — varrendo ~2.040 tiles e ~4,2 MB a 1080p, medido em
// ~0,4 ms no caso "tudo mudou" e ~2,0 ms no caso ocioso (o mais comum numa
// sessão de suporte), segundo bench_test.go. Era custo puro, pago duas vezes.
//
// Com esta interface, o loop pula o diff de software no caminho DXGI e mantém
// o detector apenas nos fallbacks (GDI e DXGI manual sem HW rects), que é
// exatamente o que o comentário de session_screen.go já previa.
type HardwareDirtyRectsReporter interface {
	// HasHardwareDirtyRects informa se ESTA instância entrega/derruba frames
	// com base em dirty rects de hardware e bloqueia quando a tela está parada.
	HasHardwareDirtyRects() bool
}

// DXGIHealthReporter permite detectar outputs DXGI "mudos" (comum em VMs
// Proxmox/VirtIO/QXL ou displays virtuais onde DuplicateOutput abre com S_OK
// mas AcquireNextFrame retorna WAIT_TIMEOUT indefinidamente) para alternar
// automaticamente para GDI + DirtyDetector 32x32 sem falsos positivos em PCs
// físicos com tela parada.
type DXGIHealthReporter interface {
	DXGIHealth() (realFrames int64, consecutiveTimeouts int)
	// ProbeGDIChanged compara um snapshot GDI rápido com ref (último frame
	// entregue). Retorna true SOMENTE se a tela realmente mudou no GDI enquanto
	// o DXGI continuou em WAIT_TIMEOUT.
	ProbeGDIChanged(ref *Frame) bool
}

// MoveRect representa uma cópia de região na própria tela (scroll de janela,
// arrasto), vinda do DXGI GetFrameMoveRects. Em vez de recomprimir os pixels
// que o viewer já possui no <canvas>, enviamos apenas 12 bytes de comando.
type MoveRect struct {
	SrcX   int `json:"srcX"`
	SrcY   int `json:"srcY"`
	DstX   int `json:"dstX"`
	DstY   int `json:"dstY"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// MoveRectsReporter é implementado por capturers que expõem regiões movidas
// (COPY_RECT) separadas dos dirty rects de pixels novos.
type MoveRectsReporter interface {
	HardwareMoveRects() []MoveRect
	// HardwareDirtyRectsWithoutMoves retorna apenas os dirty rects de pixels
	// novos (sem as áreas já cobertas por MoveRects), evitando re-codificar em
	// WebP os pixels que o <canvas> já moveu via COPY_RECT.
	HardwareDirtyRectsWithoutMoves() []DirtyRect
}

// DirtyRectsReporter é implementado por capturers que, ALÉM de saberem que a
// tela mudou, sabem ONDE mudou — pela GPU, de graça.
//
// POR QUE ISTA INTERFACE EXISTE (Fase 6, 2026-11-20):
// O DXGI Desktop Duplication entrega, em DXGI_OUTDUPL_FRAME_INFO, o
// TotalMetadataBufferSize e — via GetFrameDirtyRects/GetFrameMoveRects — a
// lista EXATA de retângulos alterados desde o último AcquireNextFrame. É a
// informação que o RustDesk usa como caminho principal de delta.
//
// O DiscoveryRMM ANTES desta interface lia apenas "mudou/não mudou" do
// hardware e DESCARTAVA as regiões. Com HardwareDirtyRectsReporter=true o
// pipeline pulava o diff de software (correto: o hardware já respondeu), mas
// ficava com rects=nil — e decideFrameKind só entra em tile-mode com
// len(rects)>0. Resultado medido em produção (DESKTOP-4PIDHO0, 3440x1440):
//
//	tile-mode=true no log, 297 env/10s, comp 1299:1 ... mas todo frame saía
//	COMPLETO (tela inteira ~5 MP recomprimida a cada quadro).
//
// Ou seja: a maior economia de banda do projeto estava DESLIGADA justamente no
// caminho que roda em produção. Esta interface fecha esse buraco.
type DirtyRectsReporter interface {
	// HardwareDirtyRects devolve as regiões alteradas desde o último frame,
	// em coordenadas do FRAME (mesmo espaço de Frame.OriginX/OriginY já
	// subtraído), já recortadas em [0,width)x[0,height).
	//
	// Contrato:
	//   - nil/len==0 significa "não sei as regiões" OU "mudou sem região útil".
	//     O chamador trata len==0 como "frame completo" — NUNCA como idle
	//     (idle chega como erro/timeout do capturer, não como lista vazia).
	//   - A lista é válida até o próximo AcquireNextFrame.
	//   - Os rects podem se sobrepor e virar muitos (centenas); o chamador
	//     consolida/limita antes de codificar (ver CoalesceDirtyRects).
	HardwareDirtyRects() []DirtyRect
}

// registraCapturer publica o capturer ativo para quem precisa consultá-lo fora do
// pipeline (hoje o banner, que pergunta se a captura sabe contornar uma região).
// Sem isso a emenda nunca liga em produção: o banner cairia sempre na escada do
// SetWindowDisplayAffinity, que no Windows 10 sem DWM devolve errno=8 e acaba
// deixando o cartão visível no stream.
func registraCapturer(c Capturer) Capturer {
	SetCapturerAtual(c)
	return c
}

// NewCapturer cria o capturador apropriado para o sistema.
// Prioridade: go-d3d (HW dirty rects + cursor) → DXGI manual → GDI fallback.
func NewCapturer(monitorIndex int) (Capturer, error) {
	return NewCapturerMode(monitorIndex, true)
}

// NewCapturerMode cria o capturador com controle de cursor.
// drawCursor=true: cursor desenhado no frame (compat).
// drawCursor=false: cursor separado (enviado via subject .cursor pelo viewer).
func NewCapturerMode(monitorIndex int, drawCursor bool) (Capturer, error) {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("DISCOVERY_CAPTURE_BACKEND")), "wgc") {
		if c, err := NewWGCCapturer(monitorIndex, drawCursor); err == nil {
			return registraCapturer(c), nil
		} else {
			log.Printf("[screen] NewWGCCapturer(monitor=%d, drawCursor=%v) forçado falhou: %v; tentando DXGI", monitorIndex, drawCursor, err)
		}
	}

	// Em monitor HDR/Advanced Color ou quando o cursor é separado (!drawCursor,
	// padrão da sessão remota), priorizamos o capturador DXGI manual:
	//   - suporta scRGB/HDR com tone mapping;
	//   - implementa DirtyRectsReporter (GetFrameDirtyRects direto da GPU),
	//     ativando o tile-mode de hardware em produção;
	//   - força B8G8R8A8_UNORM (BGRA nativo) no DuplicateOutput1 sem swizzle.
	if !drawCursor {
		if c, err := NewDXGICapturer(monitorIndex); err == nil {
			return registraCapturer(c), nil
		} else {
			log.Printf("[screen] NewDXGICapturer(monitor=%d, drawCursor=false) falhou: %v; tentando fallback", monitorIndex, err)
		}
	} else if ac, err := DetectAdvancedColor(monitorIndex); err == nil && ac != nil && ac.IsHDR {
		if c, err := NewDXGICapturer(monitorIndex); err == nil {
			return registraCapturer(c), nil
		} else {
			log.Printf("[screen] NewDXGICapturer(monitor=%d, HDR) falhou: %v; tentando fallback", monitorIndex, err)
		}
		// Se o DXGI manual falhar, cai para o fluxo normal (go-d3d → GDI).
	}

	// Fallback / modo drawCursor=true: go-d3d
	c, err := NewDXGIGoD3dCapturerMode(monitorIndex, drawCursor)
	if err == nil {
		return registraCapturer(c), nil
	}
	log.Printf("[screen] NewDXGIGoD3dCapturerMode(monitor=%d, drawCursor=%v) falhou: %v", monitorIndex, drawCursor, err)
	// Fallback: DXGI manual (caso drawCursor=true tenha falhado no go-d3d)
	if drawCursor {
		c, err = NewDXGICapturer(monitorIndex)
		if err == nil {
			return registraCapturer(c), nil
		}
		log.Printf("[screen] NewDXGICapturer(monitor=%d, drawCursor=true) fallback falhou: %v", monitorIndex, err)
	}
	// Fallback: WGC (Windows Graphics Capture GPU, respeita WDA_EXCLUDEFROMCAPTURE)
	if c, werr := NewWGCCapturer(monitorIndex, drawCursor); werr == nil {
		return registraCapturer(c), nil
	} else {
		log.Printf("[screen] NewWGCCapturer(monitor=%d, drawCursor=%v) fallback falhou: %v", monitorIndex, drawCursor, werr)
	}
	// Fallback final: GDI BitBlt (VM sem GPU, RDP)
	c, err = NewGDICapturerMonitor(monitorIndex)
	if err != nil {
		return nil, err
	}
	return registraCapturer(c), nil
}
