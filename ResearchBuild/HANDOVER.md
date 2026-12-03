# Handover: adaptive worker failure detection paper

> Last updated 2026-11-04. Changes from that session are marked **[2026-11-04]**.
> A dated narrative of that session is in `WORKLOG.txt`.

## 0. How to work with me

**Answer the actual question first.** Don't turn a simple question into a lecture. Don't explain basic concepts unless I ask. Assume I understand my own project and its architecture unless I show otherwise. If I ask for one sentence, give me one sentence.

**Don't invent context or assume.** Never assume implementation details I haven't confirmed. Distinguish what is implemented, what is proposed, and what is merely possible. If something is unclear, ask instead of filling the gap. Don't add unrelated technical detail to sound sophisticated.

**Mark action vs no-action.** When you describe how something already behaves, say so. When you are recommending I build something, say that. Do not leave me guessing which one a paragraph is.

**How to describe the contribution.** Think of it as a drawing. Body anatomy learned from artist A, eyes and faces from artist B, cloth physics from artist C, colouring from artist D. Every technique belongs to someone smarter who got there first, and none of that is disputed or hidden. The finished piece is still mine, because the selection, the combination and the result are mine. Never write that I am the first to do something, that nobody has done this, or that a mechanism is new. Write what was assembled, what was measured, and what came out. If a sentence would need to be defended with "no one has done this", cut it.

**Respect the scope.** This is an undergraduate academic paper demonstrating research ability for master's applications. It is not a thesis, dissertation, production documentation, or a professor-facing research proposal. Say "this paper", not "this research project" or "this thesis". Don't inflate the contribution past what the evidence supports.

**Don't overcomplicate.** Direct, conversational language. Avoid jargon, excessive qualifiers, overly formal academic phrasing. When explaining a technical distinction, address the specific distinction asked about. Don't explain what the audience already knows.

**Challenge my ideas properly.** Don't automatically agree. If something is technically wrong, say exactly why. If you disagree, name the specific assumption or reasoning that's wrong. Support important claims with actual papers, documentation or technical evidence. Never manufacture novelty claims or confidently declare that something has never been researched.

**Preserve existing decisions.** Read this handover before suggesting changes. Don't reopen settled decisions without a concrete reason. Don't expand scope just because another comparison, algorithm or feature exists. Finishing and validating the current experimental design beats adding ideas.

**Never add a decision I did not make.** If you reason your way to something that is not in this document, say it is a suggestion. Do not write it into the handover as settled. **[2026-11-04]** Part of §7 appears to have been added this way by an earlier session; see the audit note there.

**During development, be practical.** Implementation steps in small chunks. Respect the existing codebase and architecture. Don't rewrite unrelated components or change function signatures without reason. Help me validate each step before the next. Prefer tests and observable evidence over speculation.

**When helping with communication.** Match my tone and audience. If I'm explaining something to a professor, assume they know fundamental computer science. Don't turn a short clarification into a tutorial. Preserve my meaning; improve clarity and correctness only. For Thai, use natural conversational Thai with English technical terms where appropriate, not formal or bureaucratic wording.

**Most important:** be a technical collaborator, not an unsolicited lecturer. Help me think, implement, test and write. Don't make the work bigger than it needs to be.

---

## 1. What this is

> **[2026-11-05] DIRECTION CHANGED.** The paper is no longer about adapting a
> heartbeat timeout. It is about recovery decisions under uncertainty. See the
> four lines below and §5.

An undergraduate academic paper, roughly 6 to 8 pages, written to demonstrate research ability for master's applications to Japanese universities. Working title: **An Adaptive Approach to Worker Failure Detection in Distributed Job Scheduling Systems**.

The research objective was agreed with my professor and is **immutable**. Do not reword or redirect it:

> การหาวิธีปรับระยะเวลา Timeout ให้เหมาะสมกับสถานการณ์ (real-time) หรือศึกษาแนวทางอื่นที่ไม่ต้องพึ่งพา Fixed Timeout เพื่อให้ Reclaimer สามารถตรวจจับ Worker

Note the second clause: *or study other approaches that do not rely on a fixed timeout*. That is the half the paper now works on.

### **[2026-11-05]** The paper in four sentences

**Problem.** A worker that has crashed and a worker that is alive but temporarily unable to reach the database look identical from the outside, and the scheduler has to act on that ambiguity without being able to resolve it.

**Question.** How should a distributed job scheduler decide whether to recover a worker's unfinished work when the worker is unresponsive but its actual condition is unknown?

**Why it needs investigating.** The two ways of being wrong cost different things — waiting strands the work, acting early runs it twice — and in a broker-backed queue the scheduler has no authority to stop the worker it suspects, so the industry's usual answer of "make your consumers idempotent" pushes the problem onto applications that often cannot accept it.

**What to do.** Build a per-worker suspicion score from records the scheduler already keeps, and measure whether consulting it lets recovery happen sooner without increasing duplicate executions, compared against the fixed thresholds the system uses today.

"Better" must be defined in the second sentence of §1 of the paper, because faster recovery and fewer duplicate executions pull in opposite directions.

The contribution is **assembly, measurement and evaluation**, not a new mechanism. Component-level overlap with existing work is expected and is defended explicitly, not denied.

## 2. The system

