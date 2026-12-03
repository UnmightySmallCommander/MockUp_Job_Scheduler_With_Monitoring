package worker

// ============================================================================
// THE SCORING RULE — RECORDING ONLY, NOT DECIDING.
// ============================================================================
//
// This computes every component of the score and writes all of them onto the
// sample. It then returns ZERO, so nothing defers and no recovery decision is
// changed by it. That is deliberate and it is the whole design of this stage.
//
// WHY RECORD INSTEAD OF DECIDE
//
// The two open questions are how the per-signal confidences should combine
// (maximum or sum) and how much each signal contributes (the leave-one-out
// arms). Deciding inside the process would need a separate run for every
// combination: 2 forms x 6 masks x however many thresholds. Recording the four
// components instead lets ONE run answer all of them, because every
// combination is a function of the stored columns and can be computed
// afterwards in SQL. See scripts/scorecheck.sql.
//
// It also keeps the measured results clean. A run with this scorer active
// behaves identically to the baseline, so the signal measurements made with it
// are directly comparable to every run made before it existed.
//
// WHAT IT PRODUCES, per sample:
//
//	ConfS1..ConfA2   each signal's confidence that this worker is ALIVE, 0..1
//	ScoreMax         max of the four
//	ScoreSum         sum of the four
//	VetoFired        whether correlated silence makes the evidence unreadable
//
// TWO CONSTRAINTS CARRIED FORWARD, so they are not re-litigated:
//
//  1. The heartbeat is the MEASUREMENT, not an input. Silence is what the score
//     is weighed against, so feeding heartbeat age in would let the measurement
//     move its own bar.
//
//  2. Every signal here is proof of LIFE and never proof of death. A low value
//     establishes the worker is alive; a high one establishes nothing. So the
//     confidences only ever rise on positive evidence, and absence contributes
//     zero rather than negative. This is why the output is confidence-of-life
//     rather than risk-of-death: a risk number would have to treat absence as
//     evidence, which is the one inference the measurements do not support.
//
// WHAT IS NOT MASKED HERE
//
// ActiveMask is deliberately NOT applied. The four components are recorded raw
// so that every leave-one-out arm can be evaluated from one run's data. Masking
// belongs in whichever scorer eventually decides, and in the analysis.

import (
	"os"
	"strings"
	"time"

	"MTL_Scheduler_PII_Test/internal/models"
)

// Scorer turns one observation plus that worker's recent history into a
// confidence that the worker is alive.
//
// cur is a POINTER so a recording scorer can write its intermediate values back
// onto the sample. A deciding scorer may ignore that and only return a value.
type Scorer interface {
	// Score returns the confidence and a short identifier for the rule that
	// produced it. The identifier is written to every sample so that rows
	// produced under different rules are never compared by accident.
	Score(cur *models.WorkerSignalSample, history []models.WorkerSignalSample) (float64, string)
}

// NoopScorer returns zero for everything and records nothing. Kept so a run can
// be made with no scoring at all, for comparison against the recorded runs.
type NoopScorer struct{}

func (NoopScorer) Score(*models.WorkerSignalSample, []models.WorkerSignalSample) (float64, string) {
	return 0, "noop"
}

// ActiveScorer is what the sweep calls. Selected at startup from SCORER.
var ActiveScorer Scorer = RecordingScorer{}

// init picks the scorer. SCORER=noop reverts to recording nothing.
func init() {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SCORER")), "noop") {
		ActiveScorer = NoopScorer{}
	}
}

// ============================================================================
// Calibration constants.
//
// Each one traces to a measurement, named in its comment. They are starting
// points, not settled values: the whole reason the components are recorded
// separately is so these can be re-derived from stored data rather than guessed
// again.
// ============================================================================

