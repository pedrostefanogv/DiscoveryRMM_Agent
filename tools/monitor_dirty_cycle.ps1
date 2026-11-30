# monitor_dirty_cycle.ps1 — verifica o estado do ciclo sujo do WebView2 do agente
#
# Uso: .\monitor_dirty_cycle.ps1
# Responde a pergunta "a correcao funcionou?" sem depender de interpretacao:
#   - exited_cleanly / crash_streak no perfil EBWebView
#   - freezes novos em freeze-dumps
#   - se a linha [webview2-shutdown] apareceu nos logs
#   - se ha browser nosso vivo sem UI correspondente

$ErrorActionPreference = 'Continue'
$root    = Join-Path $env:LOCALAPPDATA 'Discovery\WebView2'
$profile = Join-Path $root 'session-1\EBWebView'
$dumps   = Join-Path $env:LOCALAPPDATA 'Discovery\logs\freeze-dumps'
$db      = Join-Path $env:LOCALAPPDATA 'Discovery\logs\logs.db'

Write-Output '=== 1. Estado do perfil WebView2 (ciclo sujo) ==='
$vs = Join-Path $profile 'Variations'
if (Test-Path $vs) {
    $raw = Get-Content $vs -Raw
    $m = [regex]::Match($raw, '"variations_crash_streak":(\d+)')
    $c = [regex]::Match($raw, '"exited_cleanly"\s*:\s*(true|false)')
    Write-Output ("  crash_streak  : " + $(if($m.Success){$m.Groups[1].Value}else{'?'}))
    Write-Output ("  exited_cleanly: " + $(if($c.Success){$c.Groups[1].Value}else{'?'}))
    Write-Output '  (esperado DEPOIS da correcao: crash_streak parado de crescer)'
} else { Write-Output '  Variations nao encontrado' }

Write-Output ''
Write-Output '=== 2. Freeze dumps (novos = reincidencia) ==='
if (Test-Path $dumps) {
    Get-ChildItem $dumps | Sort-Object LastWriteTime -Descending |
        Select-Object -First 6 Name,Length,LastWriteTime | Format-Table -AutoSize | Out-String
} else { Write-Output '  nenhum' }

Write-Output '=== 3. Linhas [webview2-shutdown] no log da UI ==='
$py = 'C:\Users\pedro\.dsh\dsh-runtimes\dsh-primary-runtime\dependencies\python\python.exe'
if ((Test-Path $py) -and (Test-Path $db)) {
    & $py -c @"
import sqlite3
c=sqlite3.connect('file:$($db.Replace('\','/'))?mode=ro',uri=True)
rows=list(c.execute(""SELECT ts_iso,message FROM log_entries WHERE message LIKE '%webview2-shutdown%' ORDER BY id DESC LIMIT 15""))
print('  total:', len(rows))
for ts,m in rows: print('   ', ts[:23], m[:150])
"@
} else { Write-Output '  python ou logs.db indisponivel' }

Write-Output ''
Write-Output '=== 4. Browsers do NOSSO perfil vivos agora ==='
Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'" | ForEach-Object {
    $cl = $_.CommandLine
    $udd = ''
    $i = $cl.IndexOf('--user-data-dir=')
    if ($i -ge 0) {
        $udd = $cl.Substring($i + 16).TrimStart('"', ' ')
        $udd = $udd.Split('"')[0]
        $udd = ($udd -split ' ')[0]
    }
    if ($udd -like ($root + '*')) {
        [pscustomobject]@{Pid=$_.ProcessId; Ppid=$_.ParentProcessId}
    }
} | Format-Table -AutoSize | Out-String

Write-Output '=== 5. UI do agente viva ==='
Get-CimInstance Win32_Process -Filter "Name='discovery-agent.exe'" |
    Select-Object ProcessId,CreationDate | Format-Table -AutoSize | Out-String