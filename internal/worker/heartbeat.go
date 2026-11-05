package worker

import (
	"context"
	"fmt"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"sync/atomic"
)

// RFC-004 §6 Worker Heartbeat: "Heartbeat frequency and health thresholds are separate concepts.
// The worker only emits facts. Monitoring interprets: ONLINE / DEGRADED / OFFLINE."
const (
	HeartbeatInterval = models.HeartbeatEmitInterval
)

func StartHeartbeat(ctx context.Context, workerId string, instanceId string) {
	for {
		select { // RFC-004 §10 Graceful Shutdown: heartbeat goroutine now shuts down alongside
		// the others rather than being killed abruptly when main() returns
		case <-ctx.Done():
			// shutdown signaled, safe point reached — stop looping
			return
		default:
			// no shutdown yet, continue as normal
		}

		value, ok := workerCounters.Load(workerId)
		if !ok {
			// no counter yet: wait one interval (and stop on shutdown) instead of spinning on this check at full speed
			if !heartbeatWait(ctx, HeartbeatInterval) {
				return
			}
			continue
		}
		counter := value.(*atomic.Int64)

		WorkerHeartbeat := models.WorkerHeartbeat{WorkerId: workerId, InstanceId: instanceId, OccurredAt: time.Now().UTC(), RunningAttempts: int(counter.Load()), Capacity: maxConcurrency()}
		err := database.DB.WithContext(ctx).Create(&WorkerHeartbeat).Error
		if err != nil {
			fmt.Println("FAILED TO WRITE WORKER HEARTBEAT: ", err)

		}

		if !heartbeatWait(ctx, HeartbeatInterval) {
			return
		}
	}
}

// heartbeatWait is how StartHeartbeat waits between beats. It is a variable only so a test can observe and shorten the wait.
var heartbeatWait = sleepCtx
