# The delta: co-op build → research build

Everything outside the two tables below is byte-identical between
`01-coop-production/` and `02-research/`. The study touches 19 files out of
roughly 170.

Diffs in `diffs/` run **co-op → research**, so `+` lines are what the study
added.

---

## New files (12)

Nothing in this list exists in the co-op build. Paths are relative to each
build's root.

| File | Lines | What it does |
|---|---|---|
| `internal/worker/suspicion.go` | 339 | The scoring rule. Computes each indicator's confidence, applies the age decay, combines by maximum. In this build it **writes every component onto the sample and then returns zero**, so it records without deciding. That is deliberate: the decision rule was applied offline to recorded samples. |
| `internal/worker/signals_collect.go` | 305 | Reads the four indicators out of Redis consumer-group state and the PostgreSQL task store. |
| `internal/worker/arms.go` | 260 | Experiment arms. Selects which detection behaviour a run uses. |
| `internal/worker/detection_signals.go` | 163 | `WorkerSignals`, one row of the evaluation loop's input. |
| `internal/worker/signals_sink.go` | 165 | File mirror of every sweep, for the one experiment the database could not serve. |
| `internal/worker/adaptive_timeouts_handler.go` | 149 | The original adaptive-timeout approach. **Abandoned**, see below. |
| `internal/worker/inject.go` | 139 | Fault injection. Database write delay, processor starvation, clock skew, heartbeat suppression. Every injected fault is confined to this file. |
| `internal/worker/signals_sweep.go` | 139 | The 15 s sweep loop. Deliberately the same period as the reclaimer. |
| `internal/worker/signals_store.go` | 71 | In-memory ring of recent samples per worker. |
| `internal/models/worker_signal_sample.go` | 158 | `WorkerSignalSample`: one observation of one worker on one sweep. The row every result in the paper is computed from. |
| `cmd/loadgen/main.go` | 286 | Load generator. Submits tasks at a set rate for a set duration from a fixed seed. |
| `internal/worker/suspicion_test.go` | 494 | Unit tests for the scoring rule. The only place the decision rule is exercised end to end inside the code. |

### On `adaptive_timeouts_handler.go`

Kept rather than deleted, because it is the record of the approach that did not
work. The plan was a per-worker heartbeat threshold derived from the four
indicators. It was dropped once the overnight soak
(`02-research/runs/03-overnight/`) showed heartbeat interval variance of 2 to
3 ms with zero missed writes in 19,067 intervals: there was nothing for an
adaptive timeout to adapt to, because the heartbeat path has no network on it.
The work moved from *adapting the timeout* to *attributing the silence*.

---

## Modified files (7)

| Diff | Changed lines | What the study changed |
|---|---|---|
| `internal_worker_job_handlers.go.diff` | 256 | Task execution path, so a run can be driven and observed. |
| `internal_worker_recovery.go.diff` | 183 | The recovery procedure, where the arm is given its place after Gate 2. |
| `internal_worker_heartbeat.go.diff` | 106 | The emitter. Holds the single injection point where `OccurredAt` is stamped, which is how clock skew is introduced without touching anything else. |
| `internal_worker_worker.go.diff` | 76 | Worker startup, to launch the sweep loop. |
| `internal_worker_reclaimer.go.diff` | 24 | The reclaim sweep, to record what it saw. |
| `main.go.diff` | 4 | Wiring. |
| `internal_models_attempt_ownership.go.diff` | 3 | Ownership record. |

The two large diffs are the execution and recovery paths. Everything else is a
hook. The design rule throughout was that the baseline must still run correctly
with the study disabled, so each change is additive and reversible.

---

## Reading order

For someone seeing this for the first time:

1. `02-research/README.md` — what the system is
2. `internal/worker/suspicion.go` — the mechanism, heavily commented
3. `diffs/internal_worker_recovery.go.diff` — where it attaches to the baseline
4. `02-research/results/19-scorecheck.txt` — a single run's output end to end
   (or `results/results15to18/18-scorecheck.txt` for the clock-skew run)
5. `02-research/WORKLOG.txt` — why each decision was taken, in order
