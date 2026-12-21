package remotesession

import (
	"encoding/binary"
	"fmt"
)

// Envelope binário "HVID" para transportar vídeo codificado por hardware (H.264/AV1)
// pelo NATS (.frame / .frame.frag) ou DataChannel "media" após o FrameHeader (12B).
//
// Layout (8 bytes + payload):
//
//	[0..3] Magic "HVID" (0x48564944)
//	[4]    codecId: 1 = h264, 2 = av1
//	[5]    flags: bit0 = isKeyframe, bit1 = isHardware
//	[6..7] reserved (0)
//	[8..]  Annex-B NALUs (H.264) ou OBU (AV1)
const (
	HvidMagic     uint32 = 0x48564944 // "HVID"
	HvidHeaderLen        = 8

	HvidCodecH264 uint8 = 1
	HvidCodecAV1  uint8 = 2

	HvidFlagKeyframe uint8 = 0x01
	HvidFlagHardware uint8 = 0x02
)

// HvidPacket representa o conteúdo decodificado de um envelope "HVID".
type HvidPacket struct {
	CodecID    uint8
	IsKeyframe bool
	IsHardware bool
	Payload    []byte
}

// EncodeHvidPayload empacota um frame H.264/AV1 no envelope binário "HVID".
func EncodeHvidPayload(codecID uint8, isKeyframe bool, isHardware bool, payload []byte) []byte {
	out := make([]byte, HvidHeaderLen+len(payload))
	writeHvidHeader(out, codecID, isKeyframe, isHardware)
	copy(out[HvidHeaderLen:], payload)
	return out
}

// EncodeFramedHvid empacota FrameHeader (12B) + HvidHeader (8B) + payload em
// uma única alocação e uma única cópia do bitstream (otimização do hot path).
func EncodeFramedHvid(seq, tsUnixMs uint32, width, height uint16, codecID uint8, isKeyframe, isHardware bool, payload []byte) []byte {
	out := make([]byte, frameHeaderLen+HvidHeaderLen+len(payload))
	binary.BigEndian.PutUint32(out[0:4], seq)
	binary.BigEndian.PutUint32(out[4:8], tsUnixMs)
	binary.BigEndian.PutUint16(out[8:10], width)
	binary.BigEndian.PutUint16(out[10:12], height)
	writeHvidHeader(out[frameHeaderLen:], codecID, isKeyframe, isHardware)
	copy(out[frameHeaderLen+HvidHeaderLen:], payload)
	return out
}

func writeHvidHeader(dst []byte, codecID uint8, isKeyframe, isHardware bool) {
	binary.BigEndian.PutUint32(dst[0:4], HvidMagic)
	dst[4] = codecID
	var flags uint8
	if isKeyframe {
		flags |= HvidFlagKeyframe
	}
	if isHardware {
		flags |= HvidFlagHardware
	}
	dst[5] = flags
	dst[6] = 0
	dst[7] = 0
}

// DecodeHvidPayload faz o parse de um envelope "HVID".
func DecodeHvidPayload(data []byte) (HvidPacket, error) {
	if len(data) < HvidHeaderLen {
		return HvidPacket{}, fmt.Errorf("envelope HVID muito curto (%d bytes)", len(data))
	}
	if binary.BigEndian.Uint32(data[0:4]) != HvidMagic {
		return HvidPacket{}, fmt.Errorf("magic HVID inválido")
	}
	codecID := data[4]
	if codecID != HvidCodecH264 && codecID != HvidCodecAV1 {
		return HvidPacket{}, fmt.Errorf("codecID HVID desconhecido: %d", codecID)
	}
	flags := data[5]
	return HvidPacket{
		CodecID:    codecID,
		IsKeyframe: (flags & HvidFlagKeyframe) != 0,
		IsHardware: (flags & HvidFlagHardware) != 0,
		Payload:    data[HvidHeaderLen:],
	}, nil
}
