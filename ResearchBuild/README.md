# Sandbox — adaptive worker failure detection

A standalone, runnable copy of the system, assembled so the failure-detection work
has somewhere to live that is separate from your real repo.

This replaces the earlier 11-package carve-out. That carve-out could not run your
real `main.go`, which imports 23 of the 24 packages in `internal/` — only
`jobstate` falls out. Trimming further would have meant rewriting the startup
sequence, and a sandbox whose startup differs from the real system is a threat to
validity in §5.5, not a convenience.

## Bootstrap

```bash
go mod tidy                 # or paste your real require block + go.sum in
docker compose up -d
cp .env.example .env        # then fill in the three CHANGE ME values
go run .
```

Run it from the repo root. `main.go` reads `policies/default.json`,
`internal/alerting/rules.json`, `internal/monitorrules/rules.json` and
`internal/auth/config.json` by relative path, so any other working directory
fails at startup.

## Running the experiment arms

`roles.Parse` already does the process splitting, so nothing needs to be built for
this. For the SIGKILL and SIGSTOP injections the worker has to be its own OS
process, with the reclaimer in a different one:

```bash
# terminal 1 — everything that must survive the injection
ROLE=api,scheduler,monitor go run .

# terminal 2 — the victim
ROLE=worker WORKER_ID=w1 go run .

# terminal 3 — the detector
ROLE=reclaimer RECLAIMER_ID=r1 go run .
```

Two things to watch:

- **`WORKER_ID` defaults to `Consumer-a`.** Every worker process that does not set
  it registers under the same id, and RFC-004 §4 requires the id to be unique
  among concurrently active processes. The fleet-median veto needs several
  workers, so set `WORKER_ID` explicitly on every one of them.
- **`monitor` must run in exactly one process.** `roles.go` says so directly. It
  is the role that starts `StartMonitoringSweep`, `StartQueueHealth`,
  `StartAlertsSweep` and `StartRetentionSweep`.

## What is copied and what is not

**Copied unchanged, verified with `diff -r`:** all 24 packages under `internal/`,
source files only, plus the four runtime data files
(`alerting/rules.json`, `auth/config.json`, `monitorrules/rules.json`,
`monitorrules/rules.json.example`). Also your `main.go`, `docker-compose.yml` and
`policies/default.json`, byte for byte.

**Not copied:** every `_test.go` file, as requested. That means the behavioural
evidence the handover cites — `monitoring_b5_test.go` for "handler hung, process
alive, still heartbeating", plus `publish_recovery_test.go`,
`stream_recovery_b5_test.go` and `prd9_queue_verdict_test.go` — is not here. Copy
those back when you need to cite them in §4, and note that `go test ./...` does
nothing in this tree.

**Written by me:** `go.mod` (no pinned versions, see the note in it), this README,
`.gitignore`, and the three placeholder values in `.env.example`. Your real
`PII_ENCR_KEY`, `ADMIN_KEY` and `ALERT_WEBHOOK_URL` were deliberately left out —
the webhook URL in particular is a live endpoint anyone with the zip could post
to. Everything else in `.env.example` is yours and matches the compose file.

## Where the paper's subject matter is

| Paper section | Files |
|---|---|
| §4.1 System under study | `main.go`, `internal/roles/roles.go`, `worker/identity.go`, `worker/worker.go` |
| §4.2 Heartbeat characterisation | `worker/heartbeat.go`, `models/heartbeat_config.go`, `models/heartbeat_model.go` |
| §4.3 Baseline algorithm | `worker/reclaimer.go`, `worker/recovery.go`, `models/attempt_ownership.go` |
| §4.4 Proposed architecture | `worker/reclaimer.go` (the loop being replaced), `worker/queuehealth.go` (the `XPending` / `XPendingExt` precedent, lines 60 and 65) |
| §4.5 Candidate indicators | `worker/monitoring.go`, `worker/monitoring_queries.go`, `worker/run_durations.go`, `worker/counters.go` |
| §4.8 Workload and injection | `worker/job_handlers.go` (`defaultHandler`, `slow_silent`) |

`project-flow.png` and `project-flow.drawio` are the same diagram in two formats,
generated from one source. Panel A is the baseline as implemented; panel B is the
architecture change from handover §5. The two dashed red boxes are the adaptation
rules, left empty on purpose.

## One open item closed

Handover §12: *"Confirm that the Redis consumer name equals `worker_id`."*

Confirmed from source, no live call needed. `SetupWorker` passes `worker_id` as
the `Consumer` argument (`worker/worker.go:443`); `ReadStreams` puts it straight
into `XReadGroupArgs.Consumer` (`worker/worker.go:301`). `XPendingExt` filtered by
consumer therefore does give per-worker pending counts.

One wrinkle for the S-tier "pending deliveries held by that worker" indicator:
`StartReclaimer` calls `XAutoClaim` with `Consumer: reclaimer_id`
(`worker/reclaimer.go:45`). A message that has already been through one reclaim
pass is owned by the reclaimer's consumer name, not the worker's. Per-consumer
pending counts will undercount for exactly the workers that have failed before.

## Current state of `monitorrules`

`internal/monitorrules/rules.json` has `defaults: {}` and `job_types: {}`, so no
per-job-type limits are set and `run_durations.go` falls back to
`RUN_SILENT_AFTER_SECONDS` (60s) and 300s for a missed schedule. `main.go` does
call `monitorrules.Activate` on it at startup, so populating that file will take
effect here.
