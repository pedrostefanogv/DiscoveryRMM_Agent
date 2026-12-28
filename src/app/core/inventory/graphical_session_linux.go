//go:build linux

package inventory

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// GraphicalSessionInfo describes the active local graphical desktop session
// (X11 or Wayland) discovered via systemd-logind.
type GraphicalSessionInfo struct {
	Active         bool   `json:"active"`
	DisplayServer  string `json:"displayServer"` // "x11", "wayland", or ""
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

// DetectGraphicalSession inspects /run/systemd/sessions/* first (zero
// fork/exec overhead on periodic heartbeats) and falls back to loginctl to
// find an active local graphical user session. Safe to call when running as
// root under systemd.
func DetectGraphicalSession(ctx context.Context) GraphicalSessionInfo {
	if ctx == nil {
		ctx = context.Background()
	}

	if info, ok := detectViaSystemdSessionFiles("/run/systemd/sessions"); ok {
		return info
	}
	if info, ok := detectViaLoginctl(ctx); ok {
		return info
	}
	return GraphicalSessionInfo{}
}

func detectViaLoginctl(ctx context.Context) (GraphicalSessionInfo, bool) {
	listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	out, err := exec.CommandContext(listCtx, "loginctl", "list-sessions", "--no-legend").Output()
	if err != nil {
		return GraphicalSessionInfo{}, false
	}

	sessionIDs := parseLoginctlSessions(string(out))
	var fallback *GraphicalSessionInfo

	for _, sid := range sessionIDs {
		showCtx, showCancel := context.WithTimeout(ctx, 2*time.Second)
		showOut, showErr := exec.CommandContext(
			showCtx,
			"loginctl",
			"show-session",
			sid,
			"-p", "Type",
			"-p", "State",
			"-p", "Class",
			"-p", "Active",
			"-p", "User",
			"-p", "Name",
			"-p", "Display",
			"-p", "Remote",
		).Output()
		showCancel()
		if showErr != nil {
			continue
		}

		props := parseLoginctlShow(string(showOut))
		info, isGraphical, isActive := buildGraphicalSessionInfo(sid, props)
		if !isGraphical {
			continue
		}
		if isActive {
			enrichGraphicalSessionEnv(&info)
			return info, true
		}
		if fallback == nil {
			cp := info
			fallback = &cp
		}
	}

	if fallback != nil {
		enrichGraphicalSessionEnv(fallback)
		return *fallback, true
	}
	return GraphicalSessionInfo{}, false
}

func detectViaSystemdSessionFiles(dir string) (GraphicalSessionInfo, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return GraphicalSessionInfo{}, false
	}

	var fallback *GraphicalSessionInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		sid := entry.Name()
		if sid == "" || strings.HasPrefix(sid, ".") || strings.HasSuffix(sid, ".ref") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, sid))
		if err != nil {
			continue
		}
		props := parseSystemdSessionFile(string(raw))
		info, isGraphical, isActive := buildGraphicalSessionInfo(sid, props)
		if !isGraphical {
			continue
		}
		if isActive {
			enrichGraphicalSessionEnv(&info)
			return info, true
		}
		if fallback == nil {
			cp := info
			fallback = &cp
		}
	}

	if fallback != nil {
		enrichGraphicalSessionEnv(fallback)
		return *fallback, true
	}
	return GraphicalSessionInfo{}, false
}

