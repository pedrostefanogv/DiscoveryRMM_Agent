package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"time"

	"discovery/app/core/screenshot"

	"github.com/google/uuid"
)

const (
	recordingHudWindowName = "screen-recording-hud"
	recordingHudWidth      = 440
	recordingHudHeight     = 52
	recordingCountdownSecs = 3

	recStateIdle       = "idle"
	recStateReady      = "ready"
	recStateCountdown  = "countdown"
	recStateRecording  = "recording"
	recStatePaused     = "paused"
	recStateProcessing = "processing"
)

func normalizeRecordingDestination(dest string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(dest)) {
	case "new-ticket", "new_ticket", "newticket":
		return "new-ticket", nil
	case "comment":
		return "comment", nil
	case "chat":
		return "chat", nil
	default:
		return "", fmt.Errorf("destino de gravacao invalido: %q", dest)
	}
}

func clampRecordingMaxSeconds(sec int) int {
	if sec <= 0 {
		return 0 // 0 = sem limite de tempo
	}
	if sec < 5 {
		return 5
	}
	return sec
}

func listRecordingMonitors() []map[string]any {
	mons := screenshot.ListMonitors()
	out := make([]map[string]any, 0, len(mons))
	for i, m := range mons {
		label := fmt.Sprintf("Tela %d (%dx%d)", i+1, m.Width, m.Height)
		if m.Primary {
			label = fmt.Sprintf("Tela %d · Principal (%dx%d)", i+1, m.Width, m.Height)
		}
		out = append(out, map[string]any{
			"index":   i,
			"label":   label,
			"width":   m.Width,
			"height":  m.Height,
			"primary": m.Primary,
		})
	}
	return out
}

func (a *App) buildRecordingStateLocked(monitors []map[string]any) map[string]any {
	state := a.screenRecState
	if state == "" {
		if a.screenRecActive {
			state = recStateRecording
		} else {
			state = recStateIdle
		}
	}
	return map[string]any{
		"active":       a.screenRecActive,
		"state":        state,
		"destination":  a.screenRecDest,
		"elapsedSec":   a.screenRecElapsed,
		"maxSec":       a.screenRecMaxSec,
		"monitorIndex": a.screenRecMonitor,
		"monitors":     monitors,
		"sizeBytes":    a.screenRecBytes,
		"countdownSec": a.screenRecCountdown,
		"paused":       state == recStatePaused,
	}
}

func (a *App) emitScreenRecordingState() {
	if a == nil {
		return
	}
	monitors := listRecordingMonitors()
	a.screenRecMu.Lock()
	payload := a.buildRecordingStateLocked(monitors)
	a.screenRecMu.Unlock()
	a.EmitEvent("recording:state", payload)
}

func (a *App) resetRecordingStateLocked() {
	a.screenRecActive = false
	a.screenRecState = recStateIdle
	a.screenRecCancelled = false
	a.screenRecCancel = nil
	a.screenRecCountdown = 0
	a.screenRecElapsed = 0
	a.screenRecBytes = 0
	a.screenRecStartedAt = time.Time{}
}

// StartScreenRecording prepara a gravação de tela, oculta a janela principal e
// exibe o HUD flutuante no estado "ready" para o usuário escolher o monitor e
// clicar em Iniciar (contagem regressiva de 3s). maxSeconds <= 0 significa sem limite.
func (a *App) StartScreenRecording(destination string, maxSeconds int) error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	normDest, err := normalizeRecordingDestination(destination)
	if err != nil {
		return err
	}
	maxSec := clampRecordingMaxSeconds(maxSeconds)

	a.screenRecMu.Lock()
	if a.screenRecActive {
		a.screenRecMu.Unlock()
		return fmt.Errorf("ja existe uma gravacao de tela em andamento")
	}
	a.screenRecActive = true
	a.screenRecState = recStateReady
	a.screenRecCancelled = false
	a.screenRecCancel = nil
	a.screenRecDest = normDest
	a.screenRecMaxSec = maxSec
	a.screenRecMonitor = 0
	a.screenRecCountdown = 0
	a.screenRecElapsed = 0
	a.screenRecBytes = 0
	a.screenRecStartedAt = time.Time{}
	a.screenRecMu.Unlock()

	a.HideMainWindow()
	a.showRecordingHudWindow()
	a.emitScreenRecordingState()
	return nil
}

// SetScreenRecordingMonitor seleciona o monitor antes de iniciar a gravação.
func (a *App) SetScreenRecordingMonitor(index int) error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	mons := screenshot.ListMonitors()
	if index < 0 || index >= len(mons) {
		return fmt.Errorf("monitor invalido: %d", index)
	}
	a.screenRecMu.Lock()
	if !a.screenRecActive || a.screenRecState != recStateReady {
		a.screenRecMu.Unlock()
		return fmt.Errorf("so e possivel trocar o monitor antes de iniciar")
	}
	a.screenRecMonitor = index
	a.screenRecMu.Unlock()

	a.emitScreenRecordingState()
	return nil
}

