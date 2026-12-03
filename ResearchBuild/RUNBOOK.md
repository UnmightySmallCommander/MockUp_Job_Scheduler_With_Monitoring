# RUNBOOK — remaining experiments

Written 2026-11-05 16:40. One page per open item: the question, why it matters,
the exact configuration, the script, and what result would confirm or kill it.

Read `WORKLOG.txt` for what has already been measured. This file is only about
what has not.

---

## 0. HOW TO RUN ANYTHING

### Before every run

Wipe both stores. Postgres alone is not enough — leftover pending messages in
the Redis consumer group age past 120s on their own and generate reclaims that
have nothing to do with the experiment.

```powershell
# stop every Go process first (Ctrl+C in each terminal)
Get-Content scripts\wipe.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
docker exec -i pii-test-redis redis-cli FLUSHALL
Remove-Item signal-samples.jsonl -ErrorAction SilentlyContinue
```

Verify clean, and do not skip this:

```powershell
docker exec -i pii-test-postgres psql -U postgres -d mydb_two -c "SELECT (SELECT count(*) FROM worker_signal_samples) AS samples, (SELECT count(*) FROM attempts) AS attempts, (SELECT count(*) FROM event_envelopes) AS events, (SELECT count(*) FROM worker_heartbeats) AS heartbeats;"
docker exec -i pii-test-redis redis-cli DBSIZE
```

The one exception: a run whose answer is **one named job** survives a dirty
database (worklog `[06]`). A run whose answer is **how many** does not.

### After every run

```powershell
Get-Content scripts\<script>.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two > results\NN-name.txt
```

Save it **before** starting the next run. The `[04]` output was lost that way.

### Standing rules learned the hard way

- Record the loadgen config line verbatim — seed, rate, duration, hang-rate.
  `seed=300` happened when `30` was meant, and only the manifest caught it.
- Capture the injector's `INJECTION START` / `INJECTION END` lines from the
  worker's terminal. They are ground truth; the scripts reconstruct the same
  window from the data and the two must agree.
- Any auto-detected parameter gets printed before it is used (`[05]`).
- Count recoveries from `event_envelopes`, never from `attempts.status` — a
  still-running attempt overwrites its own abandonment (`[06]`).

---

## 1. PRIORITY ORDER

Run them in this order. The reasoning is in each section.

| # | Experiment | Script | Blocked on |
|---|---|---|---|
| **E1** | SIGKILL — specificity | `killcheck.sql` | nothing |
| **E6** | Latency distribution | `latencycheck.sql` | folds into E1 |
| **E5** | Multi-kill — can the veto discriminate? | `vetocheck.sql` | nothing |
| **E3** | Postgres pause — the resume stampede | `pausecheck.sql` | 3 workers |
| **E4** | Redis pause — the method's own worst case | `redischeck.sql` | nothing |
| **E8** | Hang step | `hangcheck.sql` | nothing |
| **E11** | S2's 4.4% misses | `s2check.sql` | nothing |
| **E10** | Observation cost | `gatecheck.sql` ×2 | nothing |
| **E9** | Concurrency sweep | `gatecheck.sql` | nothing |
| **E7** | Veto false-positive rate | `vetocheck.sql` | long run |
| **E12** | Restart / instance flapping | `killcheck.sql` | nothing |
| **E2** | **Arms comparison** | `armcheck.sql` | **the scoring rule** |
| **E13** | SIGSTOP | — | Windows; see §E13 |
| **E14** | Scorer stability | `armcheck.sql` | the scoring rule |

E1 is first because every result so far is vacuous without it. E2 is last
because it is the only one that needs the scoring rule, and it is the one the
paper's results section is actually made of.

---

## E1 — SIGKILL: do the signals go dark for a worker that is really dead?

**The question.** Everything measured so far shows the signals say *alive* when
the worker is alive. None of it shows they say *dead* when it is dead.

**Why it matters more than anything else on this list.** A signal permanently
stuck on "alive" would have passed every test to date, including the two
injection runs. Sensitivity without specificity is not a detector, and a
reviewer will ask this first. Until E1 is done, `[04]` and `[06]` prove nothing
on their own.

**Config.** Three workers, no injector, ordinary load. Kill one process
outright (close its window, or `Stop-Process -Force`).

