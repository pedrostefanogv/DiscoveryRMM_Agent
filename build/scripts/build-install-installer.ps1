[CmdletBinding()]
param(
    [string]$ProjectRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path,
    [string]$OutputName = "discovery-agent-install.exe",
    [string]$Version = "",
    [string]$DefaultUrl = "",
    [string]$DefaultKey = "",
    [ValidateSet("0", "1")]
    [Alias("DiscoveryEnabled")]
    [string]$AutoProvisioning = "1",
    [switch]$GenericInstall
)

$ErrorActionPreference = "Stop"

# Auto-detect version from build/config.yml (Wails v3 schema: info.version).
# Fallback legado: src/wails.json (v2: info.productVersion) — removido na migracao v3.
if ($Version -eq "") {
    $configYmlPath = Join-Path $ProjectRoot "src\build\config.yml"
    if (Test-Path $configYmlPath) {
        $ymlContent = Get-Content $configYmlPath -Raw
        # Parse simples: extrai o campo "version:" dentro da seção "info:".
        # O config.yml do Wails v3 usa `info:\n  version: "1.2.0"`.
        if ($ymlContent -match '(?ms)^\s*info:\s*\n(?:.*\n)*?\s+version:\s*"?([^"\s#]+)"?') {
            $Version = $Matches[1]
            Write-Output "Versao detectada do build/config.yml: $Version"
        }
    }
    if ($Version -eq "") {
        Write-Warning "Versao nao definida e nao detectada do config.yml; binario ficara com buildinfo.Version='0.0.0' (self-update loop pode ocorrer)"
    }
}

function Assert-Command([string]$Name) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Comando '$Name' nao encontrado no PATH."
    }
}

function Resolve-MakensisPath() {
    $command = Get-Command makensis -ErrorAction SilentlyContinue
    if ($command) {
        return $command.Source
    }

    $candidates = @(
        "C:\Program Files (x86)\NSIS\makensis.exe",
        "C:\Program Files\NSIS\makensis.exe"
    )

    foreach ($candidate in $candidates) {
        if (Test-Path $candidate) {
            return $candidate
        }
    }

    throw "Comando 'makensis' nao encontrado no PATH nem nos locais padrao do NSIS."
}

function Resolve-WindresPath() {
    $command = Get-Command windres -ErrorAction SilentlyContinue
    if ($command) {
        return $command.Source
    }

    $candidates = @(
        "C:\ProgramData\Chocolatey\lib\mingw\tools\install\mingw64\bin\windres.exe",
        "C:\ProgramData\mingw64\mingw64\bin\windres.exe",
        "C:\msys64\mingw64\bin\windres.exe",
        "C:\msys64\usr\bin\windres.exe"
    )

    foreach ($candidate in $candidates) {
        if (Test-Path $candidate) {
            return $candidate
        }
    }

    throw "Comando 'windres' nao encontrado no PATH nem nos locais padrao do MinGW/MSYS2."
}

Assert-Command go
$makensisExe = Resolve-MakensisPath
$windresExe = Resolve-WindresPath

$srcRoot = Join-Path $ProjectRoot "src"
$syncIconsScript = Join-Path $ProjectRoot "build\scripts\sync-icons.ps1"
$binDir = Join-Path $srcRoot "build\bin"
$installerDir = Join-Path $srcRoot "build\windows\installer"
$nsiFile = Join-Path $installerDir "project.nsi"
$agentExe = Join-Path $binDir "discovery-agent.exe"
$iconPath = Join-Path $srcRoot "build\windows\icon.ico"
$sysoPath = Join-Path $srcRoot "resource_windows_amd64.syso"
# O .syso vale apenas para o pacote em cujo DIRETÓRIO ele está: o do agente
# (src/. inclui o da raiz), mas o serviço (./cmd/discovery-service) precisa de
# um próprio — sem ele o discovery-service.exe sai SEM ícone.
$serviceSysoPath = Join-Path $srcRoot "cmd\discovery-service\resource_windows_amd64.syso"

if (-not (Test-Path $syncIconsScript)) {
    throw "Script de sincronizacao de icones nao encontrado: $syncIconsScript"
}

Write-Output "  Sincronizando icones a partir de build\\*.png..."
& $syncIconsScript -ProjectRoot $ProjectRoot

if (-not (Test-Path $nsiFile)) {
    throw "Arquivo NSIS não encontrado: $nsiFile"
}

if (-not (Test-Path $iconPath)) {
    throw "Icone nao encontrado: $iconPath"
}

if (-not (Test-Path $binDir)) {
    New-Item -ItemType Directory -Path $binDir | Out-Null
}

