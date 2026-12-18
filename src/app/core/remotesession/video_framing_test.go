package remotesession

import (
	"bytes"
	"testing"
)

func TestEncodeDecodeHvidPayload(t *testing.T) {
	raw := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84}
	encoded := EncodeHvidPayload(HvidCodecH264, true, true, raw)
	if len(encoded) != HvidHeaderLen+len(raw) {
		t.Fatalf("tamanho inesperado: got=%d want=%d", len(encoded), HvidHeaderLen+len(raw))
	}

	pkt, err := DecodeHvidPayload(encoded)
	if err != nil {
		t.Fatalf("DecodeHvidPayload falhou: %v", err)
	}
	if pkt.CodecID != HvidCodecH264 || !pkt.IsKeyframe || !pkt.IsHardware {
		t.Fatalf("metadados incorretos: %+v", pkt)
	}
	if !bytes.Equal(pkt.Payload, raw) {
		t.Fatalf("payload divergente: got=%x want=%x", pkt.Payload, raw)
	}
}

func TestDecodeHvidPayload_Invalid(t *testing.T) {
	if _, err := DecodeHvidPayload([]byte{0xff, 0xd8, 0xff}); err == nil {
		t.Fatal("deveria falhar para payload curto")
	}
	if _, err := DecodeHvidPayload([]byte("JPEGDUMMY")); err == nil {
		t.Fatal("deveria falhar para magic inválido")
	}
}
