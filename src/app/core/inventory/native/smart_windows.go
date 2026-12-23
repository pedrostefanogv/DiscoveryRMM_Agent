//go:build windows

package native

import (
	"context"
	"encoding/json"
	"log"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"discovery/app/core/processutil"
)

// collectSmartHealth queries disk health/SMART data via PowerShell
// (Get-PhysicalDisk + Get-StorageReliabilityCounter) and returns a map keyed
// by drive letter (e.g. "C:") so it can be merged into logical volumes,
// mirroring the media-type mapping pattern. Returns nil on any failure (the
// caller degrades gracefully).
func collectSmartHealth() map[string]SmartHealth {
	if runtime.GOOS != "windows" {
		return nil
	}

	script := `$ErrorActionPreference = 'SilentlyContinue'
$result = @(Get-PhysicalDisk | ForEach-Object {
    $disk = $_
    $rel = $disk | Get-StorageReliabilityCounter
    Get-Disk -Number $disk.DeviceId | Get-Partition |
        Where-Object { $_.DriveLetter } |
        ForEach-Object {
            [PSCustomObject]@{
                DriveLetter      = $_.DriveLetter + ':'
                HealthStatus     = $disk.HealthStatus
                TemperatureC     = if ($rel) { $rel.Temperature } else { $null }
                PowerOnHours     = if ($rel) { $rel.PowerOnHours } else { $null }
                Wear             = if ($rel) { $rel.Wear } else { $null }
                ReadErrorsTotal  = if ($rel) { $rel.ReadErrorsTotal } else { $null }
                WriteErrorsTotal = if ($rel) { $rel.WriteErrorsTotal } else { $null }
            }
        }
})
if ($result.Count -eq 0) { '[]' } else { $result | ConvertTo-Json -Depth 2 -Compress }`

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell",
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-Command", script)
	processutil.HideWindow(cmd)

	output, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("[inventory] falha ao consultar saude SMART dos discos: %v", err)
		return nil
	}

	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil
	}

	type rawDisk struct {
		DriveLetter      any `json:"DriveLetter"`
		HealthStatus     any `json:"HealthStatus"`
		TemperatureC     any `json:"TemperatureC"`
		PowerOnHours     any `json:"PowerOnHours"`
		Wear             any `json:"Wear"`
		ReadErrorsTotal  any `json:"ReadErrorsTotal"`
		WriteErrorsTotal any `json:"WriteErrorsTotal"`
	}

	// C5: o coletor pode retornar um objeto único (ex.: um disco só) ou um array.
	// Aceitar ambos — antes só array era aceito e objeto único quebrava o parse.
	var raw []rawDisk
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		var single rawDisk
		if err2 := json.Unmarshal([]byte(trimmed), &single); err2 != nil {
			log.Printf("[inventory] falha ao parsear saida SMART: %v", err)
			return nil
		}
		raw = []rawDisk{single}
	}

	result := make(map[string]SmartHealth, len(raw))
	for _, r := range raw {
		letter := strings.ToUpper(strings.TrimSpace(wmiString(map[string]any{"v": r.DriveLetter}, "v")))
		letter = strings.TrimRight(letter, `\`)
		if len(letter) >= 2 && letter[1] == ':' {
			letter = letter[:2]
		}
		if letter == "" {
			continue
		}
		result[letter] = SmartHealth{
			HealthStatus:     wmiString(map[string]any{"v": r.HealthStatus}, "v"),
			TemperatureC:     wmiInt(map[string]any{"v": r.TemperatureC}, "v"),
			PowerOnHours:     wmiInt(map[string]any{"v": r.PowerOnHours}, "v"),
			Wear:             wmiInt(map[string]any{"v": r.Wear}, "v"),
			ReadErrorsTotal:  wmiInt(map[string]any{"v": r.ReadErrorsTotal}, "v"),
			WriteErrorsTotal: wmiInt(map[string]any{"v": r.WriteErrorsTotal}, "v"),
		}
	}

	// Fallback: Get-StorageReliabilityCounter pode vir vazio/zero para NVMe
	// (ex.: Samsung 980) ou falhar silenciosamente sem privilégios. Nesse caso,
	// ler ATA SMART 9 (SATA) ou o SMART/Health log do NVMe via DeviceIoControl
	// em \\.\PhysicalDriveN.
	needIoctlFallback := false
	for _, sh := range result {
		if sh.PowerOnHours <= 0 {
			needIoctlFallback = true
			break
		}
	}
	if needIoctlFallback {
		letterToIndex := driveLetterToDiskIndexWMI()
		fillMissingSmartPowerOnHours(result, letterToIndex, ReadDiskPowerOnHours)
	}

	return result
}

// fillMissingSmartPowerOnHours completa só as letras sem horas com o fallback
// (ATA/NVMe). Valores positivos já obtidos pelo WMI são preservados.
func fillMissingSmartPowerOnHours(result map[string]SmartHealth, letterToIndex map[string]string, read func(int) (int, bool)) {
	for letter, sh := range result {
		if sh.PowerOnHours > 0 {
			continue
		}
		idxStr, ok := letterToIndex[letter]
		if !ok {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
		if err != nil || idx < 0 {
			continue
		}
		if hours, ok := read(idx); ok && hours > 0 {
			sh.PowerOnHours = hours
			result[letter] = sh
		}
	}
}
