<#
.SYNOPSIS
  Start AEGIS on this Windows machine and set up the aegis-self factory.

.DESCRIPTION
  Follows docs/runbooks/self-factory.md, "Dung chung mot ban AEGIS (Windows)":
  checks what is needed, starts the gateway and one node, waits until both are
  healthy, creates the factory if there is none, and sets its limits.

  Safe to run again. What runs already is left alone, an existing factory is
  never created twice, and limits that somebody changed are only overwritten
  after a question.

  Keys are typed in without echo. They go into the environment of the one
  process that needs them, and are never printed, logged or written to disk.
  After a reboot you are therefore asked again.

  This file is ASCII only: Windows PowerShell 5.1 misreads UTF-8 without a BOM.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File scripts\start-self-factory.ps1
#>
[CmdletBinding()]
param(
    # The repository. Default: the one this script is in.
    [string]$RepoRoot = '',
    # Login on GitHub of the person who gives work and reviews. Asked if needed.
    [string]$GitHubLogin = '',
    [string]$NodeId = 'node_self_01',
    [string]$WorkerImage = 'company/aegis-worker-dev:v1',
    [string]$Workspace = 'ws_default',
    # Only needed when the address does not follow from AEGIS_GATEWAY_HTTP_ADDR.
    [string]$GatewayUrl = '',
    # Only check the prerequisites. Starts no gateway, node or factory.
    [switch]$CheckOnly,
    # Use a gateway that this script did not start.
    [switch]$UseRunningGateway,
    # Stop what this script started, then start it again with new keys.
    [switch]$Restart,
    # Stop what this script started, and nothing else.
    [switch]$Stop
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$Alias = 'aegis-self'
$Repository = '911-com-vn/AEGIS'
$DailyLimitUsd = 20
$MaxOpenPrs = 5
$BaseImage = 'company/aegis-worker:v2.0'

# Windows PowerShell 5.1 has no $IsWindows, and is always on Windows.
$OnWindows = ($PSVersionTable.PSVersion.Major -lt 6) -or $IsWindows

if (-not $RepoRoot) { $RepoRoot = Join-Path $PSScriptRoot '..' }
$RepoRoot = (Resolve-Path $RepoRoot).ProviderPath.TrimEnd('\', '/')

$stateBase = $env:LOCALAPPDATA
if (-not $stateBase) { $stateBase = Join-Path $HOME '.local/share' }
$StateDir = Join-Path (Join-Path $stateBase 'AEGIS') 'self-factory'
$StateFile = Join-Path $StateDir 'state.json'

# --- Output and questions ---

function Write-Step([string]$Text) { Write-Host "`n== $Text ==" -ForegroundColor Cyan }
function Write-Ok([string]$Text) { Write-Host "  [OK]   $Text" -ForegroundColor Green }
function Write-Note([string]$Text) { Write-Host "  [WARN] $Text" -ForegroundColor Yellow }

$script:Problems = @()
function Add-Problem([string]$Text) {
    $script:Problems += $Text
    Write-Host "  [FAIL] $Text" -ForegroundColor Red
}

function Stop-Script([string]$Text) {
    Write-Host "`n[ERROR] $Text" -ForegroundColor Red
    exit 1
}

function Read-YesNo([string]$Question) {
    # Anything but a clear yes is a no.
    return ((Read-Host "$Question [y/N]") -match '^\s*(y|yes)\s*$')
}

function Read-Secret([string]$Prompt) {
    return (Read-Host $Prompt -AsSecureString)
}

function ConvertFrom-Secret($Secret) {
    if ($null -eq $Secret) { return '' }
    return (New-Object System.Net.NetworkCredential('', $Secret)).Password.Trim()
}

# --- Configuration: this process first, then .env ---

$DotEnv = @{}
$envFile = Join-Path $RepoRoot '.env'
if (Test-Path $envFile) {
    foreach ($line in (Get-Content $envFile)) {
        if ($line -match '^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=(.*)$') {
            $name = $Matches[1]
            $value = $Matches[2].Trim()
            if ($value -match '^"(.*)"$' -or $value -match "^'(.*)'$") { $value = $Matches[1] }
            $DotEnv[$name] = $value
        }
    }
}

function Get-Setting([string]$Name) {
    $v = [Environment]::GetEnvironmentVariable($Name)
    if ($v) { return $v }
    if ($DotEnv.ContainsKey($Name)) { return $DotEnv[$Name] }
    return ''
}

# --- Processes ---

function Invoke-WithEnv([hashtable]$Set, [string[]]$Remove, [scriptblock]$Body) {
    # A child inherits the environment of this process. Change it for the
    # moment of the start only, so that no key stays in the shell of the user.
    $before = @{}
    foreach ($n in (@($Set.Keys) + @($Remove))) {
        if ($n) { $before[$n] = [Environment]::GetEnvironmentVariable($n) }
    }
    try {
        foreach ($n in $Remove) { if ($n) { [Environment]::SetEnvironmentVariable($n, $null) } }
        foreach ($n in $Set.Keys) { [Environment]::SetEnvironmentVariable($n, [string]$Set[$n]) }
        & $Body
    } finally {
        foreach ($n in $before.Keys) { [Environment]::SetEnvironmentVariable($n, $before[$n]) }
    }
}

function Invoke-Native([string]$Command, [string[]]$Arguments) {
    # Windows PowerShell 5.1 turns stderr of a program into an error that stops
    # the script, unless errors may pass here.
    $ErrorActionPreference = 'Continue'
    $global:LASTEXITCODE = -1
    $out = @()
    try {
        $out = @(& $Command @Arguments 2>&1 | ForEach-Object { "$_" })
    } catch {
        $out = @($_.Exception.Message)
    }
    return [pscustomobject]@{ Code = $global:LASTEXITCODE; Output = ($out -join "`n").Trim() }
}

function Test-Program([string]$Name) { return [bool](Get-Command $Name -ErrorAction SilentlyContinue) }

function Read-State {
    if (-not (Test-Path $StateFile)) { return $null }
    try { return (Get-Content $StateFile -Raw | ConvertFrom-Json) } catch { return $null }
}

function Get-OwnProcess($State, [string]$Name) {
    # The start time tells our process from a later one with the same number.
    if ($null -eq $State -or $null -eq $State.$Name) { return $null }
    $p = Get-Process -Id ([int]$State.$Name.pid) -ErrorAction SilentlyContinue
    if ($null -eq $p) { return $null }
    try { $ticks = $p.StartTime.ToUniversalTime().Ticks } catch { return $null }
    if ([math]::Abs($ticks - [long]$State.$Name.started) -gt 20000000) { return $null }
    return $p
}

function Save-Process([string]$Name, $Process) {
    $all = @{}
    $old = Read-State
    foreach ($n in @('gateway', 'node')) { if ($old -and $old.$n) { $all[$n] = $old.$n } }
    $all[$Name] = @{ pid = $Process.Id; started = "$($Process.StartTime.ToUniversalTime().Ticks)" }
    $all | ConvertTo-Json -Depth 4 | Set-Content -Path $StateFile -Encoding ASCII
}

function Stop-Own {
    $state = Read-State
    foreach ($n in @('node', 'gateway')) {
        $p = Get-OwnProcess $state $n
        if ($p) {
            Stop-Process -Id $p.Id -Force
            $null = $p.WaitForExit(15000)
            Write-Ok "stopped the $n (pid $($p.Id))"
        } else {
            Write-Host "  no $n that this script started is running"
        }
    }
    if (Test-Path $StateFile) { Remove-Item $StateFile }
}

function Start-Background([string]$Name, [string]$Command, [string[]]$Arguments, [hashtable]$Set, [string[]]$Remove) {
    $log = Join-Path $StateDir "$Name.log"
    $out = Join-Path $StateDir "$Name.out.log"
    foreach ($f in @($log, $out)) {
        if (Test-Path $f) { Move-Item $f "$f.previous" -Force }
    }
    $start = @{
        FilePath               = $Command
        WorkingDirectory       = $RepoRoot
        RedirectStandardError  = $log
        RedirectStandardOutput = $out
        PassThru               = $true
    }
    if ($Arguments) { $start.ArgumentList = $Arguments }
    if ($OnWindows) { $start.WindowStyle = 'Hidden' }
    $p = Invoke-WithEnv $Set $Remove { Start-Process @start }
    $null = $p.Handle # keeps the exit code readable
    Save-Process $Name $p
    return $p
}

function Show-LogEnd([string]$Name) {
    foreach ($f in @("$Name.log", "$Name.out.log")) {
        $path = Join-Path $StateDir $f
        if (Test-Path $path) {
            Write-Host "  --- $path"
            Get-Content $path -Tail 15 | ForEach-Object { Write-Host "  $_" }
        }
    }
}

# --- Gateway API ---

$script:Token = ''

function Invoke-Api([string]$Method, [string]$Path, $Body) {
    # Returns Status and Data. Never throws for an answer of the gateway.
    $req = @{ Method = $Method; Uri = "$GatewayUrl$Path"; TimeoutSec = 30; UseBasicParsing = $true; Headers = @{} }
    if ($script:Token) { $req.Headers.Authorization = "Bearer $($script:Token)" }
    if ($null -ne $Body) {
        $req.ContentType = 'application/json'
        $req.Body = ($Body | ConvertTo-Json -Depth 10 -Compress)
    }
    try {
        return [pscustomobject]@{ Status = 200; Data = (Invoke-RestMethod @req); Error = '' }
    } catch {
        $status = 0
        if ($_.Exception.PSObject.Properties['Response'] -and $_.Exception.Response) { $status = [int]$_.Exception.Response.StatusCode }
        $text = $_.Exception.Message
        if ($_.ErrorDetails -and $_.ErrorDetails.Message) { $text = $_.ErrorDetails.Message }
        return [pscustomobject]@{ Status = $status; Data = $null; Error = $text }
    }
}

function Test-Gateway {
    $r = Invoke-Api 'GET' '/healthz' $null
    return ($r.Status -eq 200 -and "$($r.Data)".Trim() -eq 'ok')
}

function Get-Nodes {
    $r = Invoke-Api 'GET' '/api/v1/nodes' $null
    if ($r.Status -ne 200) { return @() }
    return @($r.Data.items | Where-Object { $_ })
}

function Wait-Until([string]$What, [int]$Seconds, $Process, [string]$Name, [scriptblock]$Probe) {
    Write-Host "  waiting for $What (at most $Seconds s)"
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if ($Process -and $Process.HasExited) {
            Show-LogEnd $Name
            Stop-Script "The $Name stopped by itself. The end of its log is above."
        }
        if (& $Probe) { return }
        Start-Sleep -Milliseconds 1000
    }
    if ($Process) { Show-LogEnd $Name }
    Stop-Script "$What did not happen within $Seconds seconds."
}

# --- Docker, the way the node uses it ---

function ConvertTo-DockerPath([string]$Path) {
    # As node-daemon/docker_path.mjs: C:\AEGIS is /mnt/c/AEGIS for the daemon.
    if ($OnWindows -and $Path -match '^([A-Za-z]):[\\/](.*)$') {
        return '/mnt/' + $Matches[1].ToLower() + '/' + $Matches[2].Replace('\', '/')
    }
    return $Path
}

function Invoke-RunDocker([string[]]$Arguments) {
    # As resolveDockerCommand in node-daemon/container.mjs.
    $raw = (Get-Setting 'AEGIS_DOCKER_CMD').Trim()
    if (-not $raw) { return (Invoke-Native 'docker' $Arguments) }
    $parts = @()
    if ($raw.StartsWith('[')) { try { $parts = @($raw | ConvertFrom-Json | ForEach-Object { "$_" }) } catch { $parts = @() } }
    if ($parts.Count -eq 0) { $parts = @($raw -split '\s+') }
    if ($parts.Count -ge 2 -and ($parts[0] -split '[\\/]')[-1] -match '^wsl(\.exe)?$') {
        $dash = [array]::IndexOf($parts, '--')
        if ($dash -gt 0) { $parts[$dash] = '--exec' }
    }
    $rest = @()
    if ($parts.Count -gt 1) { $rest = @($parts[1..($parts.Count - 1)]) }
    return (Invoke-Native $parts[0] ($rest + $Arguments))
}

# === Stop ===

if ($Stop -or $Restart) {
    Write-Step 'Stopping what this script started'
    Stop-Own
    if ($Stop) { exit 0 }
}

# === 1. Settings ===

$PgDsn = Get-Setting 'AEGIS_PG_DSN'
if (-not $PgDsn) { $PgDsn = Get-Setting 'DATABASE_URL' }
$RedisAddr = Get-Setting 'AEGIS_REDIS_ADDR'
$NatsUrl = Get-Setting 'AEGIS_NATS_URL'
if (-not $NatsUrl) { $NatsUrl = 'nats://127.0.0.1:4222' }
$OidcIssuer = Get-Setting 'AEGIS_OIDC_ISSUER'
$NodeToken = Get-Setting 'AEGIS_NODE_TOKEN'
$HttpAddr = Get-Setting 'AEGIS_GATEWAY_HTTP_ADDR'
$HasTls = [bool]((Get-Setting 'AEGIS_TLS_CERT_FILE') -and (Get-Setting 'AEGIS_TLS_KEY_FILE'))

if (-not $HttpAddr) {
    # The gateway listens on every address by default. Its development sign-in
    # uses a key that is in the public repository, so keep that one local.
    if ($OidcIssuer) { $HttpAddr = ':8443' } else { $HttpAddr = '127.0.0.1:8443' }
}
if (-not $GatewayUrl) {
    $scheme = 'http'
    if ($HasTls) { $scheme = 'https' }
    $GatewayUrl = "${scheme}://127.0.0.1:" + ($HttpAddr -split ':')[-1]
}
$GatewayUrl = $GatewayUrl.TrimEnd('/')
$TunnelUrl = ($GatewayUrl -replace '^http', 'ws') + '/aegis/v1/tunnel'

# Work items go to a folder beside the repository; keep the sessions there too.
# The default of the node, /var/data, is not the same place for Docker.
$Sessions = Get-Setting 'AEGIS_AGENT_SESSIONS'
if (-not $Sessions) {
    $Sessions = Join-Path (Split-Path $RepoRoot -Parent) ('.aegis-sessions-' + (Split-Path $RepoRoot -Leaf))
}

# === 2. Prerequisites ===

Write-Step "Checking the prerequisites ($RepoRoot)"

foreach ($f in @('go.mod', 'cmd/gatewayd/main.go', 'node-daemon/daemon.mjs')) {
    if (-not (Test-Path (Join-Path $RepoRoot $f))) { Stop-Script "$RepoRoot is not the AEGIS repository: $f is missing." }
}

if (-not (Test-Program 'git')) { Add-Problem 'git is not on PATH. The node needs it to make a copy for each work item.' }

$haveNode = $false
if (Test-Program 'node') {
    $v = (Invoke-Native 'node' @('--version')).Output
    if ($v -match '^v(\d+)' -and [int]$Matches[1] -ge 22) { $haveNode = $true; Write-Ok "Node.js $v" }
    else { Add-Problem "Node.js 22 or newer is needed, found '$v'." }
} else { Add-Problem 'node is not on PATH.' }
if (-not (Test-Path (Join-Path $RepoRoot 'node-daemon/node_modules/ws'))) {
    Add-Problem 'The packages of the node are missing. Run: npm ci --prefix node-daemon'
}

$dockerUp = $false
if (-not (Test-Program 'docker')) {
    Add-Problem 'docker is not on PATH. The node calls it to look for the image.'
} else {
    $r = Invoke-Native 'docker' @('version', '--format', '{{.Server.Version}}')
    if ($r.Code -eq 0) { $dockerUp = $true; Write-Ok "Docker $($r.Output)" }
    else { Add-Problem "Docker does not answer. If it runs in WSL, start WSL and set DOCKER_HOST. It said: $($r.Output)" }
}
$imageReady = $false
if ($dockerUp) {
    $imageReady = (Invoke-Native 'docker' @('image', 'inspect', '--format', '{{.Id}}', $WorkerImage)).Code -eq 0
    if (-not $imageReady -and -not $CheckOnly -and (Read-YesNo "  The image $WorkerImage is missing. Build it now? This can take many minutes.")) {
        Push-Location $RepoRoot
        try {
            $ErrorActionPreference = 'Continue'
            if ((Invoke-Native 'docker' @('image', 'inspect', '--format', '{{.Id}}', $BaseImage)).Code -ne 0) {
                & docker build -f docker/Dockerfile.aegis-worker -t $BaseImage . | Out-Host
            }
            & docker build -f docker/Dockerfile.aegis-worker-dev -t $WorkerImage . | Out-Host
        } finally { $ErrorActionPreference = 'Stop'; Pop-Location }
        $imageReady = (Invoke-Native 'docker' @('image', 'inspect', '--format', '{{.Id}}', $WorkerImage)).Code -eq 0
    }
    if ($imageReady) { Write-Ok "image $WorkerImage" }
    else { Add-Problem "The image $WorkerImage is missing. Build both images as docs/runbooks/self-factory.md says." }
}
if ($imageReady) {
    # --mount fails when the source is missing; -v would create an empty folder.
    $src = ConvertTo-DockerPath $RepoRoot
    $r = Invoke-RunDocker @('run', '--rm', '--network=none', '--entrypoint=ls', '--mount', "type=bind,source=$src,target=/w,readonly", $WorkerImage, '/w/go.mod')
    if ($r.Code -eq 0 -and $r.Output -match '/w/go\.mod') {
        Write-Ok "Docker sees the repository at $src"
        New-Item -ItemType Directory -Force -Path $Sessions | Out-Null
        $probe = 'write-check-' + [guid]::NewGuid().ToString('N')
        $dst = ConvertTo-DockerPath (Resolve-Path $Sessions).ProviderPath
        $r = Invoke-RunDocker @('run', '--rm', '--network=none', '--entrypoint=touch', '--mount', "type=bind,source=$dst,target=/w", $WorkerImage, "/w/$probe")
        $file = Join-Path $Sessions $probe
        if ($r.Code -eq 0 -and (Test-Path $file)) { Write-Ok "a container can write to $dst" }
        else { Add-Problem "A container cannot write to $dst. Agents could not work. Docker said: $($r.Output)" }
        if (Test-Path $file) { Remove-Item $file }
    } elseif ($r.Code -eq 0) {
        Add-Problem 'Docker ran a container, but its output was lost. Set AEGIS_DOCKER_CMD, for example to: wsl -d Ubuntu-24.04 -- docker'
    } else {
        Add-Problem "Docker does not see the repository at $src. Drive C has to be at /mnt/c where the Docker daemon runs. Docker said: $($r.Output)"
    }
}

if (-not $PgDsn) { Add-Problem 'AEGIS_PG_DSN is not set, in the environment or in .env. Factories need Postgres.' }
if (-not $RedisAddr) { Add-Problem 'AEGIS_REDIS_ADDR is not set, in the environment or in .env (host:port).' }
if ($OidcIssuer -and -not $NodeToken) { Add-Problem 'AEGIS_NODE_TOKEN is not set. Without it the gateway refuses every node.' }

if ($haveNode) {
    $set = @{ AEGIS_WORKSPACE_SRC = $RepoRoot; AEGIS_NATS_URL = $NatsUrl; AEGIS_REDIS_ADDR = $RedisAddr; AEGIS_PG_DSN = $PgDsn }
    $r = Invoke-WithEnv $set @() { Invoke-Native 'node' @((Join-Path $RepoRoot 'node-daemon/healthcheck.mjs')) }
    $check = ''
    $seen = 0
    foreach ($line in ($r.Output -split "`r?`n")) {
        if ($line -match '^(PASS|FAIL)\s+(\S+)') {
            $check = $Matches[2]
            $seen++
            if ($Matches[1] -eq 'PASS') { Write-Ok $check }
        } elseif ($line -match '^\s+!\s+(.*)$') {
            # The node writes the staged files itself when the first run starts.
            if ($check -eq 'claude-staging-readable') { if ($Matches[1] -notmatch 'ENOENT') { Write-Note "${check}: $($Matches[1])" } }
            else { Add-Problem "${check}: $($Matches[1])" }
        }
    }
    if ($seen -eq 0) { Add-Problem "node-daemon/healthcheck.mjs did not run: $($r.Output)" }
}

function Get-MissingMigrations {
    # Returns $null when it cannot tell.
    $psql = 'psql'
    if (-not (Test-Program 'psql')) {
        $found = @(Get-Item 'C:\Program Files\PostgreSQL\*\bin\psql.exe' -ErrorAction SilentlyContinue)
        if ($found.Count -eq 0) { return $null }
        $psql = $found[-1].FullName
    }
    $u = $null
    if ($PgDsn -notmatch '^postgres(ql)?://' -or -not [Uri]::TryCreate($PgDsn, [UriKind]::Absolute, [ref]$u)) { return $null }
    # In the environment, because the command line of a process is public.
    $user, $pass = $u.UserInfo -split ':', 2
    $set = @{ PGHOST = $u.Host; PGDATABASE = [Uri]::UnescapeDataString($u.AbsolutePath.Trim('/')); PGCONNECT_TIMEOUT = '10' }
    if ($u.Port -gt 0) { $set.PGPORT = "$($u.Port)" }
    if ($user) { $set.PGUSER = [Uri]::UnescapeDataString($user) }
    if ($pass) { $set.PGPASSWORD = [Uri]::UnescapeDataString($pass) }
    if ($u.Query -match '[?&]sslmode=([a-z-]+)') { $set.PGSSLMODE = $Matches[1] }
    $r = Invoke-WithEnv $set @() { Invoke-Native $psql @('-w', '-X', '-t', '-A', '-c', 'SELECT filename FROM schema_migrations') }
    if ($r.Code -ne 0) { return $null }
    $applied = @($r.Output -split "`r?`n" | ForEach-Object { $_.Trim() })
    $files = @(Get-ChildItem (Join-Path $RepoRoot 'db/migrations') -Filter '*.sql' -File | Where-Object { $_.Name -match '^\d{4}_' })
    return , @($files | ForEach-Object { $_.Name } | Where-Object { $applied -notcontains $_ } | Sort-Object)
}
if ($PgDsn) {
    $missing = Get-MissingMigrations
    if ($null -eq $missing) { Write-Note 'could not read schema_migrations with psql. Check by hand that every migration has run.' }
    elseif ($missing.Count -gt 0) { Add-Problem "Migrations that have not run: $($missing -join ', '). Run db/migrations/run.sh first." }
    else { Write-Ok 'every migration has run' }
}

$GatewayBin = Join-Path $RepoRoot 'gatewayd.exe'
if (-not $OnWindows) { $GatewayBin = Join-Path $RepoRoot 'gatewayd' }
$go = 'go'
if (-not (Test-Program 'go') -and (Test-Path 'C:\go\bin\go.exe')) { $go = 'C:\go\bin\go.exe' }
if (Test-Path $GatewayBin) {
    Write-Ok "gateway: $GatewayBin"
    if (Test-Program $go) {
        $built = (Invoke-Native $go @('version', '-m', $GatewayBin)).Output
        $head = (Invoke-Native 'git' @('-C', $RepoRoot, 'rev-parse', 'HEAD')).Output
        if ($built -match 'vcs\.revision=([0-9a-f]{40})' -and $Matches[1] -ne $head) {
            Write-Note "it was built from $($Matches[1].Substring(0, 9)), and the repository is at $($head.Substring(0, 9))"
        }
    }
} elseif (-not (Test-Program $go)) {
    Add-Problem "$GatewayBin is missing, and Go is not installed to build it."
}

if ($script:Problems.Count -gt 0) {
    Write-Host "`nNothing was started. $($script:Problems.Count) problem(s) to solve first:" -ForegroundColor Red
    foreach ($p in $script:Problems) { Write-Host "  - $p" }
    exit 1
}
if ($CheckOnly) { Write-Host "`nAll prerequisites are met. Nothing was started." -ForegroundColor Green; exit 0 }

# === 3. What runs already ===

Write-Step 'Looking for what runs already'
New-Item -ItemType Directory -Force -Path $StateDir | Out-Null
$state = Read-State
$gateway = Get-OwnProcess $state 'gateway'
$node = Get-OwnProcess $state 'node'
$startGateway = $true
if (Test-Gateway) {
    if ($gateway) {
        Write-Ok "the gateway of this script runs (pid $($gateway.Id))"
    } elseif ($UseRunningGateway) {
        Write-Note 'using a gateway that this script did not start. It needs AEGIS_GITHUB_TOKEN to open pull requests,'
        Write-Note 'and it must accept run events (TLS on NATS, or the development setting). This cannot be seen from here.'
    } else {
        Stop-Script ("Something else answers at $GatewayUrl. This script does not stop what it did not start. " +
            "Stop that gateway and run this again, or pass -UseRunningGateway if it has AEGIS_GITHUB_TOKEN and accepts run events.")
    }
    $startGateway = $false
} elseif ($gateway) {
    Stop-Script "The gateway of this script runs (pid $($gateway.Id)) but does not answer at $GatewayUrl. Run this again with -Restart."
} else { Write-Host '  no gateway' }
$startNode = ($null -eq $node)
if ($node) { Write-Ok "the node of this script runs (pid $($node.Id))" } else { Write-Host '  no node of this script' }

# === 4. Questions, before anything starts ===

$gatewaySet = @{}
$devAuth = (Get-Setting 'AEGIS_DEV_AUTH') -eq '1'
if ($startGateway) {
    if (-not $OidcIssuer -and -not $devAuth) {
        Write-Step 'Sign-in'
        Write-Host @"
  No sign-in service is configured (AEGIS_OIDC_ISSUER), so the gateway only
  starts with AEGIS_DEV_AUTH=1. Then every program on this machine can act as
  administrator of AEGIS. The gateway will listen on $HttpAddr.
"@
        if (-not (Read-YesNo '  Start with AEGIS_DEV_AUTH=1?')) { Stop-Script 'Nothing was started. Set AEGIS_OIDC_ISSUER, then run this again.' }
        $devAuth = $true
    }
    if (-not $OidcIssuer -and $HttpAddr -notmatch '^(127\.|localhost:|\[::1\])') {
        Write-Note "AEGIS_GATEWAY_HTTP_ADDR=$HttpAddr is open to the network, and the development sign-in uses a public key."
        Write-Note 'Whoever reaches this port can be administrator. Prefer 127.0.0.1:8443.'
    }

    # As IsTrustedNatsBus in cmd/gateway/nats_consumer.go.
    $natsTls = $NatsUrl -match '^tls://'
    $natsLogin = $NatsUrl -match '^[a-z]+://[^/@:]+(:[^/@]*)?@'
    foreach ($pair in @(@('AEGIS_NATS_CLIENT_CERT', 'AEGIS_NATS_CLIENT_KEY'), @('AEGIS_TLS_CLIENT_CERT', 'AEGIS_TLS_CLIENT_KEY'))) {
        if ((Get-Setting $pair[0]) -and (Get-Setting $pair[1])) { $natsLogin = $true }
    }
    if ($natsTls -and $natsLogin) {
        Write-Ok 'NATS uses TLS and a login'
    } else {
        Write-Step 'NATS without TLS and a login'
        Write-Host @"
  The gateway learns from NATS that a step of the factory finished, and how. It
  ignores those messages on a bus that anybody can write to, and then every step
  of the factory ends in a timeout.

  AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1 makes it believe them anyway. The risk: whoever
  reaches this NATS server, a program on this machine or a computer on the
  network, can
    - fake the result of a step, such as "the tests passed" or "review approved",
      so that a bad change gets a draft pull request that looks checked;
    - read the prompts, the code in them and the tokens of the runs.
  You still review and merge every pull request yourself.

  Only accept this if NATS is closed to the network. The safe way is TLS and a
  password: deploy/nats/README.md.
"@
        if ($OnWindows -and $NatsUrl -match ':(\d+)/?$' -and (Test-Program 'Get-NetTCPConnection')) {
            $open = @(Get-NetTCPConnection -LocalPort ([int]$Matches[1]) -State Listen -ErrorAction SilentlyContinue |
                Where-Object { $_.LocalAddress -notmatch '^(127\.|::1$)' } | ForEach-Object { $_.LocalAddress } | Sort-Object -Unique)
            if ($open.Count -gt 0) { Write-Note "NATS listens on $($open -join ', '): other computers may reach it." }
        }
        if (-not (Read-YesNo '  Accept this risk and set AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1?')) {
            Stop-Script 'Nothing was started: without this the factory cannot work on this NATS. Set up TLS (deploy/nats/README.md), then run this again.'
        }
        if ($OidcIssuer -and -not $devAuth) {
            Write-Note 'the gateway accepts that setting only together with AEGIS_DEV_AUTH=1, which will be set too.'
            Write-Note 'With it, the gateway falls back to the insecure development sign-in when the sign-in service is down.'
            if (-not (Read-YesNo '  Set AEGIS_DEV_AUTH=1 as well?')) { Stop-Script 'Nothing was started.' }
            $devAuth = $true
        }
        $gatewaySet.AEGIS_DEV_ALLOW_PLAINTEXT_TAP = '1'
    }
}

if ($startGateway -or $startNode) {
    Write-Step 'Keys (nothing is shown while you type, and nothing is saved)'
}
if ($startGateway) {
    if (Get-Setting 'AEGIS_GITHUB_TOKEN') {
        Write-Ok 'AEGIS_GITHUB_TOKEN is configured already'
        $gatewaySet.AEGIS_GITHUB_TOKEN = Get-Setting 'AEGIS_GITHUB_TOKEN'
    } elseif ((Get-Setting 'AEGIS_GITHUB_APP_ID') -and (Get-Setting 'AEGIS_GITHUB_INSTALLATION_ID')) {
        Write-Ok 'a GitHub App is configured already'
    } else {
        Write-Host "  A fine-grained token for $Repository only: Contents and Pull requests (read and"
        Write-Host '  write), Issues, Actions and Checks (read). Only the gateway gets it.'
        $gatewaySet.AEGIS_GITHUB_TOKEN = ConvertFrom-Secret (Read-Secret '  GitHub token')
        if (-not $gatewaySet.AEGIS_GITHUB_TOKEN) { Stop-Script 'Nothing was started: without a GitHub token the factory cannot open pull requests.' }
    }
    if ($gatewaySet.AEGIS_GITHUB_TOKEN) {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        try {
            $null = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repository" -TimeoutSec 20 -UseBasicParsing `
                -Headers @{ Authorization = "Bearer $($gatewaySet.AEGIS_GITHUB_TOKEN)"; 'User-Agent' = 'aegis-setup' }
            Write-Ok "GitHub accepts the token (its permissions are not checked)"
        } catch {
            $status = 0
            if ($_.Exception.PSObject.Properties['Response'] -and $_.Exception.Response) { $status = [int]$_.Exception.Response.StatusCode }
            if ($status -eq 401) { Stop-Script 'Nothing was started: GitHub refuses this token (401).' }
            Write-Note "could not check the token with GitHub (status $status)"
        }
    }
}

$nodeSet = @{}
if ($startNode) {
    # Claude writes, Codex reviews; the template names both engines.
    if ((Get-Setting 'ANTHROPIC_API_KEY') -or (Get-Setting 'ANTHROPIC_AUTH_TOKEN')) {
        Write-Ok 'the key of Claude is configured already'
    } else {
        $claudeHome = Get-Setting 'AEGIS_CLAUDE_HOST_HOME'
        if (-not $claudeHome) { $claudeHome = Join-Path $HOME '.claude' }
        $hasLogin = Test-Path (Join-Path $claudeHome '.credentials.json')
        $prompt = '  Anthropic API key (Claude writes the changes)'
        if ($hasLogin) { $prompt = '  Anthropic API key (Enter: use the Claude login of this Windows user)' }
        $key = ConvertFrom-Secret (Read-Secret $prompt)
        if ($key) { $nodeSet.ANTHROPIC_API_KEY = $key }
        elseif (-not $hasLogin) { Stop-Script 'Nothing was started: Claude has neither a key nor a login on this machine.' }
    }
    if (Get-Setting 'CODEX_API_KEY') {
        Write-Ok 'the key of Codex is configured already'
    } elseif (Get-Setting 'OPENAI_API_KEY') {
        # "codex exec" documents CODEX_API_KEY only.
        $nodeSet.CODEX_API_KEY = Get-Setting 'OPENAI_API_KEY'
        Write-Ok 'using OPENAI_API_KEY for Codex'
    } else {
        # The login of Codex on this machine is not given to containers.
        $nodeSet.CODEX_API_KEY = ConvertFrom-Secret (Read-Secret '  OpenAI API key (Codex reviews the changes)')
        if (-not $nodeSet.CODEX_API_KEY) { Stop-Script 'Nothing was started: without a key for Codex no change can be reviewed.' }
    }
}

# === 5. Start ===

if ($startGateway) {
    Write-Step 'Starting the gateway'
    if (-not (Test-Path $GatewayBin)) {
        Write-Host "  building $GatewayBin"
        $r = Invoke-Native $go @('-C', $RepoRoot, 'build', '-o', $GatewayBin, './cmd/gatewayd')
        if ($r.Code -ne 0) { Stop-Script "The build failed: $($r.Output)" }
    }
    $set = @{}
    foreach ($n in $DotEnv.Keys) { $set[$n] = Get-Setting $n }
    $set.AEGIS_PG_DSN = $PgDsn
    $set.AEGIS_REDIS_ADDR = $RedisAddr
    $set.AEGIS_NATS_URL = $NatsUrl
    $set.AEGIS_GATEWAY_HTTP_ADDR = $HttpAddr
    if ($devAuth) { $set.AEGIS_DEV_AUTH = '1' }
    foreach ($n in $gatewaySet.Keys) { $set[$n] = $gatewaySet[$n] }
    $gateway = Start-Background 'gateway' $GatewayBin @() $set @()
    Wait-Until 'the gateway to answer' 90 $gateway 'gateway' { Test-Gateway }
    Write-Ok "the gateway runs at $GatewayUrl (pid $($gateway.Id))"
    $log = Join-Path $StateDir 'gateway.log'
    Wait-Until 'the gateway to follow the runs' 30 $gateway 'gateway' {
        [bool](Select-String -Path $log -Pattern 'nats_consumer: .*run-event tap' -Quiet)
    }
    if (Select-String -Path $log -Pattern 'run-event tap DISABLED' -SimpleMatch -Quiet) {
        Stop-Script "The gateway ignores run events, so no step of a factory would ever finish. See $log."
    }
    Write-Ok 'the gateway accepts run events'
}

# A token for the API of the gateway.
$r = Invoke-Api 'POST' '/api/dev-auth/token' $null
if ($r.Status -eq 200 -and $r.Data.token) {
    $script:Token = $r.Data.token
} else {
    Write-Host '  Development sign-in is off. Paste a bearer token of a person who is administrator.'
    $script:Token = ConvertFrom-Secret (Read-Secret '  Bearer token')
    if (-not $script:Token) { Stop-Script 'Without a token the factory cannot be set up. What was started keeps running.' }
}
$r = Invoke-Api 'GET' '/api/v1/factory-templates' $null
if ($r.Status -ne 200) { Stop-Script "The gateway does not offer factories (status $($r.Status)): $($r.Error)" }
if (@($r.Data.items | Where-Object { $_.id -eq $Alias }).Count -eq 0) {
    Stop-Script "This gateway is too old: it has no template $Alias. Keep the old gatewayd.exe under another name, build a new one, and run this with -Restart."
}

if ($startNode) {
    Write-Step 'Starting the node'
    # One that ended just now still counts as connected for half a minute.
    if (@(Get-Nodes | Where-Object { $_.id -eq $NodeId -and $_.online }).Count -gt 0) {
        Wait-Until "another node named $NodeId to disconnect (if it does not, stop it or pass another -NodeId)" 45 $null '' {
            @(Get-Nodes | Where-Object { $_.id -eq $NodeId -and $_.online }).Count -eq 0
        }
    }
    $set = @{}
    foreach ($n in $DotEnv.Keys) { $set[$n] = Get-Setting $n }
    foreach ($n in $nodeSet.Keys) { $set[$n] = $nodeSet[$n] }
    $set.AEGIS_NATS_URL = $NatsUrl
    $set.AEGIS_GATEWAY_WSS_URL = $TunnelUrl
    $set.AEGIS_WORKSPACE_SRC = $RepoRoot
    $set.AEGIS_WORKER_IMAGE = $WorkerImage
    $set.AEGIS_AGENT_SESSIONS = $Sessions
    $set.AEGIS_ENGINE = 'claude'
    $set.AEGIS_RUNNER_LABELS = 'engine:claude,engine:codex,docker,linux,isolation:container'
    # What only the gateway may have.
    $only = '^(AEGIS_(GITHUB|FACTORY_GITHUB|PG|REDIS|SLACK|LINEAR|JIRA|GITLAB|ADO|TEAMS|SMTP|WEBHOOK|INTEGRATION|F18|F21|METRICS|WORKLOAD_JWT|RUN_TOKEN|PREVIEW|EMBED|RERANK|KNOWLEDGE|ROUTER)(_|$)|AEGIS_DEV_|DATABASE_URL$|PGPASSWORD$)'
    $names = @($set.Keys) + @([Environment]::GetEnvironmentVariables().Keys)
    $remove = @($names | Where-Object { $_ -match $only } | Sort-Object -Unique)
    foreach ($n in $remove) { $set.Remove($n) }
    $node = Start-Background 'node' (Get-Command node -CommandType Application | Select-Object -First 1).Source `
        @('node-daemon/daemon.mjs', "--node-id=$NodeId") $set $remove
}
Wait-Until "the node $NodeId to register" 60 $node 'node' {
    @(Get-Nodes | Where-Object { $_.id -eq $NodeId -and $_.online }).Count -gt 0
}
# A second node with the same name ends at once, while the first one is connected.
if ($startNode) { Start-Sleep -Seconds 3 }
if ($node.HasExited) {
    Show-LogEnd 'node'
    Stop-Script "The node stopped by itself. The end of its log is above. If another node is named $NodeId, stop it or pass another -NodeId."
}
Write-Ok "the node $NodeId is connected (pid $($node.Id))"

foreach ($n in (Get-Nodes)) {
    if ($n.id -eq $NodeId) {
        if (-not $n.active) { Write-Note 'the node is on standby: set it to active in the Console, under Nodes' }
        continue
    }
    $engines = @($n.labels | Where-Object { $_ -like 'engine:*' })
    if ($n.online -and ($engines.Count -eq 0 -or $engines -contains 'engine:claude' -or $engines -contains 'engine:codex')) {
        Write-Note "the node $($n.id) can get work of this factory too. It needs the same image and workspace"
        Write-Note "(AEGIS_WORKER_IMAGE=$WorkerImage, AEGIS_WORKSPACE_SRC=$RepoRoot); otherwise stop it."
    }
}

# === 6. The factory ===

Write-Step "The factory $Alias"

function Find-Factory {
    $cursor = ''
    do {
        $path = "/api/v1/factories?workspace_id=$([Uri]::EscapeDataString($Workspace))&limit=100"
        if ($cursor) { $path += '&cursor=' + [Uri]::EscapeDataString($cursor) }
        $r = Invoke-Api 'GET' $path $null
        if ($r.Status -ne 200) { Stop-Script "Cannot list the factories (status $($r.Status)): $($r.Error)" }
        foreach ($f in @($r.Data.items)) { if ($f -and $f.alias -eq $Alias) { return $f } }
        $cursor = ''
        if ($r.Data.PSObject.Properties['next_cursor']) { $cursor = $r.Data.next_cursor }
    } while ($cursor)
    return $null
}

function Read-Login {
    $login = $GitHubLogin
    while ($true) {
        if (-not $login) { $login = Read-Host '  GitHub login of the person who gives work (label aegis) and reviews' }
        $login = "$login".Trim().TrimStart('@')
        if ($login -match '^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$') { return $login }
        Write-Host "  '$login' is not a GitHub login."
        $login = ''
    }
}

$factory = Find-Factory
$created = $false
$login = ''
if ($factory) {
    Write-Ok "it exists already ($($factory.id)) and is not created again"
    if ($factory.paused) { Write-Note 'it is paused, and stays so' }
} else {
    # Ask first: a factory must not be there without its limits.
    $login = Read-Login
    $r = Invoke-Api 'POST' '/api/v1/factories' @{
        workspace_id = $Workspace; name = $Alias; alias = $Alias
        source = 'managed'; template = $Alias; repository = $Repository
    }
    if ($r.Status -eq 200) { $factory = $r.Data.factory; $created = $true }
    elseif ($r.Status -eq 409) { $factory = Find-Factory } # somebody was faster
    if (-not $factory) { Stop-Script "The factory was not created (status $($r.Status)): $($r.Error)" }
    if ($created) { Write-Ok "created ($($factory.id))" }
}

$autonomy = "/api/v1/factories/$($factory.id)/autonomy"
$r = Invoke-Api 'GET' $autonomy $null
$now = $null
if ($r.Status -eq 200) { $now = $r.Data.settings }
elseif (-not $created) { Stop-Script "Cannot read the limits (status $($r.Status)): $($r.Error)" }

$assigners = @()
$reviewers = @()
if ($now) { $assigners = @($now.assigners | Where-Object { $_ }); $reviewers = @($now.reviewers | Where-Object { $_ }) }
if ($GitHubLogin -or $assigners.Count -eq 0 -or $reviewers.Count -eq 0) {
    if (-not $login) { $login = Read-Login }
    if ($assigners -notcontains $login) { $assigners += $login }
    if ($reviewers -notcontains $login) { $reviewers += $login }
}
# Keep what somebody set for the time when auto-accept is on.
$acceptance = @{ auto = $false }
if ($now -and $now.acceptance) {
    foreach ($n in @('sources', 'paths')) { $acceptance[$n] = @($now.acceptance.$n | Where-Object { $_ }) }
    foreach ($n in @('max_risk', 'max_open', 'max_total', 'expires_at')) { $acceptance[$n] = $now.acceptance.$n }
}

$changes = @()
if ($now) {
    if ([double]$now.daily_limit_usd -ne $DailyLimitUsd) { $changes += "daily limit: $($now.daily_limit_usd) -> $DailyLimitUsd USD (0 means no limit)" }
    if ([int]$now.max_open_prs -ne $MaxOpenPrs) { $changes += "open pull requests: $($now.max_open_prs) -> $MaxOpenPrs" }
    if ($now.acceptance -and $now.acceptance.auto) { $changes += 'auto-accept: on -> off' }
    if ((@($now.assigners) -join ',') -ne ($assigners -join ',')) { $changes += "assigners: $(@($now.assigners) -join ', ') -> $($assigners -join ', ')" }
    if ((@($now.reviewers) -join ',') -ne ($reviewers -join ',')) { $changes += "reviewers: $(@($now.reviewers) -join ', ') -> $($reviewers -join ', ')" }
}
$write = $created -or $changes.Count -gt 0
if ($write -and -not $created) {
    Write-Host '  The settings differ:'
    foreach ($c in $changes) { Write-Host "    $c" }
    $write = Read-YesNo '  Change them?'
    if (-not $write) { Write-Note 'the settings stay as they are' }
}
if ($write) {
    $r = Invoke-Api 'PUT' $autonomy @{
        assigners = $assigners; reviewers = $reviewers
        daily_limit_usd = $DailyLimitUsd; max_open_prs = $MaxOpenPrs; acceptance = $acceptance
    }
    if ($r.Status -ne 200) {
        $why = "status $($r.Status): $($r.Error)"
        if ($created) {
            # Without limits it could spend without end.
            $p = Invoke-Api 'POST' "/api/v1/factories/$($factory.id)/pause" @{ reason = 'its limits could not be set' }
            if ($p.Status -eq 200) { Stop-Script "The limits were not saved ($why). The new factory is paused. Run this again, then resume it in the Console." }
            Stop-Script "The limits were not saved ($why), and the new factory could NOT be paused. Stop everything now: run this with -Stop."
        }
        Stop-Script "The limits were not saved ($why)."
    }
}
$r = Invoke-Api 'GET' $autonomy $null
if ($r.Status -ne 200) { Stop-Script "Cannot read the limits back (status $($r.Status)): $($r.Error)" }
$now = $r.Data.settings
$auto = 'off'
if ($now.acceptance -and $now.acceptance.auto) { $auto = 'ON' }

Write-Step 'Done'
Write-Host "  Console:            $GatewayUrl/admin"
Write-Host "  Factory:            $Alias ($($factory.id))"
Write-Host "  Daily limit:        $($now.daily_limit_usd) USD (day in UTC; a run that is going on can pass it)"
Write-Host "  Open pull requests: at most $($now.max_open_prs)"
Write-Host "  Auto-accept:        $auto"
Write-Host "  Assigners:          $(@($now.assigners) -join ', ')"
Write-Host "  Reviewers:          $(@($now.reviewers) -join ', ')"
Write-Host "  Logs:               $StateDir"
Write-Host "  Stop:               scripts\start-self-factory.ps1 -Stop"
exit 0