```powershell
# terminal 1
$env:ROLE="worker"; $env:WORKER_ID="w1"; go run .
# terminal 2
$env:ROLE="worker"; $env:WORKER_ID="w2"; go run .
# terminal 3
$env:ROLE="worker"; $env:WORKER_ID="w3"; go run .
# terminal 4
$env:ROLE="reclaimer,monitor"; go run .
# terminal 5
go run ./cmd/loadgen -rate 12 -duration 15m -seed 500
```

Let it run 3 minutes, then kill **w2** while it is holding work. Note the wall
clock time. Let the run continue at least 5 more minutes so the corpse is
sampled repeatedly, then stop everything.

A SIGKILLed worker never runs `MarkStopped`, so `stopped_at` stays NULL, the
sampler keeps listing it as live, and the corpse stays under observation. That
is intended and is what makes the measurement possible.

**Script.** `killcheck.sql`, then `latencycheck.sql` on the same data (E6).

**What confirms it.** S1 crosses the 5,100ms ceiling within ~5s of the kill. S2
goes to zero and stays. A1 ages without bound. The recovery that follows is
**correct**. Q3's `clean_acks_after_death` is **zero**.

**What kills it.**
- S1 stays under the ceiling → fatal. It is measuring the group, not the
  worker, and S1 is not a per-worker signal at all.
- Q3 shows clean acks after death → the ack-ambiguity fix `[03]` is not
  working, and S2 can credit a corpse.

---

## E6 — Latency distribution (folds into E1)

**The question.** One latency data point exists: 130s, from one job.

**Why it matters.** The leave-one-out arms exist to establish a null result —
that the method does not make recovery slower. A null result against a single
data point is not a result. It also keeps two quantities apart that worklog
entry 41 already confused once: detection latency (governed by the 30s window)
and recovery latency (governed by 120s + the 15s poll, and dominated by it).

**Config.** No separate run. Do 3–5 kills across E1 and E5 and read the
distribution off the accumulated data.

**Script.** `latencycheck.sql`.

**What confirms it.** `det_min` at or above 30s; `rec_min` at or above ~120s;
Q3's `over_the_120s` explained by job duration rather than by policy.

---

## E5 — Multi-kill: can the veto tell "two died" from "the database died"?

**The question.** The veto fires on how many of the fleet are silent at once. On
a fleet of three, *two workers died* is 0.67 and *the database died* is 1.00.

**Why it matters.** Those are not far apart, and the first is a case where
recovery is **correct** and must not be suppressed. If no single threshold sits
between them, the veto either blocks correct recoveries or fails to block the
stampede. This experiment can force the veto to be redesigned or dropped.

**Config.** Three runs, wiped between, saved separately. Identical load each
time (`-rate 12 -duration 10m -seed 500`).

- **A** kill 1 of 3 → expect ratio 0.33, recovery correct, veto must **not** fire
- **B** kill 2 of 3 → expect ratio 0.67, recovery correct, veto must **not** fire
- **C** pause Postgres 180s → expect ratio 1.00, recovery wrong, veto **must** fire

**Script.** `vetocheck.sql` after each. Compare the three Q1 outputs.

**What confirms it.** A clean gap between B's and C's ratios.

**What kills it, and the likely rescue.** If B and C overlap, the ratio alone is
not enough. `vetocheck.sql` Q2 already computes the better quantity:
`silent_but_redis_alive` — how many workers are silent on the heartbeat **while
still visible in Redis**. A dead worker is dark on both channels; a worker cut
off by a database failure is silent on one and alive on the other. If Q2
separates B from C where Q1 does not, the veto should be rebuilt on it, and that
is a finding worth reporting rather than a setback.

---

## E3 — Postgres pause: the resume stampede

**The question.** What happens when the heartbeat channel fails for the whole
fleet at once?

**Why the obvious framing is wrong.** *During* the pause the reclaimer is
equally blind — `attemptOwnerGone` reads Postgres, fails, returns false, and
`PlanRecovery` returns Wait. Nothing is recovered and the baseline is
accidentally safe.

The damage is on **resume**. Postgres returns and every worker's last heartbeat
is as old as the pause. If the pause exceeded 120s, every in-flight message has
also aged past GATE 1. Both gates then pass for the entire fleet at once and the
reclaimer recovers from every worker simultaneously while all of them are alive
and working. Suppressing that is the veto's whole reason for existing.

