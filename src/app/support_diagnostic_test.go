package app

import (
	"strings"
	"testing"

	"discovery/app/core/models"
)

func TestBuildMachineDiagnosticMarkdown_StatusOnly(t *testing.T) {
	status := StatusOverview{
		Hostname:       "DESKTOP-01",
		OSName:         "Windows",
		OSEdition:      "11 Pro",
		AppVersion:     "2.4.0",
		Connected:      true,
		ConnectionType: "NATS",
	}

	md := buildMachineDiagnosticMarkdown(status, nil)
	for _, want := range []string{
		"Diagnóstico Automático da Máquina",
		"**Host:** DESKTOP-01",
		"**SO:** Windows 11 Pro",
		"**Agente:** 2.4.0",
		"**Conexão:** Online (NATS)",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected %q in diagnostic markdown, got:\n%s", want, md)
		}
	}
}

func TestBuildMachineDiagnosticMarkdown_WithInventory(t *testing.T) {
	status := StatusOverview{
		Hostname:   "SRV-APP-02",
		OSName:     "Windows Server 2022",
		AppVersion: "2.4.0",
		Connected:  false,
	}
	inv := &models.InventoryReport{
		Hardware: models.HardwareInfo{
			CPU:          "Intel Xeon E-2388G",
			LogicalCores: 16,
			MemoryGB:     64.0,
		},
		Volumes: []models.DiskInfo{
			{Device: "C:", SizeGB: 500, FreeGB: 120.5, FreeKnown: true},
		},
		Networks: []models.NetworkInfo{
			{FriendlyName: "Loopback", IPv4: "127.0.0.1", Enabled: true, ConnectionStatus: "Up"},
			{FriendlyName: "Ethernet0", IPv4: "10.0.0.12", Enabled: true, ConnectionStatus: "Connected"},
		},
	}

	md := buildMachineDiagnosticMarkdown(status, inv)
	for _, want := range []string{
		"**CPU:** Intel Xeon E-2388G (16 núcleos lógicos)",
		"**RAM:** 64.0 GB",
		"C:: 120.5 GB livres de 500.0 GB",
		"**Rede:** Ethernet0 (Connected)",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected %q in diagnostic markdown, got:\n%s", want, md)
		}
	}
	if strings.Contains(md, "Loopback") {
		t.Fatalf("expected loopback adapter to be omitted, got:\n%s", md)
	}
}

func TestExtractTicketIDFromMetadata(t *testing.T) {
	top := map[string]any{"ticketId": "abc-123"}
	if got := extractTicketIDFromMetadata(top); got != "abc-123" {
		t.Fatalf("expected top-level ticketId abc-123, got %q", got)
	}

	nested := map[string]any{
		"topic": "tickets",
		"payload": map[string]any{
			"ticketId": "def-456",
		},
	}
	if got := extractTicketIDFromMetadata(nested); got != "def-456" {
		t.Fatalf("expected nested payload ticketId def-456, got %q", got)
	}

	if got := extractTicketIDFromMetadata(nil); got != "" {
		t.Fatalf("expected empty string for nil metadata, got %q", got)
	}
}