// BeginScreenRecording inicia a contagem regressiva de 3s e, ao terminar,
// começa a captura da tela até o usuário parar, pausar ou atingir o teto de segurança.
func (a *App) BeginScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	if !a.screenRecActive || a.screenRecState != recStateReady {
		a.screenRecMu.Unlock()
		return fmt.Errorf("nenhuma gravacao aguardando inicio")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.screenRecCancel = cancel
	a.screenRecState = recStateCountdown
	a.screenRecCountdown = recordingCountdownSecs
	a.screenRecElapsed = 0
	a.screenRecBytes = 0
	dest := a.screenRecDest
	maxSec := a.screenRecMaxSec
	monitorIdx := a.screenRecMonitor
	a.screenRecMu.Unlock()

	a.emitScreenRecordingState()
	a.safeGo(func() {
		a.runScreenRecording(ctx, dest, maxSec, monitorIdx)
	})
	return nil
}

// PauseScreenRecording pausa temporariamente a captura mantendo o vídeo atual.
func (a *App) PauseScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	if !a.screenRecActive || a.screenRecState != recStateRecording {
		a.screenRecMu.Unlock()
		return fmt.Errorf("nenhuma gravacao ativa para pausar")
	}
	a.screenRecState = recStatePaused
	a.screenRecMu.Unlock()

	a.emitScreenRecordingState()
	return nil
}

// ResumeScreenRecording retoma uma gravação pausada.
func (a *App) ResumeScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	if !a.screenRecActive || a.screenRecState != recStatePaused {
		a.screenRecMu.Unlock()
		return fmt.Errorf("nenhuma gravacao pausada para retomar")
	}
	a.screenRecState = recStateRecording
	a.screenRecMu.Unlock()

	a.emitScreenRecordingState()
	return nil
}

// StopScreenRecording encerra a gravação atual finalizando o vídeo e anexando ao destino.
func (a *App) StopScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	active := a.screenRecActive
	state := a.screenRecState
	cancel := a.screenRecCancel
	if !active || (state != recStateRecording && state != recStatePaused) || cancel == nil {
		a.screenRecMu.Unlock()
		return fmt.Errorf("nenhuma gravacao em andamento")
	}
	a.screenRecState = recStateProcessing
	a.screenRecMu.Unlock()

	a.emitScreenRecordingState()
	cancel()
	return nil
}

// CancelScreenRecording descarta a gravação atual sem anexar nada.
func (a *App) CancelScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	if !a.screenRecActive {
		a.screenRecMu.Unlock()
		return fmt.Errorf("nenhuma gravacao em andamento")
	}
	state := a.screenRecState
	dest := a.screenRecDest
	cancel := a.screenRecCancel
	if state == recStateReady || cancel == nil {
		a.resetRecordingStateLocked()
		a.screenRecMu.Unlock()
		a.hideRecordingHudWindow()
		a.ShowMainWindow()
		a.emitScreenRecordingState()
		a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
		return nil
	}
	a.screenRecCancelled = true
	a.screenRecMu.Unlock()
	cancel()
	return nil
}

// GetScreenRecordingState permite que a barra HUD sincronize o estado atual ao abrir.
func (a *App) GetScreenRecordingState() map[string]any {
	if a == nil {
		return map[string]any{"active": false, "state": recStateIdle}
	}
	monitors := listRecordingMonitors()
	a.screenRecMu.Lock()
	defer a.screenRecMu.Unlock()
	return a.buildRecordingStateLocked(monitors)
}

func (a *App) storeRecordedFile(res *screenshot.RecordResult) string {
	if res == nil || res.FilePath == "" {
		return ""
	}
	id := uuid.NewString()
	a.screenRecMu.Lock()
	if a.screenRecFiles == nil {
		a.screenRecFiles = make(map[string]storedRecordingFile)
	}
	a.screenRecFiles[id] = storedRecordingFile{
		Path:      res.FilePath,
		FileName:  res.FileName,
		MimeType:  res.MimeType,
		SizeBytes: res.SizeBytes,
	}
	a.screenRecMu.Unlock()
	return id
}

func (a *App) popRecordedFile(recordingID string) (storedRecordingFile, bool) {
	a.screenRecMu.Lock()
	defer a.screenRecMu.Unlock()
	if a.screenRecFiles == nil {
		return storedRecordingFile{}, false
	}
	rec, ok := a.screenRecFiles[recordingID]
	if ok {
		delete(a.screenRecFiles, recordingID)
	}
	return rec, ok
}

