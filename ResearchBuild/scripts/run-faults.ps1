# run-faults.ps1 - runs 15 to 19, the in-scope fault classes.
#
#   .\scripts\run-faults.ps1 -Prepare       wipe, then start your terminals
#   .\scripts\run-faults.ps1 -Run 16        everything else, one command
#
# Runs 15, 16 and 19 need NO code change and NO worker restart for the fault
# itself. The trigger is installed in PostgreSQL from this terminal while the
# workers keep running.
#
# Run 17 needs w2 pinned to one core first, see -Prepare.
# Run 18 needs inject_clock.go and the skew variables on w2's terminal.
# Run 19 needs every worker started at MAX_CONCURRENCY=1.
#
# HOW THE TRIGGER FAULTS WORK
#
# A BEFORE INSERT trigger on the target table calls pg_sleep. The worker's
# heartbeat loop is sequential (write, then sleep 10s), so a slow INSERT stalls
# the loop exactly the way connection pool contention or a slow database does.
# No error is raised and nothing is retried, which is the real mechanism rather
# than a simulation of it. Triggers are scoped to one worker_id, so w1 and w3
# stay as controls, and the reclaimer and monitor are never touched.

[CmdletBinding(DefaultParameterSetName = "Run")]
param(
    [Parameter(ParameterSetName = "Prepare", Mandatory = $true)]
    [switch]$Prepare,

    [Parameter(ParameterSetName = "Run", Mandatory = $true)]
    [ValidateRange(15, 19)]
    [int]$Run,

    [Parameter(ParameterSetName = "Run")]
    [switch]$AnalyseOnly,

    [int]$CooldownMinutes = 5,
    [switch]$Yes,

    [string]$PgContainer    = "pii-test-postgres",
    [string]$RedisContainer = "pii-test-redis",
    [string]$Database       = "mydb_two"
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

# ---------------------------------------------------------------------------
# Run definitions
# ---------------------------------------------------------------------------

$RUNS = @{
    15 = @{
        Name     = "write contention on the heartbeat only"
        Rate     = 8; Duration = "12m"; Seed = 815
        Fault    = "pg-slow"
        Target   = "w2"
        Tables   = @("worker_heartbeats")
        SleepS   = 35          # per INSERT; the beat gap lands near 45s
        AtS      = 120
        ForS     = 300
        Expect   = "heartbeat stale, every indicator alive. The method should defer."
    }
    16 = @{
        Name     = "PostgreSQL side degradation, the A2 test"
        Rate     = 8; Duration = "12m"; Seed = 816
        Fault    = "pg-slow"
        Target   = "w2"
        Tables   = @("worker_heartbeats", "event_envelopes", "attempts")
        SleepS   = 35
        AtS      = 120
        ForS     = 300
        Expect   = "heartbeat, A1 and A2 degrade together, only S1 and S2 survive."
    }
    17 = @{
        Name     = "processor starvation, the S1 test"
        Rate     = 8; Duration = "12m"; Seed = 817
        Fault    = "cpu-burn"
        Target   = ""
        Burners  = 4           # four High-priority spinners on core 0
        AtS      = 120
        ForS     = 240
        Expect   = "everything w2 does slows, S1 included. The only fault that threatens S1."
    }
    18 = @{
        Name     = "clock skew, every indicator alive"
        Rate     = 8; Duration = "12m"; Seed = 818
        Fault    = "none"      # applied in-process, set on w2's terminal
        Target   = "w2"
        AtS      = 0
        ForS     = 0
        Expect   = "heartbeat row written on time but reads as stale. All four indicators at full confidence."
    }
    19 = @{
        Name     = "saturation and a degraded write path together"
        Rate     = 10; Duration = "12m"; Seed = 819
        Fault    = "pg-slow"
        Target   = "w2"
        Tables   = @("worker_heartbeats", "event_envelopes", "attempts")
        SleepS   = 35
        AtS      = 120
        ForS     = 300
        Expect   = "S1 blind because w2 holds no free slot, A2 dark because the write path is slow. Any sample with all four dark is the hole."
    }
}

# ---------------------------------------------------------------------------
# Helpers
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

function Psql($sql) {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $wrapped = "SET client_min_messages = warning;`n" + $sql
        $wrapped | docker exec -i $PgContainer psql -U postgres -d $Database -v ON_ERROR_STOP=1 2>&1 | Out-String
    } finally { $ErrorActionPreference = $prev }
}

