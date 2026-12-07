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
	recordingHudWidth      = 380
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

func (a *App) buildRecordingStateLocked() map[string]any {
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
		"countdownSec": a.screenRecCountdown,
		"paused":       state == recStatePaused,
	}
}

func (a *App) emitScreenRecordingState() {
	if a == nil {
		return
	}
	a.screenRecMu.Lock()
	payload := a.buildRecordingStateLocked()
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
	a.screenRecStartedAt = time.Time{}
}

// StartScreenRecording prepara a gravação curta de tela (até 2 min / 120s),
// oculta a janela principal e exibe o HUD flutuante no estado "ready" para o
// usuário clicar em Iniciar (que dispara contagem regressiva de 3s).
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
	a.screenRecCountdown = 0
	a.screenRecElapsed = 0
	a.screenRecStartedAt = time.Time{}
	a.screenRecMu.Unlock()

	a.HideMainWindow()
	a.showRecordingHudWindow()
	a.emitScreenRecordingState()
	return nil
}

// BeginScreenRecording inicia a contagem regressiva de 3s e, ao terminar,
// começa a captura da tela até o usuário parar, pausar ou atingir o limite.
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
	dest := a.screenRecDest
	maxSec := a.screenRecMaxSec
	a.screenRecMu.Unlock()

	a.emitScreenRecordingState()
	a.safeGo(func() {
		a.runScreenRecording(ctx, dest, maxSec)
	})
	return nil
}

// PauseScreenRecording pausa temporariamente a captura mantendo o GIF atual.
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

// StopScreenRecording encerra a gravação atual gerando o GIF e anexando ao destino.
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
	a.screenRecMu.Lock()
	defer a.screenRecMu.Unlock()
	return a.buildRecordingStateLocked()
}

func (a *App) runScreenRecording(ctx context.Context, dest string, maxSec int) {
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
		MonitorIndex:     0,
		MaxDuration:      time.Duration(maxSec) * time.Second,
		FPS:              screenshot.DefaultRecordFPS,
		MaxWidth:         screenshot.DefaultRecordMaxWidth,
		MaxBytes:         screenshot.DefaultRecordMaxBytes,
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
			st := a.screenRecState
			a.screenRecMu.Unlock()
			a.EmitEvent("recording:tick", map[string]any{
				"elapsedSec": elSec,
				"maxSec":     int(max.Seconds()),
				"frames":     frames,
				"estBytes":   estBytes,
				"state":      st,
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