MTL Scheduler with a PII Policy Engine. Go, Postgres, Redis Streams. Components: API, Scheduler, Worker, Reclaimer, PII Policy Engine, Monitoring, Dashboard. Built from scratch; no Kubernetes or other orchestrator.

A **worker is a long-running Go process**, not a container. One process handles several tasks concurrently and persists across tasks. `worker_id` is stable; `instance_id` is a fresh ULID per process start. Same model as Celery, Sidekiq, Temporal workers, Spark executors and Kafka consumer groups.

### The sandbox **[2026-11-04]**

A standalone copy of the system exists for this paper's work, separate from the real repo. Full `internal/` tree (24 packages, source files only, no tests), the real `main.go`, `docker-compose.yml` and `policies/default.json`, byte-for-byte. See its own README.

A smaller carve-out was tried first and abandoned: `main.go` imports 23 of the 24 packages, only `jobstate` falls out. Trimming further would have meant rewriting the startup sequence, which is a threat to validity, not a convenience.

**Running the arms.** `roles.Parse` already does process splitting — no new flag needed. `ROLE=api,scheduler,monitor`, `ROLE=worker`, `ROLE=reclaimer` as separate processes, which the SIGKILL and SIGSTOP injections require.

- `WORKER_ID` defaults to `Consumer-a`. Every worker process that doesn't set it registers under the same id, and RFC-004 §4 requires uniqueness among live processes.
- `monitor` must run in exactly one process (`roles.go` says so). It starts `StartMonitoringSweep`, `StartQueueHealth`, `StartAlertsSweep` and `StartRetentionSweep`.
- Tests were excluded, so `go test ./...` does nothing. The evidence files (`monitoring_b5_test.go` and others) must be copied back when cited.

---

## 3. Verified facts about the code

All of this was read directly from source. Do not re-derive or contradict without reading the file.

### Constants

| Constant | Value | File |
|---|---|---|
| `HeartbeatEmitInterval` | 10s | `models/heartbeat_config.go` |
| `workerHeartbeatFreshnessWindow` | 30s | `worker/monitoring.go` |
| `stuckThreshold` | 60s | `worker/monitoring.go` |
| `monitoringInterval` | 20s | `worker/monitoring.go` |
| `missedOccurrenceThreshold` | 5m | `worker/monitoring.go` |
| `reclaimIdleThreshold` | 120s | `worker/reclaimer.go:17` |
| `reclaimInterval` | 15s | `worker/reclaimer.go:18` |
| `MAX_CONCURRENCY` | default **1** | `worker/config.go:19` |
| `progressChunkDuration` | 5s | `worker/worker.go:47` |
| `progressChunkCount` | 6 | `worker/worker.go:48` |
| `SlowSilentDuration` | 90s | `worker/job_handlers.go` |

`progressChunkDuration` x `progressChunkCount` means **every default job takes exactly 30 seconds**. Both are package-level `var`, so they are overridable without refactoring.

### Detection has two gates, in sequence

1. `StartReclaimer` loops every `reclaimInterval` (15s).
2. `XAutoClaim` with `MinIdle: reclaimIdleThreshold` (120s) surfaces only messages unacknowledged for 120s or more.
3. For each, `prepareRecovery(jobId)` reads attempts in `Claimed`/`Started`, calls `attemptOwnerGone` per attempt, which uses the 30s `workerHeartbeatFreshnessWindow` and an identity check.
4. `models.PlanRecovery` decides; on Wait the message is left pending.

**Important and previously got wrong:** message age and worker silence are different measurements. A worker running a long task holds its delivery unacknowledged for 120s while heartbeating normally, so the inner gate correctly defers recovery. That is the inner gate doing its job.

The limitation is **one-sided**: when a worker has genuinely died, the message cannot surface until 120s has passed, by which point the owner has been silent at least that long, so the 30s window is satisfied whatever its value. The inner gate can prevent a recovery that should not happen but cannot bring forward one that should. This asymmetry is what motivates the architecture change.

**[2026-11-04] Corollary, verified in `models/attempt_ownership.go`:** the baseline does **not** make an incorrect recovery on a hung handler. The heartbeat stays fresh, `AttemptOwnerGone` returns false, `PlanRecovery` returns `Wait`, and the message stays pending indefinitely. The work is stranded, but no mistake is recorded. Any claim that the fixed-timeout baseline mis-reclaims a hung worker is wrong.

### Other verified behaviour

- The concurrency gate is in the **claim loop** (`worker/worker.go:436`). A full worker sleeps 5s and does not read the stream. Backpressure happens **before** the claim, never between claim and start.
- Between `MarkAttemptClaimed` (sets `ClaimedAt`) and `MarkAttemptStarted` (sets `StartedAt`) there are two database writes and nothing else.
- `attempt.heartbeat` is emitted by a goroutine on a fixed timer for as long as `runHandler` runs, regardless of handler progress. `worker/monitoring_b5_test.go` states this directly: handler hung, process alive, still heartbeating.
- `defaultHandler` emits `task.progress` once per chunk, so every 5s.
- `newestProgressEvent` already excludes `attempt.heartbeat`.
- `models.Attempt` has `WorkerId` but **not** `InstanceId`. `WorkerHeartbeat` **does** have `InstanceId`, and `newestHeartbeatPerInstance` exists, but `attemptOwnerGone` queries by `worker_id` only.
- `FailureCategory` and `ErrorCode` are columns on `models.Attempt`.
- `XPending` and `XPendingExt` are **already used** in `worker/queuehealth.go` (lines 60 and 65), aggregated by queue rather than by consumer.
- `CreateComponent` writes one `models.Worker` row per process start, with `WorkerId`, `InstanceId`, `StartedAt`, `Hostname`, `ProcessID`. It also registers the worker counter (`identity.go:85`).
- `recovery.go` comment: if evidence cannot be read it assumes the worker is alive, because running work twice is worse than waiting.

