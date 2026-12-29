package native

import (
	"testing"

	"discovery/app/core/models"
)

func TestClassifyLinuxMachine(t *testing.T) {
	tests := []struct {
		name     string
		signals  LinuxMachineSignals
		wantType string
		wantSrv  bool
	}{
		{
			name: "Proxmox VE (PVE01 Debian 13)",
			signals: LinuxMachineSignals{
				OSRelease:          map[string]string{"ID": "debian", "PRETTY_NAME": "Debian GNU/Linux 13 (trixie)"},
				HasServerAppliance: true,
				DefaultTarget:      "multi-user.target",
			},
			wantType: models.MachineTypeServer,
			wantSrv:  true,
		},
		{
			name: "DMI chassis de rack server",
			signals: LinuxMachineSignals{
				OSRelease:   map[string]string{"ID": "debian"},
				ChassisType: "23",
			},
			wantType: models.MachineTypeServer,
			wantSrv:  true,
		},
		{
			name: "Ubuntu Server headless (multi-user.target sem GUI)",
			signals: LinuxMachineSignals{
				OSRelease:     map[string]string{"ID": "ubuntu", "PRETTY_NAME": "Ubuntu 24.04.1 LTS"},
				DefaultTarget: "multi-user.target",
			},
			wantType: models.MachineTypeServer,
			wantSrv:  true,
		},
		{
			name: "Ubuntu Desktop com display manager mesmo sem sessao ativa",
			signals: LinuxMachineSignals{
				OSRelease:         map[string]string{"ID": "ubuntu", "PRETTY_NAME": "Ubuntu 26.04 LTS"},
				HasDisplayManager: true,
				DefaultTarget:     "graphical.target",
			},
			wantType: models.MachineTypeDesktop,
			wantSrv:  false,
		},
		{
			name: "Zorin OS 18 sem sessao ativa",
			signals: LinuxMachineSignals{
				OSRelease: map[string]string{"ID": "zorin", "PRETTY_NAME": "Zorin OS 18"},
			},
			wantType: models.MachineTypeDesktop,
			wantSrv:  false,
		},
		{
			name: "Notebook Linux com bateria fisica",
			signals: LinuxMachineSignals{
				OSRelease:          map[string]string{"ID": "ubuntu", "PRETTY_NAME": "Ubuntu 24.04 LTS"},
				HasPhysicalBattery: true,
				HasDisplayManager:  true,
			},
			wantType: models.MachineTypeNotebook,
			wantSrv:  false,
		},
		{
			name: "Tablet Linux via DMI",
			signals: LinuxMachineSignals{
				OSRelease:   map[string]string{"ID": "ubuntu"},
				ChassisType: "30",
			},
			wantType: models.MachineTypeTablet,
			wantSrv:  false,
		},
		{
			name: "Sinais insuficientes assume desktop por padrao",
			signals: LinuxMachineSignals{
				OSRelease: map[string]string{"ID": "ubuntu"},
			},
			wantType: models.MachineTypeDesktop,
			wantSrv:  false,
		},
		{
			name: "Variant server mas com GUI instalada classifica como desktop",
			signals: LinuxMachineSignals{
				OSRelease:           map[string]string{"ID": "fedora", "VARIANT_ID": "server"},
				HasGraphicalSession: true,
			},
			wantType: models.MachineTypeDesktop,
			wantSrv:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLinuxMachine(tc.signals)
			if got.MachineType != tc.wantType || got.IsServer != tc.wantSrv {
				t.Fatalf("classifyLinuxMachine() = (%q, isServer=%v), want (%q, isServer=%v)",
					got.MachineType, got.IsServer, tc.wantType, tc.wantSrv)
			}
		})
	}
}
