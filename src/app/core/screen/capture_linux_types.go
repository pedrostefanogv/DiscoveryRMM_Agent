//go:build linux

package screen

import "errors"

// ErrNoNewFrame matches the Windows capturer contract when no updated frame is
// available during the current poll interval.
var ErrNoNewFrame = errors.New("timeout")

// LinuxScreenCapturer is the shared interface implemented by both X11 and
// Wayland screen capture backends on Linux while reusing the existing
// Capturer, Frame, Monitor, CursorInfo, and CursorImage types from screen_other.go.
type LinuxScreenCapturer interface {
	Capturer
	ListMonitors() ([]Monitor, error)
	CaptureFrame(monitorIndex int) (*Frame, error)
	CaptureCursor() (*CursorInfo, *CursorImage, error)
	DisplayServer() string // "x11" or "wayland"
}

// WaylandPortalInputInjector exposes the org.freedesktop.portal.RemoteDesktop
// input injection methods bound to an active Wayland capture session.
type WaylandPortalInputInjector interface {
	NotifyPointerMotionAbsolute(stream uint32, x, y float64) error
	NotifyPointerButton(button int32, state uint32) error
	NotifyPointerAxisDiscrete(axis uint32, steps int32) error
	NotifyKeyboardKeycode(keycode int32, state uint32) error
}
