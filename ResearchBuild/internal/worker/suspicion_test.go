package worker

// Tests for the recording scorer.
//
// The point of these is to pin the behaviour that is easy to get wrong and
// invisible when it is: nil meaning "no evidence" rather than zero, a positive
// in history still counting after the current sample has gone dark, and the
// scorer returning zero so that running it cannot change a recovery decision.
//
//	go test ./internal/worker/ -run TestScorer -v

import (
	"math"
	"testing"
	"time"

	"MTL_Scheduler_PII_Test/internal/models"
)

const eps = 1e-9

func closeTo(a, b float64) bool { return math.Abs(a-b) < eps }

// i64 returns a pointer, for the sample's optional fields.
func i64(v int64) *int64 { return &v }

var base = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

// sample builds a sample observed at base + offset, with nothing set. Each test
// turns on only the fields it is about, so an accidental dependency on another
// field shows up as a failure rather than passing quietly.
func sample(offset time.Duration) models.WorkerSignalSample {
	return models.WorkerSignalSample{
		WorkerId:   "w1",
		ObservedAt: base.Add(offset),
	}
}

// ---------------------------------------------------------------------------
// freshness
// ---------------------------------------------------------------------------

func TestScorerFreshness(t *testing.T) {
	full := 15 * time.Second
	zero := 45 * time.Second

	cases := []struct {
		name string
		age  time.Duration
		want float64
	}{
		{"at zero age", 0, 1},
		{"inside the full window", 10 * time.Second, 1},
		{"exactly at fullWithin", 15 * time.Second, 1},
		{"halfway down the ramp", 30 * time.Second, 0.5},
		{"exactly at zeroBy", 45 * time.Second, 0},
		{"past zeroBy", 90 * time.Second, 0},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := freshness(c.age, full, zero); !closeTo(got, c.want) {
				t.Fatalf("freshness(%v) = %v, want %v", c.age, got, c.want)
			}
		})
	}

	t.Run("degenerate window does not divide by zero", func(t *testing.T) {
		if got := freshness(20*time.Second, 15*time.Second, 15*time.Second); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})
}

// ---------------------------------------------------------------------------
// S1
// ---------------------------------------------------------------------------