var (
	// S1. A consumer idle below this returned from a blocking stream read
	// recently, which only a live process does.
	// FROM: Block: 5s in XREADGROUP; measured ceiling 5,030 ms over ~2,000 idle
	// samples in [01], never exceeded by a live polling worker in any run.
	ConsumerAliveWithinMs int64 = 5_100

	// A1. A completion this recent is evidence the worker was alive then.
	// FROM: measured p50 3.4-5.8 s, p90 12.5-18 s in [01]. Note the overlap:
	// this threshold sits INSIDE the healthy distribution, which is why A1 is
	// weak as a discriminator and useful only as coverage.
	CompletionRecentWithinMs int64 = 15_000

	// A2. An attempt heartbeat this recent means the worker said it was still
	// executing something.
	// FROM: 10 s emit interval per open attempt, verified worker-written in
	// [09]. One interval plus margin. PROVISIONAL: derived from 17 sweeps of
	// one worker, the thinnest constant here.
	AttemptBeatRecentWithinMs int64 = 15_000

	// S2. Weight given to an acknowledgement that MIGHT have been the
	// reclaimer's rather than the worker's. Not zero, because discarding it
	// throws away real information; not one, because counting it as proof is
	// the exact error the [03] fix exists to prevent.
	// CALIBRATE: no measurement sets this yet.
	AmbiguousAckWeight = 0.3

	// Decay windows. A positive stays at full strength for fullWithin, then
	// falls linearly to zero at zeroBy.
	//
	// S1 and S2 are observed only at sweep resolution, so their windows are
	// expressed in sweeps. A1 and A2 carry exact ages in the sample itself and
	// decay smoothly.
	S1FullWithin = 15 * time.Second // one sweep
	S1ZeroBy     = 45 * time.Second // three sweeps
	S2FullWithin = 15 * time.Second
	S2ZeroBy     = 60 * time.Second // four sweeps; acknowledgements are sparser
	A1FullWithin = 15 * time.Second // its own recency threshold
	A1ZeroBy     = 60 * time.Second
	A2FullWithin = 15 * time.Second // one beat interval plus margin
	A2ZeroBy     = 45 * time.Second

	// Fraction of the fleet silent at once before the correlated-silence veto
	// fires. The one quantity that cannot be replaced by a per-worker band,
	// because it exists to tell "this worker is sick" from "the database is
	// slow for everyone".
	// CALIBRATE: blocked on the simultaneous-death experiment. On a fleet of
	// three, two deaths is 0.67 and a database outage is 1.00, and nothing yet
	// establishes that a threshold sits between them.
	FleetSilentVetoFraction = 0.5
)

// scorerVersion names this rule. Bump it on any change to a constant or to the
// arithmetic, so stored rows are never compared across different rules.
const scorerVersion = "record-v1"

// ============================================================================
// RecordingScorer
// ============================================================================

type RecordingScorer struct{}

// Score computes every component, records all of them on cur, and returns zero.
//
// Returning zero is what makes this safe to run against a system under
// measurement: armDefersRecovery compares the result to deferThreshold, so a
// zero can never defer and the recovery path behaves exactly as the baseline.
func (RecordingScorer) Score(cur *models.WorkerSignalSample, history []models.WorkerSignalSample) (float64, string) {
	if cur == nil {
		return 0, scorerVersion
	}

	cur.VetoFired = vetoFired(cur)

	cur.ConfS1 = confS1(cur, history)
	cur.ConfS2 = confS2(cur, history)
	cur.ConfA1 = confA1(cur)
	cur.ConfA2 = confA2(cur)

	cur.ScoreMax = maxOf(cur.ConfS1, cur.ConfS2, cur.ConfA1, cur.ConfA2)
	cur.ScoreSum = cur.ConfS1 + cur.ConfS2 + cur.ConfA1 + cur.ConfA2

	// Recording only. Nothing defers on this.
	return 0, scorerVersion
}

// ============================================================================
// The veto
// ============================================================================

// vetoFired reports whether the fleet is silent together while Redis still
// answers — the signature of a shared dependency failing rather than one worker
// dying.
//
// It is a GATE, not a term. When it fires, the evidence about any individual
// worker is not interpretable, so no per-signal confidence should be allowed to
// outvote it. It is recorded separately for exactly that reason.
func vetoFired(cur *models.WorkerSignalSample) bool {
	if cur.FleetSize <= 0 {
		return false
	}
	// On a fleet of one, "all silent" and "this one is dead" are the same
	// observation. The ratio carries no information, so the veto abstains.
	if cur.FleetSize < 2 {
		return false
	}
	ratio := float64(cur.FleetSilentCount) / float64(cur.FleetSize)
	if ratio < FleetSilentVetoFraction {
		return false
	}
	// Silence alone is not correlated failure. A fleet that is silent AND
	// invisible in Redis is a fleet that died. The veto is for silence while
	// the other channel still reports.
	return cur.ConsumerSeen
}

// ============================================================================
// Per-signal confidence
// ============================================================================

