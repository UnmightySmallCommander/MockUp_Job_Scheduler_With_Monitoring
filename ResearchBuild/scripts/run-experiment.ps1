# run-experiment.ps1 - drive a whole experiment run end to end.
#
#   .\scripts\run-experiment.ps1 -Prepare        wipe and verify, before starting terminals
#   .\scripts\run-experiment.ps1 -Run 1          do the run, save everything, shout when done
#
# WHAT YOU STILL DO BY HAND
#
#   1. .\scripts\run-experiment.ps1 -Prepare
#   2. start the four terminals (it prints the exact commands, including the
#      injector variables when the run needs them)
#   3. .\scripts\run-experiment.ps1 -Run N
#
# Everything after that is automatic: load generation, the timed kill or pause,
# the cooldown, every analysis script, the CSV exports, and a noise at the end.
#
# WHY IT IDENTIFIES WORKERS THE WAY IT DOES
#
# Picking a worker's process by start order breaks the moment you launch the
# terminals in a different sequence, and the failure is silent - you kill w1
# believing it is w3 and the run is quietly meaningless. So instead each
# go-run process is matched to a worker row by comparing its start time against
# workers.started_at. The database already knows which worker is which; this
# just asks it.

[CmdletBinding(DefaultParameterSetName = "Run")]
param(
    [Parameter(ParameterSetName = "Prepare", Mandatory = $true)]
    [switch]$Prepare,

    [Parameter(ParameterSetName = "Run", Mandatory = $true)]
    [ValidateRange(1, 5)]
    [int]$Run,

    # Skip the experiment and only run the analysis and exports against
    # whatever is already in the database. For salvaging a run whose analysis
    # step failed, without repeating twenty minutes of load.
    [Parameter(ParameterSetName = "Run")]
    [switch]$AnalyseOnly,

    # Minutes to keep observing after the timed action. The corpse has to be
    # sampled, and GATE 1 needs 120s before any recovery is even attempted.
    [int]$CooldownMinutes = 5,

    # Skip the "is this right?" pause. For when you have done it before.
    [switch]$Yes,

    # Also throw up a message box at the end, for when you have wandered off.
    [switch]$Popup,

    [string]$PgContainer = "pii-test-postgres",
    [string]$RedisContainer = "pii-test-redis",
    [string]$Database = "mydb_two"
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

# ---------------------------------------------------------------------------
# Run definitions. One row per run; everything else is driven from these.
# ---------------------------------------------------------------------------

$RUNS = @{
    1 = @{
        Name     = "scoring run - injection then kill"
        Rate     = 8;  Duration = "15m"; Seed = 800
        Action   = "kill-one"
        Injected = "w2"       # which worker carries the heartbeat injection
        KillWho  = "w3"
        Scripts  = @("scorecheck", "killcheck", "latencycheck")
        Note     = "w2 is injected (AT=60 FOR=360). The kill waits for w2 to recover first."
    }
    2 = @{
        Name     = "two of three dead - the veto's 0.67 point"
        Rate     = 8;  Duration = "10m"; Seed = 801
        Action   = "kill-two"
        Injected = ""
        KillWho  = "w2,w3"
        Scripts  = @("scorecheck", "vetocheck", "killcheck", "latencycheck")
        Note     = "No injection. Both kills fire together, 180s in."
    }
    3 = @{
        Name     = "Postgres pause - resume stampede, veto's 1.00 point"
        Rate     = 10; Duration = "10m"; Seed = 802
        Action   = "pause-postgres"
        Injected = ""
        KillWho  = ""
        Scripts  = @("scorecheck", "pausecheck", "vetocheck")
        Note     = "No samples exist during the pause; the JSONL mirror is the only record."
    }
    4 = @{
        Name     = "Redis pause - the method's own worst case"
        Rate     = 10; Duration = "10m"; Seed = 803
        Action   = "pause-redis"
        Injected = ""
        KillWho  = ""
        Scripts  = @("scorecheck", "redischeck")
        Note     = "Postgres stays up, so the whole window is recorded."
    }
    5 = @{
        Name     = "concurrency sweep - set MAX_CONCURRENCY yourself first"
        Rate     = 6;  Duration = "10m"; Seed = 804
        Action   = "none"
        Injected = ""
        KillWho  = ""
        Scripts  = @("scorecheck", "gatecheck")
        Note     = "Run four times at MAX_CONCURRENCY 1, 2, 4, 8, wiping between."
    }
}

# ---------------------------------------------------------------------------
# Small helpers
# ---------------------------------------------------------------------------

function Ensure-Results {
    if (-not (Test-Path "results")) { New-Item -ItemType Directory -Path "results" | Out-Null }
}

function Write-Event($text) {
    Ensure-Results
    $stamp = (Get-Date).ToUniversalTime().ToString("o")
    Add-Content -Path "results\event-log.txt" -Value "$stamp  $text"
    Write-Host "$stamp  $text" -ForegroundColor Cyan
}

function Say($text, $colour = "White") { Write-Host $text -ForegroundColor $colour }

function Rule { Write-Host ("-" * 76) -ForegroundColor DarkGray }

# One scalar out of Postgres. Returns $null when it cannot be read, which the
# callers treat as "unknown" rather than as zero.
function Psql-Scalar($sql) {
    $out = docker exec -i $PgContainer psql -U postgres -d $Database -t -A -c $sql 2>$null
    if ($LASTEXITCODE -ne 0 -or $null -eq $out) { return $null }
    return ($out | Out-String).Trim()
}

function Psql-Table($sql) {
    docker exec -i $PgContainer psql -U postgres -d $Database -c $sql
}

# Run a .sql file and capture everything, including NOTICEs.
#
# psql writes NOTICE lines to stderr, and under $ErrorActionPreference = Stop
# PowerShell promotes any native stderr output to a TERMINATING error. A
# harmless "table does not exist, skipping" from DROP TABLE IF EXISTS would
# therefore abort the whole run. Two defences: silence notices at the source,
# and drop to Continue for the duration of the call.
function Invoke-SqlFile($path, $out) {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $sql = "SET client_min_messages = warning;`n" + (Get-Content $path -Raw)
        $sql | docker exec -i $PgContainer psql -U postgres -d $Database 2>&1 |
            Out-File -FilePath $out -Encoding utf8
    } finally {
        $ErrorActionPreference = $prev
    }
}

