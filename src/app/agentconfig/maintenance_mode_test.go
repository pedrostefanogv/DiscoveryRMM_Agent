package agentconfig

import (
	"testing"
	"time"
)

func TestMaintenanceMode_FlatAndHierarchicalParsing(t *testing.T) {
	until := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	raw := []byte(`{
		"maintenanceEnabled": true,
		"maintenanceReason": "Troca de disco",
		"maintenanceUntilUtc": "` + until.Format(time.RFC3339) + `",
		"maintenanceBannerEnabled": false,
		"maintenanceBannerMessage": "Manutenção em andamento"
	}`)

	cfg, err := ParseAgentConfiguration(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.MaintenanceEnabled {
		t.Fatal("expected MaintenanceEnabled=true")
	}
	if cfg.MaintenanceReason != "Troca de disco" {
		t.Fatalf("unexpected reason: %q", cfg.MaintenanceReason)
	}
	if cfg.MaintenanceUntilUtc == nil || !cfg.MaintenanceUntilUtc.Equal(until) {
		t.Fatalf("unexpected until: %v", cfg.MaintenanceUntilUtc)
	}
	if cfg.MaintenanceBannerEnabled == nil || *cfg.MaintenanceBannerEnabled {
		t.Fatal("expected MaintenanceBannerEnabled=false")
	}
	if cfg.MaintenanceBannerMessage != "Manutenção em andamento" {
		t.Fatalf("unexpected banner message: %q", cfg.MaintenanceBannerMessage)
	}
}

func TestMaintenanceBanner_DefaultsAndHierarchy(t *testing.T) {
	// Ausente = default true e mensagem padrão
	cfgDefault, err := ParseAgentConfiguration([]byte(`{"server":{}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfgDefault.MaintenanceBannerEnabled == nil || !*cfgDefault.MaintenanceBannerEnabled {
		t.Fatal("expected default MaintenanceBannerEnabled=true")
	}
	if cfgDefault.MaintenanceBannerMessage == "" {
		t.Fatal("expected default MaintenanceBannerMessage")
	}

	// Cliente sobrescreve servidor; site vazio herda cliente
	cfgHier, err := ParseAgentConfiguration([]byte(`{
		"server": {"maintenanceBannerEnabled": true, "maintenanceBannerMessage": "Global"},
		"client": {"maintenanceBannerEnabled": true, "maintenanceBannerMessage": "Cliente Acme"},
		"site": {"maintenanceBannerEnabled": false}
	}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfgHier.MaintenanceBannerEnabled == nil || *cfgHier.MaintenanceBannerEnabled {
		t.Fatal("expected site override MaintenanceBannerEnabled=false")
	}
	if cfgHier.MaintenanceBannerMessage != "Cliente Acme" {
		t.Fatalf("expected inherited client message, got %q", cfgHier.MaintenanceBannerMessage)
	}
}
