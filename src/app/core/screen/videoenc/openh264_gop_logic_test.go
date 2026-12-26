//go:build windows && cgo

package videoenc

import "testing"

// TestOpenH264GOPCounterRules trava as regras do GOP de software sem depender
// da DLL: primeiro frame IDR, pedido explicito do viewer com prioridade e
// contador zerado por keyframe / estouro do GOP.
func TestOpenH264GOPCounterRules(t *testing.T) {
	e := &openH264Encoder{fps: 30}
	if got := e.gopFrames(); got != 120 {
		t.Fatalf("gopFrames(30fps) = %d, esperado 120", got)
	}

	// (a) primeiro frame sempre IDR.
	if e.beginFrameForceIDR() != 1 {
		t.Fatal("primeiro frame deveria ser IDR")
	}
	e.finishFrame(true)
	if e.framesSinceKey != 0 {
		t.Fatalf("keyframe deveria zerar o contador, got %d", e.framesSinceKey)
	}

	// Frames seguintes nao forcam IDR antes do GOP.
	for f := 1; f <= 119; f++ {
		if e.beginFrameForceIDR() != 0 {
			t.Fatalf("frame %d nao deveria forcar IDR (contador=%d)", f, e.framesSinceKey)
		}
		e.finishFrame(false)
	}
	if e.beginFrameForceIDR() != 0 {
		t.Fatalf("contador %d ainda dentro do GOP, nao deveria forcar IDR", e.framesSinceKey)
	}
	e.finishFrame(false)
	if e.framesSinceKey != 120 {
		t.Fatalf("contador = %d, esperado 120 (GOP)", e.framesSinceKey)
	}

	// (c) contador atingiu o GOP -> forca IDR.
	if e.beginFrameForceIDR() != 1 {
		t.Fatalf("contador no GOP (%d) deveria forcar IDR", e.framesSinceKey)
	}
	e.finishFrame(true)
	if e.framesSinceKey != 0 {
		t.Fatalf("IDR deveria zerar o contador, got %d", e.framesSinceKey)
	}

	// (b) pedido explicito do viewer tem prioridade, mas NAO zera o contador
	// antes de o keyframe ser de fato emitido (evita perder contagem se o encoder
	// pular ou ignorar o pedido).
	e.framesSinceKey = 12
	e.ForceKeyframe()
	if e.beginFrameForceIDR() != 1 {
		t.Fatal("ForceKeyframe deveria forcar IDR")
	}
	if e.framesSinceKey != 12 {
		t.Fatalf("beginFrameForceIDR nao deveria zerar framesSinceKey antes do encode, got %d", e.framesSinceKey)
	}

	// Se o encoder ignorar o pedido, o frame e contado normalmente a partir de 12.
	e.finishFrame(false)
	if e.framesSinceKey != 13 {
		t.Fatalf("frame nao-keyframe deveria incrementar o contador para 13, got %d", e.framesSinceKey)
	}
	e.finishFrame(true)
	if e.framesSinceKey != 0 {
		t.Fatalf("keyframe deveria zerar o contador, got %d", e.framesSinceKey)
	}

	// fps baixo -> GOP de 8 frames (~4s): IDRs nos frames 0 e 9.
	s := &openH264Encoder{fps: 2}
	if got := s.gopFrames(); got != 8 {
		t.Fatalf("gopFrames(2fps) = %d, esperado 8", got)
	}
	forces := 0
	for f := 0; f < 10; f++ {
		if s.beginFrameForceIDR() == 1 {
			forces++
			s.finishFrame(true)
			continue
		}
		s.finishFrame(false)
	}
	if forces != 2 {
		t.Fatalf("esperado 2 IDRs em 10 frames a 2fps (GOP=8), obtido %d", forces)
	}
}
