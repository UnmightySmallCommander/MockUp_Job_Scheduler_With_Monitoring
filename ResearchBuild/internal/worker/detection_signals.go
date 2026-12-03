package worker

import (
	"context"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// WorkerSignals is one row of the evaluation loop's input: the few columns of
// models.Worker that the detection decision needs, plus the per-worker facts
// gathered from the other tables in the same round trip.
//
// It is deliberately NOT models.Worker. The model carries fifteen columns the
// decision never reads (hostname, queues, policy checksum, build revision), and
// loading them per worker per 15s sweep is the read this is meant to avoid.
type WorkerSignals struct {
	// identity, from the workers row
	WorkerId   string
	InstanceId string
	StartedAt  time.Time

	// newest heartbeat for THIS instance. nil means this instance has never
	// written one, which is different from "has not written one lately".
	LastHeartbeatAt *time.Time
	RunningAttempts int
	Capacity        int

	// attempts this worker holds in Claimed or Started
	UnfinishedAttempts int

	// newest successful finish by this worker. nil means it has never completed
	// anything, so "time since last completion" has no value yet rather than a
	// very large one.
	LastFinishedAt *time.Time

	LastAttemptBeatAt *time.Time
}

// HeartbeatAge is how long this instance has been silent, measured against one
// clock passed in by the caller. The age is computed in Go, not in SQL, so every
// worker in a sweep is judged against the same instant: now() evaluated per row
// would drift across a slow query and show up as noise in the detection times.
func (s WorkerSignals) HeartbeatAge(now time.Time) (time.Duration, bool) {
	if s.LastHeartbeatAt == nil {
		return 0, false
	}
	return now.Sub(*s.LastHeartbeatAt), true
}

// SinceLastCompletion is the S-tier "time since last completion" signal, before
// normalisation against this worker's own typical interval.
func (s WorkerSignals) SinceLastCompletion(now time.Time) (time.Duration, bool) {
	if s.LastFinishedAt == nil {
		return 0, false
	}
	return now.Sub(*s.LastFinishedAt), true
}

// DeclaredBusyNoProgress is the A-tier discriminator: the worker says it is
// running something, and holds unfinished attempts, but its newest heartbeat is
// older than the window. Binary by nature, near-zero in normal operation.
func (s WorkerSignals) DeclaredBusyNoProgress(now time.Time, window time.Duration) bool {
	age, ok := s.HeartbeatAge(now)
	return ok && s.RunningAttempts > 0 && s.UnfinishedAttempts > 0 && age > window
}

func (s WorkerSignals) SinceLastAttemptBeat(now time.Time) (time.Duration, bool) {
	if s.LastAttemptBeatAt == nil {
		return 0, false
	}
	return now.Sub(*s.LastAttemptBeatAt), true
}

// LiveWorkerSignals returns one row per worker whose CURRENT instance has not
// recorded a graceful stop.
//
// The two-step shape matters and is not an optimisation. workers holds one row
// per process START, so a worker restarted ten times has ten rows. stopped_at is
// written only when the run loop returns on a signal (RFC-010 §9); a SIGKILL
// leaves it NULL for ever. Selecting on "stopped_at IS NULL" alone therefore
// returns every instance that ever crashed, and the set grows with each
// injection until the sweep is evaluating corpses.
//
// So: DISTINCT ON picks the newest instance per worker_id first, and stopped_at
// is tested on the OUTER query. Testing it inside the subquery would pick the
// newest instance that happens not to have stopped, which for a worker that did
// shut down cleanly is an older, dead instance reported as live.
//
// What is NOT here: pending deliveries held by the worker. That count lives in
// Redis (XPendingExt filtered to consumer = worker_id) and cannot be joined to a
// Postgres query. It is a separate call, and it is the one candidate that
// survives the worker's database writes stopping — so do not let its absence
// here quietly drop it from the indicator set.
func LiveWorkerSignals(ctx context.Context) ([]WorkerSignals, error) {
	db := database.DB.WithContext(ctx)

	// newest instance per worker_id. Rows written before ComponentType existed
	// are plain workers, which is what they were, so "" falls back rather than
	// being filtered out (same reading as componentInstances).
	newestInstance := db.
		Model(&models.Worker{}).
		Select("DISTINCT ON (worker_id) worker_id, instance_id, started_at, stopped_at").
		Where("deleted_at IS NULL").
		Where("component_type = ? OR component_type = ?", "Worker", "").
		Order("worker_id, started_at DESC")

	var out []WorkerSignals
	err := db.
		Table("(?) AS w", newestInstance).
		Select(`w.worker_id,
			w.instance_id,
			w.started_at,
			hb.occurred_at                   AS last_heartbeat_at,
			COALESCE(hb.running_attempts, 0) AS running_attempts,
			COALESCE(hb.capacity, 0)         AS capacity,
			COALESCE(ua.n, 0)                AS unfinished_attempts,
			fa.last_finished_at,
			ab.last_attempt_beat_at`).
		// Joined on instance_id, not worker_id: a restarted worker's old
		// heartbeats must not make the new instance look alive, nor the reverse.
		Joins(`LEFT JOIN LATERAL (
			SELECT occurred_at, running_attempts, capacity
			FROM worker_heartbeats
			WHERE instance_id = w.instance_id AND deleted_at IS NULL
			ORDER BY occurred_at DESC
			LIMIT 1
		) hb ON TRUE`).
		// Joined on worker_id, because models.Attempt has WorkerId and no
		// InstanceId. An attempt claimed by a previous instance of the same
		// worker is counted here. That is the existing limitation in
		// attemptOwnerGone, not something introduced by this query.
		Joins(`LEFT JOIN LATERAL (
			SELECT count(*) AS n
			FROM attempts
			WHERE worker_id = w.worker_id AND deleted_at IS NULL
			  AND status IN ('Claimed', 'Started')
		) ua ON TRUE`).
		// Succeeded AND Failed, never Abandoned. A failed attempt is the worker
		// finishing work and reporting, which is evidence it was alive. Abandoned
		// is written by the RECLAIMER (prepareRecovery -> MarkAttemptAbandonedFor),
		// so counting it would mean declaring a worker dead refreshed that same
		// worker's evidence of life. That is circular.
		Joins(`LEFT JOIN LATERAL (
			SELECT max(finished_at) AS last_finished_at
			FROM attempts
			WHERE worker_id = w.worker_id AND deleted_at IS NULL
			  AND status IN ('Succeeded', 'Failed')
		) fa ON TRUE`).
		Joins(`LEFT JOIN LATERAL (
			SELECT max(e.occurred_at) AS last_attempt_beat_at
			FROM event_envelopes e
			WHERE e.event_type = 'attempt.heartbeat'
			  AND e.deleted_at IS NULL
			  AND e.worker_id = w.worker_id
			  AND e.occurred_at >= w.started_at
		) ab ON TRUE`).
		Where("w.stopped_at IS NULL").
		Scan(&out).Error

	return out, err
}
