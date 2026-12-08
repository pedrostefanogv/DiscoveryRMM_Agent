package agentconfig

import "testing"

func TestParseAgentConfiguration_ChallengerNotificationBrandingPreservedVsAutoPopulated(t *testing.T) {
	// Explicit non-empty notificationBranding must be preserved even when brandingSettings differs.
	explicitPayload := []byte(`{
		"brandingSettings": {
			"applicationName": "GlobalBrand",
			"companyName": "Global Corp",
			"logoUrl": "https://cdn.global.test/logo.png",
			"logoLightUrl": "https://cdn.global.test/light.png"
		},
		"notificationBranding": {
			"companyName": "Custom Notif Corp",
			"logoUrl": "https://cdn.notif.test/custom.png"
		}
	}`)
	cfg, err := ParseAgentConfiguration(explicitPayload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.NotificationBranding.CompanyName != "Custom Notif Corp" {
		t.Fatalf("NotificationBranding.CompanyName = %q, want Custom Notif Corp", cfg.NotificationBranding.CompanyName)
	}
	if cfg.NotificationBranding.LogoURL != "https://cdn.notif.test/custom.png" {
		t.Fatalf("NotificationBranding.LogoURL = %q, want https://cdn.notif.test/custom.png", cfg.NotificationBranding.LogoURL)
	}

	// Partial explicit notificationBranding: keep non-empty CompanyName, auto-populate empty LogoURL.
	partialPayload := []byte(`{
		"brandingSettings": {
			"applicationName": "GlobalBrand",
			"companyName": "Global Corp",
			"logoLightUrl": "/api/v1/public/branding/assets/logo-light?v=abc"
		},
		"notificationBranding": {
			"companyName": "Override Name",
			"logoUrl": "   "
		}
	}`)
	cfgPartial, err := ParseAgentConfiguration(partialPayload)
	if err != nil {
		t.Fatalf("unexpected error (partial): %v", err)
	}
	if cfgPartial.NotificationBranding.CompanyName != "Override Name" {
		t.Fatalf("NotificationBranding.CompanyName = %q, want Override Name", cfgPartial.NotificationBranding.CompanyName)
	}
	if cfgPartial.NotificationBranding.LogoURL != "/api/v1/public/branding/assets/logo-light?v=abc" {
		t.Fatalf("NotificationBranding.LogoURL = %q, want auto-populated logoLightUrl", cfgPartial.NotificationBranding.LogoURL)
	}

	// Empty notificationBranding: both fields auto-populated from BrandingSettings.
	emptyPayload := []byte(`{
		"brandingSettings": {
			"applicationName": "FallbackApp",
			"logoDarkUrl": "https://cdn.global.test/dark.png"
		},
		"notificationBranding": {
			"companyName": "",
			"logoUrl": ""
		}
	}`)
	cfgEmpty, err := ParseAgentConfiguration(emptyPayload)
	if err != nil {
		t.Fatalf("unexpected error (empty): %v", err)
	}
	if cfgEmpty.NotificationBranding.CompanyName != "FallbackApp" {
		t.Fatalf("NotificationBranding.CompanyName = %q, want FallbackApp", cfgEmpty.NotificationBranding.CompanyName)
	}
	if cfgEmpty.NotificationBranding.LogoURL != "https://cdn.global.test/dark.png" {
		t.Fatalf("NotificationBranding.LogoURL = %q, want https://cdn.global.test/dark.png", cfgEmpty.NotificationBranding.LogoURL)
	}
}

func TestParseAgentConfiguration_ChallengerHexNormalizationAndFeatureCardsToggle(t *testing.T) {
	// Flat payload: #RGB -> #rrggbb and showLoginFeatureCards omitted -> true.
	flatOmitted := []byte(`{
		"brandingSettings": {
			"primaryColor": "#F0a",
			"secondaryColor": "#12C",
			"sidebarColor": "#012",
			"headerColor": "#abc"
		}
	}`)
	cfgOmitted, err := ParseAgentConfiguration(flatOmitted)
	if err != nil {
		t.Fatalf("flat omitted error: %v", err)
	}
	b := cfgOmitted.BrandingSettings
	if b.PrimaryColor != "#ff00aa" || b.SecondaryColor != "#1122cc" || b.SidebarColor != "#001122" || b.HeaderColor != "#aabbcc" {
		t.Fatalf("unexpected hex normalization: %+v", b)
	}
	if !b.ShowLoginFeatureCards {
		t.Fatal("expected ShowLoginFeatureCards=true when omitted in flat payload")
	}

	// Flat payload with explicit false.
	flatFalse := []byte(`{
		"brandingSettings": {
			"primaryColor": "#369",
			"showLoginFeatureCards": false
		}
	}`)
	cfgFlatFalse, err := ParseAgentConfiguration(flatFalse)
	if err != nil {
		t.Fatalf("flat false error: %v", err)
	}
	if cfgFlatFalse.BrandingSettings.PrimaryColor != "#336699" {
		t.Fatalf("PrimaryColor = %q, want #336699", cfgFlatFalse.BrandingSettings.PrimaryColor)
	}
	if cfgFlatFalse.BrandingSettings.ShowLoginFeatureCards {
		t.Fatal("expected ShowLoginFeatureCards=false when explicitly false in flat payload")
	}

	// V1 payload: top-level brandingSettings with omitted vs explicit false + #RGB normalization.
	v1Omitted := []byte(`{
		"server": {"supportEnabled": true},
		"brandingSettings": {
			"primaryColor": "#0F8",
			"secondaryColor": "#A1B"
		}
	}`)
	cfgV1Omitted, err := ParseAgentConfiguration(v1Omitted)
	if err != nil {
		t.Fatalf("v1 omitted error: %v", err)
	}
	if cfgV1Omitted.BrandingSettings.PrimaryColor != "#00ff88" || cfgV1Omitted.BrandingSettings.SecondaryColor != "#aa11bb" {
		t.Fatalf("v1 hex normalization failed: %+v", cfgV1Omitted.BrandingSettings)
	}
	if !cfgV1Omitted.BrandingSettings.ShowLoginFeatureCards {
		t.Fatal("expected ShowLoginFeatureCards=true when omitted in v1 payload")
	}

	v1False := []byte(`{
		"server": {"supportEnabled": true},
		"brandingSettings": {
			"primaryColor": "#0f8",
			"showLoginFeatureCards": false
		}
	}`)
	cfgV1False, err := ParseAgentConfiguration(v1False)
	if err != nil {
		t.Fatalf("v1 false error: %v", err)
	}
	if cfgV1False.BrandingSettings.ShowLoginFeatureCards {
		t.Fatal("expected ShowLoginFeatureCards=false when explicitly false in v1 payload")
	}
}
