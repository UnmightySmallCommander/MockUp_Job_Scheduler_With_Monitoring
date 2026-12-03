# delayed-pause.ps1 — pause a container for a fixed window, then resume it.
#
#   Run 3, Postgres:  .\scripts\delayed-pause.ps1 -Container pii-test-postgres
#   Run 4, Redis:     .\scripts\delayed-pause.ps1 -Container pii-test-redis
#
# Run this in a fifth terminal right after starting the workers and loadgen.
# It waits, pauses, holds, resumes, and writes both instants to the event log
# so the analysis can be aligned against what actually happened.
#
# WHY THE HOLD IS 180 SECONDS BY DEFAULT
#
# GATE 1 surfaces a message only after 120 s of idle. A pause shorter than that
# never opens the gate, so no recovery is attempted and there is no stampede to
# measure on resume. 180 s clears it with margin.
#
# WHAT TO EXPECT DURING A POSTGRES PAUSE
#
# No samples are written at all — collection needs the database. Those sweeps
# appear in signal-samples.jsonl as "kind":"degraded" records carrying the
# Redis half, which is the only record of the window. Copy that file into
# results\ before the next run overwrites it.
#
# A Redis pause is different: Postgres stays up, so the sample table records
# the whole window and consumer_seen goes false rather than values climbing.

param(
    [Parameter(Mandatory = $true)][string]$Container,

    # Seconds to wait before pausing, from when this script starts.
    [int]$DelaySeconds = 180,

    # How long to hold the pause. Must exceed 120 s for Postgres — see above.
    [int]$HoldSeconds = 180
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path "results")) { New-Item -ItemType Directory -Path "results" | Out-Null }

function Write-Event($text) {
    $stamp = (Get-Date).ToUniversalTime().ToString("o")
    $line = "$stamp  $text"
    Add-Content -Path "results\event-log.txt" -Value $line
    Write-Host $line -ForegroundColor Cyan
}

function Wait-Until($fireAt, $what) {
    Write-Host "$what at $($fireAt.ToString('HH:mm:ss'))"
    while ((Get-Date) -lt $fireAt) {
        $left = [int]($fireAt - (Get-Date)).TotalSeconds
        Write-Host -NoNewline "`r  $left s remaining     "
        Start-Sleep -Seconds 1
    }
    Write-Host ""
}

# --- confirm the container is actually running ------------------------------

$state = (docker inspect -f '{{.State.Status}}' $Container 2>$null)
if ($LASTEXITCODE -ne 0 -or -not $state) {
    Write-Host "Container '$Container' not found. Running containers:" -ForegroundColor Red
    docker ps --format "table {{.Names}}\t{{.Status}}"
    exit 1
}
if ($state.Trim() -ne "running") {
    Write-Host "Container '$Container' is '$state', not running." -ForegroundColor Red
    exit 1
}

if ($HoldSeconds -lt 130 -and $Container -like "*postgres*") {
    Write-Host "WARNING: a hold under ~130 s never opens GATE 1, so there will be no stampede to measure." -ForegroundColor Yellow
}

# --- pause ------------------------------------------------------------------

Wait-Until (Get-Date).AddSeconds($DelaySeconds) "Pausing $Container"
docker pause $Container | Out-Null
Write-Event "PAUSE  $Container"

# --- hold -------------------------------------------------------------------
#
# Resumption runs in a finally block: a Ctrl+C here would otherwise leave the
# database paused and every process in the run wedged against it.

try {
    Wait-Until (Get-Date).AddSeconds($HoldSeconds) "Resuming $Container"
}
finally {
    docker unpause $Container | Out-Null
    Write-Event "UNPAUSE  $Container"
}

Write-Host ""
Write-Host "Let the run continue at least 5 more minutes." -ForegroundColor Yellow
Write-Host "The recoveries that matter happen AFTER resume, not during the pause."
if ($Container -like "*postgres*") {
    Write-Host ""
    Write-Host "Then, before the next run wipes it:" -ForegroundColor Yellow
    Write-Host "  Copy-Item signal-samples.jsonl results\run3-sink.jsonl"
}
