package worker

// Experiment arms for the adaptive-recovery study.
//
// WHAT THIS FILE IS FOR
//
// Everything measured up to 2026-11-05 is about the SIGNALS: do they vary, do
// they discriminate, are they trustworthy. None of it compares the method
// against the baseline, because there was no way to switch between them. This
// file is that switch, and nothing else. It contains no scoring rule.
//
// THE SCORING RULE IS NOT HERE AND IS NOT IN THIS FILE'S SCOPE.
// It lives in suspicion.go and is deliberately unwritten. While ActiveScorer
// is NoopScorer (returning 0), EVERY arm below behaves exactly like the
// baseline, so this file can be merged and run before the rule exists without
// changing a single measurement. That property is the reason it is safe to
// ship now.
//
// THE ONE SAFETY PROPERTY THAT MATTERS
//
// The arm can only ever DEFER a recovery. It is consulted AFTER the baseline
// rule has already returned "gone", and its only power is to turn that back
// into "not yet". It can never declare a worker gone that the baseline thought
// alive, and it can never shorten any timeout.
//
// This is not a limitation to work around later. It follows from the signals
// themselves: every usable signal in this system is proof OF LIFE and never
// proof of death, so the only sound inference is "there is evidence this
// worker is alive, so do not recover from it yet". It also matches the cost
// structure — an early recovery duplicates work, a late one only delays it.
//
// WHERE THE HISTORY COMES FROM  (read this before running an arm)
//
// The scorer needs SignalHistory, which lives in memory in whichever process
// runs StartSignalSweep. The recovery decision runs in the RECLAIMER. If those
// are two separate processes, the reclaimer has no history, every lookup
// misses, and every arm silently degrades to the baseline — producing a run
// that looks completed and means nothing.
//
// So arm runs MUST put the sweep and the reclaimer in the SAME process:
//
//     ROLE=reclaimer,monitor
//
// armHistoryMisses counts the lookups that found nothing. Check it is zero
// before believing any arm result. See scripts/armcheck.sql.

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

// Arm names one experiment condition.
type Arm string

const (
	// ArmBaseline is the unmodified system: the 30s heartbeat check decides,
	// nothing else is consulted. This is the default and the control.
	ArmBaseline Arm = "baseline"

	// ArmMethod is every signal available to the scorer.
	ArmMethod Arm = "method"

	// The leave-one-out arms. Each removes exactly one signal so its
	// contribution is separable, which is the only reason the additive form was
	// chosen for the scoring rule (worklog entry 25).
	ArmNoS1   Arm = "no-s1"
	ArmNoS2   Arm = "no-s2"
	ArmNoA1   Arm = "no-a1"
	ArmNoVeto Arm = "no-veto"
)

// SignalMask says which signals the active arm permits. A scorer MAY read
// ActiveMask to honour the leave-one-out arms; one that ignores it will produce
// identical results for every arm, which armcheck.sql will show as suspicious.
type SignalMask struct {
	S1   bool // Redis consumer activity
	S2   bool // Redis pending-membership turnover
	A1   bool // Postgres recent completion
	Veto bool // correlated-silence veto
}

var armMasks = map[Arm]SignalMask{
	ArmBaseline: {},
	ArmMethod:   {S1: true, S2: true, A1: true, Veto: true},
	ArmNoS1:     {S1: false, S2: true, A1: true, Veto: true},
	ArmNoS2:     {S1: true, S2: false, A1: true, Veto: true},
	ArmNoA1:     {S1: true, S2: true, A1: false, Veto: true},
	ArmNoVeto:   {S1: true, S2: true, A1: true, Veto: false},
}

var (
	armOnce sync.Once

	activeArm = ArmBaseline

	// ActiveMask is read by the scorer. Set once at startup, never mutated
	// afterwards, so no lock is needed on the read path.
	ActiveMask = SignalMask{}

	// deferThreshold is the score at or above which the arm defers a recovery.
	//
	// A fixed number, on purpose. The adaptive quantity in this study is the
	// SCORE, not this comparison; a fixed bar against an adaptive score is the
	// design, not a shortcut. The scale is whatever the scorer author chooses,
	// so this is overridable with RECOVERY_DEFER_SCORE.
	deferThreshold = 1.0

	// armHistoryMisses counts decisions where no usable sample was found. A
	// non-zero value on an arm run invalidates it: see the header note.
	armHistoryMisses atomic.Int64

	// armDeferrals counts recoveries this arm turned into a wait.
	armDeferrals atomic.Int64

	// armSuperseded counts deferrals refused because the claiming instance had
	// already been replaced. Non-zero means the caller's own guard is missing:
	// prepareRecovery is supposed to catch these before calling in at all.
	armSuperseded atomic.Int64
)

