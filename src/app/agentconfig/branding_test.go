package agentconfig

import "testing"

func TestParseAgentConfiguration_BrandingDefaultsWhenAbsent(t *testing.T) {
	cfg, err := ParseAgentConfiguration([]byte(`{"siteId":"s1"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	b := cfg.BrandingSettings
	if b.ApplicationName != "Discovery" {
		t.Fatalf("ApplicationName = %q, want Discovery", b.ApplicationName)
	}
	if b.PrimaryColor != "#6366f1" {
		t.Fatalf("PrimaryColor = %q, want #6366f1", b.PrimaryColor)
	}
	if b.SecondaryColor != "#ec4899" {
		t.Fatalf("SecondaryColor = %q, want #ec4899", b.SecondaryColor)
	}
	if !b.ShowLoginFeatureCards {
		t.Fatal("ShowLoginFeatureCards should default to true")
	}
	if cfg.NotificationBranding.CompanyName != "Discovery" {
		t.Fatalf("NotificationBranding.CompanyName fallback = %q, want Discovery", cfg.NotificationBranding.CompanyName)
	}
}

func TestParseAgentConfiguration_BrandingFlatPayload(t *testing.T) {
	payload := []byte(`{
		"siteId": "s1",
		"brandingSettings": {
			"applicationName": "  Acme RMM  ",
			"logoUrl": "https://cdn.acme.test/logo.png",
			"logoLightUrl": "/api/v1/public/branding/assets/logo-light?v=abc123",
			"logoDarkUrl": "/api/v1/public/branding/assets/logo-dark?v=def456",
			"faviconUrl": "/api/v1/public/branding/assets/favicon?v=111",
			"primaryColor": "#ABC",
			"secondaryColor": "#123456",
			"sidebarColor": "#0f172a",
			"headerColor": "#1E293B",
			"companyName": "Acme Corp",
			"companyWebsite": "https://acme.test",
			"supportEmail": "support@acme.test",
			"loginSubtitle": "Portal Corporativo",
			"loginFooterText": "Acme © 2026",
			"showLoginFeatureCards": false
		}
	}`)

	cfg, err := ParseAgentConfiguration(payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	b := cfg.BrandingSettings
	if b.ApplicationName != "Acme RMM" {
		t.Fatalf("ApplicationName = %q, want Acme RMM", b.ApplicationName)
	}
	if b.LogoLightURL != "/api/v1/public/branding/assets/logo-light?v=abc123" {
		t.Fatalf("LogoLightURL = %q", b.LogoLightURL)
	}
	if b.LogoDarkURL != "/api/v1/public/branding/assets/logo-dark?v=def456" {
		t.Fatalf("LogoDarkURL = %q", b.LogoDarkURL)
	}
	if b.PrimaryColor != "#aabbcc" {
		t.Fatalf("PrimaryColor = %q, want #aabbcc", b.PrimaryColor)
	}
	if b.SecondaryColor != "#123456" {
		t.Fatalf("SecondaryColor = %q, want #123456", b.SecondaryColor)
	}
	if b.SidebarColor != "#0f172a" || b.HeaderColor != "#1e293b" {
		t.Fatalf("SidebarColor/HeaderColor = %q / %q", b.SidebarColor, b.HeaderColor)
	}
	if b.CompanyName != "Acme Corp" || b.CompanyWebsite != "https://acme.test" || b.SupportEmail != "support@acme.test" {
		t.Fatalf("org fields unexpected: %+v", b)
	}
	if b.ShowLoginFeatureCards {
		t.Fatal("ShowLoginFeatureCards should be false")
	}
	if cfg.NotificationBranding.CompanyName != "Acme Corp" {
		t.Fatalf("NotificationBranding.CompanyName = %q, want Acme Corp", cfg.NotificationBranding.CompanyName)
	}
	if cfg.NotificationBranding.LogoURL != "https://cdn.acme.test/logo.png" {
		t.Fatalf("NotificationBranding.LogoURL = %q", cfg.NotificationBranding.LogoURL)
	}
}

func TestParseAgentConfiguration_BrandingV1ServerJsonAndTopLevel(t *testing.T) {
	v1ServerJSON := []byte(`{
		"server": {
			"brandingSettingsJson": "{\"applicationName\":\"BetaOps\",\"logoLightUrl\":\"/api/v1/public/branding/assets/logo-light?v=1\",\"primaryColor\":\"#112233\",\"companyName\":\"Beta Ltda\"}"
		},
		"client": {},
		"site": {}
	}`)
	cfg, err := ParseAgentConfiguration(v1ServerJSON)
	if err != nil {
		t.Fatalf("v1 server json error: %v", err)
	}
	if cfg.BrandingSettings.ApplicationName != "BetaOps" {
		t.Fatalf("ApplicationName = %q, want BetaOps", cfg.BrandingSettings.ApplicationName)
	}
	if cfg.BrandingSettings.PrimaryColor != "#112233" {
		t.Fatalf("PrimaryColor = %q, want #112233", cfg.BrandingSettings.PrimaryColor)
	}
	if !cfg.BrandingSettings.ShowLoginFeatureCards {
		t.Fatal("ShowLoginFeatureCards should default to true when omitted in server JSON")
	}
	if cfg.NotificationBranding.CompanyName != "Beta Ltda" {
		t.Fatalf("NotificationBranding.CompanyName = %q, want Beta Ltda", cfg.NotificationBranding.CompanyName)
	}
	if cfg.NotificationBranding.LogoURL != "/api/v1/public/branding/assets/logo-light?v=1" {
		t.Fatalf("NotificationBranding.LogoURL = %q", cfg.NotificationBranding.LogoURL)
	}

	v1TopLevel := []byte(`{
		"server": {"supportEnabled": true},
		"client": {},
		"site": {},
		"brandingSettings": {
			"applicationName": "TopBrand",
			"primaryColor": "#0f766e",
			"secondaryColor": "#f59e0b",
			"logoDarkUrl": "https://cdn.top.test/dark.webp"
		}
	}`)
	cfgTop, err := ParseAgentConfiguration(v1TopLevel)
	if err != nil {
		t.Fatalf("v1 top-level branding error: %v", err)
	}
	if cfgTop.BrandingSettings.ApplicationName != "TopBrand" {
		t.Fatalf("TopBrand ApplicationName = %q", cfgTop.BrandingSettings.ApplicationName)
	}
	if cfgTop.NotificationBranding.CompanyName != "TopBrand" {
		t.Fatalf("NotificationBranding.CompanyName = %q, want TopBrand", cfgTop.NotificationBranding.CompanyName)
	}
	if cfgTop.NotificationBranding.LogoURL != "https://cdn.top.test/dark.webp" {
		t.Fatalf("NotificationBranding.LogoURL = %q", cfgTop.NotificationBranding.LogoURL)
	}
}

func TestParseAgentConfiguration_BrandingSanitizesDangerousValues(t *testing.T) {
	payload := []byte(`{
		"brandingSettings": {
			"applicationName": "Evil\r\nApp",
			"logoUrl": "javascript:alert(1)",
			"logoLightUrl": "data:image/svg+xml,<svg></svg>",
			"companyWebsite": "ftp://evil.example",
			"primaryColor": "red;background:url(x)",
			"sidebarColor": "rgb(1,2,3)"
		}
	}`)
	cfg, err := ParseAgentConfiguration(payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := cfg.BrandingSettings
	if b.ApplicationName != "EvilApp" {
		t.Fatalf("ApplicationName control chars not stripped: %q", b.ApplicationName)
	}
	if b.LogoURL != "" || b.LogoLightURL != "" || b.CompanyWebsite != "" {
		t.Fatalf("dangerous URLs should be rejected: %+v", b)
	}
	if b.PrimaryColor != "#6366f1" {
		t.Fatalf("invalid primaryColor should fallback to default, got %q", b.PrimaryColor)
	}
	if b.SidebarColor != "" {
		t.Fatalf("invalid sidebarColor should normalize to empty, got %q", b.SidebarColor)
	}
}

func TestParseAgentConfiguration_BrandingRejectsPathTraversalAndArbitraryInternalPaths(t *testing.T) {
	payload := []byte(`{
		"brandingSettings": {
			"logoUrl": "/api/v1/public/branding/assets/../../etc",
			"logoLightUrl": "/api/v1/public/branding/assets/logo-light?v=ok_123",
			"logoDarkUrl": "/api/v1/public/branding/assets/org-1/arbitrary.png",
			"faviconUrl": "/api/v1/public/branding/assets/favicon?v=1&evil=2"
		}
	}`)
	cfg, err := ParseAgentConfiguration(payload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := cfg.BrandingSettings
	if b.LogoURL != "" {
		t.Fatalf("expected path traversal LogoURL to be rejected, got %q", b.LogoURL)
	}
	if b.LogoLightURL != "/api/v1/public/branding/assets/logo-light?v=ok_123" {
		t.Fatalf("expected valid internal asset path to be preserved, got %q", b.LogoLightURL)
	}
	if b.LogoDarkURL != "" {
		t.Fatalf("expected arbitrary subpath LogoDarkURL to be rejected, got %q", b.LogoDarkURL)
	}
	if b.FaviconURL != "" {
		t.Fatalf("expected extra query param FaviconURL to be rejected, got %q", b.FaviconURL)
	}
}
