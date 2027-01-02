package winget

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRejectUnsafeArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"safe args", []string{"upgrade", "--id", "Google.Chrome", "--silent"}, false},
		{"direct flag", []string{"upgrade", "--ignore-security-hash"}, true},
		{"uppercase flag", []string{"--IGNORE-SECURITY-HASH"}, true},
		{"embedded flag", []string{"--custom", "/S --ignore-security-hash"}, true},
		{"flag with equals", []string{"--ignore-security-hash=true"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := RejectUnsafeArgs(tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("RejectUnsafeArgs(%v) err=%v, wantErr=%v", tc.args, err, tc.wantErr)
			}
		})
	}
}

func TestValidateAllowedSource(t *testing.T) {
	cases := []struct {
		name          string
		source        string
		allowed       []string
		privateSource string
		want          string
		wantErr       bool
	}{
		{"empty defaults to winget", "", nil, "", "winget", false},
		{"winget allowed", "winget", nil, "", "winget", false},
		{"msstore allowed", "MSStore", nil, "", "msstore", false},
		{"unlisted source blocked", "evil-repo", nil, "", "", true},
		{"configured private source allowed", "corp-repo", nil, "corp-repo", "corp-repo", false},
		{"wrong private source blocked", "other-repo", nil, "corp-repo", "", true},
		{"explicit allowlist respected", "custom", []string{"custom"}, "", "custom", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateAllowedSource(tc.source, tc.allowed, tc.privateSource)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateAllowedSource(%q) err=%v, wantErr=%v", tc.source, err, tc.wantErr)
			}
			if !tc.wantErr && got != tc.want {
				t.Fatalf("ValidateAllowedSource(%q) = %q, want %q", tc.source, got, tc.want)
			}
		})
	}
}

func TestBuildHardenedUpgradeArgs(t *testing.T) {
	args, src, err := BuildHardenedUpgradeArgs("Google.Chrome", "", "", UpgradePolicy{
		Source:              "winget",
		EnforceMachineScope: true,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if src != "winget" {
		t.Fatalf("source = %q, want winget", src)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--source winget", "--scope machine", "--accept-source-agreements", "--disable-interactivity"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}

	// Rejects --ignore-security-hash in extra args
	if _, _, err := BuildHardenedUpgradeArgs("Google.Chrome", "", "", UpgradePolicy{
		ExtraArgs: []string{"--ignore-security-hash"},
	}); err == nil {
		t.Fatal("expected error when --ignore-security-hash is passed in ExtraArgs")
	}

	// Rejects untrusted source
	if _, _, err := BuildHardenedUpgradeArgs("Google.Chrome", "", "", UpgradePolicy{
		Source: "untrusted-feed",
	}); err == nil {
		t.Fatal("expected error for untrusted source")
	}
}

func TestCheckRunningApps(t *testing.T) {
	fakeProcs := func() ([]string, error) {
		return []string{"explorer.exe", "CHROME.EXE", "svchost.exe"}, nil
	}
	found, err := CheckRunningApps("Google.Chrome", nil, fakeProcs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(found) != 1 || found[0] != "chrome.exe" {
		t.Fatalf("found = %v, want [chrome.exe]", found)
	}

	// Custom process list override
	found, err = CheckRunningApps("Vendor.CustomApp", []string{"MyApp.exe"}, func() ([]string, error) {
		return []string{"myapp"}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(found) != 1 || found[0] != "myapp.exe" {
		t.Fatalf("found = %v, want [myapp.exe]", found)
	}

	// App not running
	found, err = CheckRunningApps("Zoom.Zoom", nil, fakeProcs)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(found) != 0 {
		t.Fatalf("expected no running apps, got %v", found)
	}
}

func TestUpgradeWithPolicy_UserScopeAndAppInUseAndSecurity(t *testing.T) {
	c := NewClient(5 * time.Second)
	ctx := context.Background()

	// 1) Auto-patch skips user-scoped packages
	res := c.UpgradeWithPolicy(ctx, "Brave.Brave", "", "", UpgradePolicy{
		EnforceMachineScope: true,
		InstalledScope:      "user",
		VersionFrom:         "1.70.0",
		VersionTo:           "1.71.0",
	}, func() ([]string, error) { return nil, nil })
	if res.Status != StatusUserScopeSkipped || res.FailureClass != StatusUserScopeSkipped {
		t.Fatalf("expected user_scope_skipped, got %+v", res)
	}

	// 2) Running app defers upgrade when closing is not allowed
	res = c.UpgradeWithPolicy(ctx, "Google.Chrome", "", "", UpgradePolicy{
		EnforceMachineScope:  true,
		InstalledScope:       "machine",
		AllowCloseRunningApp: false,
		VersionFrom:          "130.0",
		VersionTo:            "131.0",
	}, func() ([]string, error) { return []string{"chrome.exe"}, nil })
	if res.Status != StatusDeferredAppInUse || len(res.RunningApps) != 1 {
		t.Fatalf("expected deferred_app_in_use with chrome.exe, got %+v", res)
	}

	// 3) --ignore-security-hash blocked
	res = c.UpgradeWithPolicy(ctx, "Google.Chrome", "", "", UpgradePolicy{
		ExtraArgs:            []string{"--ignore-security-hash"},
		AllowCloseRunningApp: true,
	}, func() ([]string, error) { return nil, nil })
	if res.Status != StatusSecurityBlocked || res.ExitCode != 2 {
		t.Fatalf("expected security_blocked exit=2, got %+v", res)
	}

	// 4) Run itself rejects --ignore-security-hash
	if _, err := c.run(ctx, "upgrade", "--id", "Google.Chrome", "--ignore-security-hash"); err == nil {
		t.Fatal("Client.run must reject --ignore-security-hash")
	}
}

func TestIsUserScopedPath(t *testing.T) {
	if !IsUserScopedPath(`C:\Users\alice\AppData\Local\Programs\App\app.exe`) {
		t.Fatal("expected user-scoped path to be detected")
	}
	if IsUserScopedPath(`C:\Program Files\App\app.exe`) {
		t.Fatal("expected Program Files path not to be user-scoped")
	}
}
