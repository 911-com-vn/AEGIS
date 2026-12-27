param(
    [switch]$ApplyMigrations,
    [switch]$Analyze,
    [switch]$CheckOnly
)

$ErrorActionPreference = 'Stop'

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
Set-Location $repoRoot

function Test-DuplicateMigrations {
    $files = Get-ChildItem -Path (Join-Path $repoRoot 'db\migrations') -Filter '*.sql' -File |
        Where-Object { $_.Name -match '^(\d{4})_.+\.sql$' }
    $groups = $files | Group-Object { $_.Name.Substring(0, 4) } |
        Where-Object { $_.Count -gt 1 -and $_.Name -ne '0015' }
    if ($groups) {
        Write-Host '[ERROR] Duplicate migration prefix(es) detected:' -ForegroundColor Red
        foreach ($g in $groups) {
            foreach ($f in $g.Group) {
                Write-Host "  db/migrations/$($f.Name)" -ForegroundColor Red
            }
        }
        return $false
    }
    return $true
}

function Test-OnlyGitNexusStatsDiff {
    param([string]$FilePath)
    $diff = (cmd /c "git diff -U0 -- ""$FilePath"" 2>nul") -join "`n"
    if (-not $diff) { return $false }
    $changedLines = $diff -split "`n" | Where-Object { $_ -match '^(\+|-)(?!(\+\+|--))' }
    if ($changedLines.Count -eq 0) { return $false }
    $nonStats = $changedLines | Where-Object {
        $_ -notmatch 'This project is indexed by GitNexus as \*\*AEGIS\*\*' -and
        $_ -notmatch '^(\+|-)\s*$'
    }
    return ($nonStats.Count -eq 0)
}

Write-Host "== AEGIS Local Sync ($repoRoot) ==" -ForegroundColor Cyan

# 1. Inspect working tree
$statusLines = & git status --porcelain --untracked-files=no
if ($statusLines) {
    $blocking = @()
    foreach ($line in $statusLines) {
        $path = $line.Substring(3).Trim()
        if (($path -eq 'AGENTS.md' -or $path -eq 'CLAUDE.md') -and (Test-OnlyGitNexusStatsDiff -FilePath $path)) {
            Write-Host "[WARN] $path has only GitNexus stats churn (run 'git restore $path' to keep PRs clean)." -ForegroundColor Yellow
        } else {
            $blocking += $line
        }
    }
    if ($blocking.Count -gt 0 -and -not $CheckOnly) {
        Write-Host '[ERROR] Tracked files have uncommitted changes. Commit, stash, or use a sibling worktree first:' -ForegroundColor Red
        $blocking | ForEach-Object { Write-Host "  $_" }
        exit 1
    }
}

# 2. Check current branch
$branch = (& git rev-parse --abbrev-ref HEAD).Trim()
Write-Host "Branch: $branch"
if ($branch -ne 'main' -and -not $CheckOnly) {
    Write-Host "[ERROR] Expected branch 'main' to pull origin/main (currently on '$branch')." -ForegroundColor Red
    exit 1
}

# 3. Fetch origin (wrap via cmd /c to avoid PS 5.1 stderr NativeCommandError)
Write-Host 'Fetching origin...' -ForegroundColor Cyan
cmd /c "git fetch origin --prune 2>&1" | Out-Host
if ($LASTEXITCODE -ne 0) {
    Write-Host '[ERROR] git fetch origin failed.' -ForegroundColor Red
    exit $LASTEXITCODE
}

# Report remote claude/* branches status
$claudeBranches = & git branch -r --list 'origin/claude/*'
if ($claudeBranches) {
    Write-Host 'Remote Claude branches:' -ForegroundColor Cyan
    foreach ($cb in $claudeBranches) {
        $name = $cb.Trim()
        cmd /c "git merge-base --is-ancestor $name origin/main >nul 2>&1"
        if ($LASTEXITCODE -eq 0) {
            Write-Host "  [MERGED] $name (safe to delete on GitHub)" -ForegroundColor DarkGray
        } else {
            $ahead = (& git rev-list --count "origin/main..$name").Trim()
            Write-Host "  [OPEN]   $name ($ahead commit(s) ahead of origin/main)" -ForegroundColor Yellow
        }
    }
}

$before = (& git rev-parse HEAD).Trim()
$remoteHead = (& git rev-parse origin/main).Trim()
$behind = (& git rev-list --count "$before..origin/main").Trim()
$aheadLocal = (& git rev-list --count "origin/main..$before").Trim()
Write-Host "Sync state: local ahead=$aheadLocal, behind=$behind"

if ($CheckOnly) {
    if (-not (Test-DuplicateMigrations)) { exit 1 }
    if ([int]$behind -gt 0) {
        Write-Host "Changed files on origin/main:" -ForegroundColor Cyan
        & git diff --name-only "$before..origin/main" | ForEach-Object { Write-Host "  $_" }
    }
    exit 0
}

if ([int]$aheadLocal -gt 0) {
    Write-Host '[ERROR] Local main has commits not on origin/main. Move them to a local/* branch and open a PR instead of pushing straight to main.' -ForegroundColor Red
    exit 1
}

if ([int]$behind -eq 0) {
    Write-Host 'Already up to date with origin/main.' -ForegroundColor Green
    if (-not (Test-DuplicateMigrations)) { exit 1 }
    if ($Analyze) {
        cmd /c "npx gitnexus analyze 2>&1" | Out-Host
    }
    exit 0
}