func TestScorerConfS1(t *testing.T) {
	t.Run("polling now is full confidence", func(t *testing.T) {
		cur := sample(0)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = i64(4_000)

		if got := confS1(&cur, nil); !closeTo(got, 1) {
			t.Fatalf("got %v, want 1", got)
		}
	})

	t.Run("idle past the ceiling is not a positive", func(t *testing.T) {
		cur := sample(0)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = i64(9_000)

		if got := confS1(&cur, nil); got != 0 {
			t.Fatalf("got %v, want 0 with no history to fall back on", got)
		}
	})

	t.Run("consumer not seen is absence, not a negative", func(t *testing.T) {
		// Redis unreadable. The worker said nothing either way, so this must
		// not be treated as having observed it silent.
		cur := sample(0)
		cur.ConsumerSeen = false
		cur.ConsumerIdleMs = i64(100)

		if got := confS1(&cur, nil); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("nil idle is absence", func(t *testing.T) {
		cur := sample(0)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = nil

		if got := confS1(&cur, nil); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("a positive in history still counts, decayed", func(t *testing.T) {
		// Alive 30s ago, dark since: halfway down the S1 ramp.
		old := sample(0)
		old.ConsumerSeen = true
		old.ConsumerIdleMs = i64(1_000)

		cur := sample(30 * time.Second)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = i64(31_000)

		got := confS1(&cur, []models.WorkerSignalSample{old})
		if !closeTo(got, 0.5) {
			t.Fatalf("got %v, want 0.5", got)
		}
	})

	t.Run("a positive older than the window is gone", func(t *testing.T) {
		old := sample(0)
		old.ConsumerSeen = true
		old.ConsumerIdleMs = i64(1_000)

		cur := sample(90 * time.Second)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = i64(91_000)

		if got := confS1(&cur, []models.WorkerSignalSample{old}); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("the newest positive wins", func(t *testing.T) {
		older := sample(0)
		older.ConsumerSeen = true
		older.ConsumerIdleMs = i64(1_000)

		newer := sample(20 * time.Second)
		newer.ConsumerSeen = true
		newer.ConsumerIdleMs = i64(1_000)

		cur := sample(30 * time.Second)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = i64(11_000)

		// newest positive is 10s old, inside the full window
		got := confS1(&cur, []models.WorkerSignalSample{older, newer})
		if !closeTo(got, 1) {
			t.Fatalf("got %v, want 1", got)
		}
	})
}

// ---------------------------------------------------------------------------
// S2
// ---------------------------------------------------------------------------

func TestScorerConfS2(t *testing.T) {
	t.Run("a clean acknowledgement is full confidence", func(t *testing.T) {
		cur := sample(0)
		cur.DiffValid = true
		cur.AckedSinceLast = 1

		if got := confS2(&cur, nil); !closeTo(got, 1) {
			t.Fatalf("got %v, want 1", got)
		}
	})

	t.Run("an ambiguous acknowledgement is partial", func(t *testing.T) {
		cur := sample(0)
		cur.DiffValid = true
		cur.AckedAmbiguous = 2

		if got := confS2(&cur, nil); !closeTo(got, AmbiguousAckWeight) {
			t.Fatalf("got %v, want %v", got, AmbiguousAckWeight)
		}
	})

	t.Run("a clean acknowledgement outranks an ambiguous one", func(t *testing.T) {
		cur := sample(0)
		cur.DiffValid = true
		cur.AckedSinceLast = 1
		cur.AckedAmbiguous = 5

		if got := confS2(&cur, nil); !closeTo(got, 1) {
			t.Fatalf("got %v, want 1", got)
		}
	})

	t.Run("an invalid diff is ignored, not counted as silence", func(t *testing.T) {
		// A truncated pending read makes still-present ids look acknowledged,
		// so the sweep must not be read either way.
		cur := sample(0)
		cur.DiffValid = false
		cur.AckedSinceLast = 3

		if got := confS2(&cur, nil); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("reassignment is not an acknowledgement", func(t *testing.T) {
		// The reclaimer took the message. That is the [03] case and it must
		// never be credited to the worker.
		cur := sample(0)
		cur.DiffValid = true
		cur.ReassignedSinceLast = 4

		if got := confS2(&cur, nil); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("an acknowledgement in history decays over four sweeps", func(t *testing.T) {
		old := sample(0)
		old.DiffValid = true
		old.AckedSinceLast = 1

		cur := sample(60 * time.Second)
		cur.DiffValid = true

		if got := confS2(&cur, []models.WorkerSignalSample{old}); got != 0 {
			t.Fatalf("got %v, want 0 at S2ZeroBy", got)
		}
	})
}

// ---------------------------------------------------------------------------
// A1 and A2
// ---------------------------------------------------------------------------

func TestScorerConfA1(t *testing.T) {
	t.Run("nil means never completed anything, not long ago", func(t *testing.T) {
		cur := sample(0)
		cur.LastCompletionAgeMs = nil

		if got := confA1(&cur); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("a recent completion is full confidence", func(t *testing.T) {
		cur := sample(0)
		cur.LastCompletionAgeMs = i64(4_000)

		if got := confA1(&cur); !closeTo(got, 1) {
			t.Fatalf("got %v, want 1", got)
		}
	})

	t.Run("decays between its window and zero", func(t *testing.T) {
		cur := sample(0)
		cur.LastCompletionAgeMs = i64(37_500) // halfway from 15s to 60s

		if got := confA1(&cur); !closeTo(got, 0.5) {
			t.Fatalf("got %v, want 0.5", got)
		}
	})
}

func TestScorerConfA2(t *testing.T) {
	t.Run("nil means no open attempt, which is absence", func(t *testing.T) {
		// An idle worker emits no attempt beats. That is not the same as a
		// worker whose beats have stopped.
		cur := sample(0)
		cur.LastAttemptBeatAgeMs = nil

		if got := confA2(&cur); got != 0 {
			t.Fatalf("got %v, want 0", got)
		}
	})

	t.Run("a recent beat is full confidence", func(t *testing.T) {
		cur := sample(0)
		cur.LastAttemptBeatAgeMs = i64(5_000)

		if got := confA2(&cur); !closeTo(got, 1) {
			t.Fatalf("got %v, want 1", got)
		}
	})

	t.Run("a long task keeps A2 alive where A1 and S2 are dark", func(t *testing.T) {
		// Measured in the [09] smoke test: five consecutive sweeps of a 90s
		// task with no acknowledgements and no completion, A2 under 5,076 ms
		// throughout. This is the case A2 was added for.
		cur := sample(0)
		cur.DiffValid = true          // no acks
		cur.LastCompletionAgeMs = nil // never completed
		cur.LastAttemptBeatAgeMs = i64(5_076)
		cur.ConsumerSeen = true
		cur.ConsumerIdleMs = i64(60_000) // saturated, not polling

		if got := confS2(&cur, nil); got != 0 {
			t.Fatalf("S2 = %v, want 0", got)
		}
		if got := confA1(&cur); got != 0 {
			t.Fatalf("A1 = %v, want 0", got)
		}
		if got := confS1(&cur, nil); got != 0 {
			t.Fatalf("S1 = %v, want 0", got)
		}
		if got := confA2(&cur); !closeTo(got, 1) {
			t.Fatalf("A2 = %v, want 1 — this is the whole reason A2 exists", got)
		}
	})
}

// ---------------------------------------------------------------------------
// veto
// ---------------------------------------------------------------------------

func TestScorerVeto(t *testing.T) {
	cases := []struct {
		name   string
		size   int
		silent int
		seen   bool
		want   bool
	}{
		{"one of three is not correlated", 3, 1, true, false},
		{"two of three reaches the fraction", 3, 2, true, true},
		{"all of three", 3, 3, true, true},
		{"silent AND invisible in Redis is a dead fleet, not a shared failure", 3, 3, false, false},
		{"a fleet of one carries no information", 1, 1, true, false},
		{"an empty fleet abstains", 0, 0, true, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cur := sample(0)
			cur.FleetSize = c.size
			cur.FleetSilentCount = c.silent
			cur.ConsumerSeen = c.seen

			if got := vetoFired(&cur); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Score: the contract
// ---------------------------------------------------------------------------

func TestScorerRecordsButDoesNotDecide(t *testing.T) {
	cur := sample(0)
	cur.ConsumerSeen = true
	cur.ConsumerIdleMs = i64(1_000)
	cur.DiffValid = true
	cur.AckedSinceLast = 2
	cur.LastCompletionAgeMs = i64(3_000)
	cur.LastAttemptBeatAgeMs = i64(2_000)
	cur.FleetSize = 3
	cur.FleetSilentCount = 1

	score, version := RecordingScorer{}.Score(&cur, nil)

	// The property that makes this safe to run against a measured system.
	if score != 0 {
		t.Fatalf("Score returned %v; the recording scorer must return 0 so no recovery can be deferred", score)
	}
	if version != scorerVersion {
		t.Fatalf("version = %q, want %q", version, scorerVersion)
	}

	// Every signal is at full strength here.
	for name, got := range map[string]float64{
		"ConfS1": cur.ConfS1, "ConfS2": cur.ConfS2,
		"ConfA1": cur.ConfA1, "ConfA2": cur.ConfA2,
	} {
		if !closeTo(got, 1) {
			t.Errorf("%s = %v, want 1", name, got)
		}
	}
	if !closeTo(cur.ScoreMax, 1) {
		t.Errorf("ScoreMax = %v, want 1", cur.ScoreMax)
	}
	if !closeTo(cur.ScoreSum, 4) {
		t.Errorf("ScoreSum = %v, want 4", cur.ScoreSum)
	}
	if cur.VetoFired {
		t.Errorf("VetoFired = true at one silent of three")
	}
}

func TestScorerDeadWorkerScoresZero(t *testing.T) {
	// Every signal dark, as measured across 50 post-death sweeps in [07] and
	// [08]: consumer idle climbing without bound, no acknowledgements, no
	// completion, no attempt beat.
	cur := sample(0)
	cur.ConsumerSeen = true
	cur.ConsumerIdleMs = i64(294_400)
	cur.DiffValid = true
	cur.AckedSinceLast = 0
	cur.LastCompletionAgeMs = i64(306_636)
	cur.LastAttemptBeatAgeMs = i64(240_000)
	cur.FleetSize = 3
	cur.FleetSilentCount = 1

	RecordingScorer{}.Score(&cur, nil)

	if cur.ScoreMax != 0 {
		t.Fatalf("ScoreMax = %v, want 0 for a worker dark on every signal", cur.ScoreMax)
	}
	if cur.ScoreSum != 0 {
		t.Fatalf("ScoreSum = %v, want 0", cur.ScoreSum)
	}
}

func TestScorerNilSampleIsSafe(t *testing.T) {
	if score, version := (RecordingScorer{}).Score(nil, nil); score != 0 || version != scorerVersion {
		t.Fatalf("Score(nil) = (%v, %q)", score, version)
	}
}

func TestScorerNoopRecordsNothing(t *testing.T) {
	cur := sample(0)
	cur.ConsumerSeen = true
	cur.ConsumerIdleMs = i64(1_000)

	score, version := NoopScorer{}.Score(&cur, nil)

	if score != 0 || version != "noop" {
		t.Fatalf("got (%v, %q)", score, version)
	}
	if cur.ConfS1 != 0 || cur.ScoreMax != 0 {
		t.Fatalf("NoopScorer wrote to the sample: ConfS1=%v ScoreMax=%v", cur.ConfS1, cur.ScoreMax)
	}
}

// ---------------------------------------------------------------------------
// max and sum, which is the open question
// ---------------------------------------------------------------------------

func TestScorerMaxAndSumDiffer(t *testing.T) {
	// One strong signal against several weak ones. Max cannot tell these
	// apart; sum can. Which behaviour is wanted is exactly what the recorded
	// columns are for, so this test only pins that the two forms are not the
	// same number.
	oneStrong := sample(0)
	oneStrong.ConsumerSeen = true
	oneStrong.ConsumerIdleMs = i64(1_000) // S1 = 1
	RecordingScorer{}.Score(&oneStrong, nil)

	severalWeak := sample(0)
	severalWeak.LastCompletionAgeMs = i64(37_500)  // A1 = 0.5
	severalWeak.LastAttemptBeatAgeMs = i64(30_000) // A2 = 0.5
	RecordingScorer{}.Score(&severalWeak, nil)

	if !closeTo(oneStrong.ScoreMax, 1) || !closeTo(severalWeak.ScoreMax, 0.5) {
		t.Fatalf("max: one strong = %v, several weak = %v", oneStrong.ScoreMax, severalWeak.ScoreMax)
	}
	if !closeTo(oneStrong.ScoreSum, 1) || !closeTo(severalWeak.ScoreSum, 1) {
		t.Fatalf("sum: one strong = %v, several weak = %v", oneStrong.ScoreSum, severalWeak.ScoreSum)
	}
	if !closeTo(oneStrong.ScoreSum, severalWeak.ScoreSum) {
		t.Fatalf("expected sum to be unable to distinguish these two cases")
	}
	if closeTo(oneStrong.ScoreMax, severalWeak.ScoreMax) {
		t.Fatalf("expected max to distinguish them")
	}
}

func TestScorerMaxOf(t *testing.T) {
	if got := maxOf(); got != 0 {
		t.Fatalf("maxOf() = %v, want 0", got)
	}
	if got := maxOf(0.2, 0.9, 0.4); !closeTo(got, 0.9) {
		t.Fatalf("got %v, want 0.9", got)
	}
	if got := maxOf(0, 0, 0); got != 0 {
		t.Fatalf("got %v, want 0", got)
	}
}