func (a *App) peekRecordedFile(recordingID string) (storedRecordingFile, bool) {
	a.screenRecMu.Lock()
	defer a.screenRecMu.Unlock()
	if a.screenRecFiles == nil {
		return storedRecordingFile{}, false
	}
	rec, ok := a.screenRecFiles[recordingID]
	return rec, ok
}

// DiscardScreenRecordingFile remove o arquivo temporário de gravação descartado pelo usuário.
func (a *App) DiscardScreenRecordingFile(recordingID string) error {
	if a == nil || strings.TrimSpace(recordingID) == "" {
		return nil
	}
	if rec, ok := a.popRecordedFile(recordingID); ok && rec.Path != "" {
		_ = os.Remove(rec.Path)
	}
	return nil
}

// UploadTicketAttachmentFromRecording envia uma gravação salva em disco diretamente
// para um chamado recém-criado sem trafegar base64 pelo WebView2.
func (a *App) UploadTicketAttachmentFromRecording(ticketID, recordingID string) (string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return "", err
	}
	rec, ok := a.peekRecordedFile(recordingID)
	if !ok {
		return "", fmt.Errorf("gravacao nao encontrada ou ja expirada")
	}
	type result struct {
		AttachmentID string `json:"attachmentId"`
	}
	res, err := supportTransferOrLocal(a, "support:ticket_attachment_upload", map[string]any{
		"ticketId":    ticketID,
		"fileName":    rec.FileName,
		"contentType": rec.MimeType,
		"filePath":    rec.Path,
	}, func() (result, error) {
		data, readErr := os.ReadFile(rec.Path)
		if readErr != nil {
			return result{}, fmt.Errorf("ler arquivo de gravacao: %w", readErr)
		}
		attachmentID, uploadErr := a.SupportSvc.UploadTicketAttachment(ticketID, rec.FileName, rec.MimeType, data)
		if uploadErr != nil {
			return result{}, uploadErr
		}
		return result{AttachmentID: attachmentID}, nil
	})
	if err != nil {
		return "", err
	}
	_ = a.DiscardScreenRecordingFile(recordingID)
	return res.AttachmentID, nil
}

// UploadTicketCommentAttachmentFromRecording envia uma gravação salva em disco diretamente
// para um comentário de chamado sem trafegar base64 pelo WebView2.
func (a *App) UploadTicketCommentAttachmentFromRecording(ticketID, commentID, recordingID string) (string, error) {
	if err := a.requireSupportSvc(); err != nil {
		return "", err
	}
	rec, ok := a.peekRecordedFile(recordingID)
	if !ok {
		return "", fmt.Errorf("gravacao nao encontrada ou ja expirada")
	}
	type result struct {
		AttachmentID string `json:"attachmentId"`
	}
	res, err := supportTransferOrLocal(a, "support:comment_attachment_upload", map[string]any{
		"ticketId":    ticketID,
		"commentId":   commentID,
		"fileName":    rec.FileName,
		"contentType": rec.MimeType,
		"filePath":    rec.Path,
	}, func() (result, error) {
		data, readErr := os.ReadFile(rec.Path)
		if readErr != nil {
			return result{}, fmt.Errorf("ler arquivo de gravacao: %w", readErr)
		}
		attachmentID, uploadErr := a.SupportSvc.UploadTicketCommentAttachment(ticketID, commentID, rec.FileName, rec.MimeType, data)
		if uploadErr != nil {
			return result{}, uploadErr
		}
		return result{AttachmentID: attachmentID}, nil
	})
	if err != nil {
		return "", err
	}
	_ = a.DiscardScreenRecordingFile(recordingID)
	return res.AttachmentID, nil
}

