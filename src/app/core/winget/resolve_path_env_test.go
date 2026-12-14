package winget

import (
	"os"
	"strings"
	"testing"
)

func TestWithDirInPath_AppendsOnceAndPreservesExisting(t *testing.T) {
	dir := `C:\Program Files\WindowsApps\Microsoft.DesktopAppInstaller_1.6.10121.0_x64__8wekyb3d8bbwe`
	env := []string{
		"SYSTEMROOT=C:\\Windows",
		"Path=C:\\Windows\\System32",
	}

	got := WithDirInPath(env, dir)
	expected := "Path=C:\\Windows\\System32" + string(os.PathListSeparator) + dir
	if got[1] != expected {
		t.Fatalf("expected %q, got %q", expected, got[1])
	}

	// Idempotente se já existir (case-insensitive)
	got2 := WithDirInPath(got, strings.ToLower(dir))
	if got2[1] != expected {
		t.Fatalf("expected no duplicate, got %q", got2[1])
	}

	// Cria PATH se ausente
	got3 := WithDirInPath([]string{"FOO=bar"}, dir)
	if len(got3) != 2 || got3[1] != "PATH="+dir {
		t.Fatalf("expected PATH added, got %v", got3)
	}
}