function Container-Running($name) {
    $state = docker inspect -f '{{.State.Status}}' $name 2>$null
    return ($LASTEXITCODE -eq 0 -and $state -and $state.Trim() -eq "running")
}

function Countdown($seconds, $what) {
    $fireAt = (Get-Date).AddSeconds($seconds)
    Say "$what at $($fireAt.ToString('HH:mm:ss'))" "Yellow"
    while ((Get-Date) -lt $fireAt) {
        $left = [int]($fireAt - (Get-Date)).TotalSeconds
        Write-Host -NoNewline "`r    $left s remaining        "
        Start-Sleep -Seconds 1
    }
    Write-Host ""
}

# ---------------------------------------------------------------------------
# Matching processes to workers, via the database rather than by start order
# ---------------------------------------------------------------------------

function Resolve-WorkerPids {
    $procs = @(Get-Process | Where-Object {
        $_.Path -like "*go-build*" -and $_.Path -notlike "*loadgen*"
    })
    if ($procs.Count -eq 0) { throw "No go-run processes found. Are the terminals started?" }

    $raw = Psql-Scalar "SELECT string_agg(worker_id || '=' || to_char(started_at AT TIME ZONE 'UTC','YYYY-MM-DD HH24:MI:SS'), '|') FROM (SELECT DISTINCT ON (worker_id) worker_id, started_at FROM workers WHERE component_type = 'Worker' AND deleted_at IS NULL AND stopped_at IS NULL ORDER BY worker_id, started_at DESC) t;"
    if (-not $raw) { throw "Could not read the workers table. Is Postgres up and are the workers registered yet?" }

    $map = @{}
    foreach ($pair in $raw.Split("|")) {
        if ($pair -notmatch "=") { continue }
        $id, $ts = $pair.Split("=", 2)
        $started = [datetime]::ParseExact($ts, "yyyy-MM-dd HH:mm:ss", $null)
        $startedUtc = [datetime]::SpecifyKind($started, [DateTimeKind]::Utc)

        # nearest process by start time; the two should agree within seconds
        $best = $null; $bestGap = [double]::MaxValue
        foreach ($p in $procs) {
            $gap = [math]::Abs(($p.StartTime.ToUniversalTime() - $startedUtc).TotalSeconds)
            if ($gap -lt $bestGap) { $bestGap = $gap; $best = $p }
        }
        if ($best -and $bestGap -lt 90) {
            $map[$id] = @{ Pid = $best.Id; Gap = [math]::Round($bestGap, 1) }
        } else {
            $map[$id] = @{ Pid = $null; Gap = $bestGap }
        }
    }
    return $map
}