func (a *App) runScreenRecording(ctx context.Context, dest string, maxSec, monitorIdx int) {
	defer func() {
		a.hideRecordingHudWindow()
		a.ShowMainWindow()
		a.screenRecMu.Lock()
		a.resetRecordingStateLocked()
		a.screenRecMu.Unlock()
		a.emitScreenRecordingState()
	}()

	// Fase de contagem regressiva (3, 2, 1) antes de iniciar a captura.
	for sec := recordingCountdownSecs; sec >= 1; sec-- {
		a.screenRecMu.Lock()
		cancelled := a.screenRecCancelled
		a.screenRecCountdown = sec
		a.screenRecMu.Unlock()
		if cancelled {
			a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
			return
		}
		a.emitScreenRecordingState()

		select {
		case <-ctx.Done():
			a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
			return
		case <-time.After(1 * time.Second):
		}
	}

	a.screenRecMu.Lock()
	cancelledEarly := a.screenRecCancelled
	if !cancelledEarly {
		a.screenRecState = recStateRecording
		a.screenRecCountdown = 0
		a.screenRecStartedAt = time.Now()
	}
	a.screenRecMu.Unlock()
	if cancelledEarly {
		a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
		return
	}

	a.emitScreenRecordingState()
	a.EmitEvent("recording:started", map[string]any{
		"destination": dest,
		"maxSec":      maxSec,
	})

	res, err := screenshot.RecordScreen(ctx, screenshot.RecordOptions{
		MonitorIndex:     monitorIdx,
		MaxDuration:      time.Duration(maxSec) * time.Second,
		FPS:              screenshot.DefaultRecordFPS,
		Bitrate:          screenshot.DefaultRecordBitrate,
		MaxWidth:         screenshot.DefaultRecordMaxWidth,
		MaxBytes:         screenshot.DefaultRecordMaxBytes,
		KeepFile:         true,
		ExtractKeyframes: dest == "chat",
		MaxKeyframes:     screenshot.DefaultMaxKeyframes,
		IsPaused: func() bool {
			a.screenRecMu.Lock()
			defer a.screenRecMu.Unlock()
			return a.screenRecState == recStatePaused
		},
		OnTick: func(elapsed, max time.Duration, frames int, estBytes int) {
			elSec := int(elapsed.Seconds())
			a.screenRecMu.Lock()
			a.screenRecElapsed = elSec
			a.screenRecBytes = int64(estBytes)
			st := a.screenRecState
			a.screenRecMu.Unlock()
			a.EmitEvent("recording:tick", map[string]any{
				"elapsedSec": elSec,
				"maxSec":     int(max.Seconds()),
				"frames":     frames,
				"estBytes":   estBytes,
				"sizeBytes":  estBytes,
				"state":      st,
			})
		},
	})

	a.screenRecMu.Lock()
	wasCancelled := a.screenRecCancelled
	a.screenRecMu.Unlock()

	if wasCancelled {
		if res != nil && res.FilePath != "" {
			_ = os.Remove(res.FilePath)
		}
		a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
		return
	}
	if err != nil {
		if res != nil && res.FilePath != "" {
			_ = os.Remove(res.FilePath)
		}
		a.Logs.Append("[recording] erro na gravacao de tela: " + err.Error())
		a.EmitEvent("recording:error", map[string]any{
			"destination": dest,
			"error":       err.Error(),
		})
		return
	}

	recordingID := a.storeRecordedFile(res)
	sizeBytes := res.SizeBytes
	var dataBase64 string
	if recordingID == "" {
		dataBytes := res.DataBytes
		if len(dataBytes) == 0 {
			dataBytes = res.GIFBytes
		}
		sizeBytes = int64(len(dataBytes))
		dataBase64 = base64.StdEncoding.EncodeToString(dataBytes)
	}

	a.EmitEvent("recording:completed", map[string]any{
		"destination":     dest,
		"recordingId":     recordingID,
		"fileName":        res.FileName,
		"mimeType":        res.MimeType,
		"sizeBytes":       sizeBytes,
		"thumbnailBase64": res.ThumbnailBase64,
		"width":           res.Width,
		"height":          res.Height,
		"durationMs":      res.DurationMs,
		"frameCount":      res.FrameCount,
		"stoppedByLimit":  res.StoppedByLimit,
		"limitReason":     res.LimitReason,
		"dataBase64":      dataBase64,
		"keyframes":       res.Keyframes,
	})
}

func (a *App) showRecordingHudWindow() {
	if a == nil || a.app == nil {
		return
	}
	a.screenRecMu.Lock()
	win := a.screenRecHudWin
	if win == nil {
		win = a.app.NewWebviewWindow(uiWebviewWindowOptions{
			Name:          recordingHudWindowName,
			Title:         "Gravação de Tela",
			Frameless:     true,
			DisableResize: true,
			Hidden:        true,
			AlwaysOnTop:   true,
			Width:         recordingHudWidth,
			Height:        recordingHudHeight,
			URL:           "/recording-hud.html",
		})
		a.screenRecHudWin = win
		win.RegisterHook(uiEventWindowClosing, func(uiWindowEvent) {
			_ = a.CancelScreenRecording()
			a.screenRecMu.Lock()
			if a.screenRecHudWin == win {
				a.screenRecHudWin = nil
			}
			a.screenRecMu.Unlock()
		})
	}
	a.screenRecMu.Unlock()

	win.Show()
	excludeWindowFromCapture(win)
	positionRecordingHudWindow(win, recordingHudWidth)
}

func (a *App) hideRecordingHudWindow() {
	if a == nil {
		return
	}
	a.screenRecMu.Lock()
	win := a.screenRecHudWin
	a.screenRecMu.Unlock()
	if win != nil {
		win.Hide()
	}
}
