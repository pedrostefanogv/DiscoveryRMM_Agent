//go:build windows

package remotesession

import (
	"encoding/json"
	"testing"
	"time"

	"discovery/app/core/screen"
	"discovery/app/core/sessioncontrol"
)

// TestViewerKeyframeRequestArmaIDRNoVideo trava a causa raiz do congelamento
// (2026-12-18): o pedido de keyframe do viewer precisa virar IDR NOVO no
// encoder de video.
//
// O bug: forceKeyFrame era o UNICO flag e era consumido pelo PRODUTOR
// (decideFrameKind, CompareAndSwap) antes de o worker de encode le-lo. O
// encoder OpenH264 emite um unico IDR por sessao (uiIntraPeriod=0), entao o
// browser ficava sem IDR e nunca ressincronizava: primeiro quadro congelado,
// HUD em 0 FPS, sem erro no log. O teste exercita as funcoes de PRODUCAO
// (RequestKeyFrame e decideFrameKind), nao uma copia da regra.
func TestViewerKeyframeRequestArmaIDRNoVideo(t *testing.T) {
	s := &SessionScreen{}
	// Sessao ja publicou um frame: sem isto o "primeiro frame" mascara o teste.
	s.useDirtyRect = true

	s.RequestKeyFrame()
	if !s.forceKeyFrame.Load() {
		t.Fatal("RequestKeyFrame deve armar forceKeyFrame (frame completo)")
	}
	if !s.forceVideoIDR.Load() {
		t.Fatal("RequestKeyFrame deve armar forceVideoIDR (IDR novo no encoder)")
	}

	// O produtor classifica o proximo frame e consome o flag de frame completo.
	frame := &screen.Frame{Width: 100, Height: 100, Stride: 400}
	fullFrame, _ := s.decideFrameKind(frame, []screen.DirtyRect{{X: 0, Y: 0, Width: 8, Height: 8}})
	if !fullFrame {
		t.Fatal("frame com forceKeyFrame armado deve sair COMPLETO")
	}
	if s.forceKeyFrame.Load() {
		t.Fatal("forceKeyFrame deve ter sido consumido pelo produtor")
	}
	// ...e a intencao de IDR PRECISA sobreviver para o worker de encode.
	if !s.forceVideoIDR.Load() {
		t.Fatal("decideFrameKind NAO pode consumir forceVideoIDR: quem consome e o worker de encode")
	}
}

// TestVideoEgressWatchdogSuspendeSemProva: entregar amostra ao pion devolve
// sucesso mesmo sem pacote sair, entao o unico sinal honesto e a prova de
// RECEBIMENTO do viewer. Sem ela dentro do prazo, o video e suspenso e a tela
// volta ao caminho de frames (WebP/JPEG) em vez de ficar congelada.
func TestVideoEgressWatchdogSuspendeSemProva(t *testing.T) {
	s := &SessionScreen{sessionID: "s-sem-prova"}
	s.webrtcVideoCodecFn = func() string { return "video/H264" }

	s.noteVideoRTPSent(make([]byte, 1234))
	if s.videoRTPSamples.Load() != 1 {
		t.Fatalf("videoRTPSamples = %d, esperado 1", s.videoRTPSamples.Load())
	}
	if s.videoRTPBytes.Load() != 1234 {
		t.Fatalf("videoRTPBytes = %d, esperado 1234", s.videoRTPBytes.Load())
	}
	if s.videoRPTSendStartUnixMs.Load() == 0 {
		t.Fatal("noteVideoRTPSent deve marcar o inicio da janela do watchdog")
	}

	s.videoRPTSendStartUnixMs.Store(time.Now().Add(-videoEgressTimeout - time.Second).UnixMilli())
	s.checkVideoEgress()

	if !s.videoDisabled.Load() {
		t.Fatal("sem prova de recebimento o caminho de video deve ser suspenso")
	}
	if !s.forceKeyFrame.Load() {
		t.Fatal("a suspensao deve pedir frame COMPLETO para dar base ao canvas do viewer")
	}
	if s.videoFallbackReason() == "" {
		t.Fatal("a razao da suspensao deve ficar registrada para o operador")
	}
}

// TestVideoEgressWatchdogMantemComProva garante que o watchdog NAO derruba um
// video que o viewer comprovadamente recebe (RTCP RR ou video_ready).
func TestVideoEgressWatchdogMantemComProva(t *testing.T) {
	s := &SessionScreen{sessionID: "s-com-prova"}
	s.webrtcVideoCodecFn = func() string { return "video/H264" }

	s.noteVideoRTPSent([]byte{1})
	s.NoteVideoReceived("rtcp-rr")
	if !s.videoProofReceived.Load() {
		t.Fatal("NoteVideoReceived deve registrar a prova de recebimento")
	}

	s.videoRPTSendStartUnixMs.Store(time.Now().Add(-time.Hour).UnixMilli())
	s.checkVideoEgress()
	if s.videoDisabled.Load() {
		t.Fatal("com prova de recebimento o video NAO pode ser suspenso")
	}
}