Write-Output "[1/3] Build do agente (Windows AMD64)..."
Push-Location $srcRoot
try {
    Write-Output "  Gerando recurso de icone (.syso) para o executavel..."
    $rcPath = Join-Path $env:TEMP "discovery_icon.rc"
    $iconPathForRc = ($iconPath -replace '\\', '/')
    Set-Content -Path $rcPath -Value "IDI_APP_ICON ICON `"$iconPathForRc`"" -Encoding ASCII
    & $windresExe --target=pe-x86-64 -i $rcPath -o $sysoPath
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path $sysoPath)) {
        throw "Falha ao gerar recurso de icone com windres"
    }
    # Mesmo ícone para o binário do serviço (.syso no diretório do pacote).
    $serviceSysoDir = Split-Path $serviceSysoPath -Parent
    if (-not (Test-Path $serviceSysoDir)) {
        New-Item -ItemType Directory -Path $serviceSysoDir | Out-Null
    }
    & $windresExe --target=pe-x86-64 -i $rcPath -o $serviceSysoPath
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path $serviceSysoPath)) {
        throw "Falha ao gerar recurso de icone do servico com windres"
    }

    # Build Windows AMD64 (go build direto — Wails v3 embeda o frontend via //go:embed).
    $ldflags = @("-w", "-s", "-H=windowsgui")
    if ($Version -ne "") {
        $ldflags += "-X discovery/app.Version=$Version"
        $ldflags += "-X discovery/app/core/buildinfo.Version=$Version"
    } else {
        Write-Warning "BUILD SEM VERSAO: -ldflags sem -X discovery/app/core/buildinfo.Version â o binario ficara com '0.0.0' (self-update pode entrar em loop)"
    }
    # Injeta commit hash do git para decisao de self-update (version+commit)
    $gitCommit = (git -C $srcRoot rev-parse --short=8 HEAD 2>$null)
    if ($gitCommit) {
        $ldflags += "-X discovery/app/core/buildinfo.Commit=$gitCommit"
        Write-Output "  buildinfo.Commit = $gitCommit"
    } else {
        Write-Warning "  git rev-parse falhou; buildinfo.Commit ficara 'unknown'"
    }

    # Wails v3: o frontend é embedado via //go:embed all:frontend e os bindings
    # já estão gerados em frontend/bindings. Usamos `go build` direto para ter
    # controle total sobre -o e -ldflags (injeção de versão/commit).
    # cgo é OBRIGATÓRIO: os arquivos //go:build windows && cgo
    # (mf_hw_windows.go / openh264_windows.go) ficam de fora se CGO_ENABLED=0
    # e o agente sai SEM encoder de hardware. No Windows o default do Go vira
    # 0 quando o gcc não está no PATH — por isso fixamos e falhamos alto.
    if (-not $env:CGO_ENABLED) { $env:CGO_ENABLED = "1" }
    $cgoEnabled = (go env CGO_ENABLED).Trim()
    if ($cgoEnabled -ne "1") {
        throw "CGO_ENABLED=${cgoEnabled}: build do agente precisa de cgo (MinGW/gcc no PATH) para incluir o encoder de hardware."
    }

    $goBuildArgs = @(
        "build",
        "-trimpath",
        "-buildvcs=false",
        "-tags", "desktop,production,wailsui",
        "-o", $agentExe
    )
    if ($ldflags.Count -gt 0) {
        $goBuildArgs += "-ldflags"
        $goBuildArgs += ($ldflags -join ' ')
    }
    & go @goBuildArgs
    if ($LASTEXITCODE -ne 0) {
        throw "Falha no go build (exit code: $LASTEXITCODE)"
    }

    # Build do binário dedicado do serviço Windows
    # (PLANO_SEPARACAO_SERVICO_UI.md, Fase B/D1 — cmd/discovery-service).
    # Sem este binário o instalador NSIS registra um serviço apontando para
    # discovery-service.exe inexistente e o `sc start` falha com erro 2.
    Write-Output "  Build do binário do serviço (discovery-service.exe)..."
    $serviceExe = Join-Path $binDir "discovery-service.exe"
    $serviceLdflags = @("-w", "-s")
    if ($Version -ne "") {
        $serviceLdflags += "-X discovery/app/core/buildinfo.Version=$Version"
    }
    if ($gitCommit) {
        $serviceLdflags += "-X discovery/app/core/buildinfo.Commit=$gitCommit"
    }
    $serviceBuildArgs = @(
        "build",
        "-trimpath",
        "-buildvcs=false",
        "-ldflags", ($serviceLdflags -join ' '),
        "-o", $serviceExe,
        "./cmd/discovery-service"
    )
    & go @serviceBuildArgs
    if ($LASTEXITCODE -ne 0) {
        throw "Falha no go build do discovery-service (exit code: $LASTEXITCODE)"
    }
}
finally {
    if ($rcPath -and (Test-Path $rcPath)) {
        Remove-Item $rcPath -Force -ErrorAction SilentlyContinue
    }
    if ($sysoPath -and (Test-Path $sysoPath)) {
        Remove-Item $sysoPath -Force -ErrorAction SilentlyContinue
    }
    if ($serviceSysoPath -and (Test-Path $serviceSysoPath)) {
        Remove-Item $serviceSysoPath -Force -ErrorAction SilentlyContinue
    }
    Pop-Location
}

if (-not (Test-Path $agentExe)) {
    throw "Binário do agente não foi gerado: $agentExe"
}
if (-not (Test-Path $serviceExe)) {
    throw "Binário do serviço não foi gerado: $serviceExe"
}
# Generate agent-version.json for API post-build commit resolution
$agentVersionJson = Join-Path $binDir "agent-version.json"
$agentVer = if ($Version) { $Version } else { "unknown" }
$agentCommit = if ($gitCommit) { $gitCommit } else { "unknown" }
@{ version = $agentVer; commitHash = $agentCommit } | ConvertTo-Json -Compress | Set-Content -Path $agentVersionJson -Encoding UTF8
Write-Output "  agent-version.json gerado: version=$agentVer, commitHash=$agentCommit"

Write-Output "[2/3] Build do instalador padrao (NSIS)..."

# Garantir que o WebView2 bootstrapper existe na pasta tmp/ (necessario pelo macro wails.webview2runtime)
$tmpDir = Join-Path $installerDir "tmp"
$webview2Exe = Join-Path $tmpDir "MicrosoftEdgeWebview2Setup.exe"
if (-not (Test-Path $webview2Exe)) {
    Write-Output "  Baixando WebView2 bootstrapper da Microsoft..."
    if (-not (Test-Path $tmpDir)) {
        New-Item -ItemType Directory -Path $tmpDir | Out-Null
    }
    Invoke-WebRequest -Uri "https://go.microsoft.com/fwlink/p/?LinkId=2124703" -OutFile $webview2Exe -UseBasicParsing
    Write-Output "  WebView2 bootstrapper baixado: $webview2Exe"
}

$nsisArgs = @(
    "/V3",
    "/INPUTCHARSET",
    "UTF8",
    "/DARG_WAILS_AMD64_BINARY=$agentExe",
    "/DARG_SERVICE_AMD64_BINARY=$serviceExe",
    "/DARG_OUTFILE_NAME=$OutputName",
    "/DARG_DEFAULT_DISCOVERY=$AutoProvisioning"
)

if ($DefaultUrl -ne "") {
    $nsisArgs += "/DARG_DEFAULT_URL=$DefaultUrl"
}
if ($DefaultKey -ne "") {
    $nsisArgs += "/DARG_DEFAULT_KEY=$DefaultKey"
}
if ($GenericInstall) {
    $nsisArgs += "/DARG_GENERIC_INSTALL=1"
}
if ($Version -ne "") {
    $nsisArgs += "/DINFO_PRODUCTVERSION=$Version"

    # Calcular versao numerica X.X.X.X para VIFileVersion do NSIS (nao aceita pre-release semver)
    # Ex: 1.0.5-beta.1 -> 1.0.5.1 | 1.0.5 -> 1.0.5.0
    $nsisFileVersion = "1.0.0.0"
    if ($Version -match '^(\d+)\.(\d+)\.(\d+)(?:[._-][a-zA-Z]*\.?(\d+))?') {
        $build = if ($Matches[4]) { $Matches[4] } else { "0" }
        $nsisFileVersion = "$($Matches[1]).$($Matches[2]).$($Matches[3]).$build"
    }
    $nsisArgs += "/DINFO_FILEVERSION=$nsisFileVersion"
}

$nsisArgs += $nsiFile
& $makensisExe @nsisArgs
if ($LASTEXITCODE -ne 0) {
    throw "Falha no makensis (exit code: $LASTEXITCODE)"
}

$installerPath = Join-Path $binDir $OutputName
if (-not (Test-Path $installerPath)) {
    throw "Instalador não encontrado após build: $installerPath"
}

Write-Output "[3/3] Concluido."
Write-Output "Instalador gerado em: $installerPath"
Write-Output "Observacao: o instalador configura autostart da UI no logon (Task Scheduler) e cria a regra de Windows Firewall para o discovery-agent.exe."

