//go:build windows

package platform

import "testing"

func TestClassifyJoinState(t *testing.T) {
	cases := []struct {
		aad, domain bool
		want        string
	}{
		{true, true, JoinStateHybridJoined},
		{true, false, JoinStateAzureADJoined},
		{false, true, JoinStateDomainJoined},
		{false, false, JoinStateWorkgroup},
	}
	for _, tc := range cases {
		if got := classifyJoinState(tc.aad, tc.domain); got != tc.want {
			t.Fatalf("classifyJoinState(%v, %v) = %q, want %q", tc.aad, tc.domain, got, tc.want)
		}
	}
}

func TestIsWellKnownOrSystemSID(t *testing.T) {
	rejected := []string{
		"", "   ",
		"S-1-5-18", "S-1-5-19", "S-1-5-20",
		"S-1-5-32", "S-1-5-32-544", "S-1-1-0", "S-1-2-0", "S-1-0-0", "S-1-3-0",
	}
	for _, sid := range rejected {
		if !IsWellKnownOrSystemSID(sid) {
			t.Fatalf("expected IsWellKnownOrSystemSID(%q) == true", sid)
		}
	}
	allowed := []string{
		"S-1-5-21-1004336348-1177238915-682003330-1001",
		"S-1-12-1-123456789-987654321-111111111-222222222",
	}
	for _, sid := range allowed {
		if IsWellKnownOrSystemSID(sid) {
			t.Fatalf("expected IsWellKnownOrSystemSID(%q) == false", sid)
		}
	}
}

func TestIsLocalOrWorkgroupDomain(t *testing.T) {
	if !isLocalOrWorkgroupDomain("", "PC01") {
		t.Fatal("empty domain should be local")
	}
	if !isLocalOrWorkgroupDomain("WORKGROUP", "PC01") {
		t.Fatal("WORKGROUP should be local")
	}
	if !isLocalOrWorkgroupDomain("pc01", "PC01") {
		t.Fatal("matching computer NetBIOS name should be local")
	}
	if !isLocalOrWorkgroupDomain("NT AUTHORITY", "PC01") {
		t.Fatal("NT AUTHORITY should be local")
	}
	if isLocalOrWorkgroupDomain("CORP", "PC01") {
		t.Fatal("AD domain CORP should not be classified as local")
	}
}

func TestGetDeviceJoinInfoAndCurrentUserIdentity(t *testing.T) {
	info := GetDeviceJoinInfo()
	switch info.JoinState {
	case JoinStateAzureADJoined, JoinStateHybridJoined, JoinStateDomainJoined, JoinStateWorkgroup:
	default:
		t.Fatalf("unexpected JoinState: %q", info.JoinState)
	}

	id, err := GetCurrentUserIdentity()
	if err != nil {
		t.Fatalf("GetCurrentUserIdentity: %v", err)
	}
	if id.SID == "" || id.SamAccount == "" {
		t.Fatalf("expected non-empty SID and SamAccount, got %+v", id)
	}
}

func TestResolveSessionUserIdentity_RejectsInvalidSessions(t *testing.T) {
	if _, err := ResolveSessionUserIdentity(0); err == nil {
		t.Fatal("expected error for session 0")
	}
	if _, err := ResolveSessionUserIdentity(0xFFFFFFFF); err == nil {
		t.Fatal("expected error for invalid session 0xFFFFFFFF")
	}
}
