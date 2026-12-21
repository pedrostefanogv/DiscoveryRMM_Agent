#Requires -Version 5.1
<#
.SYNOPSIS
    Instala o agente Discovery RMM.

.DESCRIPTION
    Com -Enrollment (enrollmentCode = rawToken@serverUrl), baixa o instalador
    personalizado pelo proprio token (POST /api/v1/deploy-tokens/download-installer)
    e o executa. Sem -Enrollment cai no zero-touch existente: baixa o instalador
    generico de {ServerUrl}/api/v1/download/agent/generic e executa /S /AP=1.

.PARAMETER Enrollment
    Codigo de convite: rawToken@https://servidor[:porta][/caminho].
    O PRIMEIRO @ e o separador. O token NUNCA vai em argumento de linha de
    comando (apenas no corpo do POST TLS).

.PARAMETER Channel
    online (bootstrap) ou offline (instalador completo).

.PARAMETER UseDefaults
    Ignora settings recebidos e usa os defaults canonicos (online, '', 600,
    1800, 3, 10, false). Nao altera -Enrollment nem -ServerUrl.
#>
[CmdletBinding()]
param(
    [string]$Enrollment = '',
    [ValidateSet('online', 'offline')]
    [string]$Channel = 'online',
    [string]$InstallDir = '',
    [int]$DownloadTimeoutSec = 600,
    [int]$InstallTimeoutSec = 1800,
    [int]$RetryCount = 3,
    [int]$RetryIntervalSec = 10,
    [switch]$VerboseLog,
    [switch]$UseDefaults,
    [string]$ServerUrl = '',
    [switch]$AllowHttp,
    [string]$ExpectedSha256 = '',
    [switch]$RequireSigned
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$ProgressPreference = 'SilentlyContinue'
$script:ExitCode = 1000
$script:LogFile = Join-Path (Join-Path $env:ProgramData 'Discovery') 'install-agent.log'
$tmpExe = $null

function Write-InstallLog {
    param(
        [Parameter(Mandatory = $true)][string]$Message,
        [string]$Level = 'INFO'
    )
    $line = '{0} [{1}] {2}' -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $Level, $Message
    try {
        $dir = Split-Path -Parent $script:LogFile
        if ($dir -and -not (Test-Path -LiteralPath $dir)) {
            New-Item -Path $dir -ItemType Directory -Force | Out-Null
        }
        Add-Content -LiteralPath $script:LogFile -Value $line -Encoding UTF8
    } catch { }
    if ($VerboseLog -or $Level -eq 'ERROR' -or $Level -eq 'WARN') {
        Write-Host $line
    }
}

function Stop-Install {
    param([int]$Code, [string]$Message)
    $script:ExitCode = $Code
    if ($Message) { Write-InstallLog $Message 'ERROR' }
    throw $Message
}

function Test-ValidToken {
    param([string]$Token)
    if (-not $Token) { return $false }
    if ($Token.Contains('@')) { return $false }
    foreach ($ch in $Token.ToCharArray()) {
        $n = [int]$ch
        if ($n -le 32 -or $n -eq 127) { return $false }
    }
    return $true
}

function Split-EnrollmentCode {
    param([string]$Code)
    $trimmed = $Code.Trim().Trim('"').Trim("'")
    if (-not $trimmed) { Stop-Install 2 'Enrollment vazio' }
    $at = $trimmed.IndexOf('@')
    if ($at -le 0 -or $at -ge ($trimmed.Length - 1)) {
        Stop-Install 2 'Enrollment invalido: esperado rawToken@https://servidor'
    }
    $token = $trimmed.Substring(0, $at)
    $srv = $trimmed.Substring($at + 1).Trim()
    if (-not (Test-ValidToken $token)) {
        Stop-Install 2 'Enrollment invalido: token com caracteres nao permitidos'
    }
    if ($srv -notmatch '^[a-zA-Z][a-zA-Z0-9+.-]*://') { $srv = 'https://' + $srv }
    try { $u = [System.Uri]$srv } catch { Stop-Install 2 ('Enrollment invalido: URL do servidor invalida: ' + $srv) }
    if ($u.Scheme -ne 'https' -and (-not ($AllowHttp -and $u.Scheme -eq 'http'))) {
        Stop-Install 2 ('Enrollment invalido: apenas https:// e aceito (use -AllowHttp para permitir http://): ' + $u.Scheme)
    }
    if ($u.UserInfo) {
        Stop-Install 2 'Enrollment invalido: URL do servidor nao pode conter credenciais (UserInfo)'
    }
    if (-not $u.Host) { Stop-Install 2 'Enrollment invalido: URL sem host' }
    $origin = $u.GetLeftPart([System.UriPartial]::Authority).TrimEnd('/')
    return @{ Token = $token; Origin = $origin }
}

function Invoke-DownloadWithRetry {
    param(
        [string]$Url,
        [string]$OutFile,
        [string]$Method = 'Get',
        [string]$Body = '',
        [string]$ContentType = ''
    )
    $attempts = [Math]::Max(1, $RetryCount)
    $lastError = ''
    for ($i = 1; $i -le $attempts; $i++) {
        try {
            if (Test-Path -LiteralPath $OutFile) { Remove-Item -LiteralPath $OutFile -Force -ErrorAction SilentlyContinue }
            $params = @{
                Uri = $Url
                Method = $Method
                OutFile = $OutFile
                UseBasicParsing = $true
                TimeoutSec = $DownloadTimeoutSec
                ErrorAction = 'Stop'
            }
            if ($Body) {
                $params['Body'] = $Body
                $params['ContentType'] = $ContentType
            }
            Invoke-WebRequest @params
            if (-not (Test-Path -LiteralPath $OutFile)) { throw 'download nao gerou arquivo' }
            $len = (Get-Item -LiteralPath $OutFile).Length
            if ($len -le 0) { throw 'arquivo baixado vazio' }
            Write-InstallLog ('Download OK ({0} bytes) em {1}' -f $len, $Url)
            return
        } catch {
            $lastError = $_.Exception.Message
            Write-InstallLog ('Falha no download tentativa {0}/{1}: {2}' -f $i, $attempts, $lastError) 'WARN'
            if ($i -lt $attempts) { Start-Sleep -Seconds $RetryIntervalSec }
        }
    }
    Stop-Install 1001 ('Falha definitiva no download: ' + $lastError)
}

function Invoke-InstallerRun {
    param([string]$ExePath, [string]$ExtraArgs)
    $argLine = '/S'
    if ($ExtraArgs) { $argLine = $argLine + ' ' + $ExtraArgs }
    if ($InstallDir) { $argLine = $argLine + ' /D=' + $InstallDir }
    Write-InstallLog ('Executando: "' + $ExePath + '" ' + $argLine)
    $proc = Start-Process -FilePath $ExePath -ArgumentList $argLine -PassThru
    $waitMs = [int]($InstallTimeoutSec * 1000)
    if (-not $proc.WaitForExit($waitMs)) {
        try { $proc.Kill() } catch { }
        Stop-Install 1002 ('Instalador excedeu o timeout de ' + $InstallTimeoutSec + 's')
    }
    $code = $proc.ExitCode
    Write-InstallLog ('Instalador finalizou com exit code ' + $code)
    if ($code -eq 0 -or $code -eq 3010) { return $code }
    Stop-Install 1002 ('Instalador falhou (exit code ' + $code + ')')
}

try {
    Write-InstallLog '=== install-agent Discovery RMM: inicio ==='
    Write-InstallLog ('Host=' + $env:COMPUTERNAME + ' Channel=' + $Channel + ' Enrollment=' + [bool]$Enrollment + ' UseDefaults=' + [bool]$UseDefaults)

    if ($UseDefaults) {
        $Channel = 'online'
        $InstallDir = ''
        $DownloadTimeoutSec = 600
        $InstallTimeoutSec = 1800
        $RetryCount = 3
        $RetryIntervalSec = 10
        $VerboseLog = $false
    }

    if ($Channel -ne 'online' -and $Channel -ne 'offline') { Stop-Install 2 ('Channel invalido: ' + $Channel) }
    if ($DownloadTimeoutSec -lt 30 -or $DownloadTimeoutSec -gt 3600) { Stop-Install 2 'DownloadTimeoutSec fora do limite (30..3600)' }
    if ($InstallTimeoutSec -lt 60 -or $InstallTimeoutSec -gt 7200) { Stop-Install 2 'InstallTimeoutSec fora do limite (60..7200)' }
    if ($RetryCount -lt 1 -or $RetryCount -gt 10) { Stop-Install 2 'RetryCount fora do limite (1..10)' }
    if ($RetryIntervalSec -lt 1 -or $RetryIntervalSec -gt 300) { Stop-Install 2 'RetryIntervalSec fora do limite (1..300)' }
    if ($InstallDir -and $InstallDir -match '[<>|?*"]') { Stop-Install 2 'InstallDir contem caracteres invalidos' }

    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    } catch { }

    $tmpExe = Join-Path $env:TEMP ('discovery-agent-install-' + [Guid]::NewGuid().ToString('N') + '.exe')

    if ($Enrollment) {
        $parts = Split-EnrollmentCode -Code $Enrollment
        $origin = $parts.Origin
        $json = @{ rawToken = $parts.Token; installerType = $Channel } | ConvertTo-Json -Compress
        Write-InstallLog ('Baixando instalador personalizado (' + $Channel + ') de ' + $origin)
        Invoke-DownloadWithRetry -Url ($origin + '/api/v1/deploy-tokens/download-installer') -OutFile $tmpExe -Method 'Post' -Body $json -ContentType 'application/json'
        $extra = ''
    }
    else {
        if (-not $ServerUrl) {
            Stop-Install 2 'Sem -Enrollment: informe -ServerUrl (ou use o script servido pelo servidor)'
        }
        try { $u = [System.Uri]$ServerUrl } catch { Stop-Install 2 ('ServerUrl invalida: ' + $ServerUrl) }
        if ($u.Scheme -ne 'https' -and (-not ($AllowHttp -and $u.Scheme -eq 'http'))) {
            Stop-Install 2 ('ServerUrl invalida: apenas https:// e aceito (use -AllowHttp para permitir http://): ' + $u.Scheme)
        }
        if ($u.UserInfo) {
            Stop-Install 2 'ServerUrl invalida: URL nao pode conter credenciais (UserInfo)'
        }
        if (-not $u.Host) {
            Stop-Install 2 'ServerUrl invalida: URL sem host'
        }
        $origin = $u.GetLeftPart([System.UriPartial]::Authority).TrimEnd('/')
        Write-InstallLog ('Baixando instalador zero-touch generico de ' + $origin)
        Invoke-DownloadWithRetry -Url ($origin + '/api/v1/download/agent/generic') -OutFile $tmpExe -Method 'Get'
        $extra = '/AP=1 /URL="' + $origin + '"'
    }

    if (-not (Test-Path -LiteralPath $tmpExe)) { Stop-Install 1001 'Download nao gerou o instalador' }
    $fs = [System.IO.File]::OpenRead($tmpExe)
    try {
        $b1 = $fs.ReadByte()
        $b2 = $fs.ReadByte()
    } finally { $fs.Close() }
    if ($b1 -ne 0x4D -or $b2 -ne 0x5A) { Stop-Install 1001 'Arquivo baixado nao e um executavel Windows (MZ)' }

    if ($ExpectedSha256) {
        $expectedHash = $ExpectedSha256.Trim().ToLowerInvariant()
        if ($expectedHash -notmatch '^[0-9a-f]{64}$') {
            Stop-Install 2 'ExpectedSha256 invalido: esperado 64 caracteres hexadecimais'
        }
        $actualHash = (Get-FileHash -LiteralPath $tmpExe -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($actualHash -ne $expectedHash) {
            Stop-Install 1001 ('Falha na verificacao SHA256 do instalador (esperado ' + $expectedHash + ', obtido ' + $actualHash + ')')
        }
        Write-InstallLog ('SHA256 verificado com sucesso: ' + $actualHash)
    }

    $sig = Get-AuthenticodeSignature -LiteralPath $tmpExe
    if ($sig.Status -eq 'Valid') {
        Write-InstallLog ('Assinatura Authenticode valida: ' + $sig.SignerCertificate.Subject)
    } elseif ($sig.Status -eq 'NotSigned') {
        if ($RequireSigned) {
            Stop-Install 1001 'Instalador nao possui assinatura Authenticode (-RequireSigned ativo)'
        }
        Write-InstallLog 'Aviso: instalador sem assinatura Authenticode (NotSigned)' 'WARN'
    } else {
        Stop-Install 1001 ('Assinatura Authenticode invalida (' + $sig.Status + '): ' + $sig.StatusMessage)
    }

    $installCode = Invoke-InstallerRun -ExePath $tmpExe -ExtraArgs $extra
    Write-InstallLog ('Instalacao concluida (exit code ' + $installCode + ')')
    Write-InstallLog '=== install-agent Discovery RMM: fim ==='
    exit $installCode
}
catch {
    Write-InstallLog ('ERRO: ' + $_.Exception.Message) 'ERROR'
    exit $script:ExitCode
}
finally {
    if ($tmpExe -and (Test-Path -LiteralPath $tmpExe)) {
        Remove-Item -LiteralPath $tmpExe -Force -ErrorAction SilentlyContinue
    }
}