function Psql-Scalar($sql) {
    $out = docker exec -i $PgContainer psql -U postgres -d $Database -t -A -c $sql 2>$null
    if ($LASTEXITCODE -ne 0 -or $null -eq $out) { return $null }
    return ($out | Out-String).Trim()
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
# The fault itself
# ---------------------------------------------------------------------------
#
# One plpgsql function per table. event_envelopes is narrowed to
# attempt.heartbeat rows so that only A2 is affected and the reclaimer's own
# event writes are left alone, which matters because a blocked reclaimer would
# stop the recovery these runs exist to observe.

function Fault-Install($tables, $target, $sleepS) {
    foreach ($t in $tables) {
        $cond = switch ($t) {
            "event_envelopes" { "NEW.event_type = 'attempt.heartbeat' AND NEW.worker_id = '$target'" }
            default           { "NEW.worker_id = '$target'" }
        }
        $sql = @"
CREATE OR REPLACE FUNCTION inject_slow_$t() RETURNS trigger AS `$fn`$
BEGIN
  IF $cond THEN
    PERFORM pg_sleep($sleepS);
  END IF;
  RETURN NEW;
END `$fn`$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS inject_slow_trg ON $t;
CREATE TRIGGER inject_slow_trg BEFORE INSERT ON $t
  FOR EACH ROW EXECUTE FUNCTION inject_slow_$t();
"@
        Psql $sql | Out-Null
        Say "  trigger on $t, ${sleepS}s per insert, scoped to $target" "Green"
    }
}

function Fault-Remove($tables) {
    foreach ($t in $tables) {
        Psql "DROP TRIGGER IF EXISTS inject_slow_trg ON $t; DROP FUNCTION IF EXISTS inject_slow_$t();" | Out-Null
        Say "  trigger removed from $t" "Green"
    }
}

# Burners are pinned to core 0 at High priority. w2 must already be pinned to
# core 0 at Idle priority, see -Prepare. Saturating one core beats trying to
# starve every core at once, and it leaves the monitor free to keep sampling.
function Burners-Start($count) {
    if ($count -le 0) {
        $count = [Math]::Max(1, [Environment]::ProcessorCount - 2)
    }
    $procs = @()
    for ($i = 0; $i -lt $count; $i++) {
        $proc = Start-Process powershell `
            -ArgumentList '-NoProfile', '-Command', '$x=0; while($true){$x++}' `
            -WindowStyle Hidden -PassThru
        try { $proc.ProcessorAffinity = 1; $proc.PriorityClass = 'High' } catch { }
        $procs += $proc
    }
    Say "  $count burner processes started on core 0" "Green"
    return $procs
}

function Burners-Stop($procs) {
    foreach ($p in $procs) {
        try { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } catch { }
    }
    Say "  burners stopped" "Green"
}

# ---------------------------------------------------------------------------
# Prepare
# ---------------------------------------------------------------------------

if ($Prepare) {
    Rule; Say "PREPARE" "Cyan"; Rule

    foreach ($c in @($PgContainer, $RedisContainer)) {
        if (-not (Container-Running $c)) { throw "$c is not running." }
        Say "  $c up" "Green"
    }

    # any trigger left behind by an aborted run would silently poison the next one
    Fault-Remove @("worker_heartbeats", "event_envelopes", "attempts")

    Get-Content scripts\wipe.sql -Raw | docker exec -i $PgContainer psql -U postgres -d $Database | Out-Null
    docker exec -i $RedisContainer redis-cli FLUSHALL | Out-Null
    Remove-Item signal-samples.jsonl -ErrorAction SilentlyContinue
    Say "  database wiped, Redis flushed, sink removed" "Green"

    Rule
    Say "Start the four terminals, w2 last:" "Yellow"
    Say '  $env:ROLE="api,scheduler,reclaimer,monitor"; go run .'
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w1"; go run .'
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w3"; go run .'
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w2"; go run .'
    Say ""
    Say "RUN 17 only - after the terminals are up, pin w2 to core 0:" "Yellow"
    Say '  docker exec -i pii-test-postgres psql -U postgres -d mydb_two -c "SELECT worker_id, started_at FROM workers ORDER BY started_at;"'
    Say '  Get-Process | Where-Object { $_.Path -like "*go-build*" } | Select-Object Id, StartTime | Sort-Object StartTime'
    Say '  # match the last row in both, then:'
    Say '  $w2 = Get-Process -Id <matched id>; $w2.ProcessorAffinity = 1; $w2.PriorityClass = "Idle"'
    Say ""
    Say "RUN 18 only - start w2 with the skew instead:" "Yellow"
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w2"; $env:INJECT_CLOCK_SKEW_WORKER="w2"; $env:INJECT_CLOCK_SKEW_SECONDS="45"; go run .'
    Say ""
    Say "RUN 19 only - start ALL THREE workers at concurrency 1:" "Yellow"
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w1"; $env:MAX_CONCURRENCY="1"; go run .'
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w3"; $env:MAX_CONCURRENCY="1"; go run .'
    Say '  $env:ROLE="worker"; $env:WORKER_ID="w2"; $env:MAX_CONCURRENCY="1"; go run .'
    Say ""
    Say "Environment variables persist in a PowerShell window. Close the w2" "DarkYellow"
    Say "terminal after run 18, and the worker terminals after run 19." "DarkYellow"
    Say ""
    Say "Then: .\scripts\run-faults.ps1 -Run 15" "Yellow"
    return
}

# ---------------------------------------------------------------------------
# Run
# ---------------------------------------------------------------------------

$cfg = $RUNS[$Run]
$tag = "{0:D2}" -f $Run
Ensure-Results

Rule
Say "RUN $Run  -  $($cfg.Name)" "Cyan"
Rule
Say "  load      : $($cfg.Rate)/min for $($cfg.Duration), seed $($cfg.Seed)"
Say "  fault     : $($cfg.Fault)"
if ($cfg.Target)  { Say "  target    : $($cfg.Target)" }
if ($cfg.Fault -eq "pg-slow") {
    Say "  tables    : $($cfg.Tables -join ', ')"
    Say "  per insert: $($cfg.SleepS)s"
}
if ($cfg.AtS -gt 0) { Say "  window    : from +$($cfg.AtS)s for $($cfg.ForS)s" }
Say "  expect    : $($cfg.Expect)" "Yellow"
Rule

# --- pre-flight checks that catch a silently meaningless run ----------------

if ($Run -eq 18) {
    $skewed = Psql-Scalar "SELECT count(*) FROM worker_heartbeats WHERE worker_id = '$($cfg.Target)' AND occurred_at < now() - interval '30 seconds';"
    if (-not $skewed -or [int]$skewed -eq 0) {
        Say "WARNING: no skewed heartbeat rows for $($cfg.Target) yet." "Red"
        Say "Did you start w2 with INJECT_CLOCK_SKEW_WORKER set? See -Prepare." "Red"
    } else {
        Say "  skew confirmed, $skewed rows already read as stale" "Green"
    }
}

if ($Run -eq 19) {
    $caps = Psql-Scalar "SELECT DISTINCT capacity FROM worker_heartbeats WHERE worker_id IN ('w1','w2','w3');"
    if ($caps -ne "1") {
        Say "WARNING: worker capacity reads '$caps', expected 1." "Red"
        Say "Run 19 is meaningless unless every worker is at MAX_CONCURRENCY=1," "Red"
        Say "because a worker with a free slot keeps polling and S1 never goes blind." "Red"
        Say "Stop the terminals, set it, and start them again." "Red"
    } else {
        Say "  capacity confirmed at 1 on every worker" "Green"
    }
}

if (-not $Yes -and -not $AnalyseOnly) {
    $null = Read-Host "Looks right? (enter to go, Ctrl+C to stop)"
}

$burners = @()
$installed = $false

try {
    if (-not $AnalyseOnly) {
        # --- load -------------------------------------------------------------
        $loadLog = "results\$tag-loadgen.log"
        Write-Event "RUN $Run START  rate=$($cfg.Rate) duration=$($cfg.Duration) seed=$($cfg.Seed)"
        $load = Start-Process -FilePath "go" `
            -ArgumentList @("run", "./cmd/loadgen", "-rate", $cfg.Rate, "-duration", $cfg.Duration, "-seed", $cfg.Seed) `
            -NoNewWindow -PassThru `
            -RedirectStandardOutput $loadLog -RedirectStandardError "results\$tag-loadgen.err"
        Say "loadgen started, pid $($load.Id)" "Green"

        # --- the fault --------------------------------------------------------
        if ($cfg.AtS -gt 0) {
            Countdown $cfg.AtS "fault starts"

            switch ($cfg.Fault) {
                "pg-slow" {
                    Write-Event "RUN $Run FAULT ON  pg-slow tables=$($cfg.Tables -join '+') target=$($cfg.Target) sleep=$($cfg.SleepS)s"
                    Fault-Install $cfg.Tables $cfg.Target $cfg.SleepS
                    $installed = $true
                }
                "cpu-burn" {
                    Write-Event "RUN $Run FAULT ON  cpu-burn"
                    $burners = Burners-Start $cfg.Burners
                }
            }

            Countdown $cfg.ForS "fault ends"

            switch ($cfg.Fault) {
                "pg-slow" {
                    Fault-Remove $cfg.Tables
                    $installed = $false
                    Write-Event "RUN $Run FAULT OFF"
                }
                "cpu-burn" {
                    Burners-Stop $burners
                    $burners = @()
                    Write-Event "RUN $Run FAULT OFF"
                }
            }
        }

        # --- cooldown ---------------------------------------------------------
        # GATE 1 needs 120s before any recovery is attempted, and the corpse has
        # to be sampled after that, so this is not optional.
        if (-not $load.HasExited) {
            Say "waiting for loadgen to finish..." "Yellow"
            $load.WaitForExit()
        }
        Write-Event "RUN $Run loadgen finished"
        Countdown ($CooldownMinutes * 60) "cooldown ends"
        Write-Event "RUN $Run END"
    }

    # --- analysis -------------------------------------------------------------
    Rule; Say "Analysis" "Cyan"; Rule

    foreach ($s in @("scorecheck", "gatecheck")) {
        $path = "scripts\$s.sql"
        if (-not (Test-Path $path)) { continue }
        $out = "results\$tag-$s.txt"
        $prev = $ErrorActionPreference
        $ErrorActionPreference = "Continue"
        try {
            $sql = "SET client_min_messages = warning;`n" + (Get-Content $path -Raw)
            $sql | docker exec -i $PgContainer psql -U postgres -d $Database 2>&1 |
                Out-File -FilePath $out -Encoding utf8
        } finally { $ErrorActionPreference = $prev }
        Say "  $out" "Green"
    }

    # Which indicators were still reporting while the heartbeat was stale.
    # This is the question these runs exist to answer, so the OUTPUT is written
    # to the file, not the query.
    $target = $cfg.Target
    $perIndicator = @"
SELECT count(*) FILTER (WHERE heartbeat_age_ms > 30000)                     AS stale_samples,
       count(*) FILTER (WHERE heartbeat_age_ms > 30000 AND conf_s1 > 0)     AS s1_alive,
       count(*) FILTER (WHERE heartbeat_age_ms > 30000 AND conf_s2 > 0)     AS s2_alive,
       count(*) FILTER (WHERE heartbeat_age_ms > 30000 AND conf_a1 > 0)     AS a1_alive,
       count(*) FILTER (WHERE heartbeat_age_ms > 30000 AND conf_a2 > 0)     AS a2_alive,
       count(*) FILTER (WHERE heartbeat_age_ms > 30000 AND score_max = 0)   AS all_dark,
       round(avg(score_max) FILTER (WHERE heartbeat_age_ms > 30000)::numeric, 3) AS mean_max,
       round(avg(score_sum) FILTER (WHERE heartbeat_age_ms > 30000)::numeric, 3) AS mean_sum
FROM worker_signal_samples
WHERE '$target' = '' OR worker_id = '$target';
"@
    Rule; Say "Indicator survival while the heartbeat was stale" "Cyan"; Rule
    $out = "results\$tag-indicator-survival.txt"
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        docker exec -i $PgContainer psql -U postgres -d $Database -c $perIndicator 2>&1 |
            Tee-Object -FilePath $out
    } finally { $ErrorActionPreference = $prev }

    # --- exports --------------------------------------------------------------
    Rule; Say "Exports" "Cyan"; Rule
    foreach ($t in @("worker_signal_samples", "attempts", "worker_heartbeats", "event_envelopes")) {
        $out = "results\$tag-$t.csv"
        docker exec -i $PgContainer psql -U postgres -d $Database `
            -c "COPY (SELECT * FROM $t) TO STDOUT WITH CSV HEADER" > $out
        $size = [math]::Round((Get-Item $out).Length / 1KB, 1)
        Say "  $out  (${size} KB)" "Green"
    }
    if (Test-Path "signal-samples.jsonl") {
        Copy-Item signal-samples.jsonl "results\$tag-sink.jsonl" -Force
        Say "  results\$tag-sink.jsonl" "Green"
    }

    @"
run       : $Run
name      : $($cfg.Name)
load      : rate $($cfg.Rate)/min, duration $($cfg.Duration), seed $($cfg.Seed)
fault     : $($cfg.Fault)
target    : $($cfg.Target)
tables    : $(if ($cfg.ContainsKey('Tables')) { $cfg.Tables -join ', ' } else { 'n/a' })
sleep     : $(if ($cfg.ContainsKey('SleepS')) { "$($cfg.SleepS)s per insert" } else { 'n/a' })
window    : +$($cfg.AtS)s for $($cfg.ForS)s
cooldown  : $CooldownMinutes min
expected  : $($cfg.Expect)
finished  : $((Get-Date).ToUniversalTime().ToString('o'))
"@ | Out-File -FilePath "results\$tag-manifest.txt" -Encoding utf8

    Rule
    Say "RUN $Run DONE. Wipe before the next one." "Green"
    [console]::beep(880, 300); [console]::beep(1320, 400)
}
finally {
    # An aborted run must never leave a trigger behind. The next run would
    # inherit it and the data would be wrong without looking wrong.
    if ($installed) {
        Say "cleaning up fault triggers" "Yellow"
        Fault-Remove $cfg.Tables
    }
    if ($burners.Count -gt 0) { Burners-Stop $burners }
}