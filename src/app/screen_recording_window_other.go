//go:build !windows

package app

func excludeWindowFromCapture(_ uiWindow) {}

func positionRecordingHudWindow(_ uiWindow, _ int) {}
