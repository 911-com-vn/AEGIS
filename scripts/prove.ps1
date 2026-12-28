<#
.SYNOPSIS
AEGIS Red-Before / Green-After Prove Harness (Windows PowerShell)
Proves a new/modified test FAILS on the merge-base and PASSES on HEAD.
#>
param(
    [Parameter(Mandatory = $true)][string]$TestCmd,
    [string]$SuiteCmd = "",
    [string]$TestFiles = "",
    [string]$BaseRef = "origin/main"
)

$ErrorActionPreference = "Stop"
$baseSha = (git merge-base $BaseRef HEAD 2>$null)
if (-not $baseSha) { $baseSha = (git rev-parse HEAD~1) }
$baseSha = $baseSha.Trim()

$tmpWt = Join-Path ([System.IO.Path]::GetTempPath()) ("aegis-prove-" + [System.Guid]::NewGuid().ToString("N").Substring(0, 8))
try {
    git worktree add --detach $tmpWt $baseSha | Out-Null

    if (-not $TestFiles) {
        $changed = git diff --name-only $baseSha HEAD
        $matched = $changed | Where-Object { $_ -match '(_test\.go|\.test\.[cm]?[jt]sx?$|\.spec\.[cm]?[jt]sx?$|_test\.py$|tests/)' }
        $TestFiles = ($matched -join ",")
    }
    if (-not $TestFiles) {
        Write-Error "REFUSED: no new or modified test files found between $baseSha and HEAD"
        exit 1
    }

    foreach ($f in ($TestFiles -split ",")) {
        $f = $f.Trim()
        if ($f -and (Test-Path $f)) {
            $dst = Join-Path $tmpWt $f
            $dstDir = Split-Path -Parent $dst
            if (-not (Test-Path $dstDir)) { New-Item -ItemType Directory -Path $dstDir -Force | Out-Null }
            Copy-Item -Path $f -Destination $dst -Force
        }
    }

    Write-Host "[prove] Step 1/3: Running test on OLD code ($baseSha) - MUST FAIL..."
    Push-Location $tmpWt
    try {
        cmd /c $TestCmd
        $beforeRc = $LASTEXITCODE
    } finally {
        Pop-Location
    }
    if ($beforeRc -eq 0) {
        Write-Error "REFUSED: lazy_test_passed_on_base (test passed on $baseSha without your fix!)"
        exit 1
    }
    Write-Host "[prove] Step 1/3 OK: failed as expected on base (exit=$beforeRc)."

    Write-Host "[prove] Step 2/3: Running test on NEW code (HEAD) - MUST PASS..."
    cmd /c $TestCmd
    if ($LASTEXITCODE -ne 0) {
        Write-Error "REFUSED: test failed on HEAD (exit=$LASTEXITCODE)"
        exit 1
    }
    Write-Host "[prove] Step 2/3 OK: passed on HEAD."

    if ($SuiteCmd) {
        Write-Host "[prove] Step 3/3: Running full regression suite..."
        cmd /c $SuiteCmd
        if ($LASTEXITCODE -ne 0) {
            Write-Error "REFUSED: full regression suite failed (exit=$LASTEXITCODE)"
            exit 1
        }
        Write-Host "[prove] Step 3/3 OK: full suite passed."
    }

    Write-Host "PROVED: red before ($beforeRc), green after (0)."
    exit 0
} finally {
    git worktree remove --force $tmpWt 2>$null | Out-Null
    if (Test-Path $tmpWt) { Remove-Item -Recurse -Force $tmpWt -ErrorAction SilentlyContinue }
}