### **[2026-11-04]** Newly verified

- **The Redis consumer name equals `worker_id`.** `SetupWorker` passes `worker_id` as the `Consumer` argument (`worker.go:443`); `ReadStreams` puts it straight into `XReadGroupArgs.Consumer` (`worker.go:301`). This closes the open item in §12 without a live call.
- **But reclaimed messages change consumer.** `StartReclaimer` calls `XAutoClaim` with `Consumer: reclaimer_id` (`reclaimer.go:45`). A message that has been through one reclaim pass is owned by the reclaimer's consumer name, not the worker's. Per-consumer pending counts therefore undercount for exactly the workers that have failed before.
- **The worker heartbeat is a Postgres write.** `StartHeartbeat` calls `database.DB.Create` and, on error, prints and keeps looping. So heartbeat silence means "no row reached the database", not "the process stopped". The signal is one-sided: **present → alive, always; absent → dead, or alive with a broken DB path.** Redis and Postgres are separate connections, so this state is reachable, not theoretical.
- **`FinishedAt` is set by `Succeeded`, `Failed` and `Abandoned`.** `Abandoned` is written by the *reclaimer* (`prepareRecovery` → `MarkAttemptAbandonedFor`), so including it in a "time since last completion" signal is circular: declaring a worker dead would refresh its last-completion time. Use `Succeeded` and `Failed` only.
- **`WORKER_FAILURE` is written by the reclaimer**, for the same reason. It must not count toward a worker-conduct failure rate.
- **`EventEnvelope.WorkerID` is populated only on `attempt.heartbeat` events.** `task.progress` carries no worker id, so any per-worker progress query must route worker_id → unfinished attempts → job_id → events.
- **`internal/monitorrules/rules.json` is empty of overrides** (`defaults: {}`, `job_types: {}`), so `run_durations.go` falls back to `RUN_SILENT_AFTER_SECONDS` (60s) and 300s for a missed schedule. `main.go` does call `monitorrules.Activate` on it, so populating it would take effect.
- **`checkStuckTasks` writes a `RUN_STUCK` annotation** at the silence threshold. It detects; it does not recover anything.
- **There is no recovery from a hung handler.** Go cannot kill a goroutine from outside, `invokeHandler` recovers panics but not hangs, and `ctx` only cancels at process shutdown. At `MAX_CONCURRENCY=1` the worker is out of service until the process restarts.
- **`XInfoConsumers` returns pending count and idle time for every consumer in one call** and is already used at `queuehealth.go:89`. `XPendingExt` without a `Consumer` filter returns the whole group with per-entry `Consumer` and `Idle`, so per-worker calls are only needed after a "gone" verdict, to get the IDs for `XCLAIM`.

---

### **[2026-11-05]** The detector cannot stop what it detects

This is the most important finding so far and it was not in the plan.

`prepareRecovery` declares a worker gone and abandons its attempt. It has **no authority over that worker's process.** Go cannot interrupt a running handler from outside it, `invokeHandler` recovers panics but not hangs, and `ctx` only cancels at process shutdown. So:

```
t=0    worker W claims job J, attempt A1 → Claimed → Started, handler running
t=5    W loses its database connection; the handler keeps running
t=35   reclaimer: W silent >30s → prepareRecovery finds A1 in Started
       → attemptOwnerGone(A1) = true → PlanRecovery = Abandon
       → MarkAttemptAbandonedFor(A1)        ← A1 no longer Claimed/Started
t=35   reclaimer → ProcessStream → ProcessTask(J)
       the duplicate guard (worker.go:113) looks for Claimed/Started.
       A1 is Abandoned, so nothing matches. The guard passes.
       → creates A2, runs the handler
t=35+  J executes on two processes at once
```

**Abandoning A1 is exactly what disarms the duplicate guard.** The guard is a pre-flight check; it stops a second *delivery* starting while an attempt is live, and cannot stop a run already in flight on another process.

It also corrupts state. When W finishes it calls `MarkAttemptSucceeded` on A1 and flips it from Abandoned to Succeeded, and it will `XACK` a message the reclaimer is still working on, since `XACK` does not care which consumer holds it.

`Task.IdempotencyKey` does not help: it has a unique index and prevents duplicate **submission**. Here there is one Task row, executed twice.

**Three consequences.**

1. **Incorrect recovery and duplicate execution are the same event here.** Worker genuinely dead means no duplicate, ever. One metric counts both.
2. **The 120s is not a general safety net.** It is specifically a two-minute grace period for a worker to re-establish its database connection before its work gets run twice.
3. **This is the fencing problem** — leases (Gray & Cheriton 1989), Chubby, ZooKeeper sessions, Kubernetes leases. Falcon's answer was to kill the suspected node outright and convert suspicion into certainty. Precedent exists, so no novelty claim; but it confirms the problem is real enough that an SOSP paper took a drastic approach to it.

