//go:build windows

package native

import (
	"encoding/binary"
	"testing"
)

func TestBuildNvmeHealthLogQueryLayout(t *testing.T) {
	buf := buildNvmeHealthLogQuery()
	if len(buf) != 560 {
		t.Fatalf("tamanho da consulta = %d, want 560", len(buf))
	}
	checks := []struct {
		name string
		off  int
		want uint32
	}{
		{"property", 0, nvmeStorageDeviceProtocolSpecificProperty},
		{"queryType", 4, nvmePropertyStandardQuery},
		{"protocolType", 8, nvmeProtocolTypeNvme},
		{"dataType", 12, nvmeDataTypeLogPage},
		{"logPage", 16, nvmeLogPageHealthInfo},
		{"subValue", 20, 0},
		{"protocolDataOffset", 24, nvmeProtocolDataOffset},
		{"protocolDataLength", 28, nvmeHealthInfoLogLength},
	}
	for _, check := range checks {
		if got := binary.LittleEndian.Uint32(buf[check.off : check.off+4]); got != check.want {
			t.Errorf("%s = %d, want %d", check.name, got, check.want)
		}
	}
}

func TestParseNvmePowerOnHours128BitLittleEndian(t *testing.T) {
	log := make([]byte, nvmeHealthInfoLogLength)
	binary.LittleEndian.PutUint64(log[nvmePowerOnHoursOffset:nvmePowerOnHoursOffset+8], 19746)

	got, ok := parseNvmePowerOnHours(log)
	if !ok || got != 19746 {
		t.Fatalf("parseNvmePowerOnHours = (%d,%v), want (19746,true)", got, ok)
	}

	log[nvmePowerOnHoursOffset+8] = 1 // parte alta da 128-bit diferente de zero
	if _, ok := parseNvmePowerOnHours(log); ok {
		t.Fatal("valor de 128 bits que não cabe em int deve ser rejeitado, não truncado")
	}

	if _, ok := parseNvmePowerOnHours(make([]byte, nvmePowerOnHoursOffset+15)); ok {
		t.Fatal("log curto deve ser rejeitado")
	}
}

func TestNvmePowerOnHoursFromQueryResponse(t *testing.T) {
	buf := buildNvmeHealthLogQuery()
	payload := buf[nvmeHealthPayloadOffset:]
	binary.LittleEndian.PutUint64(payload[nvmePowerOnHoursOffset:nvmePowerOnHoursOffset+8], 4321)

	got, ok := nvmePowerOnHoursFromQueryResponse(buf)
	if !ok || got != 4321 {
		t.Fatalf("response = (%d,%v), want (4321,true)", got, ok)
	}

	// Alguns drivers não preenchem offset/length na resposta (ficam zero): usar
	// o layout fixo logo após os headers continua funcionando.
	binary.LittleEndian.PutUint32(buf[24:28], 0)
	binary.LittleEndian.PutUint32(buf[28:32], 0)
	if got, ok := nvmePowerOnHoursFromQueryResponse(buf); !ok || got != 4321 {
		t.Fatalf("response com header zerado = (%d,%v), want (4321,true)", got, ok)
	}
}

func TestReadDiskPowerOnHoursFallbackChain(t *testing.T) {
	cases := []struct {
		name     string
		ataHours int
		nvmeH    int
		nvmeOK   bool
		want     int
		wantOK   bool
	}{
		{name: "ATA vence NVMe quando positivo", ataHours: 100, nvmeH: 200, nvmeOK: true, want: 100, wantOK: true},
		{name: "NVMe cobre ATA ausente", ataHours: 0, nvmeH: 200, nvmeOK: true, want: 200, wantOK: true},
		{name: "sem leitura", ataHours: 0, nvmeH: 0, nvmeOK: false, want: 0, wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nvmeCalls := 0
			got, ok := readDiskPowerOnHoursWith(2, func(int) int { return tc.ataHours }, func(int) (int, bool) {
				nvmeCalls++
				return tc.nvmeH, tc.nvmeOK
			})
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("readDiskPowerOnHoursWith = (%d,%v), want (%d,%v)", got, ok, tc.want, tc.wantOK)
			}
			if tc.ataHours > 0 && nvmeCalls != 0 {
				t.Fatalf("NVMe foi consultado depois de um ATA positivo (%d chamadas)", nvmeCalls)
			}
		})
	}
}

func TestFillMissingSmartPowerOnHoursOnlyFillsEmptyEntries(t *testing.T) {
	result := map[string]SmartHealth{
		"C:": {HealthStatus: "Healthy", PowerOnHours: 0},
		"E:": {PowerOnHours: 100},
		"Z:": {PowerOnHours: 0},
	}
	letters := map[string]string{"C:": "2", "E:": "0", "Z:": "invalido"}
	var calls []int
	fillMissingSmartPowerOnHours(result, letters, func(idx int) (int, bool) {
		calls = append(calls, idx)
		if idx == 2 {
			return 19746, true
		}
		return 999, true
	})

	if result["C:"].PowerOnHours != 19746 {
		t.Fatalf("C: = %d, want 19746", result["C:"].PowerOnHours)
	}
	if result["E:"].PowerOnHours != 100 {
		t.Fatalf("E: deveria manter as horas do WMI: %d", result["E:"].PowerOnHours)
	}
	if result["Z:"].PowerOnHours != 0 {
		t.Fatalf("Z: sem índice válido não deveria ser preenchido: %d", result["Z:"].PowerOnHours)
	}
	if len(calls) != 1 || calls[0] != 2 {
		t.Fatalf("reader chamado para %v, want apenas índice 2", calls)
	}
}
