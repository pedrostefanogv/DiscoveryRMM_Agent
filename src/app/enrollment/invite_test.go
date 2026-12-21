package enrollment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseInviteCodeBasic(t *testing.T) {
	inv, err := ParseInviteCode("tok_abc-123@https://api.example.com")
	if err != nil {
		t.Fatalf("ParseInviteCode: %v", err)
	}
	if inv.Token != "tok_abc-123" || inv.ServerURL != "https://api.example.com" || inv.Host != "api.example.com" || inv.Scheme != "https" {
		t.Fatalf("invite inesperado: %+v", inv)
	}
	if inv.Code() != "tok_abc-123@api.example.com" {
		t.Fatalf("Code() = %q", inv.Code())
	}
}

func TestParseInviteCodeNormalizesServerOrigin(t *testing.T) {
	cases := map[string]string{
		"tok@https://api.example.com:8443/api/": "https://api.example.com:8443",
		"tok@HTTPS://API.EXAMPLE.COM/Api/":      "https://api.example.com",
		"tok@api.example.com":                   "https://api.example.com",
		"tok@http://10.0.0.5:8080/":             "http://10.0.0.5:8080",
		"tok@https://api.example.com/base/path": "https://api.example.com",
		"tok@https://api.example.com/p@th":      "https://api.example.com",
	}
	for raw, want := range cases {
		inv, err := ParseInviteCode(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if inv.ServerURL != want {
			t.Fatalf("%q: ServerURL = %q, want %q", raw, inv.ServerURL, want)
		}
	}
}

func TestParseInviteCodeSplitsAtFirstAt(t *testing.T) {
	inv, err := ParseInviteCode("token@https://api.example.com/a@b")
	if err != nil {
		t.Fatalf("ParseInviteCode: %v", err)
	}
	if inv.Token != "token" || inv.ServerURL != "https://api.example.com" {
		t.Fatalf("split incorreto: %+v", inv)
	}
}

func TestInviteCodeKeepsExplicitHttpScheme(t *testing.T) {
	inv, err := ParseInviteCode("tok@http://10.0.0.5:8080")
	if err != nil {
		t.Fatal(err)
	}
	if inv.Code() != "tok@http://10.0.0.5:8080" {
		t.Fatalf("Code() = %q", inv.Code())
	}
}

func TestParseInviteCodeRejectsInvalid(t *testing.T) {
	bad := []string{
		"",
		"semarroba",
		"@https://api.example.com",
		"tok@",
		"tok@ftp://api.example.com",
		"tok@https://",
		"tok@https://user@api.example.com",
		"tok@https://api.example.com/?x=1",
		"tok@https://api.example.com/#frag",
		"to k@https://api.example.com",
		"tok@javascript:alert(1)",
	}
	for _, raw := range bad {
		if _, err := ParseInviteCode(raw); err == nil {
			t.Fatalf("ParseInviteCode(%q) deveria falhar", raw)
		}
	}
}

func TestDeepLinkRoundTrip(t *testing.T) {
	inv := Invite{Token: "tok_abc-123", ServerURL: "https://api.example.com:8443", Scheme: "https", Host: "api.example.com:8443"}
	link := inv.DeepLink()
	wantPrefix := "discovery-agent://enroll?v=1&code="
	if !strings.HasPrefix(link, wantPrefix) {
		t.Fatalf("deep link = %q, want prefix %q", link, wantPrefix)
	}
	if strings.Contains(link, "https://") {
		t.Fatalf("code deveria estar url-encoded no deep link: %q", link)
	}
	got, err := ParseInviteURI(link)
	if err != nil {
		t.Fatalf("ParseInviteURI: %v", err)
	}
	if got != inv {
		t.Fatalf("roundtrip = %+v, want %+v", got, inv)
	}
}

func TestParseInviteURIAcceptsForms(t *testing.T) {
	// %40 no lugar de @ e parâmetros fora de ordem.
	inv, err := ParseInviteURI("discovery-agent://enroll?code=tok%4010.0.0.5%3A8080&v=1")
	if err != nil {
		t.Fatalf("ParseInviteURI: %v", err)
	}
	if inv.Token != "tok" || inv.ServerURL != "https://10.0.0.5:8080" {
		t.Fatalf("invite = %+v", inv)
	}
}

func TestParseInviteURIRejectsInvalid(t *testing.T) {
	bad := []string{
		"",
		"discovery-agent://other?v=1&code=tok%40https%3A%2F%2Fh",
		"discovery-agent://enroll?v=2&code=tok%40https%3A%2F%2Fh",
		"discovery-agent://enroll?code=tok%40https%3A%2F%2Fh",
		"discovery-agent://enroll?v=1",
		"discovery-agent://enroll?v=1&code=",
		"other://enroll?v=1&code=tok%40https%3A%2F%2Fh",
	}
	for _, raw := range bad {
		if _, err := ParseInviteURI(raw); err == nil {
			t.Fatalf("ParseInviteURI(%q) deveria falhar", raw)
		}
	}
}

func TestParseInviteSurfaceForms(t *testing.T) {
	want := "tok@api.example.com"
	forms := []string{
		"tok@https://api.example.com",
		" /ENROLL=tok@https://api.example.com ",
		"--enroll=tok@https://api.example.com",
		"-enroll=tok@https://api.example.com",
		"discovery-agent://enroll?v=1&code=tok%40https%3A%2F%2Fapi.example.com",
		"/ENROLL=" + want,
	}
	for _, raw := range forms {
		got, err := ParseInvite(raw)
		if err != nil {
			t.Fatalf("ParseInvite(%q): %v", raw, err)
		}
		if got.Code() != want {
			t.Fatalf("ParseInvite(%q) = %q, want %q", raw, got.Code(), want)
		}
	}
}

func TestParseInviteFileAllowsBOMAndNewline(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, InviteFileName)
	content := "\ufeff  tok@https://api.example.com/api/\r\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	inv, err := ParseInviteFile(p)
	if err != nil {
		t.Fatalf("ParseInviteFile: %v", err)
	}
	if inv.Code() != "tok@api.example.com" {
		t.Fatalf("code = %q", inv.Code())
	}
}