**The model matters.** In YARN or Spark the framework owns the executors and can kill them, so a verdict converts into a guarantee. In a broker-backed queue (SQS visibility timeout, Kafka consumer groups, Redis Streams, RabbitMQ, Celery `acks_late`) the queue has no authority over its consumers at all. The industry's answer is "delivery is at-least-once, make your consumers idempotent", which works for a database upsert and does not for sending an email or charging a card.

## 4. Measurements taken so far

### Heartbeat intervals, 7,617 consecutive gaps

```
n=7617  min=10.00  p50=10.00  p90=10.00  p99=10.02  max=10.36  sd=0.006
```

By load bucket: 7,581 idle (p50 10.00, max 10.36), 36 full (p50 10.00, max 10.02).

**Conclusions.** The heartbeat is flat and carries no variance, so it is not a candidate for adaptation. The 30s timeout is three times the worst gap ever observed. The load split proves nothing because `MAX_CONCURRENCY` defaults to 1, so `running_attempts` is only ever 0 or 1.

**[2026-11-04]** This measurement now does a second job: it justifies the **floor** on the adaptive threshold from data rather than by choice. With sd=0.006 and a worst observed gap of 10.36s, a floor of two to three times the 10s emit interval is defensible. That turns §5.1 from "the heartbeat is flat" into a result the algorithm rests on.

### **[2026-11-04]** The database write is an unmeasured gap

**What the 30s window actually is.** `StartHeartbeat` writes a row to Postgres and, on error, logs and waits for the next tick — **it does not retry**. So the 30s freshness window is a budget of exactly two consecutive failed writes, not a margin on timing jitter. That is not how a freshness window is normally read, and it has never been stated anywhere.

**The 7,617-gap measurement cannot speak to this**, for two separate reasons:

1. It was taken on a healthy database that accepted every write. It measures the *emitter*, not the channel.
2. It is retrospective, and `occurred_at` is stamped at emission, before `Create`. A write that takes 5s still lands carrying its original timestamp, so the interval looks undisturbed afterwards — while at decision time the reclaimer read a newest-heartbeat that was 15s stale. **The gap measured after the fact is not the gap the detector saw.**

**So the two failure modes leave different traces.** A failed write punches a permanent one-interval hole in the series, which is visible. A slow write creates transient staleness that heals itself and leaves none.

**What to measure:** failed-write rate and write-latency distribution under sustained load, alongside the emission interval.

- If writes never fail, the 30s is three times a margin for something that does not happen, it could be far tighter, and the fixed-timeout objection gets **stronger**.
- If writes fail or slow under load, observed gaps are load-dependent after all. But database pressure is shared across the fleet, so that belongs in the correlated-silence veto, not the per-worker score.

**Do not randomise the heartbeat emission interval.** The method depends on its regularity for prolonged silence to be unambiguous. Adding jitter means every threshold must cover the jitter, which makes everything worse. The 10s interval stays fixed and out of study (§5).

**Wider point for §6:** every indicator except pending deliveries reaches the detector through the database. The behaviour of that one write path under pressure sets a floor on how tight any threshold can safely be.

### Attempt records

The `attempts` table has **4 rows**, two with zero-value timestamps. No real workload has ever run. Nothing about the candidate signals has been measured.

---

## 5. Settled decisions — do not reopen without a concrete reason

### **[2026-11-05]** Plan B is back, with a reason

§5 previously read "Plan A (adaptive threshold), not Plan B (multi-signal verdict)", with Pigeon given as the reason. Plan A collapsed: the 30s threshold turns out to be well chosen already, the 120s is per-message rather than per-worker, and there is no third timeout to adapt. That is the concrete reason to reopen.

Plan B returns as a **per-worker suspicion score consulted by the recovery decision**, and it is positioned on layer and on coupling, not on novelty:

- **φ accrual** consumes arrival times only. A deadlocked process with a healthy heartbeat thread reads as fine. Its principle — replace a binary timeout with a continuously valued suspicion built from history — is taken; its mechanism is not.
- **Falcon / Pigeon** gather evidence from several sources, but through privileged spies at OS, VMM and switch level. This work is at the application layer, from records the scheduler already persists, with no privileged access.
- **Memishi** is the closest and the real overlap risk: same domain, same layer. The honest difference is the recovery primitive, not the detector. Memishi works in MapReduce/YARN, where the framework owns the executors and can kill them. This system is a broker-backed queue where recovery means claiming a pending message away from a consumer that cannot be stopped.
- All three stop at the verdict. The question here is what the verdict licenses you to **do**.

Do not write the three-paragraph differentiation that an LLM produced on 2026-11-05 claiming unstructured log semantics, zero worker changes and noisy data streams. All three are false about this codebase and would collapse on inspection.

### Carried forward, unchanged

