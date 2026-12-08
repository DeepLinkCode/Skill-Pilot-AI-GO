# Pre-demo smoke check: verifies the running app and the repository are ready to record and submit.
# Usage: pwsh scripts/predemo.ps1 [-BaseUrl https://skillpilot-ai.d1d.me] [-SkipTests]
param([string]$BaseUrl = 'http://localhost:8080', [switch]$SkipTests)
$ErrorActionPreference = 'Continue'
$root = git rev-parse --show-toplevel
Set-Location $root
$fail = 0
function Check($name, [scriptblock]$test) {
    try { $ok = & $test } catch { $ok = $false }
    if ($ok) { Write-Host "OK    $name" } else { Write-Host "FAIL  $name"; $script:fail++ }
}

Check "health at $BaseUrl" {
    $h = Invoke-RestMethod -Uri "$BaseUrl/healthz" -TimeoutSec 10
    $h.status -eq 'ok' -and $h.database -eq 'ok'
}
Check 'security headers (CSP, nosniff, frame-ancestors)' {
    $r = Invoke-WebRequest -Uri "$BaseUrl/login" -UseBasicParsing -TimeoutSec 10
    $csp = $r.Headers['Content-Security-Policy']
    ($csp -match "script-src 'self'") -and ($csp -match "frame-ancestors 'none'") -and $r.Headers['X-Content-Type-Options'] -eq 'nosniff'
}
Check 'unknown share token is 404' {
    try { Invoke-WebRequest -Uri "$BaseUrl/share/$('A' * 43)" -UseBasicParsing -TimeoutSec 10 | Out-Null; $false }
    catch { $_.Exception.Response.StatusCode.value__ -eq 404 }
}
Check '.env is not tracked' { -not (git ls-files .env) }
Check 'no .env value in tracked files' {
    $leaks = 0
    if (Test-Path .env) {
        Get-Content .env | Where-Object { $_ -match '^(LLM_API_KEY|AUTH0_CLIENT_SECRET|SESSION_SECRET|AUTH0_CLIENT_ID)=(.{8,})$' } | ForEach-Object {
            git grep -q -F -- $Matches[2].Trim(); if ($LASTEXITCODE -eq 0) { $leaks++ }
        }
    }
    $leaks -eq 0
}
Check 'worklog links' { & "$root/scripts/verify-worklog.ps1" *> $null; $LASTEXITCODE -eq 0 }
Check 'working tree clean' { -not (git status --porcelain) }
if (-not $SkipTests) {
    $env:REQUIRE_DB = '1'
    Check 'go vet' { go vet ./... 2>$null; $LASTEXITCODE -eq 0 }
    Check 'go test (REQUIRE_DB=1)' { go test ./... *> $null; $LASTEXITCODE -eq 0 }
    Check 'agent evaluation scorecard' { go run ./cmd/agenteval *> $null; $LASTEXITCODE -eq 0 }
}
if ($fail -gt 0) { Write-Host "$fail check(s) failed"; exit 1 }
Write-Host 'Ready to record.'