func TestParseInviteFileRejectsOversized(t *testing.T) {
	p := filepath.Join(t.TempDir(), InviteFileName)
	if err := os.WriteFile(p, []byte(strings.Repeat("a", MaxInviteFileSize+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseInviteFile(p); err == nil {
		t.Fatal("arquivo acima do limite deveria falhar")
	}
}

func TestParseCLIArgs(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, InviteFileName)
	if err := os.WriteFile(p, []byte("filetok@https://file.example.com"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		args       []string
		wantToken  string
		wantServer string
		wantSource string
		wantFile   string
	}{
		{name: "slash enroll", args: []string{"/ENROLL=clitok@https://cli.example.com"}, wantToken: "clitok", wantServer: "https://cli.example.com", wantSource: "code"},
		{name: "double dash", args: []string{"--startup-minimized", "--enroll=clitok@https://cli.example.com"}, wantToken: "clitok", wantServer: "https://cli.example.com", wantSource: "code"},
		{name: "enroll-file", args: []string{"--enroll-file=" + p}, wantToken: "filetok", wantServer: "https://file.example.com", wantSource: "file", wantFile: p},
		{name: "enroll-file spaced", args: []string{"--enroll-file", p}, wantToken: "filetok", wantServer: "https://file.example.com", wantSource: "file", wantFile: p},
		{name: "enroll-uri spaced", args: []string{"--enroll-uri", "discovery-agent://enroll?v=1&code=uritok%40https%3A%2F%2Furi.example.com"}, wantToken: "uritok", wantServer: "https://uri.example.com", wantSource: "uri"},
		{name: "positional dagent", args: []string{p}, wantToken: "filetok", wantServer: "https://file.example.com", wantSource: "file", wantFile: p},
		{name: "uri", args: []string{"discovery-agent://enroll?v=1&code=uritok%40https%3A%2F%2Furi.example.com"}, wantToken: "uritok", wantServer: "https://uri.example.com", wantSource: "uri"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found, err := ParseCLIArgs(tc.args)
			if err != nil {
				t.Fatalf("ParseCLIArgs: %v", err)
			}
			if !found {
				t.Fatal("found=false")
			}
			if got.Token != tc.wantToken || got.ServerURL != tc.wantServer || got.Source != tc.wantSource || got.SourceFile != tc.wantFile {
				t.Fatalf("parsed = %+v", got)
			}
		})
	}

	if _, found, err := ParseCLIArgs([]string{"--debug", "--startup-minimized"}); found || err != nil {
		t.Fatalf("sem convite: found=%v err=%v", found, err)
	}
	if _, found, err := ParseCLIArgs([]string{"/ENROLL="}); !found || err == nil {
		t.Fatalf("enroll vazio deveria falhar: found=%v err=%v", found, err)
	}
}