- **The 10s heartbeat emission interval is fixed and not under study.** Randomising it destroys the regularity the method depends on for prolonged silence to be unambiguous.
- **No network experiments. No CPU, memory or other machine metrics.**
- **Job-type expected duration is excluded as a signal.** Describes the job, not the worker; collides with Memishi.
- **Architecture change:** replace the loop that polls messages with a loop that evaluates workers. Recovery is then targeted via `XPendingExt` filtered to that consumer, then `XCLAIM`.
- **The contribution is assembly, measurement and evaluation.** Never claim novelty. See the drawing analogy in §0.

### **[2026-11-05]** Added

- **Detection and recovery are different quantities and must be reported separately.** The architecture change improves detection latency. It improves recovery latency only if the 120s comes off the recovery path, which is a separate question with its own risk.
- **An incorrect recovery and a duplicate execution are the same event** in this system, so one metric counts both (§3).
- **Fencing is the precondition for removing the 120s.** Without it the answer is already known: the gate cannot be removed, because nothing stops the old owner. The lease ordering constraint `fence timeout < reclaimer threshold − margin` is itself a result.
- **Conditional terminal writes are a bug fix, to be done regardless.** `MarkAttemptSucceeded` writes unconditionally, which is how a fenced worker flips its own Abandoned attempt back to Succeeded.
- **Four arms, plus fixed-timeout reference points** (§7).
- **The workload declares work as a list of instruction steps**, each with a name and duration, and the handler emits `task.progress` after each step completes. Progress must come from work completing, never from a timer beside it. Carried in `Task.Payload`; no schema change.
- **A failsafe for "alive with a broken DB path" was previously out of scope.** The narrower version — a worker cancelling its own in-flight handlers when it cannot write a heartbeat — is now in scope, because it is what the central question depends on.
- **Degradation is a parameter set**, not fixed scenarios: onset, growth rate, ceiling multiplier, hold duration, outcome (recover / die / persist), seed.

## 6. Signal selection state

### Originally chosen three

1. Declared busy with no progress — **[2026-11-04] rejected, see below**
2. Claim-to-start latency — rejected earlier
3. Instance flapping

### Prediction from code reading, not yet measured

**Claim-to-start latency is structurally dead.** Two database writes separate the timestamps, and the concurrency gate sits in the claim loop so a saturated worker stops reading the stream rather than queueing internally. No workload makes it vary.

### **[2026-11-04]** A1 moved to considered-and-rejected

**Declared busy with no progress does not work as a threshold input.** Now written as its own placeholder subsection in §4.5 of the docx.

*Original hypothesis.* A worker reporting itself busy (`running_attempts > 0`) while recording no `task.progress` for an extended period might be becoming unhealthy, on the intuition that a healthy worker shows observable progress while executing, whereas a degrading one might keep heartbeating while ceasing to progress.

*Issue 1 — it does not separate healthy from degrading.* Both produce the same observation. A healthy worker may run a long operation without emitting intermediate progress, and task-level errors or inefficient task logic can halt progress independently of the worker's condition. Absence of progress is not evidence about worker reliability.

*Issue 2 — it detects a task-level problem, not a worker-level one.* A task can stall while its worker process stays alive and keeps updating its heartbeat. Detecting that establishes nothing about the worker. Task-level recovery is out of scope, and the system implements no mechanism to recover a stalled task anyway.

*Issue 3 — no advance warning, and this is the decisive one.* When a worker process stops it ceases to emit progress and heartbeats together, so A1 fires at the same moment the heartbeat timeout already has what it needs. The purpose of an indicator in this method is to say something about a worker's condition **before** its heartbeat disappears, so the threshold can be adjusted in advance. A1 does not do that.

Supporting structural point: the heartbeat answers liveness definitively — present means alive, always — so an indicator of stalled progress cannot improve a decision the heartbeat already makes correctly. During a hung handler the baseline already behaves correctly by refusing to reclaim (§3), so A1 has no mistake to prevent and no detection to accelerate.

The condition A1 was meant to catch is handled by the **run-level** stuck detector that already exists (`checkStuckTasks` → `RUN_STUCK`). This is the Hadoop two-halves split from the universality check, demonstrated in our own system rather than cited.

This is a result, not a failure, and it sits in §4.5 alongside claim-to-start latency as the second example of a plausible signal killed for a specific reason — and the stronger of the two, because it was rejected on an argument about what the heartbeat already proves rather than on a measurement.

**Consequence:** either drop to five arms, or promote a replacement from the B tier. Not yet decided.

### **[2026-11-05]** Tier ranking — rewritten for the new question

The criterion changed. It is no longer "does this predict the worker will die?" but **"does this help decide whether recovering this worker's work is safe right now?"** That ranks things differently, and it splits the evidence in two: facts that raise suspicion, and facts that are evidence of life arriving through a channel other than the one that went quiet. The second kind is what resolves the ambiguity the paper is about.

**Certainties — act on these directly, never score them**

- A newer instance of that worker started after the attempt was claimed → the old owner is gone. Already how `AttemptOwnerGone` works.
- A conditional terminal write affected zero rows → this worker was superseded while still running. This is the mistake count (§7).

**S — resolves the ambiguity, cheap, maintained outside the channel that went quiet**

- **Consumer activity in Redis**, per consumer (`XInfoConsumers` idle; also `inactive` on Redis 7.2+). Heartbeat silent but the consumer still reading or acking → demonstrably alive. Evidence of life. Caveat: a worker inside a long job neither reads nor acks, so idle grows while it is healthy — informative with the pending count and against its own history, not alone.
- **Pending deliveries held by that consumer, and their age** (`XPendingExt`). Redis-maintained, survives the worker's database writes stopping. Raises suspicion as count and age grow.