// confS1: did this worker return from a blocking stream read recently?
func confS1(cur *models.WorkerSignalSample, history []models.WorkerSignalSample) float64 {
	age, ok := ageOfLastPositive(cur, history, func(s models.WorkerSignalSample) bool {
		// ConsumerSeen false means Redis was unreadable or had no consumer by
		// this name. Either way it is not a negative observation of the worker.
		return s.ConsumerSeen && s.ConsumerIdleMs != nil && *s.ConsumerIdleMs <= ConsumerAliveWithinMs
	})
	if !ok {
		return 0
	}
	return freshness(age, S1FullWithin, S1ZeroBy)
}

// confS2: did a message leave this worker's hold in a way only the worker could
// have caused?
//
// Two tiers. A clean acknowledgement is full strength. An ambiguous one — the
// id left, but it was old enough that the reclaimer could have taken it — is
// worth AmbiguousAckWeight, because it is real information that is not proof.
func confS2(cur *models.WorkerSignalSample, history []models.WorkerSignalSample) float64 {
	clean, okClean := ageOfLastPositive(cur, history, func(s models.WorkerSignalSample) bool {
		return s.DiffValid && s.AckedSinceLast > 0
	})
	if okClean {
		return freshness(clean, S2FullWithin, S2ZeroBy)
	}

	ambiguous, okAmbiguous := ageOfLastPositive(cur, history, func(s models.WorkerSignalSample) bool {
		return s.DiffValid && s.AckedAmbiguous > 0
	})
	if okAmbiguous {
		return AmbiguousAckWeight * freshness(ambiguous, S2FullWithin, S2ZeroBy)
	}

	return 0
}

// confA1: how long since this worker finished something?
//
// The sample carries the age directly, so no history walk is needed. nil means
// the worker has never completed anything, which is an absence of evidence and
// not a very old completion.
func confA1(cur *models.WorkerSignalSample) float64 {
	if cur.LastCompletionAgeMs == nil {
		return 0
	}
	return freshness(time.Duration(*cur.LastCompletionAgeMs)*time.Millisecond, A1FullWithin, A1ZeroBy)
}

// confA2: how long since this worker said it was still executing an attempt?
//
// nil means the worker holds no open attempt and so has nothing to report —
// again an absence, not a stale report. This is the signal that keeps reporting
// through a long task, when A1 and S2 are both silent for its whole duration.
func confA2(cur *models.WorkerSignalSample) float64 {
	if cur.LastAttemptBeatAgeMs == nil {
		return 0
	}
	return freshness(time.Duration(*cur.LastAttemptBeatAgeMs)*time.Millisecond, A2FullWithin, A2ZeroBy)
}

// ============================================================================
// Helpers
// ============================================================================

// freshness maps the age of a positive observation onto 0..1: full strength
// until fullWithin, then falling linearly to zero at zeroBy.
//
// Linear rather than exponential on purpose. The signals are near-binary — a
// low S1 means "polled", not "polled strongly" — so the decay expresses how
// long an observation remains relevant, not a probability. A linear ramp is
// readable in a results table; an exponential would imply precision the
// measurements do not support.
func freshness(age, fullWithin, zeroBy time.Duration) float64 {
	if age <= fullWithin {
		return 1
	}
	if age >= zeroBy || zeroBy <= fullWithin {
		return 0
	}
	return 1 - float64(age-fullWithin)/float64(zeroBy-fullWithin)
}

// ageOfLastPositive finds how long before cur this signal last proved life.
//
// cur is checked first, then history newest-first. cur may or may not already
// be present in history depending on the caller — the sweep scores before
// remembering, the recovery arm scores a sample taken from history — so
// checking cur explicitly makes the result the same either way.
//
// Samples observed after cur are skipped: history can contain a newer sample
// than the one being scored, and a positive from the future is not evidence
// about this moment.
func ageOfLastPositive(
	cur *models.WorkerSignalSample,
	history []models.WorkerSignalSample,
	positive func(models.WorkerSignalSample) bool,
) (time.Duration, bool) {
	if positive(*cur) {
		return 0, true
	}
	for i := len(history) - 1; i >= 0; i-- {
		s := history[i]
		if s.ObservedAt.After(cur.ObservedAt) {
			continue
		}
		if positive(s) {
			return cur.ObservedAt.Sub(s.ObservedAt), true
		}
	}
	return 0, false
}

func maxOf(values ...float64) float64 {
	out := 0.0
	for _, v := range values {
		if v > out {
			out = v
		}
	}
	return out
}
