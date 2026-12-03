package worker

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/redis/go-redis/v9"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/models"
)

// pendingEntry is one message a consumer is holding, and how long it has been
// held. The age matters as much as the id: see diffPendingMembership.
type pendingEntry struct {
	id    string
	ageMs int64
}

// redisConsumerFacts is what one sweep learns about one consumer from Redis.
//
// This half matters more than the Postgres half. Redis maintains it as a
// consequence of the worker reading and acknowledging, so it keeps being true
// after the worker's database writes have stopped — which is exactly the case
// the study is about.
type redisConsumerFacts struct {
	seen            bool
	pending         int64
	oldestPendingMs int64
	idleMs          int64
	entries         []pendingEntry
}

// redisGroupView is one sweep's picture of the whole consumer group.
//
// owner maps every pending message id to the consumer currently holding it.
// That is what makes the difference between an acknowledgement and a reclaim
// visible: an id that has left the map was acked by somebody, while an id whose
// owner has changed was taken by XAutoClaim.
//
// truncated is set when the pending read came back at the limit, meaning the
// map may be missing entries. A missing id looks acknowledged, so every diff
// computed from a truncated view is discarded rather than trusted.
type redisGroupView struct {
	byConsumer map[string]*redisConsumerFacts
	owner      map[string]string
	truncated  bool
}

// collectRedisFacts asks Redis, once per queue, about every consumer in the
// group, and folds the answers together by consumer name.
//
// Two calls per queue, not per worker. XInfoConsumers gives a row for every
// consumer; XPendingExt without a Consumer filter returns the whole group's
// pending entries, each carrying the consumer that holds it and how long it has
// been held. Per-consumer calls are only needed after a verdict, to collect ids
// for XCLAIM.
//
// The pending COUNT comes from XInfoConsumers and is exact. XPendingExt is
// capped by Count, which bounds how many entries are examined.
func collectRedisFacts(ctx context.Context, sampleSize int64) redisGroupView {
	view := redisGroupView{
		byConsumer: map[string]*redisConsumerFacts{},
		owner:      map[string]string{},
	}

	rdb := cache.Client
	if rdb == nil {
		return view
	}

	factsFor := func(name string) *redisConsumerFacts {
		f := view.byConsumer[name]
		if f == nil {
			f = &redisConsumerFacts{}
			view.byConsumer[name] = f
		}
		return f
	}

	for _, queue := range cache.AllowedQueues() {
		consumers, err := rdb.XInfoConsumers(ctx, queue, WorkerGroupA).Result()
		if err == nil {
			for _, c := range consumers {
				f := factsFor(c.Name)
				f.seen = true
				f.pending += c.Pending
				// go-redis v9 reports Idle as a time.Duration. If this does not
				// compile, the pinned version is older and reports milliseconds
				// as an integer; drop the conversion.
				if ms := c.Idle.Milliseconds(); ms > f.idleMs {
					f.idleMs = ms
				}
			}
		}

		ext, err := rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
			Stream: queue,
			Group:  WorkerGroupA,
			Start:  "-",
			End:    "+",
			Count:  sampleSize,
		}).Result()
		if err != nil {
			continue
		}
		if int64(len(ext)) >= sampleSize {
			view.truncated = true
		}
		for _, p := range ext {
			f := factsFor(p.Consumer)
			age := p.Idle.Milliseconds()
			f.seen = true
			f.entries = append(f.entries, pendingEntry{id: p.ID, ageMs: age})
			view.owner[p.ID] = p.Consumer
			if age > f.oldestPendingMs {
				f.oldestPendingMs = age
			}
		}
	}
	return view
}