**A — useful, with a stated limitation each**

- **Recent completion**, used **asymmetrically**. A completion in the last N seconds proves the worker was alive then: evidence of life. The *absence* of one proves nothing, because the job may simply be long, so it contributes zero. This sidesteps the normalisation problem below entirely.
  - The problem it sidesteps: "that worker's own normal" is not well defined here. Any task type can land on any worker, so one worker's completion intervals might be 10s and then 200s. The clean fix — condition on the job's declared duration — is the one thing the detector must never read, because that is job-type expected duration, excluded for colliding with Memishi. State this limitation in §4.5 rather than engineering around it.

**B — plausible, not collected yet, weaker than S and A**

- Heartbeat gap history. Flat at 10s until a write actually fails; a *slow* write leaves no trace, because `occurred_at` is stamped at emission. If gaps do occur, that worker's silence is weaker evidence than another's — it lowers confidence rather than raising suspicion. Empirically F until the gate check finds a failed write.
- Declared concurrency versus unfinished attempts. Purest says-versus-does, near-always zero.

**C — fleet-level, belongs in the veto rather than a per-worker score**

- Correlated silence across many workers at once. **Keep this**: it is the only thing that tells "this worker is sick" from "the database is slow for everyone", and fixed bands cannot replace it. Crude enough to work with four or five workers, which fleet-relative *scoring* is not.
- Retryable and infrastructure failure rate. A worker failing jobs is still alive, so it barely speaks to whether recovery is safe.
- Restart frequency. The restart itself is a certainty above; counting them adds nothing to the safety question.
- Delivery-to-claim across the fleet. Capacity, not condition.

**F — no useful information for this question**

- Declared busy with no progress (reasoning above).
- Claim-to-start latency — structurally constant.
- Expected duration per job type — describes the job, not the worker; collides with Memishi.
- `attempt.heartbeat` cadence — a fixed timer that runs regardless of handler progress.
- CPU, memory, machine metrics — not collected, out of scope.

**Scoring thresholds are fixed values, calibrated from experimentation.** Fixed constants are not the problem the paper has with the current system; the adaptive quantity is now the *score*, not the timers. Fleet comparison is used only for the veto.

### Universality check (done)

Declared concurrency, task progress, attempt transitions, worker restart counts and graceful-shutdown flags are all present in Hadoop/YARN, Temporal, Celery, Sidekiq, Airflow and Kubernetes in some form. `attempt.heartbeat` as its own stream is **not** universal — Temporal has it, Hadoop does not.

Also established: **Hadoop has both halves** — NodeManager expiry for node liveness and `mapreduce.task.timeout` for task progress. Do not claim otherwise. **[2026-11-04]** Our own system turns out to have both halves too, which is why A1 was rejected.

---

## 7. Experiment design

> **[2026-11-05] The audit warning still stands.** Parts of this section were
> written by an earlier session without being agreed, the mistake oracle in
> particular. Check it before relying on it.

### **[2026-11-05]** Arms

| # | Arm | What it isolates |
|---|---|---|
| 1 | Today: GATE 1 (120s) then GATE 2 (30s) | The baseline. Without it no number is interpretable |
| 2 | Worker-first evaluation, fixed 30s, 120s retained on recovery | 1→2 prices the **architecture change** |
| 3 | Worker-first, fixed 30s, 120s removed from recovery, fencing on | 2→3 prices the **safety net** |
| 4 | Worker-first, suspicion score, 120s removed, fencing on | 3→4 prices the **score** |

Plus fixed-15s and fixed-60s reference points on arm 2. A sceptical reader asks first whether adaptation beats simply picking a different constant, and that comparison answers it.

Leave-one-out arms per surviving indicator come after the gate check, once it is known how many indicators survive.

**Injected conditions.** SIGKILL, SIGSTOP, database-write failure for one worker (block its connection for 25s or so), and degradation by parameter set. Scripted, same schedule for every arm, seed recorded.

- **SIGKILL is a negative control.** Every indicator is at baseline when a healthy worker dies, so arms 2–4 should not separate. A difference there would mean adaptation harms the common case; its absence is the claim that it does not.
- **Write-failure injection is the one that tests the risky half.** It produces exactly the condition in §3 where a live worker is declared gone, and it exercises both the fence and the upward half of the score without depending on degradation predicting anything.
- **Degradation conditions are the only ones that can separate arms 3 and 4**, because they are the only ones where a worker's behaviour differs from its own baseline while it is still running.

**Metrics:** detection latency (injection → verdict), recovery latency (injection → the work being claimed by someone else), duplicate executions, and evaluation overhead per sweep. Detection and recovery must be reported separately; they are not the same number.

### **[2026-11-05]** Mistake oracle — resolved

**The oracle is the zero-row result on a conditional terminal write.** When a superseded worker finishes and tries to write its terminal state, the `WHERE status IN ('Claimed','Started')` clause matches nothing. That is the worker discovering its work was taken while it was still running — the event to be counted, observed directly and locally.