// TestVideoEgressWatchdogIgnoraCaminhoDeFrames: sem track RTP negociado nao ha
// o que suspender — o pipeline ja e o de frames.
func TestVideoEgressWatchdogIgnoraCaminhoDeFrames(t *testing.T) {
	s := &SessionScreen{sessionID: "s-sem-rtp"}
	s.webrtcVideoCodecFn = func() string { return "" }

	s.noteVideoRTPSent([]byte{1})
	s.videoRPTSendStartUnixMs.Store(time.Now().Add(-time.Hour).UnixMilli())
	s.checkVideoEgress()
	if s.videoDisabled.Load() {
		t.Fatal("sem RTP negociado o watchdog nao deve suspender nada")
	}
}

// TestSuspendResumeVideo cobre a valvula de escape do viewer: suspender volta ao
// caminho de frames (idempotente) e retomar arma um IDR novo.
func TestSuspendResumeVideo(t *testing.T) {
	s := &SessionScreen{sessionID: "s-suspend"}

	s.SuspendVideo("pedido do viewer (video_suspend)")
	if !s.videoDisabled.Load() {
		t.Fatal("SuspendVideo deve desligar o caminho de video")
	}
	path, _ := s.activeVideoPath.Load().(string)
	if path != "frames-suspended" {
		t.Fatalf("activeVideoPath = %q, esperado frames-suspended", path)
	}
	if s.videoFallbackReason() != "pedido do viewer (video_suspend)" {
		t.Fatalf("razao = %q", s.videoFallbackReason())
	}

	// Idempotente: a segunda chamada nao pode reescrever a razao original.
	s.SuspendVideo("outra razao")
	if s.videoFallbackReason() != "pedido do viewer (video_suspend)" {
		t.Fatal("SuspendVideo deve ser idempotente e preservar a primeira razao")
	}

	// Um erro de encode pode ter marcado falha (inclusive o erro esperado de um
	// encoder fechado pelo SuspendVideo em voo). Retomar TEM de limpar isso,
	// senao o gate !videoEncFailed bloqueia o video para sempre.
	s.videoEncFailed.Store(true)
	s.ResumeVideo()
	if s.videoDisabled.Load() {
		t.Fatal("ResumeVideo deve reabilitar o caminho de video")
	}
	if s.videoEncFailed.Load() {
		t.Fatal("ResumeVideo deve limpar videoEncFailed para permitir nova tentativa de encoder")
	}
	if !s.forceVideoIDR.Load() {
		t.Fatal("ResumeVideo deve armar IDR novo (o decoder do browser precisa de keyframe)")
	}
	if s.videoFallbackReason() != "" {
		t.Fatal("apos retomar nao deve haver razao de fallback")
	}
}

// TestDecodeRemoteSessionControlVideoActions: as acoes novas chegam no MESMO
// formato legado ja usado pelo keyframe do viewer, com hifen ou underscore.
func TestDecodeRemoteSessionControlVideoActions(t *testing.T) {
	if !sessioncontrol.RemoteSessionTypes.Has(ControlTypeVideoSuspend) ||
		!sessioncontrol.RemoteSessionTypes.Has(ControlTypeVideoResume) ||
		!sessioncontrol.RemoteSessionTypes.Has(ControlTypeVideoReady) {
		t.Fatal("a allow-list do .control precisa dos tipos de video novos")
	}

	for _, tc := range []struct{ action, want string }{
		{"keyframe", ControlTypeKeyframe},
		{"video-suspend", ControlTypeVideoSuspend},
		{"video_suspend", ControlTypeVideoSuspend},
		{"video-resume", ControlTypeVideoResume},
		{"video-ready", ControlTypeVideoReady},
	} {
		raw, err := json.Marshal(map[string]string{"action": tc.action})
		if err != nil {
			t.Fatalf("marshal de %q falhou: %v", tc.action, err)
		}
		env, err := DecodeRemoteSessionControl(raw)
		if err != nil {
			t.Fatalf("%s: erro inesperado %v", raw, err)
		}
		if env.Type != tc.want {
			t.Fatalf("%s: tipo %q, esperado %q", raw, env.Type, tc.want)
		}
		if env.From != sessioncontrol.RoleViewer {
			t.Fatalf("%s: from %q, esperado viewer", raw, env.From)
		}
	}
}