**Config.** Three workers (the ratio is degenerate below three — `[06]`
finding 3). Load running. Pause **longer than 120s** or GATE 1 never opens and
there is no stampede to measure.

```powershell
docker pause pii-test-postgres
# wait 180 seconds
docker unpause pii-test-postgres
```

**Script.** `pausecheck.sql`, **plus** `signal-samples.jsonl`. The table cannot
be written while Postgres is paused, so the only record of the window itself is
the file mirror, where those sweeps appear as `"kind":"degraded"` carrying the
Redis half. `pausecheck.sql` Q5 reports how many sweeps are missing from the
table so the two sources can be reconciled.

**What confirms it.** Q2 shows multiple `task.recovery_started` within seconds
of resume; Q3 shows `jobs_executed_twice` greater than zero. That is the
stampede, and the number is the veto's reason to exist stated as a measurement.

**What would be interesting instead.** If nothing is recovered on resume, find
out why before calling it a null result — most likely the pause was under 120s,
or the workers had no long jobs in flight.

---

## E4 — Redis pause: the method's own worst case

**The question.** S1 and S2 are both Redis-sourced. What survives when Redis
goes away?

**Why this was missing from the list and matters most after E1.** The method's
central claim is that the Redis signals keep reporting when the Postgres
heartbeat has gone quiet — true, and measured. But S1 and S2 are **not
independent of each other**. They share one dependency. Pause Redis and two of
three signals die in the same instant, leaving only A1, which `[01]` already
showed is the weakest and is itself Postgres-sourced.

A paper that measures only the Postgres pause has tested the baseline's weakness
and not its own. Whatever this returns goes in the paper; if it is bad, it is a
stated limit, not a flaw to hide.

**Config.** Three workers, load running, Postgres untouched:

```powershell
docker pause pii-test-redis
# wait 180 seconds
docker unpause pii-test-redis
```

Postgres stays up, so unlike E3 the sample table records the whole window.

**Script.** `redischeck.sql`.

**What to expect.** `consumer_seen` false for every worker at once; S1 and S2
dark; A1 the only signal left; and `heartbeat_fresh` **true throughout** — the
baseline can still see everything perfectly while the method is blind. Q2's
`all_dark` column is the honest cost.

---

## E8 — Hang step

**The question.** A worker that is healthy and heartbeating while its work makes
no progress.

**Status.** Still untested. `[06]` got its duplicate from an ordinary 174s task
instead, so this is no longer on the critical path — but it is the only way to
produce a *healthy* worker with stalled work, which is a different condition
from everything else on this list.

**Config.** No new code. `loadgen` already has the flag:

```powershell
go run ./cmd/loadgen -rate 10 -duration 10m -seed 600 -hang-rate 0.03
```

Three workers, no injector. The hang holds a message forever, so it crosses 120s
idle on its own; with the heartbeat healthy, GATE 2 should **veto** and no
recovery should happen (worklog entry 20).

**Script.** `hangcheck.sql`.

**What confirms it.** Q7 shows the hung attempt open and ageing without bound.
Q6 shows **zero** recoveries for it. If the baseline *does* recover a hung
handler on a fresh heartbeat, worklog entry 20 is wrong and needs correcting.

**Note.** A hung handler permanently consumes a concurrency slot. At
`MAX_CONCURRENCY=4` a worker with two hangs is at half capacity for the rest of
the run; budget for it when reading throughput.

---

## E11 — S2's 4.4% misses

**The question.** 95.6% coverage means 9 of 204 full-and-flat sweeps produced no
event. What are those nine?

**Why it matters.** It is the difference between "S2 is strong" and "S2 is strong
except under condition X" — and if X is a condition the paper cares about, the
95.6% is misleading.

**Config.** No new run. Re-query the `[02]` data if it still exists, or fold it
into E1's data.

**Script.** `s2check.sql` Q2 and Q3, then drill into the misses by hand: were
they `diff_valid = false` (truncated read), `acked_ambiguous` only, or genuinely
no turnover because every job outlasted the sweep?

**Likely answer, to be confirmed not assumed.** "Full, all jobs longer than a
sweep" — already noted as a factor for the scoring rule in `[02]`.

