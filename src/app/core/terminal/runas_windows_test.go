//go:build windows

package terminal

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestParseAndValidRunAs(t *testing.T) {
	cases := []struct {
		in      string
		valid   bool
		parsed  RunAs
		eff     string
	}{
		{"", true, RunAsInherit, "inherit"},
		{"inherit", true, RunAsInherit, "inherit"},
		{"user", true, RunAsUser, "user"},
		{"USER", true, RunAsUser, "user"},
		{"admin", true, RunAsAdmin, "admin"},
		{"Admin", true, RunAsAdmin, "admin"},
		{"system", true, RunAsSystem, "system"},
		{"custom", true, RunAsCustom, "custom"},
		{"root", false, RunAsInherit, "inherit"},
	}

	for _, tc := range cases {
		if got := ValidRunAs(tc.in); got != tc.valid {
			t.Errorf("ValidRunAs(%q) = %v, want %v", tc.in, got, tc.valid)
		}
		p := ParseRunAs(tc.in)
		if p != tc.parsed {
			t.Errorf("ParseRunAs(%q) = %q, want %q", tc.in, p, tc.parsed)
		}
		if eff := EffectiveRunAs(p); eff != tc.eff {
			t.Errorf("EffectiveRunAs(%q) = %q, want %q", p, eff, tc.eff)
		}
	}
}

func TestParseLogonCredentials(t *testing.T) {
	cases := []struct {
		username string
		domain   string
		wantUser string
		wantDom  string
		wantUPN  bool
	}{
		{"pedro", "", "pedro", ".", false},
		{`.\pedro`, "", "pedro", ".", false},
		{`CORP\pedro`, "", "pedro", "CORP", false},
		{"pedro@corp.local", "", "pedro@corp.local", "", true},
		{"pedro", "CORP", "pedro", "CORP", false},
	}

	for _, tc := range cases {
		u, d, upn := parseLogonCredentials(tc.username, tc.domain)
		if u != tc.wantUser || d != tc.wantDom || upn != tc.wantUPN {
			t.Errorf("parseLogonCredentials(%q, %q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.username, tc.domain, u, d, upn, tc.wantUser, tc.wantDom, tc.wantUPN)
		}
	}
}

func TestResolveCustomUserToken_RejectsIncompleteCreds(t *testing.T) {
	if _, err := resolveRunAsWithCreds(RunAsCustom, nil); err == nil {
		t.Fatal("expected error for nil credentials")
	}
	if _, err := resolveRunAsWithCreds(RunAsCustom, &RunAsCredentials{Username: "pedro", Password: ""}); err == nil {
		t.Fatal("expected error for empty password")
	}
	if _, err := resolveRunAsWithCreds(RunAsCustom, &RunAsCredentials{Username: "", Password: "secret"}); err == nil {
		t.Fatal("expected error for empty username")
	}
}

func TestUserAndAdminTokenCacheIsolated(t *testing.T) {
	resetUserTokenCache()
	defer resetUserTokenCache()

	origUser := resolveUserTokenFn
	origAdmin := resolveAdminTokenFn
	defer func() {
		resolveUserTokenFn = origUser
		resolveAdminTokenFn = origAdmin
	}()

	userCalls := 0
	adminCalls := 0

	resolveUserTokenFn = func() (windows.Token, uint32, string, error) {
		userCalls++
		return windows.Token(0x101), 1, `CORP\pedro`, nil
	}
	resolveAdminTokenFn = func() (*userTokenCacheEntry, error) {
		adminCalls++
		return &userTokenCacheEntry{
			tok:            windows.Token(0x202),
			session:        1,
			ident:          `CORP\pedro`,
			effectiveRunAs: "user",
			elevated:       false,
			warning:        "O usuário logado não possui privilégios de administrador.",
		}, nil
	}

	uEntry, err := cachedTokenEntry(RunAsUser)
	if err != nil {
		t.Fatalf("cachedTokenEntry(user) err: %v", err)
	}
	aEntry, err := cachedTokenEntry(RunAsAdmin)
	if err != nil {
		t.Fatalf("cachedTokenEntry(admin) err: %v", err)
	}

	if uEntry.tok == aEntry.tok {
		t.Fatalf("expected distinct cached tokens for user (%v) vs admin (%v)", uEntry.tok, aEntry.tok)
	}
	if userCalls != 1 || adminCalls != 1 {
		t.Fatalf("expected 1 call each, got user=%d admin=%d", userCalls, adminCalls)
	}
	if aEntry.effectiveRunAs != "user" || aEntry.warning == "" || aEntry.elevated {
		t.Fatalf("expected non-admin warning degradation, got %+v", aEntry)
	}

	// Zera tokens falsos antes do resetUserTokenCache() para não chamar CloseHandle em 0x101/0x202.
	userTokenMu.Lock()
	for _, e := range userTokenCache {
		if e != nil {
			e.tok = 0
		}
	}
	userTokenMu.Unlock()
}