function Wait-InjectionOver($workerId, $maxWaitMinutes = 25) {
    # TWO conditions, and the second one alone is not enough.
    #
    # Checking only "is the heartbeat fresh" passes instantly when called
    # before the injection has started, which is the normal case: the injector
    # fires 60s after the worker's first heartbeat, and this script usually
    # starts sooner than that. The countdown then runs THROUGH the injection
    # and the kill lands inside it - two workers silent at once, which is the
    # exact condition the gap exists to avoid.
    #
    # So wait for evidence the injection actually happened (a gap in this
    # worker's heartbeats longer than a minute) AND for it to be over (the
    # newest heartbeat is fresh).
    Say "Waiting for $workerId's injection to start and finish..." "Yellow"
    $giveUp = (Get-Date).AddMinutes($maxWaitMinutes)
    $sql = "SELECT COALESCE((SELECT round(extract(epoch FROM max(gap)))::int FROM (SELECT occurred_at - lag(occurred_at) OVER (ORDER BY occurred_at) AS gap FROM worker_heartbeats WHERE worker_id = '$workerId') g), 0)::text || ',' || COALESCE((SELECT round(extract(epoch FROM now() - max(occurred_at)))::int FROM worker_heartbeats WHERE worker_id = '$workerId'), 9999)::text;"
    while ((Get-Date) -lt $giveUp) {
        $v = Psql-Scalar $sql
        $maxGap = 0; $age = 9999
        if ($v -and $v.Contains(",")) {
            $parts = $v.Split(",")
            [void][int]::TryParse($parts[0], [ref]$maxGap)
            [void][int]::TryParse($parts[1], [ref]$age)
        }
        if ($maxGap -gt 60 -and $age -lt 30) {
            Write-Host ""
            Say "  $workerId had a ${maxGap}s heartbeat gap and is now ${age}s fresh - injection over." "Green"
            return
        }
        Write-Host -NoNewline "`r    $workerId max gap ${maxGap}s, current age ${age}s...        "
        Start-Sleep -Seconds 5
    }
    throw "$workerId's injection never completed within $maxWaitMinutes minutes. Was the injector armed in its window?"
}

# ---------------------------------------------------------------------------
# -Prepare
# ---------------------------------------------------------------------------