---

## E10 — Observation cost

**The question.** The sweep makes two Redis calls per queue plus one Postgres
query every 15s. Does it cost measurable throughput?

**Why it matters.** A reviewer will ask. If the method costs 5% throughput that
belongs in the paper next to whatever it saves.

**Config.** Two identical runs, same seed, wiped between:

1. `ROLE=reclaimer` (no monitor, so no sweep)
2. `ROLE=reclaimer,monitor` (sweep running)

**Script.** `gatecheck.sql` on each; compare completed counts over the same span.

**What confirms it.** Throughput within noise. Anything larger needs
investigating before the method is presented as cheap.

---

## E9 — Concurrency sweep

**The question.** Do the signals behave the same at `MAX_CONCURRENCY` 1, 2, 4, 8?

**Why it matters.** S1's ceiling and S2's coverage were both measured at one
concurrency setting. The classifier that died in `[02]` died *because* of
capacity effects, so capacity is known to matter here.

**Config.** Four runs, same seed and rate, `MAX_CONCURRENCY` set to 1 / 2 / 4 / 8.
Remember it is now read once at startup, so each value needs a restart.

**Script.** `gatecheck.sql` per run.

---

## E7 — Veto false-positive rate

**The question.** How often does fleet silence look correlated when nothing is
wrong?

**Why it matters.** E5 measures whether the veto *can* discriminate. This
measures how often it would fire spuriously in normal operation, which is its
cost.

**Config.** Three workers, no injection, no kill, ≥2h of ordinary load.

**Script.** `vetocheck.sql` Q1. Every row with a ratio above the chosen
threshold is a false positive.

---

## E12 — Restart / instance flapping

**The question.** A worker that dies and comes back under a new instance id.

**Status.** Partly closed by accident: `[06]` showed `fleet_size = 1` with w1/w3
having run earlier that day, proving clean shutdown sets `stopped_at` and the
newest-instance query excludes dead instances. The deliberate test is still
missing.

**Config.** Kill w2, wait 60s, restart it with the same `WORKER_ID`. Do it three
times in one run.

**Script.** `killcheck.sql` Q0 and Q5. `AttemptOwnerGone`'s instance-identity
check should treat the new instance as proof the old one is gone.

**What to watch.** Whether signal history keyed by `worker_id` carries stale
samples from the previous instance across the restart. If it does, the scorer
will score the new instance using the dead one's evidence.

---

## E2 — ARMS COMPARISON  (needs the scoring rule)

**The question.** Does the method reduce incorrect recoveries, and at what cost?

**Why it was missing from the list entirely.** There was no way to switch
between baseline and method. `internal/worker/arms.go` is that switch. This is
the experiment the paper's results section is made of.

**What is still required.** The scoring rule in `suspicion.go`. That is yours to
write and nothing in this drop touches it. While `ActiveScorer` is `NoopScorer`,
every arm behaves exactly like the baseline — which is what makes `arms.go` safe
to merge and run now.

**Config.** One arm per run, wiped between, **identical seed every time**:

```powershell
$env:ROLE="reclaimer,monitor"          # SAME PROCESS — see below
$env:RECOVERY_ARM="method"             # baseline | method | no-s1 | no-s2 | no-a1 | no-veto
$env:RECOVERY_DEFER_SCORE="1.0"
go run .
```

Then three workers and the load that produces incorrect recoveries — which means
the heartbeat injector, since that is the only way to make the baseline fail:

```powershell
$env:INJECT_HB_FAIL_WORKER="w2"; $env:INJECT_HB_FAIL_AT_SECONDS="60"; $env:INJECT_HB_FAIL_FOR_SECONDS="360"
go run ./cmd/loadgen -rate 8 -duration 10m -seed 700
```

### The one setup mistake that would silently void every arm run

The scorer reads `SignalHistory` **from memory**. The recovery decision is taken
in the **reclaimer**. If the sweep and the reclaimer are separate processes the
reclaimer has no history, every lookup misses, and every arm quietly degrades to
the baseline — producing a run that looks finished and means nothing.

`ROLE=reclaimer,monitor`. One process. `armcheck.sql` Q0 is the check, and
`arms.go` logs a warning on every miss.

