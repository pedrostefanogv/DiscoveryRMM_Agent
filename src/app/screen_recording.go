package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"discovery/app/core/screenshot"
)

const (
	recordingHudWindowName = "screen-recording-hud"
	recordingHudWidth      = 288
	recordingHudHeight     = 48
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
		return int(screenshot.DefaultRecordMaxDuration.Seconds())
	}
	if sec < 5 {
		return 5
	}
	maxSec := int(screenshot.DefaultRecordMaxDuration.Seconds())
	if sec > maxSec {
		return maxSec
	}
	return sec
}

// StartScreenRecording inicia uma gravação curta de tela (até 2 min / 120s),
// oculta a janela principal, exibe a barra HUD flutuante arrastável e emite
// recording:completed ou recording:cancelled ao concluir.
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
	ctx, cancel := context.WithCancel(context.Background())
	a.screenRecActive = true
	a.screenRecCancelled = false
	a.screenRecCancel = cancel
	a.screenRecDest = normDest
	a.screenRecMaxSec = maxSec
	a.screenRecStartedAt = time.Now()
	a.screenRecMu.Unlock()

	a.HideMainWindow()
	a.showRecordingHudWindow()
	a.EmitEvent("recording:started", map[string]any{
		"destination": normDest,
		"maxSec":      maxSec,
	})

	a.safeGo(func() {
		a.runScreenRecording(ctx, normDest, maxSec)
	})
	return nil
}

// StopScreenRecording encerra a gravação atual gerando o GIF e anexando ao destino.
func (a *App) StopScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	active := a.screenRecActive
	cancel := a.screenRecCancel
	a.screenRecMu.Unlock()
	if !active || cancel == nil {
		return fmt.Errorf("nenhuma gravacao em andamento")
	}
	cancel()
	return nil
}

// CancelScreenRecording descarta a gravação atual sem anexar nada.
func (a *App) CancelScreenRecording() error {
	if a == nil {
		return fmt.Errorf("app indisponivel")
	}
	a.screenRecMu.Lock()
	active := a.screenRecActive
	a.screenRecCancelled = true
	cancel := a.screenRecCancel
	a.screenRecMu.Unlock()
	if !active || cancel == nil {
		return fmt.Errorf("nenhuma gravacao em andamento")
	}
	cancel()
	return nil
}

// GetScreenRecordingState permite que a barra HUD sincronize o contador ao abrir.
func (a *App) GetScreenRecordingState() map[string]any {
	if a == nil {
		return map[string]any{"active": false}
	}
	a.screenRecMu.Lock()
	defer a.screenRecMu.Unlock()
	elapsed := 0
	if a.screenRecActive && !a.screenRecStartedAt.IsZero() {
		elapsed = int(time.Since(a.screenRecStartedAt).Seconds())
	}
	return map[string]any{
		"active":      a.screenRecActive,
		"destination": a.screenRecDest,
		"elapsedSec":  elapsed,
		"maxSec":      a.screenRecMaxSec,
	}
}

func (a *App) runScreenRecording(ctx context.Context, dest string, maxSec int) {
	defer func() {
		a.hideRecordingHudWindow()
		a.ShowMainWindow()
		a.screenRecMu.Lock()
		a.screenRecActive = false
		a.screenRecCancel = nil
		a.screenRecMu.Unlock()
	}()

	// Pequena pausa para a janela principal ocultar completamente antes do 1º frame
	select {
	case <-ctx.Done():
	case <-time.After(220 * time.Millisecond):
	}

	a.screenRecMu.Lock()
	cancelledEarly := a.screenRecCancelled
	a.screenRecMu.Unlock()
	if cancelledEarly {
		a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
		return
	}

	res, err := screenshot.RecordScreen(ctx, screenshot.RecordOptions{
		MonitorIndex:     0,
		MaxDuration:      time.Duration(maxSec) * time.Second,
		FPS:              screenshot.DefaultRecordFPS,
		MaxWidth:         screenshot.DefaultRecordMaxWidth,
		MaxBytes:         screenshot.DefaultRecordMaxBytes,
		ExtractKeyframes: dest == "chat",
		MaxKeyframes:     screenshot.DefaultMaxKeyframes,
		OnTick: func(elapsed, max time.Duration, frames int, estBytes int) {
			a.EmitEvent("recording:tick", map[string]any{
				"elapsedSec": int(elapsed.Seconds()),
				"maxSec":     int(max.Seconds()),
				"frames":     frames,
				"estBytes":   estBytes,
			})
		},
	})

	a.screenRecMu.Lock()
	wasCancelled := a.screenRecCancelled
	a.screenRecMu.Unlock()

	if wasCancelled {
		a.EmitEvent("recording:cancelled", map[string]any{"destination": dest})
		return
	}
	if err != nil {
		a.Logs.Append("[recording] erro na gravacao de tela: " + err.Error())
		a.EmitEvent("recording:error", map[string]any{
			"destination": dest,
			"error":       err.Error(),
		})
		return
	}

	a.EmitEvent("recording:completed", map[string]any{
		"destination":    dest,
		"fileName":       res.FileName,
		"mimeType":       res.MimeType,
		"sizeBytes":      len(res.GIFBytes),
		"width":          res.Width,
		"height":         res.Height,
		"durationMs":     res.DurationMs,
		"frameCount":     res.FrameCount,
		"stoppedByLimit": res.StoppedByLimit,
		"limitReason":    res.LimitReason,
		"dataBase64":     base64.StdEncoding.EncodeToString(res.GIFBytes),
		"keyframes":      res.Keyframes,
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
			Name:        recordingHudWindowName,
			Title:       "Gravação de Tela",
			Frameless:   true,
			Hidden:      true,
			AlwaysOnTop: true,
			Width:       recordingHudWidth,
			Height:      recordingHudHeight,
			URL:         "/recording-hud.html",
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
