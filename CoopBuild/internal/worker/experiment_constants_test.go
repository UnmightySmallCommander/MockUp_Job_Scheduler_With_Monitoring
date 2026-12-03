package worker

// The second half of the experiment harness, for the values that live inside
// this package and cannot be reached from test/integration.
//
// Place this file at:  internal/worker/experiment_constants_test.go
//
// It reuses the TestMain already defined in internal/worker/worker_test.go.
//
// Run it with:
//
//     go test ./internal/worker -run TestExperimentConstants -v
//
// It takes a second or two. Copy the whole block it prints.

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"MTL_Scheduler_PII_Test/internal/models"
)

func TestExperimentConstants_Print(t *testing.T) {
	var out []string
	say := func(format string, args ...interface{}) {
		line := fmt.Sprintf(format, args...)
		out = append(out, line)
		fmt.Println(line)
	}

	say("")
	say("================ COPY FROM HERE ================")
	say("TABLE 5.1, the values compiled into internal/worker")
	say("")

	say("%-38s %-12s %s", "SETTING", "VALUE", "HOW IT IS SET")
	say("%-38s %-12s %s", "heartbeat emit interval", models.HeartbeatEmitInterval, "constant")
	say("%-38s %-12s %s", "heartbeat degraded threshold", models.HeartbeatDegradedAfter, "env HEARTBEAT_DEGRADED_AFTER_SECONDS")
	say("%-38s %-12s %s", "heartbeat offline threshold", models.HeartbeatOfflineAfter, "env HEARTBEAT_OFFLINE_AFTER_SECONDS")
	say("%-38s %-12s %s", "reclaimer idle threshold", reclaimIdleThreshold, "CONSTANT, cannot be varied")
	say("%-38s %-12s %s", "reclaimer scan interval", reclaimInterval, "CONSTANT, cannot be varied")
	say("%-38s %-12s %s", "monitoring sweep interval", monitoringInterval, "CONSTANT, cannot be varied")
	say("%-38s %-12s %s", "stuck run threshold", stuckThreshold, "CONSTANT, cannot be varied")
	say("%-38s %-12s %s", "ownership heartbeat freshness window", workerHeartbeatFreshnessWindow, "CONSTANT, cannot be varied")
	say("%-38s %-12s %s", "missed occurrence threshold", missedOccurrenceThreshold, "CONSTANT, cannot be varied")
	say("%-38s %-12d %s", "worker concurrency limit", maxConcurrency(), "env MAX_CONCURRENCY")

	say("")
	say("MAX_CONCURRENCY in this process  %q", os.Getenv("MAX_CONCURRENCY"))
	say("QUEUES in this process           %q", os.Getenv("QUEUES"))
	say("")

	// The reclaimer idle threshold is what Experiment 4 is supposed to vary.
	// While it is a constant this is what the report has to say instead.
	say("Experiment 4 varies the reclaimer idle threshold. It is currently a")
	say("constant of %s, so only that one value can be measured. To vary it,", reclaimIdleThreshold)
	say("change the const block at the top of internal/worker/reclaimer.go into")
	say("a var block, or read it from the environment the way the heartbeat")
	say("thresholds in internal/models/heartbeat_config.go already are.")
	say("")

	// A sanity check on the relationship the design depends on, printed so it
	// can be quoted rather than asserted.
	say("relationships that matter")
	say("  idle threshold / heartbeat interval   %.1f  (how many beats a worker misses before a delivery is eligible)",
		float64(reclaimIdleThreshold)/float64(models.HeartbeatEmitInterval))
	say("  freshness window / heartbeat interval %.1f  (how many beats before the ownership check calls a worker gone)",
		float64(workerHeartbeatFreshnessWindow)/float64(models.HeartbeatEmitInterval))
	say("  worst case detection delay            %s  (idle threshold plus one scan interval)",
		reclaimIdleThreshold+reclaimInterval)

	say("")
	say("================ COPY TO HERE ==================")
	say("")

	t.Log("\n" + strings.Join(out, "\n"))
}