This **supersedes** the earlier heartbeat-after-reclaim oracle, which was never agreed and which depends on the superseded worker still being able to write to the database. That dependency makes it miss exactly the case of most interest: a worker reclaimed *because* its database writes were failing. The §7 audit warning on this item is closed; the rest of the section still needs checking.

**What fencing does not close, and is out of scope.** Two cases remain where a live worker can still be reclaimed:

1. It loses the database inside its own fence window, so the detector acts before the worker has stopped itself. Bounded by the ordering margin, and the margin should be reported.
2. Its handler never reaches a point where cancellation takes effect — a non-cooperative hang. Nothing a failure detector can do about this; it needs a per-task deadline enforced by a separate process.

Both go in §5.5 as a stated gap. Neither is being built.

## 8. The method, as currently described

Keep the heartbeat exactly as it is: a fixed-interval flag meaning the process exists. Because it is that regular, prolonged silence is already unambiguous. It is the **measurement**, not an input to the score — feeding it in would let the measurement adjust its own bar.

**Three layers, kept distinct.**

1. **Evidence.** Per-worker facts read from records the scheduler already writes, in one query (`detection_signals.go`): newest heartbeat age, unfinished attempts, time since last completion against that worker's own normal, failure rate against the fleet, and pending deliveries held — the last from Redis, the only signal that survives the worker's database writes stopping.
2. **Score.** A per-worker suspicion value accumulated over a rolling history. Accrual-style in spirit: if the word "accrual" is used, each signal's contribution must be derived as a probability of the observation given health, or use a different word.
3. **Decision.** Verdict of healthy, watch, or gone. A fleet-median check vetoes action entirely when workers fall silent together, since that means the database or scheduler rather than the workers — this is also the mitigation for the broken-DB-path blind spot, which is why no self-fencing-on-DB-loss shutdown is being built.

**Then fencing, before recovery.** A verdict is not authority. The worker cancels its own in-flight handlers after N consecutive failed heartbeat writes — a lease. Terminal attempt writes become conditional, so a fenced worker cannot resurrect its own abandoned attempt. Only then is it safe to ask whether the 120s message-age condition can come off the recovery path.

**The score rule is the open item**, and it is blocked on the gate check. Writing it before the numbers exist would be fitting a curve to data that does not yet exist.

## 9. Literature state

Section 3.1 of the paper is **written**, following the gas-leakage model paper's structure: comparison table first, framing paragraph, then six numbered themes. 17 approaches plus a Proposed Work row.

Read in full: Chen/Toueg/Aguilera (2000, 2002), φ accrual (JAIST IS-RR-2004-010), Lund thesis 2024, ZooKeeper GSoC project page 2010, Dynatune (IEEE Access), BALLAST (arXiv preprint), Macêdo (WTF 2026), Dobre et al., 2W-FD (IPDPS 2015), Memishi et al. (Information Sciences), Zang et al. M-MFSA-HDA (2018), FALCON (SOSP 2011), Pigeon (NSDI 2013), SafeTimer slides (ATC 2018).

**[2026-11-05] Full citation for the highest-overlap paper**, verified: Bunjamin Memishi, María S. Pérez, Gabriel Antoniu. "Failure detector abstractions for MapReduce-based systems." *Information Sciences*, vol. 379, pp. 112–127, **2017**. DOI not confirmed — check on ScienceDirect. The same group also has "On the Dynamic Shifting of the MapReduce Timeout" (IGI Global chapter), which may be the closer overlap now that the direction has changed; it is about adapting the timeout itself.

**Not read, second-hand only:** Bertier/Marin/Sens (DSN 2002) and Zhu & Haopeng (ApSCC 2011). Both have rows in the table sourced from other papers' descriptions. Get them or keep the attribution visible.

**Version pairs, do not double-count:** Chen (DSN 2000 / IEEE ToC 2002), φ accrual (JAIST report / SRDS 2004), Dynatune (IPDPSW 2025 / IEEE Access).

**Overlap defence:** a spreadsheet exists listing 15 papers, what overlaps, and the stated difference for each. Medium risk: Memishi (closest in domain) and Zhu & Haopeng (unread).

Useful real-world anchor for the introduction: Kafka consumer groups have `heartbeat.interval.ms`, `session.timeout.ms` and `max.poll.interval.ms`, which map onto 10s, 30s and 120s here. All three hand-set, all three notoriously awkward to tune.

---

## 10. Paper state

A .docx exists with full structure. Only §3.1 is written; everything else is a bracketed placeholder in grey italic.

```
Abstract / Keywords
1. Introduction
2. Theoretical Framework
   2.1 Failure detectors, completeness and accuracy
   2.2 Quality of service metrics
   2.3 Accumulation of evidence over time
   2.4 Asymmetric feedback adjustment
3. Literature Review
   3.1 Comparative Literature Review of Existing Systems   <- WRITTEN
   3.2 Research Gap
4. System Design and Implementation
   4.1 System under study
   4.2 Characterisation of the heartbeat signal
   4.3 Baseline algorithm
   4.4 Proposed detection architecture
   4.5 Candidate indicators and selection
   4.6 Threshold adaptation
   4.7 Implementation
   4.8 Workload generation and failure injection
   4.9 Experimental design
5. Results (5.1 heartbeat, 5.2 indicators, 5.3 performance, 5.4 components, 5.5 threats)
6. Conclusion and Future Work
References
```