if ($Prepare) {
    Rule
    Say "PREPARE - wiping both stores" "Cyan"
    Rule

    foreach ($c in @($PgContainer, $RedisContainer)) {
        if (-not (Container-Running $c)) { throw "Container '$c' is not running." }
    }

    $live = @(Get-Process | Where-Object { $_.Path -like "*go-build*" })
    if ($live.Count -gt 0) {
        Say "These go-run processes are still up. Stop them first - wiping under a running worker leaves rows it re-creates:" "Red"
        $live | Sort-Object StartTime | Format-Table Id, StartTime, Path
        exit 1
    }

    Get-Content scripts\wipe.sql -Raw | docker exec -i $PgContainer psql -U postgres -d $Database | Out-Null
    docker exec -i $RedisContainer redis-cli FLUSHALL | Out-Null
    Remove-Item signal-samples.jsonl -ErrorAction SilentlyContinue

    Rule
    Say "Verifying empty:" "Cyan"
    Psql-Table "SELECT (SELECT count(*) FROM worker_signal_samples) AS samples, (SELECT count(*) FROM attempts) AS attempts, (SELECT count(*) FROM event_envelopes) AS events, (SELECT count(*) FROM worker_heartbeats) AS heartbeats, (SELECT count(*) FROM workers) AS workers;"
    Say "redis keys: $(docker exec -i $RedisContainer redis-cli DBSIZE)"
    Rule
    Say "All zeros? Then start the four terminals:" "Green"
    Write-Host ""
    Write-Host '  $env:ROLE="api,scheduler,reclaimer,monitor"; go run .'
    Write-Host '  $env:ROLE="worker"; $env:WORKER_ID="w1"; go run .'
    Write-Host '  $env:ROLE="worker"; $env:WORKER_ID="w3"; go run .'
    Write-Host '  $env:ROLE="worker"; $env:WORKER_ID="w2"; go run .'
    Write-Host ""
    Say "For Run 1 only, w2's window needs the injector BEFORE go run .:" "Yellow"
    Write-Host '  $env:INJECT_HB_FAIL_WORKER="w2"; $env:INJECT_HB_FAIL_AT_SECONDS="60"; $env:INJECT_HB_FAIL_FOR_SECONDS="360"'
    Write-Host ""
    Say "For any other run, clear it or the injection fires when you do not want it:" "Yellow"
    Write-Host '  Remove-Item Env:INJECT_HB_FAIL_WORKER -ErrorAction SilentlyContinue'
    Write-Host ""
    Say "Then run it, e.g.:  .\scripts\run-experiment.ps1 -Run 1" "Green"
    exit 0
}

# ---------------------------------------------------------------------------
# -Run N
# ---------------------------------------------------------------------------

$cfg = $RUNS[$Run]
$tag = "run$Run"
Ensure-Results

Rule
Say "RUN $Run - $($cfg.Name)" "Cyan"
Rule
Say "  load      rate $($cfg.Rate)/min, duration $($cfg.Duration), seed $($cfg.Seed)"
Say "  action    $($cfg.Action)"
Say "  cooldown  $CooldownMinutes min after the action"
Say "  note      $($cfg.Note)" "DarkGray"
Rule

# --- preflight --------------------------------------------------------------

foreach ($c in @($PgContainer, $RedisContainer)) {
    if (-not (Container-Running $c)) { throw "Container '$c' is not running." }
}

$existing = Psql-Scalar "SELECT count(*) FROM worker_signal_samples;"
if ($existing -and [int]$existing -gt 0) {
    Say "NOTE: worker_signal_samples already has $existing rows." "Yellow"
    Say "A few dozen is normal - the sweep runs from the moment the terminals start," "Yellow"
    Say "which is usually a minute or two before this script. Hundreds means a previous" "Yellow"
    Say "run was not wiped, and that is the problem below." "Yellow"
    Say "Mixing two runs in one table breaks scorecheck's alive/dead labelling: a worker" "Red"
    Say "killed in an earlier run that heartbeats in this one is labelled ALIVE for its" "Red"
    Say "entire dead period, and every number in Q3 is wrong without looking wrong." "Red"
    if (-not $Yes) {
        $a = Read-Host "Continue anyway? (type YES)"
        if ($a -ne "YES") { exit 1 }
    }
}

$pids = @{}
$needed = @()

