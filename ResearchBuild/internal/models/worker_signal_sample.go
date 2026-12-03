package models

import (
	"time"

	"gorm.io/gorm"
)

// WorkerSignalSample is one observation of one worker, taken on one sweep.
//
// This table exists for the adaptive-recovery study and nothing in the running
// system reads it. It is written so that §5.2 has data to report: without rows
// here there is no way to answer whether the candidate signals vary at all.
//
// Pointer fields are nil when the fact is unknown, which is deliberately
// distinct from zero. A worker that has never completed anything has a nil
// LastCompletionAgeMs, not a very large one; a worker Redis has never seen as a
// consumer has nil pending counts, not zero. Collapsing those two cases is the
// easiest way to manufacture a signal that is not there.
type WorkerSignalSample struct {
	gorm.Model

	// SweepID groups every row written by one pass, so the fleet-level view can
	// be reconstructed afterwards exactly as the detector saw it.
	SweepID    string    `json:"sweep_id" gorm:"index"`
	ObservedAt time.Time `json:"observed_at" gorm:"index"`

	WorkerId   string `json:"worker_id" gorm:"index"`
	InstanceId string `json:"instance_id"`

	// ---- from Postgres -----------------------------------------------------

	// Age of this instance's newest heartbeat. nil means it has never written
	// one, which is not the same as having written one a long time ago.
	HeartbeatAgeMs *int64 `json:"heartbeat_age_ms"`

	RunningAttempts    int `json:"running_attempts"`
	Capacity           int `json:"capacity"`
	UnfinishedAttempts int `json:"unfinished_attempts"`

	// Age of this worker's newest finished attempt, counting Succeeded and
	// Failed only. Abandoned is excluded on purpose: the reclaimer writes it,
	// so including it would mean declaring a worker dead refreshed its own
	// evidence of life.
	LastCompletionAgeMs *int64 `json:"last_completion_age_ms"`

	// A2. Age of the newest attempt heartbeat across this worker's OPEN
	// attempts. The worker emits one every 10s per running attempt, so unlike
	// LastCompletionAgeMs it does not go stale during a long task — which is
	// the condition that takes S2 and A1 dark together and, at low
	// concurrency, S1 with them.
	//
	// nil means the worker holds no open attempt and has nothing to beat
	// about, which is not the same as having gone quiet.
	//
	// Verified worker-written in [09]: beats stop at a force-termination and
	// resume only once a live process owns the attempt. NOT independent of
	// Postgres — same store, same process as the worker heartbeat.
	LastAttemptBeatAgeMs *int64 `json:"last_attempt_beat_age_ms"`

	// ---- from Redis, which survives the worker's database writes stopping ---

	// ConsumerSeen is false when Redis reported no consumer under this worker's
	// name, or when Redis could not be reached at all. Every Redis field below
	// is nil or zero in that case.
	ConsumerSeen bool `json:"consumer_seen"`

	PendingCount        *int64 `json:"pending_count"`
	PendingOldestIdleMs *int64 `json:"pending_oldest_idle_ms"`

	// Time since this consumer last interacted with the group. Low while the
	// database says the worker is silent is direct evidence it is alive.
	ConsumerIdleMs *int64 `json:"consumer_idle_ms"`

	// ---- pending membership, not just its size -----------------------------
	//
	// The count alone goes flat under saturation: a worker pinned at capacity
	// replaces every completion with a new claim, so the number never moves
	// even though the worker is finishing work constantly. Measured at
	// saturation the count dropped on 20 sweeps out of 268, while membership
	// turned over on 205 of them. The count was blind 95.6% of the time.
	//
	// PendingEntries records this worker's held messages as "id:ageMs" pairs,
	// comma separated. The age is needed as well as the id, for the reason in
	// AckedSinceLast below.
	PendingEntries string `json:"pending_entries"`

	// Diffed against this worker's previous sample.
	//
	// AckedSinceLast counts ids that have left the consumer group entirely and
	// could NOT have been taken by the reclaimer in between. The qualification
	// is load bearing: XAutoClaim takes a message once it passes the idle
	// threshold, and if the reclaimer then decides the owner is gone it runs
	// the job and acknowledges it itself. Counting that as the worker's
	// acknowledgement would report proof of life for a worker that had just
	// been declared dead — a false positive produced BY the recovery of the
	// very worker in question, which is exactly backwards and would land on
	// every abrupt-termination run.
	//
	// So an acknowledgement is only counted when the message was too young at
	// the previous sweep to have reached the idle threshold before this one.
	// Then nothing but its holder could have removed it.
	AckedSinceLast int `json:"acked_since_last"`

	// AckedAmbiguous counts ids that left the group but were old enough that a
	// reclaim could have intervened. Recorded rather than discarded silently,
	// so the frequency of the ambiguous case is visible instead of assumed.
	AckedAmbiguous int `json:"acked_ambiguous"`

	// ReassignedSinceLast counts ids now held by a different consumer: taken by
	// XAutoClaim. Says nothing about the worker, and is why a per-consumer
	// pending count undercounts for any job running past the idle threshold.
	ReassignedSinceLast int `json:"reassigned_since_last"`

	StillHeldSinceLast int `json:"still_held_since_last"`

	// DiffValid is false when there was no previous sample to compare against,
	// or when the group's pending list came back at the read limit and may
	// therefore be incomplete. A truncated read would make still-present ids
	// look acknowledged, which is the other way this signal could lie.
	DiffValid bool `json:"diff_valid"`

	// ---- fleet context, stored so the veto can be reconstructed ------------

	FleetSize        int `json:"fleet_size"`
	FleetSilentCount int `json:"fleet_silent_count"`

	// ---- scorer output -----------------------------------------------------

	// Score is whatever the active scorer returned. ScorerVersion names the rule
	// that produced it, so samples taken under different rules are never
	// compared by accident.
	Score         float64 `json:"score"`
	ScorerVersion string  `json:"scorer_version" gorm:"index"`

	// ---- recorded scorer components, not acted on --------------------------
	//
	// Each signal's confidence that this worker is ALIVE, 0..1. Recorded rather
	// than combined so that both combination forms and every leave-one-out mask
	// can be evaluated from ONE run's data instead of one run each.
	//
	// Explicit column names: GORM's naming of fields containing digits is
	// ambiguous, and scripts/scorecheck.sql depends on these exact spellings.
	ConfS1 float64 `json:"conf_s1" gorm:"column:conf_s1"`
	ConfS2 float64 `json:"conf_s2" gorm:"column:conf_s2"`
	ConfA1 float64 `json:"conf_a1" gorm:"column:conf_a1"`
	ConfA2 float64 `json:"conf_a2" gorm:"column:conf_a2"`

	// Both combination forms, stored side by side. Which one is right is the
	// open question, and these columns are the data that answers it.
	ScoreMax float64 `json:"score_max" gorm:"column:score_max"`
	ScoreSum float64 `json:"score_sum" gorm:"column:score_sum"`

	// The correlated-silence veto is a GATE, not a term, so it is recorded
	// separately rather than folded into a score where a strong individual
	// signal could outvote it.
	VetoFired bool `json:"veto_fired" gorm:"column:veto_fired"`
}
