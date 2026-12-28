package selfupdate

import (
	"fmt"
	"runtime"
	"testing"
)

func TestPlatformQueryUsesRuntimeGOOSAndGOARCH(t *testing.T) {
	u := &Updater{}
	got := u.platformQuery()
	want := fmt.Sprintf("?platform=%s&architecture=%s", runtime.GOOS, runtime.GOARCH)
	if got != want {
		t.Fatalf("platformQuery() = %q, want %q", got, want)
	}
}
