# Non-destructive AEGIS production environment readiness check (never prints secret values).
param([string]$EnvFile = ".env")

$vars = @{}
if (Test-Path $EnvFile) {
  Get-Content $EnvFile | ForEach-Object {
    if ($_ -match '^\s*([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
      $vars[$Matches[1]] = $Matches[2].Trim()
    }
  }
}

function Get-Val([string]$name) {
  $envVal = [Environment]::GetEnvironmentVariable($name)
  if ($envVal) { return $envVal }
  if ($vars.ContainsKey($name)) { return $vars[$name] }
  return ""
}

$required = @(
  'AEGIS_PG_DSN',
  'AEGIS_REDIS_ADDR',
  'AEGIS_NATS_URL',
  'AEGIS_NODE_TOKEN',
  'AEGIS_TLS_CERT_FILE',
  'AEGIS_TLS_KEY_FILE',
  'AEGIS_TLS_CLIENT_CA_FILE',
  'AEGIS_WORKLOAD_JWT_KEY',
  'AEGIS_PREVIEW_TICKET_SECRET',
  'AEGIS_METRICS_TOKEN',
  'AEGIS_MCP_URL'
)
$recommended = @(
  'AEGIS_TLS_CLIENT_CRL_FILE',
  'AEGIS_EMBED_URL',
  'AEGIS_ARTIFACT_S3_BUCKET',
  'AEGIS_GITHUB_APP_ID',
  'AEGIS_ROUTER_CLASSIFIER_URL'
)

$missingReq = 0
Write-Output "== Required production env vars =="
foreach ($k in $required) {
  $v = Get-Val $k
  if ([string]::IsNullOrWhiteSpace($v)) {
    Write-Output "  [MISSING] $k"
    $missingReq++
  } else {
    $note = ""
    if ($k -eq 'AEGIS_NATS_URL' -and $v -notmatch '^tls://') { $note = " (WARN: expected tls://)" }
    Write-Output "  [OK]      $k$note"
  }
}

Write-Output "`n== Recommended optional env vars =="
foreach ($k in $recommended) {
  $v = Get-Val $k
  if ([string]::IsNullOrWhiteSpace($v)) {
    Write-Output "  [UNSET]   $k"
  } else {
    Write-Output "  [OK]      $k"
  }
}

if ($missingReq -gt 0) {
  Write-Output "`nResult: $missingReq required variable(s) missing."
  exit 1
}
Write-Output "`nResult: All required production variables are set."
