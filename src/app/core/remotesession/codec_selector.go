//go:build windows

package remotesession

import (
	"fmt"
	"strings"

	"discovery/app/core/screen"
)

// CodecSelector seleciona o encoder apropriado baseado no codec solicitado.
type CodecSelector struct {
	preferredCodec string
}

func NewCodecSelector() CodecSelector {
	return CodecSelector{
		preferredCodec: "auto",
	}
}

// SetPreferred define o codec preferido (auto/jpeg/webp).
func (cs *CodecSelector) SetPreferred(codec string) {
	cs.preferredCodec = codec
}

// ErrCodecUnavailable é devolvido quando um codec explícito foi pedido e não
// está disponível NESTE build. Ver SelectChecked.
type ErrCodecUnavailable struct {
	Codec  string
	Reason string
}

func (e *ErrCodecUnavailable) Error() string {
	return fmt.Sprintf("codec %q indisponível: %s", e.Codec, e.Reason)
}

// Select retorna o encoder para o codec desejado, com fallback silencioso para
// JPEG. Mantido para os caminhos internos que não têm como reportar erro.
//
// ATENÇÃO: para a APLICAÇÃO de um codec pedido pelo operador use
// SelectChecked. O fallback silencioso é exatamente o antipadrão que já causou
// o incidente do H.264 anunciado sem implementação (o viewer pedia um codec e
// recebia outro sem saber) — ver ANALISE_RMM_OPEN_SOURCE_ACESSO_REMOTO.
func (cs *CodecSelector) Select(profile string, preferredCodec string) screen.Encoder {
	enc, _ := cs.SelectChecked(preferredCodec)
	return enc
}

// SelectChecked resolve o encoder de imagem (tiles/fallback) e REPORTA quando
// o codec pedido não existe ou não está disponível neste build.
//
// Contrato:
//   - "auto"/"" → WebP quando cgo+libwebp está presente; caso contrário JPEG.
//   - "jpeg"/"jpg" → JPEG.
//   - "webp" → WebP quando o build tem cgo+libwebp; caso contrário erro
//     EXPLÍCITO (nunca JPEG silencioso).
//   - "h264"/"avc"/"av1" → gerenciados pelo pipeline de vídeo (videoenc);
//     devolve WebP/JPEG como encoder de fallback de imagem sem erro.
//   - desconhecido → erro explícito (*ErrCodecUnavailable) com fallback JPEG.
//
// Nunca devolve encoder nil: o chamador sempre tem algo para usar; o erro
// existe para o operador saber que NÃO recebeu o que pediu.
func (cs *CodecSelector) SelectChecked(preferredCodec string) (screen.Encoder, error) {
	switch strings.ToLower(strings.TrimSpace(preferredCodec)) {
	case "", "auto":
		if enc := screen.NewWebPEncoder(); enc != nil {
			return enc, nil
		}
		return screen.NewJPEGEncoder(), nil

	case "jpeg", "jpg":
		return screen.NewJPEGEncoder(), nil

	case "webp":
		if enc := screen.NewWebPEncoder(); enc != nil {
			return enc, nil
		}
		// Build sem cgo/libwebp: o operador PEDIU webp e não tem. Dizer isso é
		// obrigatório; cair em JPEG em silêncio esconde a diferença de banda.
		return screen.NewJPEGEncoder(), &ErrCodecUnavailable{
			Codec:  "webp",
			Reason: "este build do agente não inclui libwebp (compilado sem cgo); usando JPEG",
		}

	case "h264", "avc", "av1":
		// H.264/AV1 são gerenciados pelo pipeline videoenc (SessionScreen) com
		// fallback para WebP/JPEG quando o encoder de vídeo não está ativo.
		if enc := screen.NewWebPEncoder(); enc != nil {
			return enc, nil
		}
		return screen.NewJPEGEncoder(), nil

	default:
		return screen.NewJPEGEncoder(), &ErrCodecUnavailable{
			Codec:  preferredCodec,
			Reason: "codec desconhecido; usando JPEG",
		}
	}
}
