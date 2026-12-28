//go:build !linux

package inventory

import "context"

// GraphicalSessionInfo describes the active local graphical desktop session.
// On non-Linux platforms DetectGraphicalSession returns a zero-value struct.
type GraphicalSessionInfo struct {
	Active         bool   `json:"active"`
	DisplayServer  string `json:"displayServer"`
	SessionID      string `json:"sessionId,omitempty"`
	Username       string `json:"username,omitempty"`
	UID            uint32 `json:"uid,omitempty"`
	GID            uint32 `json:"gid,omitempty"`
	Display        string `json:"display,omitempty"`
	WaylandDisplay string `json:"waylandDisplay,omitempty"`
	XdgRuntimeDir  string `json:"xdgRuntimeDir,omitempty"`
	XAuthority     string `json:"xAuthority,omitempty"`
	DBusAddress    string `json:"dbusAddress,omitempty"`
}

// DetectGraphicalSession is a no-op on non-Linux platforms.
func DetectGraphicalSession(ctx context.Context) GraphicalSessionInfo {
	return GraphicalSessionInfo{}
}