§4.5 deliberately lists **all** candidates considered and rejected, with reasons, so the selection reads as a process rather than three signals appearing from nowhere. Claim-to-start gets its own paragraph as the best example of something plausible on paper that died for a specific structural reason. **[2026-11-04]** A1 now gets a second such paragraph, and it is the stronger of the two because it was rejected on a structural argument about what the heartbeat already proves, not on a measurement.

§4.3 includes a note that the baseline is a minimal implementation of the conventional approach, not a mature production scheduler, and that no claim is made of outperforming production systems.

---

## 11. Next steps, in order

> **[2026-11-05]** Reordered. The fencing work moved up, because without it the
> central question has a known answer.

1. **Conditional terminal writes.** Make `MarkAttemptSucceeded` / `Failed` / `Abandoned` conditional on the attempt still being `Claimed`/`Started`, and check rows affected. Cheap, fixes a real bug, and a zero-row result is a clean fenced signal. Do this first.
2. **The lease.** Count consecutive failed heartbeat writes in `StartHeartbeat`; after N, cancel a per-worker context that `ProcessTask` derives its handler context from. Roughly 30–50 lines. Fence timeout must sit below the reclaimer threshold with margin.
3. **Build the load generator.** Seeded plans of instruction steps, durations skewed so most are short and a few much longer, varied submission rate. Record the seed. The payload format exists; the generator does not.
4. **Raise `MAX_CONCURRENCY`** so `running_attempts` has range.
5. **Add a supervisor** (compose restart policy, systemd, or a shell loop) if instance flapping is ever to be measured. Nothing restarts workers today.
6. **Gate check.** Do the candidate signals vary under load? Also measure failed-write rate and write-latency distribution — that is a prerequisite for any threshold claim (§4). If a signal is flat, drop it and report that as a result.
7. **Write the scoring rule** against the real numbers.
8. **Implement the worker-evaluation loop** and the four arms behind one config switch.
9. **Scripted injection**, then runs, then analysis, then write-up.

### **[2026-11-05]** Signal collection — BUILT

Five files, observation only. Decides nothing, triggers no recovery.

| File | What it does |
|---|---|
| `models/worker_signal_sample.go` | One row per worker per sweep. Pointer fields are nil for "unknown", which is distinct from zero |
| `worker/signals_collect.go` | One SQL query + two Redis calls per queue, merged by consumer name. Redis unreachable leaves `ConsumerSeen` false rather than faking zeros |
| `worker/signals_store.go` | Rolling in-memory history per worker (depth 64) + batch persist. In memory on purpose: the detector must not depend on database writes succeeding |
| `worker/suspicion.go` | **The black box. Empty.** `Scorer` interface, `NoopScorer`, `ActiveScorer` var, and the CALIBRATE constants |
| `worker/signals_sweep.go` | `StartSignalSweep(ctx)` — every 15s, migrates its own table, collects, scores with the stub, persists |

Started under `ROLE=monitor` in `main.go`, one line, marked. Remove that line to run the system exactly as it was.

`detection_signals.go` completion filter changed to `IN ('Succeeded','Failed')` — never `Abandoned`.

To activate a rule later: implement `Scorer` and set `ActiveScorer`. Nothing else changes. `ScorerVersion` is written to every row so samples from different rules are never compared by accident.

### **[2026-11-05]** Immediate code items

- ~~`detection_signals.go` completion filter~~ — **done**. The per-worker typical interval is no longer needed: recent completion is used asymmetrically instead (§6).
- `adaptive_timeouts_handler.go`: move the negative-duration check into `ParsePlan`; add an explicit `hang` boolean on a step rather than overloading a negative duration.
- `events/marker_cmd.go`: conditional terminal writes (item 1 above).
- `worker/heartbeat.go`: failed-write counter and the lease context (item 2 above).

---

## 12. Open items

- **The scoring rule.** Shape settled (§8), numbers blocked on the gate check.
- **[2026-11-05]** Define "better recovery decision" explicitly — faster recovery, fewer duplicate executions, or a stated trade between them. The whole evaluation hangs on it and it belongs in the second sentence of §1 of the paper.
- **[2026-11-05]** Decide whether "accrual" is used with the φ formalism (probability of the observation given health) or whether a different word is used. Borrowing the name without the mathematics is the first thing a reviewer will poke at.
- **[2026-11-05]** `Task.Payload` is PII-scanned as `JOB_PAYLOAD`, and `default.json` has a `demo-forbidden-term` dictionary containing `Bad_Apple` with action `BLOCK`. Step names must avoid it.
- Bertier (DSN 2002) and Zhu & Haopeng (ApSCC 2011) originals unread.
- **[2026-11-04]** Audit §7 for decisions that were never agreed, the mistake oracle especially.
- **[2026-11-04]** Per-consumer pending undercounts for previously-reclaimed messages, since they are reassigned to the reclaimer's consumer name. Decide whether that matters or is a §5.5 note.
- ~~Confirm the Redis consumer name equals `worker_id`~~ — **closed**, verified from source (§3).
- ~~Choose the A1 replacement or reduce the arm count~~ — **[2026-11-05] superseded** by the four arms in §7.
