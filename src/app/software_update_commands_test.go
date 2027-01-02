package app

import (
	"testing"

	"discovery/app/core/winget"
)

func TestIsSoftwareUpdateCommandType(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"softwareupdate", true},
		{"SoftwareUpdate", true},
		{"software-update", true},
		{"software_update", true},
		{" powershell ", false},
		{"systeminfo", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsSoftwareUpdateCommandType(tc.in); got != tc.want {
			t.Fatalf("IsSoftwareUpdateCommandType(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestEvaluateSoftwareUpdateHardening(t *testing.T) {
	// Rejects --ignore-security-hash
	res, _, err := evaluateSoftwareUpdateHardening(softwareUpdatePayload{
		PackageID:        "Google.Chrome",
		InstallationType: "winget",
		ExtraArgs:        []string{"--ignore-security-hash"},
	}, nil)
	if err == nil || res == nil || res.Status != winget.StatusSecurityBlocked {
		t.Fatalf("expected security_blocked, got res=%+v err=%v", res, err)
	}

	// Rejects untrusted source
	res, _, err = evaluateSoftwareUpdateHardening(softwareUpdatePayload{
		PackageID:        "Google.Chrome",
		InstallationType: "winget",
		Source:           "rogue-repo",
	}, nil)
	if err == nil || res == nil || res.Status != winget.StatusSecurityBlocked {
		t.Fatalf("expected security_blocked for rogue source, got res=%+v err=%v", res, err)
	}

	// Auto-patch skips user-scoped app detected via installPath
	res, _, err = evaluateSoftwareUpdateHardening(softwareUpdatePayload{
		PackageID:        "Brave.Brave",
		InstallationType: "winget",
		AutoPatch:        true,
		InstallPath:      `C:\Users\bob\AppData\Local\BraveSoftware\Brave-Browser\Application\brave.exe`,
		VersionFrom:      "1.0",
		VersionTo:        "1.1",
	}, func() ([]string, error) { return nil, nil })
	if err != nil || res == nil || res.Status != winget.StatusUserScopeSkipped {
		t.Fatalf("expected user_scope_skipped, got res=%+v err=%v", res, err)
	}

	// Defers when app is open and policy forbids closing
	res, _, err = evaluateSoftwareUpdateHardening(softwareUpdatePayload{
		PackageID:            "Microsoft.Teams",
		InstallationType:     "winget",
		AutoPatch:            true,
		InstalledScope:       "machine",
		AllowCloseRunningApp: false,
	}, func() ([]string, error) { return []string{"ms-teams.exe"}, nil })
	if err != nil || res == nil || res.Status != winget.StatusDeferredAppInUse {
		t.Fatalf("expected deferred_app_in_use, got res=%+v err=%v", res, err)
	}

	// Allows configured private source when app is not running
	res, src, err := evaluateSoftwareUpdateHardening(softwareUpdatePayload{
		PackageID:            "Corp.App",
		InstallationType:     "winget",
		Source:               "msp-private",
		PrivateSource:        "msp-private",
		InstalledScope:       "machine",
		AllowCloseRunningApp: false,
	}, func() ([]string, error) { return nil, nil })
	if err != nil || res != nil || src != "msp-private" {
		t.Fatalf("expected allowed msp-private source, got res=%+v src=%q err=%v", res, src, err)
	}
}