if ($AnalyseOnly) {
    Rule
    Say "ANALYSE ONLY - no load, no kill, no pause. Using whatever is in the database." "Yellow"
    Rule
} else {

$pids = Resolve-WorkerPids
Say "Workers resolved from the database (gap = process start vs workers.started_at):" "Cyan"
foreach ($k in ($pids.Keys | Sort-Object)) {
    $e = $pids[$k]
    if ($e.Pid) { Say ("  {0}  pid {1}  (gap {2}s)" -f $k, $e.Pid, $e.Gap) }
    else        { Say ("  {0}  NOT MATCHED to any process" -f $k) "Red" }
}

$needed = @()
if ($cfg.KillWho) { $needed = $cfg.KillWho.Split(",") }
foreach ($w in $needed) {
    if (-not $pids.ContainsKey($w) -or -not $pids[$w].Pid) {
        throw "Run $Run needs to kill $w but no process matched it. Check the terminals."
    }
}

if (-not $Yes) {
    Rule
    $a = Read-Host "Looks right? (enter to go, Ctrl+C to stop)"
}

# --- load -------------------------------------------------------------------

$loadLog = "results\$tag-loadgen.log"
Write-Event "RUN $Run START  rate=$($cfg.Rate) duration=$($cfg.Duration) seed=$($cfg.Seed)"
$load = Start-Process -FilePath "go" `
    -ArgumentList @("run", "./cmd/loadgen", "-rate", $cfg.Rate, "-duration", $cfg.Duration, "-seed", $cfg.Seed) `
    -NoNewWindow -PassThru -RedirectStandardOutput $loadLog -RedirectStandardError "results\$tag-loadgen.err"
Say "loadgen started, pid $($load.Id), logging to $loadLog" "Green"

# --- the timed action -------------------------------------------------------

switch ($cfg.Action) {
    "kill-one" {
        # The injection is timed from the worker's FIRST heartbeat, not from
        # now, so this waits on the database rather than on arithmetic. Two
        # workers silent at once would be a fleet ratio of 0.67 and would fire
        # the veto across a sample set that has nothing to do with correlated
        # failure.
        Wait-InjectionOver $cfg.Injected
        Countdown 180 "Killing $($cfg.KillWho)"

        $pc = Psql-Scalar "SELECT COALESCE(pending_count, 0) FROM worker_signal_samples WHERE worker_id = '$($cfg.KillWho)' ORDER BY observed_at DESC LIMIT 1;"
        if ($pc -and [int]$pc -eq 0) {
            Say "NOTE: $($cfg.KillWho) is holding nothing right now, so there may be nothing to recover." "Yellow"
        }

        Stop-Process -Id $pids[$cfg.KillWho].Pid -Force
        Write-Event "FORCE-KILL $($cfg.KillWho) pid=$($pids[$cfg.KillWho].Pid)"
    }
    "kill-two" {
        Countdown 180 "Killing $($cfg.KillWho)"
        foreach ($w in $needed) {
            Stop-Process -Id $pids[$w].Pid -Force
            Write-Event "FORCE-KILL $w pid=$($pids[$w].Pid)"
        }
    }
    "pause-postgres" {
        Countdown 180 "Pausing $PgContainer"
        docker pause $PgContainer | Out-Null
        Write-Event "PAUSE $PgContainer"
        try { Countdown 180 "Resuming $PgContainer" }
        finally {
            docker unpause $PgContainer | Out-Null
            Write-Event "UNPAUSE $PgContainer"
        }
    }
    "pause-redis" {
        Countdown 180 "Pausing $RedisContainer"
        docker pause $RedisContainer | Out-Null
        Write-Event "PAUSE $RedisContainer"
        try { Countdown 180 "Resuming $RedisContainer" }
        finally {
            docker unpause $RedisContainer | Out-Null
            Write-Event "UNPAUSE $RedisContainer"
        }
    }
    "none" { Say "No timed action for this run." "DarkGray" }
}

# --- wait out the load, then the cooldown -----------------------------------

if (-not $load.HasExited) {
    Say "Waiting for loadgen to finish..." "Yellow"
    Wait-Process -Id $load.Id
}
Write-Event "loadgen finished"

Countdown ($CooldownMinutes * 60) "Cooldown - sampling the corpse and letting GATE 1 open"

}  # end of -not $AnalyseOnly