// CollectSignals takes one observation of every live worker.
//
// It never returns a partial failure as an empty result: if Redis cannot be
// reached the Postgres half is still recorded with ConsumerSeen false, because
// "we could not see Redis" and "this worker holds nothing" are different facts
// and only one of them is evidence.
//
// Ages are computed in Go against a single instant, so every worker in a sweep
// is judged against the same clock. Evaluating now() per row would let query
// time leak into the measurements as noise.
func CollectSignals(ctx context.Context) ([]models.WorkerSignalSample, error) {
	now := time.Now().UTC()
	sweepID := ulid.Make().String()

	live, err := LiveWorkerSignals(ctx)
	if err != nil {
		return nil, err
	}

	view := collectRedisFacts(ctx, signalPendingSampleSize)

	// The fleet view, taken from this same sweep, so the correlated-silence
	// veto can be reconstructed later exactly as the detector would have seen
	// it. Silence is measured against the existing freshness window; that is an
	// observation threshold here, not a decision.
	silent := 0
	for _, s := range live {
		age, ok := s.HeartbeatAge(now)
		if !ok || age > workerHeartbeatFreshnessWindow {
			silent++
		}
	}

	samples := make([]models.WorkerSignalSample, 0, len(live))
	for _, s := range live {
		sample := models.WorkerSignalSample{
			SweepID:            sweepID,
			ObservedAt:         now,
			WorkerId:           s.WorkerId,
			InstanceId:         s.InstanceId,
			RunningAttempts:    s.RunningAttempts,
			Capacity:           s.Capacity,
			UnfinishedAttempts: s.UnfinishedAttempts,
			FleetSize:          len(live),
			FleetSilentCount:   silent,
		}

		if age, ok := s.HeartbeatAge(now); ok {
			ms := age.Milliseconds()
			sample.HeartbeatAgeMs = &ms
		}
		if age, ok := s.SinceLastCompletion(now); ok {
			ms := age.Milliseconds()
			sample.LastCompletionAgeMs = &ms
		}
		if age, ok := s.SinceLastAttemptBeat(now); ok {
			ms := age.Milliseconds()
			sample.LastAttemptBeatAgeMs = &ms
		}

		// Consumer name equals worker_id: SetupWorker passes worker_id as the
		// Consumer argument (worker.go:443) and ReadStreams puts it straight
		// into XReadGroupArgs.Consumer (worker.go:301).
		if f := view.byConsumer[s.WorkerId]; f != nil && f.seen {
			sample.ConsumerSeen = true
			pending := f.pending
			sample.PendingCount = &pending
			oldest := f.oldestPendingMs
			sample.PendingOldestIdleMs = &oldest
			idle := f.idleMs
			sample.ConsumerIdleMs = &idle
			sample.PendingEntries = encodePendingEntries(f.entries)

			diffPendingMembership(&sample, view, s.WorkerId, now)
		}

		samples = append(samples, sample)
	}

	return samples, nil
}

// diffPendingMembership compares this worker's held messages against the ones
// it held on the previous sweep, and classifies what happened to each.
//
// This is what rescues the pending signal at saturation. A worker at capacity
// has a constant pending COUNT — every completion is immediately replaced by a
// new claim — so the count carries no information about whether it is still
// working. Membership still turns over.
//
// Four outcomes, and they are not equivalent evidence:
//
//	acked       gone from the group, and too young at the previous sweep for
//	            the reclaimer to have taken it before this one. Nothing but the
//	            holder could have removed it. Proof the worker was alive.
//	ambiguous   gone from the group, but old enough that XAutoClaim could have
//	            taken it in between, in which case the RECLAIMER acknowledged
//	            it after running the job itself. Counting this as the worker's
//	            acknowledgement would report proof of life for a worker that
//	            had just been declared dead, which happens on every abrupt
//	            termination. Counted separately, never as evidence.
//	reassigned  now held by a different consumer. Taken by XAutoClaim and still
//	            pending. Says nothing about the worker.
//	stillHeld   unchanged.
//
// The age bound is exact rather than a heuristic. A message whose age was A at
// the previous sweep has age A+elapsed now, so it can only have crossed the
// reclaim threshold if A+elapsed >= reclaimIdleThreshold.
func diffPendingMembership(sample *models.WorkerSignalSample, view redisGroupView, workerID string, now time.Time) {
	if view.truncated {
		return // DiffValid stays false: a missing id would look acknowledged
	}

	history := SignalHistory(workerID)
	if len(history) == 0 {
		return // nothing to compare against yet
	}

	previous := history[len(history)-1]
	if !previous.ConsumerSeen {
		return
	}

	elapsed := now.Sub(previous.ObservedAt)
	if elapsed <= 0 {
		return
	}

	for _, e := range decodePendingEntries(previous.PendingEntries) {
		owner, present := view.owner[e.id]
		switch {
		case present && owner == workerID:
			sample.StillHeldSinceLast++
		case present:
			sample.ReassignedSinceLast++
		case time.Duration(e.ageMs)*time.Millisecond+elapsed < reclaimIdleThreshold:
			sample.AckedSinceLast++
		default:
			sample.AckedAmbiguous++
		}
	}
	sample.DiffValid = true
}

// encodePendingEntries renders entries as "id:ageMs" pairs, comma separated.
// Stream ids contain a dash but never a colon, so the separator is unambiguous.
func encodePendingEntries(entries []pendingEntry) string {
	if len(entries) == 0 {
		return ""
	}
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, e.id+":"+strconv.FormatInt(e.ageMs, 10))
	}
	return strings.Join(parts, ",")
}

// decodePendingEntries parses what encodePendingEntries wrote. A malformed pair
// is skipped rather than guessed at: one unparsable entry must not turn into a
// phantom acknowledgement.
func decodePendingEntries(joined string) []pendingEntry {
	if joined == "" {
		return nil
	}
	parts := strings.Split(joined, ",")
	out := make([]pendingEntry, 0, len(parts))
	for _, p := range parts {
		i := strings.LastIndex(p, ":")
		if i < 0 {
			continue
		}
		age, err := strconv.ParseInt(p[i+1:], 10, 64)
		if err != nil {
			continue
		}
		out = append(out, pendingEntry{id: p[:i], ageMs: age})
	}
	return out
}