# 4. Fast-forward pull
cmd /c "git pull --ff-only origin main 2>&1" | Out-Host
if ($LASTEXITCODE -ne 0) {
    Write-Host '[ERROR] Fast-forward pull failed.' -ForegroundColor Red
    exit $LASTEXITCODE
}
$after = (& git rev-parse HEAD).Trim()
Write-Host "Updated: $($before.Substring(0,7)) -> $($after.Substring(0,7))" -ForegroundColor Green

if (-not (Test-DuplicateMigrations)) { exit 1 }

# 5. Classify changed paths
$changed = @(& git diff --name-only "$before..$after")
$newMigrations = @(& git diff --name-only --diff-filter=A "$before..$after" -- 'db/migrations/*.sql' | Sort-Object)
$uiChanged = @($changed | Where-Object { $_ -like 'admin-console/*' })
$goChanged = @($changed | Where-Object { $_ -like 'cmd/*' -or $_ -like 'internal/*' -or $_ -eq 'go.mod' -or $_ -eq 'go.sum' })
$nodeChanged = @($changed | Where-Object { $_ -like 'node-daemon/*' })

Write-Host "`n== Follow-up Actions ==" -ForegroundColor Cyan

if ($newMigrations.Count -gt 0) {
    Write-Host "[DB] New migration(s) detected:" -ForegroundColor Yellow
    foreach ($m in $newMigrations) {
        $fullPath = Join-Path $repoRoot $m
        $sha = (Get-FileHash $fullPath -Algorithm SHA256).Hash.ToLower()
        $ver = ([System.IO.Path]::GetFileName($m)).Substring(0, 4)
        Write-Host "  $m (version=$ver, sha256=$sha)"
    }
    if ($ApplyMigrations) {
        $psql = 'C:\Program Files\PostgreSQL\18\bin\psql.exe'
        if (-not (Test-Path $psql)) {
            Write-Host "[ERROR] psql not found at $psql" -ForegroundColor Red
            exit 1
        }
        $dsn = ''
        $envFile = Join-Path $repoRoot '.env'
        if (Test-Path $envFile) {
            Get-Content $envFile | ForEach-Object {
                if ($_ -match '^\s*(DATABASE_URL|AEGIS_PG_DSN)=(.*)$') { $dsn = $Matches[2].Trim() }
            }
        }
        if (-not $dsn) {
            Write-Host '[ERROR] DATABASE_URL / AEGIS_PG_DSN not found in .env' -ForegroundColor Red
            exit 1
        }
        $env:PGPASSFILE = [Environment]::GetEnvironmentVariable('PGPASSFILE', 'User')
        $env:PGCLIENTENCODING = 'UTF8'
        $testDsn = $dsn -replace '/aegis(\?|$)', '/aegis_test$1'
        foreach ($m in $newMigrations) {
            $fullPath = Join-Path $repoRoot $m
            $sha = (Get-FileHash $fullPath -Algorithm SHA256).Hash.ToLower()
            $fname = [System.IO.Path]::GetFileName($m)
            $ver = $fname.Substring(0, 4)
            Write-Host "Applying $m to aegis..." -ForegroundColor Cyan
            & $psql "$dsn" -v ON_ERROR_STOP=1 -f "$fullPath"
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
            & $psql "$dsn" -v ON_ERROR_STOP=1 -c "INSERT INTO schema_migrations (version, filename, checksum, applied_at) VALUES ('$ver', '$fname', '$sha', NOW()) ON CONFLICT (filename) DO NOTHING;"
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
            if ($testDsn -ne $dsn) {
                Write-Host "Applying $m to aegis_test..." -ForegroundColor Cyan
                & $psql "$testDsn" -f "$fullPath" 2>&1 | Out-Host
                & $psql "$testDsn" -c "INSERT INTO schema_migrations (version, filename, checksum, applied_at) VALUES ('$ver', '$fname', '$sha', NOW()) ON CONFLICT (filename) DO NOTHING;" 2>&1 | Out-Host
            }
        }
        Write-Host '[DB] Migrations applied and recorded in schema_migrations.' -ForegroundColor Green
    } else {
        Write-Host '  Re-run with -ApplyMigrations to apply to local Postgres (aegis & aegis_test).' -ForegroundColor DarkGray
    }
}

if ($uiChanged.Count -gt 0) {
    Write-Host "[UI] admin-console/ changed ($($uiChanged.Count) file(s)):" -ForegroundColor Yellow
    Write-Host '  npm --prefix admin-console run build:embed'
}

if ($goChanged.Count -gt 0) {
    Write-Host "[GO] cmd/ or internal/ changed ($($goChanged.Count) file(s)):" -ForegroundColor Yellow
    Write-Host '  & "c:\go\bin\go.exe" build -o gatewayd-new.exe ./cmd/gatewayd'
    Write-Host '  Then stop gatewayd.exe, move gatewayd-new.exe -> gatewayd.exe, and restart.'
}

if ($nodeChanged.Count -gt 0) {
    Write-Host "[NODE] node-daemon/ changed ($($nodeChanged.Count) file(s)):" -ForegroundColor Yellow
    Write-Host '  Restart affected daemons: node_claude_01, node_codex_01, node_agy_01, node_opencode_01'
}

if ($Analyze) {
    Write-Host "`nRefreshing GitNexus index..." -ForegroundColor Cyan
    cmd /c "npx gitnexus analyze 2>&1" | Out-Host
} else {
    Write-Host "`n[INDEX] Remember to run: npx gitnexus analyze (or pass -Analyze)" -ForegroundColor DarkGray
}
