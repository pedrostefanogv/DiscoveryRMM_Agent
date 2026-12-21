//go:build windows

package remotesession

import (
	"log"
	"time"

	"discovery/app/core/screen"
)

// Guarda do caminho de vídeo RTP.
//
// POR QUE ESTE ARQUIVO EXISTE (2026-12-18): o acesso remoto passou a mandar a
// tela por um track H.264 (WebRTC RTP). O pipeline reportava sucesso em TODAS
// as camadas — 289 frames "enviados", enc=34ms, tx webrtc=282 — enquanto a tela
// do operador ficava CONGELADA no primeiro quadro, HUD em 0 FPS, sem um único
// erro no log. Duas razões:
//
//  1. entregar uma amostra ao pion devolve nil mesmo quando o track ainda NÃO
//     foi ligado (Bind) e nenhum pacote sai do processo;
//  2. um frame descartado pelo encoder (FRAME_SKIP) era contado como enviado.
//
// Aqui ficam as guardas que faltavam: a prova POSITIVA de recebimento do lado
// do viewer (video_ready no .control ou RTCP Receiver Report) e a suspensão
// automática do vídeo quando essa prova não chega a tempo. Suspender significa
// voltar ao caminho de frames (WebP/JPEG), que é o comprovado em produção.

// videoEgressTimeout é o prazo, contado da primeira amostra entregue ao track,
// para o viewer provar que recebe/decodifica o vídeo. Sem prova, o caminho RTP
// é suspenso e a tela volta a andar pelo pipeline de frames.
const videoEgressTimeout = 6 * time.Second

// noteVideoRTPSent registra uma amostra REALMENTE entregue ao track RTP: só é
// chamado depois de webrtcSendVideo devolver true, o que agora exige o bind.
// Também marca o início da janela do watchdog de egresso.
func (s *SessionScreen) noteVideoRTPSent(data []byte) {
	if s == nil {
		return
	}
	now := time.Now().UnixMilli()
	s.videoRPTSendStartUnixMs.CompareAndSwap(0, now)
	s.videoRTPSamples.Add(1)
	s.videoRTPBytes.Add(int64(len(data)))
}

// NoteVideoReceived registra a prova de que o viewer está recebendo o track:
// mensagem video_ready no .control ou um RTCP Receiver Report do browser. É a
// única evidência honesta — o envio local não prova nada.
func (s *SessionScreen) NoteVideoReceived(source string) {
	if s == nil {
		return
	}
	if s.videoProofReceived.CompareAndSwap(false, true) {
		log.Printf("[remote-session-screen] vídeo RTP CONFIRMADO pelo viewer (fonte=%s, sessionId=%s)\n", source, s.sessionID)
	}
}

// ResetVideoProof esquece a prova de recebimento do track ANTERIOR. Chamado
// quando a sessão troca de stack/track (renegociação): a prova do track velho
// não pode manter o track NOVO ativo sem que ele tenha provado receber.
func (s *SessionScreen) ResetVideoProof() {
	if s == nil {
		return
	}
	s.videoProofReceived.Store(false)
	s.videoRPTSendStartUnixMs.Store(0)
}