**Script.** `armcheck.sql` after each arm. Compare saved outputs.

**What confirms it.** `method` shows fewer `jobs_executed_twice` than `baseline`
on identical load, with `succeeded` counts matching so no arm won by doing less
work. Each leave-one-out arm sits between the two, and the gap from `method`
is that signal's contribution.

**What would be a reportable negative result.** All arms identical. That means
the signals, though measurable and discriminating, do not change the decision at
any threshold — which is a real finding about what is observable from inside a
broker-backed queue, and the direction chosen in `[00]` was picked partly
because this outcome is still publishable.

---

## E13 — SIGSTOP

**Status: deprioritised, with a reason.**

SIGSTOP does not exist for a native Windows process, and the workers run as
`go run .` on the host rather than in containers. There is no clean equivalent.

Its marginal value over E1 is also low: a stopped process is observationally
identical to a dead one except that its Redis consumer entry and OS process
persist, and the correct action is the same — recover the work. It only becomes
a distinct condition if the process later resumes.

**If it is wanted later**, the honest options are to containerise the worker and
`docker pause` it, or to add an injector mode that blocks the claim loop and the
heartbeat together. The second simulates the *observation* rather than the
*signal* and the paper would have to say so.

---

## E14 — Scorer stability

**Blocked on the scoring rule.** Once it exists: does the score oscillate across
sweeps for a healthy worker? A score that crosses the threshold back and forth
would defer and un-defer the same recovery repeatedly.

`armcheck.sql` Q5 and Q6 give the distribution to check it against. Worth
recording on the open list now so it is not discovered during a final run.

---

## 2. FILES IN THIS DROP

### New code

| File | What it does |
|---|---|
| `internal/worker/arms.go` | The experiment arm switch. **No scoring rule.** Can only defer a recovery, never accelerate one. Behaves as baseline while the scorer is noop. |
| `internal/worker/signals_sink.go` | JSONL mirror of every sweep, written before Postgres. The only record of the window during E3. |

### Modified code

| File | Change |
|---|---|
| `internal/worker/recovery.go` | One `if` in `prepareRecovery`, after the baseline verdict. Marked with a study comment. |
| `internal/worker/signals_sweep.go` | Mirrors each sweep to the sink; a failed collection now records the Redis half as degraded instead of returning silently. A failed `AutoMigrate` no longer stops the sweep. |

### Unchanged but included, because the sandbox copy is stale

`inject.go`, `heartbeat.go`, `signals_collect.go`, `worker_signal_sample.go`,
`adaptive_timeouts_handler.go`.

### New scripts

`killcheck.sql`, `pausecheck.sql`, `redischeck.sql`, `vetocheck.sql`,
`latencycheck.sql`, `armcheck.sql`

### New environment variables

| Variable | Default | Used by |
|---|---|---|
| `RECOVERY_ARM` | `baseline` | E2. Unknown value exits with code 2 rather than falling back. |
| `RECOVERY_DEFER_SCORE` | `1.0` | E2. The fixed bar the adaptive score is compared against. |
| `SIGNAL_SINK_PATH` | `signal-samples.jsonl` | E3. `off` disables. |

Nothing changes behaviour unless set, except the sink, which only writes a file.

---

## 3. WHAT IS STILL DELIBERATELY EMPTY

`internal/worker/suspicion.go` — the scoring rule. `ActiveScorer` is
`NoopScorer` returning `(0, "noop")`.

This drop deliberately does not touch it. What it adds is everything needed to
**measure** the rule once written: the arm switch, the leave-one-out masks, the
deferral event, and `armcheck.sql`. A scorer may read `ActiveMask` to honour the
leave-one-out arms; one that ignores it will produce identical results for every
arm, which `armcheck.sql` Q0 will show.

Inputs the rule has to work with, all now measured:

| | source | established |
|---|---|---|
| S1 consumer idle, ceiling 5,030ms | Redis | `[01]` `[04]` `[06]` |
| S2 pending-membership turnover, 95.6% coverage | Redis | `[02]` |
| A1 recent completion, p50 3.4–5.8s | Postgres | `[01]` |
| correlated silence ratio | both | `[04]`, threshold open pending E5 |
| "full, all jobs longer than a sweep" | derived | `[02]`, pending E11 |
