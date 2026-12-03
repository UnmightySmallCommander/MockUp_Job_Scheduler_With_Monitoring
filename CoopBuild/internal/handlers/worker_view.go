package handlers

import (
	"context"
	"strings"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// workerItemFor builds the one shape both GET /workers and GET /workers/:id return for a worker, so the two can never disagree.
// The server works out health, uptime, queues and the policy comparison; the browser only displays them.
//
//   - hb is the worker's newest heartbeat, nil when it has never sent one.
//   - held is how many attempts the worker still holds (Claimed or Started).
//   - currentPolicy is the checksum of the PII policy last activated ("" when unknown).
func workerItemFor(w models.Worker, hb *models.WorkerHeartbeat, held int, currentPolicy string, now time.Time) WorkerListItem {
	item := WorkerListItem{
		WorkerId:           w.WorkerId,
		InstanceId:         w.InstanceId,
		ComponentType:      w.ComponentType,
		Hostname:           w.Hostname,
		StartedAt:          w.StartedAt,
		ConfiguredCapacity: w.ConfiguredCapacity,
		BuildRevision:      w.BuildRevision,
		ProcessID:          w.ProcessID,
		Queues:             splitQueues(w.Queues),
	}
	if hb != nil {
		item.LastHeartbeat = hb.OccurredAt
		item.RunningAttempts = hb.RunningAttempts
		item.Capacity = hb.Capacity
	}

	// RFC-005 §7 Worker Projection "derived health": worked out here, with the SAME thresholds the monitoring sweep uses
	item.Health, item.HealthReason = models.InstanceHealth(models.ComponentInstance{LastSeenAt: item.LastHeartbeat}, now, models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter)

	inst := models.ComponentInstance{StartedAt: w.StartedAt, LastSeenAt: item.LastHeartbeat}
	if w.StoppedAt != nil {
		inst.StoppedAt = *w.StoppedAt
	}
	item.UptimeSeconds = int64(models.InstanceUptime(inst, item.Health, now).Seconds())

	// PRD s42: attempts still held by an OFFLINE worker are the lost-run candidates. For any other worker they are simply its running work.
	if item.Health == "OFFLINE" {
		item.HeldAttempts = held
	}

	// A policy reload reaches only the process that received it. A live process still on an older policy is flagged; one that is gone is not.
	if item.Health != "OFFLINE" && w.PolicyChecksum != "" && currentPolicy != "" {
		current := w.PolicyChecksum == currentPolicy
		item.PolicyCurrent = &current
	}
	return item
}

// splitQueues turns the stored comma-separated list into a slice; a component that consumes nothing gets an empty list, never null.
func splitQueues(stored string) []string {
	out := []string{}
	for _, q := range strings.Split(stored, ",") {
		if q = strings.TrimSpace(q); q != "" {
			out = append(out, q)
		}
	}
	return out
}

// activeStatuses are the attempt states in which a worker still holds the attempt.
var activeAttemptStatuses = []string{"Claimed", "Started"}

// heldAttemptCounts returns, for each worker id, how many attempts it still holds.
func heldAttemptCounts(ctx context.Context, workerIDs []string) (map[string]int, error) {
	counts := map[string]int{}
	if len(workerIDs) == 0 {
		return counts, nil
	}
	var rows []struct {
		WorkerId string
		N        int
	}
	err := database.DB.WithContext(ctx).Model(&models.Attempt{}).
		Select("worker_id, COUNT(*) AS n").
		Where("worker_id IN ? AND status IN ?", workerIDs, activeAttemptStatuses).
		Group("worker_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		counts[r.WorkerId] = r.N
	}
	return counts, nil
}

// currentPolicyChecksum is the checksum of the PII policy last activated successfully, or "" when there is none.
func currentPolicyChecksum(ctx context.Context) string {
	var a models.PolicyActivation
	if err := database.DB.WithContext(ctx).Where("result = ?", "SUCCESS").Order("activated_at DESC").First(&a).Error; err != nil {
		return ""
	}
	return a.Checksum
}
