//go:build windows

package automation

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

// ─────────────────────────────────────────────────────────────────────────────
// Fase 3 — Novos sensores nativos Windows:
//   - WindowsUpdateStatus (updates pendentes, críticos, segurança, reboot)
//   - ScheduledTaskStatus (estado, último resultado, perdidas, idade)
//   - FileAge             (arquivo único ou glob — validação de backups)
//   - FolderSize          (tamanho total e contagem de arquivos com teto)
// ─────────────────────────────────────────────────────────────────────────────

const (
	sensorWindowsUpdateTimeout = 90 * time.Second
	sensorDefaultMaxFolderFiles = 250000
)

// ── 1) WindowsUpdateStatus ──

type sensorWindowsUpdateReport struct {
	Pending  int `json:"pending"`
	Critical int `json:"critical"`
	Security int `json:"security"`
}

const sensorWindowsUpdateScript = `$ErrorActionPreference = 'Stop'
$session = New-Object -ComObject Microsoft.Update.Session
$searcher = $session.CreateUpdateSearcher()
$result = $searcher.Search("IsInstalled=0 and Type='Software' and IsHidden=0")
$pending = 0; $critical = 0; $security = 0
foreach ($u in $result.Updates) {
  $pending++
  $sev = "$($u.MsrcSeverity)".ToLowerInvariant()
  if ($sev -eq 'critical') { $critical++ }
  $isSec = $false
  foreach ($c in $u.Categories) {
    if ("$($c.Name)" -match 'Security') { $isSec = $true; break }
  }
  if ($isSec) { $security++ }
}
[pscustomobject]@{ pending = $pending; critical = $critical; security = $security } | ConvertTo-Json -Compress
`

// detectWindowsRebootRequired verifica as chaves canônicas de reboot pendente.
func detectWindowsRebootRequired() bool {
	keys := []string{
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending`,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired`,
	}
	for _, path := range keys {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
		if err == nil {
			_ = k.Close()
			return true
		}
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, registry.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if vals, _, getErr := k.GetStringsValue("PendingFileRenameOperations"); getErr == nil && len(vals) > 0 {
			return true
		}
	}
	return false
}

func parseWindowsUpdateJSON(output string) (sensorWindowsUpdateReport, error) {
	var report sensorWindowsUpdateReport
	if err := decodeSensorJSON(output, &report); err != nil {
		return report, err
	}
	if report.Pending < 0 {
		report.Pending = 0
	}
	if report.Critical < 0 {
		report.Critical = 0
	}
	if report.Security < 0 {
		report.Security = 0
	}
	return report, nil
}

func collectWindowsUpdateStatusSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	rebootRequired := detectWindowsRebootRequired()
	timeout := sensorCommandTimeout(cfg, sensorWindowsUpdateTimeout)
	output, runErr := runSensorPowerShell(ctx, timeout, sensorWindowsUpdateScript)
	report, parseErr := parseWindowsUpdateJSON(output)
	if parseErr != nil {
		if runErr != nil {
			// Mesmo sem consultar o serviço WU (ex.: offline/WSUS), reporta rebootRequired se soubermos.
			return sensorCollection{
				Measure: SensorMeasure{RebootRequired: sensorBool(rebootRequired)},
				Err:     fmt.Sprintf("falha ao consultar Windows Update: %v", runErr),
			}
		}
		return sensorCollection{
			Measure: SensorMeasure{RebootRequired: sensorBool(rebootRequired)},
			Err:     fmt.Sprintf("saida do Windows Update invalida: %v", parseErr),
		}
	}
	return sensorCollection{
		Measure: SensorMeasure{
			PendingUpdatesCount:  sensorInt(report.Pending),
			CriticalUpdatesCount: sensorInt(report.Critical),
			SecurityUpdatesCount: sensorInt(report.Security),
			RebootRequired:       sensorBool(rebootRequired),
		},
	}
}

// ── 2) ScheduledTaskStatus ──

var sensorScheduledTaskNamePattern = regexp.MustCompile(`^[A-Za-z0-9 _.\-\\/()]+$`)

type sensorScheduledTaskReport struct {
	Found      bool    `json:"found"`
	State      string  `json:"state"`
	LastResult *int    `json:"lastResult"`
	LastRunAt  *string `json:"lastRunAt"`
	MissedRuns *int    `json:"missedRuns"`
}

