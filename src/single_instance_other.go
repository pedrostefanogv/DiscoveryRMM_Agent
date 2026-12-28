//go:build !linux || !wailsui

package main

func trySignalExistingDesktopInstance(bool) bool { return false }

func startDesktopSingleInstanceListener(func()) func() { return func() {} }