// loadArm reads the configuration once.
//
//	RECOVERY_ARM           baseline | method | no-s1 | no-s2 | no-a1 | no-veto
//	RECOVERY_DEFER_SCORE   float, default 1.0
//
// An unrecognised arm name is a hard stop rather than a fallback to baseline: a
// typo that silently runs the control would be discovered only after the run.
func loadArm() {
	name := strings.ToLower(strings.TrimSpace(os.Getenv("RECOVERY_ARM")))
	if name == "" {
		name = string(ArmBaseline)
	}
	mask, ok := armMasks[Arm(name)]
	if !ok {
		slog.Error("RECOVERY_ARM is not a known arm; refusing to guess",
			"got", name,
			"known", "baseline, method, no-s1, no-s2, no-a1, no-veto")
		os.Exit(2)
	}
	activeArm = Arm(name)
	ActiveMask = mask

	if v, err := strconv.ParseFloat(os.Getenv("RECOVERY_DEFER_SCORE"), 64); err == nil {
		deferThreshold = v
	}

	if activeArm == ArmBaseline {
		slog.Info("recovery arm: baseline, signals not consulted")
		return
	}
	// Deliberately does NOT call scorerName() here. loadArm runs inside
	// armOnce.Do, and scorerName invokes the scorer; a scorer that reads the
	// arm by calling ActiveArm() would re-enter the same sync.Once and
	// deadlock. StartSignalSweep logs the scorer separately at startup.
	slog.Warn("RECOVERY ARM ACTIVE — the recovery decision is no longer the unmodified rule",
		"arm", activeArm,
		"defer_at_score", deferThreshold,
		"s1", mask.S1, "s2", mask.S2, "a1", mask.A1, "veto", mask.Veto,
		"note", "with NoopScorer this arm is behaviourally identical to baseline")
}

// ActiveArm reports the arm in force. Safe to call from anywhere.
func ActiveArm() Arm {
	armOnce.Do(loadArm)
	return activeArm
}

// ArmCounters reports the numbers that say whether an arm run is valid at all.
// Logged at shutdown by the reclaimer, and worth printing in any report.
func ArmCounters() (deferrals, historyMisses, superseded int64) {
	return armDeferrals.Load(), armHistoryMisses.Load(), armSuperseded.Load()
}

// armDefersRecovery is the whole of the arm's effect on the system.
//
// It is called ONLY when the baseline has already decided the worker is gone.
// Returning true turns that decision into a wait; returning false leaves the
// baseline's verdict untouched.
//
// Three conditions make it return false, each conservative on purpose:
//   - the baseline said the worker is alive        (never consulted)
//   - the arm is baseline                           (control)
//   - no sample, or a stale sample, for this worker  (absence is not evidence)
func armDefersRecovery(ctx context.Context, jobId string, attempt models.Attempt) bool {
	armOnce.Do(loadArm)

	if activeArm == ArmBaseline {
		return false
	}

	history := SignalHistory(attempt.WorkerId)
	if len(history) == 0 {
		armHistoryMisses.Add(1)
		slog.Warn("recovery arm: no signal history for this worker, falling back to the baseline verdict",
			"worker_id", attempt.WorkerId, "arm", activeArm,
			"hint", "is the sweep running in this process? ROLE=reclaimer,monitor")
		return false
	}

	latest := history[len(history)-1]

	// A sample older than a few sweeps describes a system that has moved on.
	// Three intervals tolerates one missed sweep without accepting a stale one.
	if age := time.Now().UTC().Sub(latest.ObservedAt); age > 3*signalSweepInterval {
		armHistoryMisses.Add(1)
		slog.Warn("recovery arm: newest sample is too old to be evidence",
			"worker_id", attempt.WorkerId, "sample_age", age,
			"max_age", 3*signalSweepInterval)
		return false
	}

	score, version := ActiveScorer.Score(&latest, history)
	if score < deferThreshold {
		return false
	}

	// SAFETY NET, duplicating the check prepareRecovery is expected to make.
	// Placed here rather than at the top of the function on purpose: it costs a
	// database read, and it only matters on the rare path where the arm would
	// actually defer. A superseded instance is the one verdict the arm must
	// never override — the signals describe the REPLACEMENT process, not the
	// one holding the work — and getting it wrong is silent: the method would
	// strand work the baseline recovers correctly.
	if attemptOwnerSuperseded(ctx, attempt) {
		armSuperseded.Add(1)
		slog.Warn("recovery arm: refusing to defer, the claiming instance has been superseded",
			"job_id", jobId,
			"worker_id", attempt.WorkerId,
			"attempt_id", attempt.AttemptId,
			"note", "prepareRecovery should have caught this before calling in")
		return false
	}

	armDeferrals.Add(1)

	// The deferral has to be countable from the database, because it is the
	// method's entire output. Without this event an arm run and a baseline run
	// are indistinguishable in the data when nothing happens to go wrong.
	events.LogEvent(ctx, jobId, "task.recovery_deferred_by_signals", "reclaimer")

	slog.Warn("recovery DEFERRED by signals: the baseline would have recovered from this worker",
		"job_id", jobId,
		"worker_id", attempt.WorkerId,
		"attempt_id", attempt.AttemptId,
		"arm", activeArm,
		"score", score,
		"scorer", version,
		"threshold", deferThreshold)

	return true
}