const sensorScheduledTaskScriptTemplate = `$ErrorActionPreference = 'Stop'
$taskPath = '%s'
$taskName = '%s'
try {
  if ($taskPath -ne '') {
    $t = Get-ScheduledTask -TaskPath $taskPath -TaskName $taskName -ErrorAction Stop
  } else {
    $t = Get-ScheduledTask -TaskName $taskName -ErrorAction Stop | Select-Object -First 1
  }
} catch {
  [pscustomobject]@{ found = $false; state = 'NotFound' } | ConvertTo-Json -Compress
  exit 0
}
$info = Get-ScheduledTaskInfo -InputObject $t -ErrorAction SilentlyContinue
$lastRun = $null
$lastResult = $null
$missed = $null
if ($info) {
  $lastResult = [int]$info.LastTaskResult
  $missed = [int]$info.NumberOfMissedRuns
  if ($info.LastRunTime -and $info.LastRunTime.Year -gt 2000) {
    $lastRun = $info.LastRunTime.ToUniversalTime().ToString('o')
  }
}
[pscustomobject]@{
  found      = $true
  state      = "$($t.State)"
  lastResult = $lastResult
  lastRunAt  = $lastRun
  missedRuns = $missed
} | ConvertTo-Json -Compress
`

// splitScheduledTaskTarget separa "\Pasta\Tarefa" em (taskPath="\Pasta\", taskName="Tarefa").
func splitScheduledTaskTarget(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("sensor de tarefa agendada sem alvo")
	}
	if !sensorScheduledTaskNamePattern.MatchString(trimmed) {
		return "", "", fmt.Errorf("nome de tarefa agendada invalido: %q", trimmed)
	}
	normalized := strings.ReplaceAll(trimmed, "/", `\`)
	idx := strings.LastIndex(normalized, `\`)
	if idx < 0 {
		return "", normalized, nil
	}
	taskPath := normalized[:idx+1]
	if !strings.HasPrefix(taskPath, `\`) {
		taskPath = `\` + taskPath
	}
	taskName := strings.TrimSpace(normalized[idx+1:])
	if taskName == "" {
		return "", "", fmt.Errorf("nome de tarefa agendada vazio em %q", trimmed)
	}
	return taskPath, taskName, nil
}

func parseScheduledTaskJSON(output string, now time.Time) (sensorCollection, error) {
	var report sensorScheduledTaskReport
	if err := decodeSensorJSON(output, &report); err != nil {
		return sensorCollection{}, err
	}
	if !report.Found || strings.EqualFold(strings.TrimSpace(report.State), "NotFound") {
		return sensorCollection{
			Measure: SensorMeasure{ScheduledTaskState: sensorString("NotFound")},
		}, nil
	}
	state := strings.TrimSpace(report.State)
	if state == "" {
		state = "Unknown"
	}
	measure := SensorMeasure{
		ScheduledTaskState:      sensorString(state),
		ScheduledTaskLastResult: report.LastResult,
		ScheduledTaskMissedRuns: report.MissedRuns,
	}
	if report.LastRunAt != nil && strings.TrimSpace(*report.LastRunAt) != "" {
		if normalized, err := parseEventLogTimestamp(*report.LastRunAt); err == nil && normalized != nil {
			measure.ScheduledTaskLastRunAt = normalized
			if parsed, parseErr := time.Parse(time.RFC3339, *normalized); parseErr == nil {
				ageMin := now.Sub(parsed).Minutes()
				if ageMin < 0 {
					ageMin = 0
				}
				measure.ScheduledTaskAgeMinutes = sensorFloat(sensorRound2(ageMin))
			}
		}
	}
	return sensorCollection{Measure: measure}, nil
}

func collectScheduledTaskStatusSample(ctx context.Context, cfg *SensorConfig) sensorCollection {
	taskPath, taskName, err := splitScheduledTaskTarget(cfg.Policy.Target)
	if err != nil {
		return sensorCollection{Err: err.Error()}
	}
	script := fmt.Sprintf(sensorScheduledTaskScriptTemplate, taskPath, taskName)
	output, runErr := runSensorPowerShell(ctx, sensorCommandTimeout(cfg, sensorPowershellTimeout), script)
	collection, parseErr := parseScheduledTaskJSON(output, time.Now())
	if parseErr != nil {
		if runErr != nil {
			return sensorCollection{TargetKey: taskName, Err: fmt.Sprintf("falha ao consultar tarefa %q: %v", cfg.Policy.Target, runErr)}
		}
		return sensorCollection{TargetKey: taskName, Err: fmt.Sprintf("saida invalida da tarefa %q: %v", cfg.Policy.Target, parseErr)}
	}
	collection.TargetKey = taskName
	return collection
}

// ── 3) FileAge (nativo Go, suporta caminho exato ou glob) ──

func collectFileAgeSample(cfg *SensorConfig) sensorCollection {
	return collectFileAgeSampleAt(cfg.Policy.Target, time.Now())
}

func collectFileAgeSampleAt(rawTarget string, now time.Time) sensorCollection {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return sensorCollection{Err: "sensor FileAge sem alvo (caminho ou glob)"}
	}

	var candidates []string
	if strings.ContainsAny(target, "*?[") {
		matches, err := filepath.Glob(target)
		if err != nil {
			return sensorCollection{TargetKey: target, Err: fmt.Sprintf("padrao glob invalido %q: %v", target, err)}
		}
		candidates = matches
	} else {
		candidates = []string{target}
	}

	var (
		foundCount int
		newestMod  time.Time
		newestSize int64
	)
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		foundCount++
		if newestMod.IsZero() || info.ModTime().After(newestMod) {
			newestMod = info.ModTime()
			newestSize = info.Size()
		}
	}

	if foundCount == 0 {
		return sensorCollection{
			TargetKey: target,
			Measure: SensorMeasure{
				FileExists: sensorBool(false),
				FileCount:  sensorInt(0),
			},
		}
	}

	ageMinutes := now.Sub(newestMod).Minutes()
	if ageMinutes < 0 {
		ageMinutes = 0
	}
	return sensorCollection{
		TargetKey: target,
		Measure: SensorMeasure{
			FileExists:     sensorBool(true),
			FileAgeMinutes: sensorFloat(sensorRound2(ageMinutes)),
			FileSizeBytes:  sensorFloat(float64(newestSize)),
			FileCount:      sensorInt(foundCount),
		},
	}
}

// ── 4) FolderSize (nativo Go, com limite opcional maxDepth/maxFiles) ──

func collectFolderSizeSample(cfg *SensorConfig) sensorCollection {
	target := strings.TrimSpace(cfg.Policy.Target)
	maxDepth := cfg.Options.Int(0, "maxDepth", "depth")
	maxFiles := cfg.Options.Int(sensorDefaultMaxFolderFiles, "maxFiles", "limit")
	if maxFiles <= 0 {
		maxFiles = sensorDefaultMaxFolderFiles
	}
	return collectFolderSizeSampleWith(target, maxDepth, maxFiles)
}

func collectFolderSizeSampleWith(rawTarget string, maxDepth, maxFiles int) sensorCollection {
	target := strings.TrimSpace(rawTarget)
	if target == "" {
		return sensorCollection{Err: "sensor FolderSize sem alvo (caminho da pasta)"}
	}
	rootInfo, err := os.Stat(target)
	if err != nil {
		return sensorCollection{TargetKey: target, Err: fmt.Sprintf("pasta inacessivel %q: %v", target, err)}
	}
	if !rootInfo.IsDir() {
		return sensorCollection{TargetKey: target, Err: fmt.Sprintf("alvo %q nao e uma pasta", target)}
	}

	cleanRoot := filepath.Clean(target)
	var totalBytes int64
	var fileCount int

	walkErr := filepath.WalkDir(cleanRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// Melhor esforço: subpasta sem permissão não aborta o restante.
			return nil
		}
		if entry.IsDir() {
			if maxDepth > 0 && path != cleanRoot {
				rel, relErr := filepath.Rel(cleanRoot, path)
				if relErr == nil {
					depth := strings.Count(rel, string(filepath.Separator)) + 1
					if depth > maxDepth {
						return filepath.SkipDir
					}
				}
			}
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		totalBytes += info.Size()
		fileCount++
		if maxFiles > 0 && fileCount >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && walkErr != fs.SkipAll {
		return sensorCollection{TargetKey: target, Err: fmt.Sprintf("erro ao percorrer pasta %q: %v", target, walkErr)}
	}

	return sensorCollection{
		TargetKey: target,
		Measure: SensorMeasure{
			FolderSizeBytes: sensorFloat(float64(totalBytes)),
			FileCount:       sensorInt(fileCount),
		},
	}
}
