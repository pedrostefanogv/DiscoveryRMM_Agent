//go:build linux

package inventory

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseLoginctlSessions(t *testing.T) {
	raw := `
  2 1000 pedro seat0 tty2
  c1 120 gdm seat0 tty1
  5 0 root pts/0
`
	got := parseLoginctlSessions(raw)
	want := []string{"2", "c1", "5"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("index %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseLoginctlShowAndBuildWayland(t *testing.T) {
	raw := `Type=wayland
State=active
Class=user
Active=yes
User=1000
Name=pedro
Display=
Remote=no
`
	props := parseLoginctlShow(raw)
	info, isGraphical, isActive := buildGraphicalSessionInfo("2", props)
	if !isGraphical || !isActive {
		t.Fatalf("expected graphical active session, got graphical=%v active=%v", isGraphical, isActive)
	}
	if info.DisplayServer != "wayland" {
		t.Fatalf("DisplayServer=%q, want wayland", info.DisplayServer)
	}
	if info.UID != 1000 || info.Username != "pedro" {
		t.Fatalf("unexpected user info: %+v", info)
	}
	if info.XdgRuntimeDir != "/run/user/1000" {
		t.Fatalf("XdgRuntimeDir=%q, want /run/user/1000", info.XdgRuntimeDir)
	}
	if info.DBusAddress != "unix:path=/run/user/1000/bus" {
		t.Fatalf("DBusAddress=%q", info.DBusAddress)
	}
}

func TestBuildGraphicalSessionInfoSkipsGreeterAndTTYAndRemote(t *testing.T) {
	cases := []struct {
		name  string
		props map[string]string
	}{
		{"tty", map[string]string{"Type": "tty", "Class": "user", "State": "active", "Active": "yes", "Remote": "no"}},
		{"greeter", map[string]string{"Type": "wayland", "Class": "greeter", "State": "active", "Active": "yes", "Remote": "no"}},
		{"remote", map[string]string{"Type": "x11", "Class": "user", "State": "active", "Active": "yes", "Remote": "yes"}},
		{"closing", map[string]string{"Type": "x11", "Class": "user", "State": "closing", "Active": "no", "Remote": "no"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, isGraphical, _ := buildGraphicalSessionInfo("x", tc.props)
			if isGraphical {
				t.Fatalf("expected %s to be skipped as non-graphical", tc.name)
			}
		})
	}
}

func TestParseSystemdSessionFile(t *testing.T) {
	raw := `# systemd session file
UID=1001
USER=alice
ACTIVE=1
STATE=active
TYPE=x11
CLASS=user
DISPLAY=:1
REMOTE=0
`
	props := parseSystemdSessionFile(raw)
	info, isGraphical, isActive := buildGraphicalSessionInfo("7", props)
	if !isGraphical || !isActive {
		t.Fatalf("expected graphical active session, got graphical=%v active=%v", isGraphical, isActive)
	}
	if info.DisplayServer != "x11" || info.Display != ":1" || info.UID != 1001 || info.Username != "alice" {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestDetectViaSystemdSessionFiles(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "1"), []byte("TYPE=tty\nCLASS=user\nSTATE=active\nUID=0\nUSER=root\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "c1"), []byte("TYPE=wayland\nCLASS=greeter\nSTATE=active\nUID=120\nUSER=gdm\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "4"), []byte("TYPE=x11\nCLASS=user\nSTATE=active\nACTIVE=1\nUID=1000\nUSER=pedro\nDISPLAY=:0\n"), 0o600)

	info, ok := detectViaSystemdSessionFiles(dir)
	if !ok {
		t.Fatal("expected active graphical session from systemd session files")
	}
	if info.SessionID != "4" || info.DisplayServer != "x11" || info.Display != ":0" || info.UID != 1000 {
		t.Fatalf("unexpected session info: %+v", info)
	}
}

func TestFindXAuthorityInDirs(t *testing.T) {
	xdgDir := t.TempDir()
	tmpDir := t.TempDir()

	// 1. SDDM/LightDM in /tmp/xauth_*
	tmpXauth := filepath.Join(tmpDir, "xauth_abc123")
	if err := os.WriteFile(tmpXauth, []byte("cookie"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := findXAuthorityInDirs(xdgDir, tmpDir, 0); got != tmpXauth {
		t.Fatalf("got %q, want %q", got, tmpXauth)
	}

	// 2. XDG_RUNTIME_DIR/xauth_* takes precedence over /tmp/xauth_*
	xdgXauth := filepath.Join(xdgDir, "xauth_kde456")
	if err := os.WriteFile(xdgXauth, []byte("cookie"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := findXAuthorityInDirs(xdgDir, tmpDir, 0); got != xdgXauth {
		t.Fatalf("got %q, want %q", got, xdgXauth)
	}
}