// SuspendVideo desliga o caminho de vídeo desta sessão e devolve o pipeline ao
// caminho de frames. Idempotente. Motivos típicos: pedido do viewer
// (video_suspend) e watchdog de egresso sem prova de recebimento.
func (s *SessionScreen) SuspendVideo(reason string) {
	if s == nil || !s.videoDisabled.CompareAndSwap(false, true) {
		return
	}
	s.videoSuspendReason.Store(reason)
	// O próximo frame precisa ir COMPLETO: o canvas do viewer está com o último
	// quadro recebido e não tem base para aplicar deltas. Só forceKeyFrame
	// (atômico) — NÃO tocar em useDirtyRect, que pertence à goroutine produtora.
	// Também força cópia integral no capturer DXGI para evitar partialCopy sobre
	// frameBuf obsoleto após sair do modo zero-copy.
	if cap := s.currentCapturer(); cap != nil {
		if ff, ok := cap.(screen.FullFrameForcer); ok {
			ff.ForceFullFrame()
		}
	}
	s.forceKeyFrame.Store(true)

	s.videoEncMu.Lock()
	if s.videoEnc != nil {
		// Close bloqueia até o encode em voo terminar (mutex do encoder), então
		// não há uso depois do free.
		_ = s.videoEnc.Close()
		s.videoEnc = nil
	}
	s.videoEncW, s.videoEncH = 0, 0
	s.videoEncMu.Unlock()

	s.activeVideoPath.Store("frames-suspended")
	log.Printf("[remote-session-screen] caminho de VÍDEO suspenso, voltando a enviar frames WebP/JPEG: %s (sessionId=%s)\n", reason, s.sessionID)
	if s.natsStream != nil {
		s.natsStream.PublishEvent(s.sessionID, "video_suspended", map[string]string{"reason": reason})
	}
}

// ResumeVideo reabilita o caminho de vídeo (pedido explícito do viewer) e arma
// um IDR novo: o decoder do browser precisa de keyframe para voltar a pintar.
func (s *SessionScreen) ResumeVideo() {
	if s == nil || !s.videoDisabled.CompareAndSwap(true, false) {
		return
	}
	s.videoSuspendReason.Store("")
	s.videoProofReceived.Store(false)
	s.videoRPTSendStartUnixMs.Store(0)
	// Reabilita uma eventual falha registrada: o resume precisa TENTAR de novo
	// (se o encoder falhar de novo, ele marca videoEncFailed outra vez).
	s.videoEncFailed.Store(false)
	// NÃO escrever s.useDirtyRect aqui: é o produtor quem o lê/escreve (bool
	// simples) e esta função roda na goroutine do canal .control. forceKeyFrame
	// (atômico) já garante o próximo quadro COMPLETO.
	s.forceKeyFrame.Store(true)
	s.forceVideoIDR.Store(true)
	log.Printf("[remote-session-screen] caminho de VÍDEO retomado pelo viewer (sessionId=%s)\n", s.sessionID)
}

// checkVideoEgress é o watchdog do caminho de vídeo: só o mantém ativo com prova
// de recebimento. Chamado do loop de captura (barato: leituras atômicas).
func (s *SessionScreen) checkVideoEgress() {
	if s == nil || s.videoDisabled.Load() || s.videoEncFailed.Load() {
		return
	}
	// Ordem importa: os atômicos baratos vêm antes de webrtcVideoCodecFn(), que
	// toma o mutex do stack de mídia. Sem pressa nenhuma (nada enviado ainda,
	// ou prova já recebida) o watchdog sai sem tocar no stack.
	start := s.videoRPTSendStartUnixMs.Load()
	if start == 0 || s.videoProofReceived.Load() {
		return // ainda não enviamos amostra, ou o viewer já provou receber
	}
	if s.webrtcVideoCodecFn == nil || s.webrtcVideoCodecFn() == "" {
		return // RTP não negociado: o caminho é de frames
	}
	if time.Since(time.UnixMilli(start)) < videoEgressTimeout {
		return
	}
	s.SuspendVideo("watchdog: nenhum video_ready/RTCP RR em " + videoEgressTimeout.String())
}

// videoBound informa se o track RTP já está ligado (Bound) no pion.
func (s *SessionScreen) videoBound() bool {
	if s == nil || s.webrtcVideoBoundFn == nil {
		return false
	}
	return s.webrtcVideoBoundFn()
}

// videoFallbackReason devolve a razão da suspensão do vídeo (vazio quando o
// caminho está ativo).
func (s *SessionScreen) videoFallbackReason() string {
	if s == nil {
		return ""
	}
	if v, ok := s.videoSuspendReason.Load().(string); ok {
		return v
	}
	return ""
}