# --- verify the kill counted as a death -------------------------------------

if ($needed.Count -gt 0) {
    Rule
    Say "Killed workers must have an EMPTY stopped_at, or killcheck.sql will skip them:" "Cyan"
    Psql-Table "SELECT worker_id, started_at, stopped_at FROM workers WHERE component_type='Worker' ORDER BY started_at;"
}

# --- analysis ---------------------------------------------------------------

Rule
Say "Running analysis" "Cyan"
Rule
$saved = @()
$n = 1
foreach ($s in $cfg.Scripts) {
    $path = "scripts\$s.sql"
    if (-not (Test-Path $path)) { Say "  skipped $s.sql (not found)" "Yellow"; continue }
    $out = "results\$tag-{0:d2}-$s.txt" -f $n
    Invoke-SqlFile $path $out
    Say "  $out" "Green"
    $saved += $out
    $n++
}

# --- exports ----------------------------------------------------------------

Rule
Say "Exporting raw tables" "Cyan"
Rule
$tables = @("worker_signal_samples", "attempts", "worker_heartbeats", "event_envelopes")
foreach ($t in $tables) {
    $out = "results\$tag-$t.csv"
    docker exec -i $PgContainer psql -U postgres -d $Database -c "COPY (SELECT * FROM $t) TO STDOUT WITH CSV HEADER" > $out
    $size = [math]::Round((Get-Item $out).Length / 1KB, 1)
    Say "  $out  (${size} KB)" "Green"
    $saved += $out
}

if (Test-Path "signal-samples.jsonl") {
    Copy-Item signal-samples.jsonl "results\$tag-sink.jsonl" -Force
    Say "  results\$tag-sink.jsonl" "Green"
}

# manifest, so the configuration is attached to the data rather than remembered
@"
run            : $Run - $($cfg.Name)
started        : $(Get-Date -Format o)
loadgen        : rate $($cfg.Rate)/min, duration $($cfg.Duration), seed $($cfg.Seed)
action         : $($cfg.Action)
injected       : $($cfg.Injected)
killed         : $($cfg.KillWho)
cooldown       : $CooldownMinutes min
worker pids    : $(($pids.Keys | Sort-Object | ForEach-Object { "$_=$($pids[$_].Pid)" }) -join ' ')
note           : $($cfg.Note)
"@ | Set-Content "results\$tag-manifest.txt"
Say "  results\$tag-manifest.txt" "Green"

Write-Event "RUN $Run COMPLETE"

# --- the noise --------------------------------------------------------------

Rule
Say ""
Say "   ####   ####  #   #  #####" "Green"
Say "   #   # #    # ##  # #" "Green"
Say "   #   # #    # # # # #  ##" "Green"
Say "   #   # #    # #  ## #   #" "Green"
Say "   ####   ####  #   #  ####" "Green"
Say ""
Say "RUN $Run finished. $($saved.Count) files in results\" "Green"
Rule
Say "Read first:" "Yellow"
Say "  results\$tag-01-scorecheck.txt  - Q2 must show BOTH was_alive classes,"
Say "                                    and Q5 must show zero alive all-dark rows."
Say ""
Say "Stop the four terminals when you are ready. The data is already saved." "DarkGray"

for ($i = 0; $i -lt 3; $i++) { [console]::beep(880, 180); Start-Sleep -Milliseconds 120 }

if ($Popup) {
    Add-Type -AssemblyName System.Windows.Forms
    [System.Windows.Forms.MessageBox]::Show("Run $Run finished.`n`n$($saved.Count) files saved to results\", "ya donnnnneeee") | Out-Null
}