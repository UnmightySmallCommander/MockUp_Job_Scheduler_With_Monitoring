# delayed-kill.ps1 — force-kill a worker after a delay, without watching a clock.
#
#   .\scripts\delayed-kill.ps1 -TargetPid 12345 -WaitForWorkerHealthy w2
#
# Run this in a fifth terminal right after starting the workers and loadgen.
#
# WHY -WaitForWorkerHealthy EXISTS
#
# Run 1 requires that w2's injected heartbeat failure is fully over before w3
# is killed. If they overlap, two of three workers are silent at once, the
# fleet ratio reaches 0.67, and the correlated-silence veto fires across a
# sample set that has nothing to do with correlated failure.
#
# Counting seconds from when you happened to press enter is fragile, because
# the injection is timed from w2's FIRST HEARTBEAT and not from your clock.
# So instead of arithmetic, this asks the database: it waits until the named
# worker's heartbeat is fresh again, and only then starts the kill countdown.
# Nothing to line up by hand.

param(
    # PID of the process to kill. Get it from the listing this script prints.
    [Parameter(Mandatory = $true)][int]$TargetPid,

    # Wait until this worker's heartbeat is fresh before counting down.
    # Leave empty to skip the check and just wait out the delay.
    [string]$WaitForWorkerHealthy = "",

    # Seconds to wait after the health check passes.
    [int]$DelaySeconds = 180,

    # Label written to the event log, so the analysis can be cross-checked
    # against what actually happened rather than what was intended.
    [string]$Label = "force-kill",

    [string]$Container = "pii-test-postgres",
    [string]$Database = "mydb_two"
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path "results")) { New-Item -ItemType Directory -Path "results" | Out-Null }

function Write-Event($text) {
    $stamp = (Get-Date).ToUniversalTime().ToString("o")
    $line = "$stamp  $text"
    Add-Content -Path "results\event-log.txt" -Value $line
    Write-Host $line -ForegroundColor Cyan
}

# --- confirm the target exists before committing to anything ----------------

$proc = Get-Process -Id $TargetPid -ErrorAction SilentlyContinue
if (-not $proc) {
    Write-Host "No process with PID $TargetPid. Current go-run processes:" -ForegroundColor Red
    Get-Process | Where-Object { $_.Path -like "*go-build*" -and $_.Path -notlike "*loadgen*" } |
        Sort-Object StartTime | Format-Table Id, StartTime, Path
    exit 1
}
Write-Host "Target: PID $TargetPid, started $($proc.StartTime.ToString('HH:mm:ss'))"

# --- wait for the named worker to be healthy again --------------------------

if ($WaitForWorkerHealthy -ne "") {
    Write-Host "Waiting for $WaitForWorkerHealthy's heartbeat to be fresh (under 30s old)..."
    $sql = "SELECT COALESCE(round(extract(epoch FROM now() - max(occurred_at)))::int, 9999) FROM worker_heartbeats WHERE worker_id = '$WaitForWorkerHealthy';"
    while ($true) {
        $raw = docker exec -i $Container psql -U postgres -d $Database -t -A -c $sql 2>$null
        $age = 9999
        if ($raw -and [int]::TryParse($raw.Trim(), [ref]$age)) { }
        if ($age -lt 30) {
            Write-Host "  $WaitForWorkerHealthy heartbeat is ${age}s old — healthy."
            break
        }
        Write-Host -NoNewline "`r  $WaitForWorkerHealthy heartbeat ${age}s old, still waiting...   "
        Start-Sleep -Seconds 5
    }
    Write-Event "$WaitForWorkerHealthy recovered, starting kill countdown"
}

# --- countdown --------------------------------------------------------------

$fireAt = (Get-Date).AddSeconds($DelaySeconds)
Write-Host "Killing PID $TargetPid at $($fireAt.ToString('HH:mm:ss'))"
while ((Get-Date) -lt $fireAt) {
    $left = [int]($fireAt - (Get-Date)).TotalSeconds
    Write-Host -NoNewline "`r  $left s remaining     "
    Start-Sleep -Seconds 1
}
Write-Host ""

# --- the kill ---------------------------------------------------------------
#
# -Force skips deferred functions, so MarkStopped never runs and stopped_at
# stays NULL. That is the difference between a death and a shutdown, and
# killcheck.sql excludes any worker whose stopped_at is set.

Stop-Process -Id $TargetPid -Force
Write-Event "$Label pid=$TargetPid"

Write-Host ""
Write-Host "Done. Confirm it counts as a death, not a shutdown:" -ForegroundColor Yellow
Write-Host "  docker exec -i $Container psql -U postgres -d $Database -c `"SELECT worker_id, started_at, stopped_at FROM workers WHERE component_type='Worker' ORDER BY started_at;`""
Write-Host "stopped_at must be EMPTY for the killed worker."