// parseLoginctlSessions extracts session IDs from `loginctl list-sessions --no-legend`.
func parseLoginctlSessions(output string) []string {
	var ids []string
	sc := bufio.NewScanner(bytes.NewReader([]byte(output)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		ids = append(ids, fields[0])
	}
	return ids
}

// parseLoginctlShow parses KEY=VALUE output from `loginctl show-session`.
func parseLoginctlShow(output string) map[string]string {
	props := make(map[string]string)
	sc := bufio.NewScanner(bytes.NewReader([]byte(output)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		props[k] = v
	}
	return props
}

// parseSystemdSessionFile normalizes keys from /run/systemd/sessions/<id>
// into the same PascalCase keys produced by `loginctl show-session`.
func parseSystemdSessionFile(output string) map[string]string {
	raw := parseLoginctlShow(output)
	props := make(map[string]string, len(raw))
	for k, v := range raw {
		switch strings.ToUpper(k) {
		case "TYPE":
			props["Type"] = v
		case "STATE":
			props["State"] = v
		case "CLASS":
			props["Class"] = v
		case "ACTIVE":
			props["Active"] = v
		case "UID":
			props["User"] = v
		case "USER":
			props["Name"] = v
		case "DISPLAY":
			props["Display"] = v
		case "REMOTE":
			props["Remote"] = v
		default:
			props[k] = v
		}
	}
	return props
}

func buildGraphicalSessionInfo(sessionID string, props map[string]string) (info GraphicalSessionInfo, isGraphical bool, isActive bool) {
	sessType := strings.ToLower(strings.TrimSpace(props["Type"]))
	if sessType != "x11" && sessType != "wayland" {
		return GraphicalSessionInfo{}, false, false
	}

	sessClass := strings.ToLower(strings.TrimSpace(props["Class"]))
	if sessClass != "" && sessClass != "user" {
		return GraphicalSessionInfo{}, false, false
	}

	remote := strings.ToLower(strings.TrimSpace(props["Remote"]))
	if remote == "yes" || remote == "true" || remote == "1" {
		return GraphicalSessionInfo{}, false, false
	}

	state := strings.ToLower(strings.TrimSpace(props["State"]))
	activeProp := strings.ToLower(strings.TrimSpace(props["Active"]))
	isActive = state == "active" || activeProp == "yes" || activeProp == "true" || activeProp == "1"
	if state == "closing" {
		return GraphicalSessionInfo{}, false, false
	}

	info = GraphicalSessionInfo{
		Active:        isActive,
		DisplayServer: sessType,
		SessionID:     sessionID,
		Username:      strings.TrimSpace(props["Name"]),
		Display:       strings.TrimSpace(props["Display"]),
	}

	if uidStr := strings.TrimSpace(props["User"]); uidStr != "" {
		if uid, err := strconv.ParseUint(uidStr, 10, 32); err == nil {
			info.UID = uint32(uid)
		}
	}

	if info.UID > 0 {
		info.XdgRuntimeDir = "/run/user/" + strconv.FormatUint(uint64(info.UID), 10)
		info.DBusAddress = "unix:path=" + filepath.Join(info.XdgRuntimeDir, "bus")
	}

	if info.DisplayServer == "x11" && info.Display == "" {
		info.Display = ":0"
	}

	return info, true, isActive
}

func enrichGraphicalSessionEnv(info *GraphicalSessionInfo) {
	if info == nil {
		return
	}

	if info.UID > 0 {
		if u, err := user.LookupId(strconv.FormatUint(uint64(info.UID), 10)); err == nil && u != nil {
			if info.Username == "" {
				info.Username = u.Username
			}
			if gid, err := strconv.ParseUint(u.Gid, 10, 32); err == nil {
				info.GID = uint32(gid)
			}
			if info.XAuthority == "" && u.HomeDir != "" {
				xauth := filepath.Join(u.HomeDir, ".Xauthority")
				if _, err := os.Stat(xauth); err == nil {
					info.XAuthority = xauth
				}
			}
		}
	} else if info.Username != "" {
		if u, err := user.Lookup(info.Username); err == nil && u != nil {
			if uid, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
				info.UID = uint32(uid)
			}
			if gid, err := strconv.ParseUint(u.Gid, 10, 32); err == nil {
				info.GID = uint32(gid)
			}
			if info.XdgRuntimeDir == "" && info.UID > 0 {
				info.XdgRuntimeDir = "/run/user/" + strconv.FormatUint(uint64(info.UID), 10)
				info.DBusAddress = "unix:path=" + filepath.Join(info.XdgRuntimeDir, "bus")
			}
			if info.XAuthority == "" && u.HomeDir != "" {
				xauth := filepath.Join(u.HomeDir, ".Xauthority")
				if _, err := os.Stat(xauth); err == nil {
					info.XAuthority = xauth
				}
			}
		}
	}

	if info.XdgRuntimeDir != "" {
		if info.DisplayServer == "wayland" && info.WaylandDisplay == "" {
			if matches, err := filepath.Glob(filepath.Join(info.XdgRuntimeDir, "wayland-*")); err == nil {
				for _, m := range matches {
					if strings.HasSuffix(m, ".lock") {
						continue
					}
					info.WaylandDisplay = filepath.Base(m)
					break
				}
			}
			if info.WaylandDisplay == "" {
				info.WaylandDisplay = "wayland-0"
			}
		}
		if info.DisplayServer == "x11" && info.XAuthority == "" {
			info.XAuthority = findXAuthorityInDirs(info.XdgRuntimeDir, "/tmp", info.UID)
		}
		if info.DBusAddress == "" {
			busPath := filepath.Join(info.XdgRuntimeDir, "bus")
			if _, err := os.Stat(busPath); err == nil {
				info.DBusAddress = "unix:path=" + busPath
			}
		}
	} else if info.DisplayServer == "x11" && info.XAuthority == "" {
		info.XAuthority = findXAuthorityInDirs("", "/tmp", info.UID)
	}
}

func findXAuthorityInDirs(xdgRuntimeDir, tmpDir string, uid uint32) string {
	var patterns []string
	if xdgRuntimeDir != "" {
		patterns = append(patterns,
			filepath.Join(xdgRuntimeDir, "gdm", "Xauthority"),
			filepath.Join(xdgRuntimeDir, ".mutter-Xwaylandauth.*"),
			filepath.Join(xdgRuntimeDir, "xauth_*"),
		)
	}
	if tmpDir != "" {
		patterns = append(patterns, filepath.Join(tmpDir, "xauth_*"))
	}

	var fallback string
	for _, pat := range patterns {
		matches, err := filepath.Glob(pat)
		if err != nil || len(matches) == 0 {
			continue
		}
		for _, m := range matches {
			fi, err := os.Stat(m)
			if err != nil || fi.IsDir() {
				continue
			}
			if uid > 0 {
				if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid == uid {
					return m
				}
			}
			if fallback == "" {
				fallback = m
			}
		}
		if uid == 0 && fallback != "" {
			return fallback
		}
	}
	return fallback
}
