package worker

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func registered(t *testing.T, id, componentType string) models.Worker {
	t.Helper()
	w := CreateComponent(context.Background(), id, componentType)
	t.Cleanup(func() { database.DB.Where("worker_id = ?", id).Delete(&models.Worker{}) })
	var stored models.Worker
	if err := database.DB.Where("instance_id = ?", w.InstanceId).First(&stored).Error; err != nil {
		t.Fatalf("the registration was not stored: %v", err)
	}
	return stored
}

func TestCreateComponent_RecordsProcessIdQueuesAndPolicy(t *testing.T) {
	w := registered(t, "prd4-worker-"+ulid.Make().String(), "Worker")
	if w.ProcessID != os.Getpid() {
		t.Errorf("process_id = %d, want %d", w.ProcessID, os.Getpid())
	}
	if w.Queues != cache.TaskStream {
		t.Errorf("queues = %q, want the stream a worker reads (%q)", w.Queues, cache.TaskStream)
	}
	if w.PolicyChecksum == "" || w.PolicyChecksum != loadedPolicyChecksum() {
		t.Errorf("policy_checksum = %q, want the loaded policy's checksum", w.PolicyChecksum)
	}
}

func TestCreateComponent_OnlyAWorkerConsumesAQueue(t *testing.T) {
	for _, kind := range []string{"Scheduler", "Reclaimer"} {
		w := registered(t, "prd4-"+strings.ToLower(kind)+"-"+ulid.Make().String(), kind)
		if w.Queues != "" {
			t.Errorf("%s registered queues %q; it consumes none", kind, w.Queues)
		}
		if w.ProcessID != os.Getpid() {
			t.Errorf("%s process_id = %d", kind, w.ProcessID)
		}
	}
}

// PRD s15: the stuck sweep decides "the worker is still alive" with the configured offline threshold, not a literal 5 minutes.
func TestCheckStuckTasks_AliveMeansNotOfflineUnderTheConfiguredThreshold(t *testing.T) {
	d0, o0 := models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter
	t.Cleanup(func() { models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter = d0, o0 })

	stuckWith := func(heartbeatAge time.Duration) int64 {
		task := models.Task{JobId: ulid.Make().String(), TaskName: "prd4", TaskType: "dummy", Status: "Running"}
		database.DB.Create(&task)
		wid := "prd4-w-" + ulid.Make().String()
		database.DB.Create(&models.Attempt{AttemptId: ulid.Make().String(), JobId: task.JobId, WorkerId: wid, Status: "Started", StartedAt: time.Now().Add(-10 * time.Minute)})
		database.DB.Create(&models.WorkerHeartbeat{WorkerId: wid, InstanceId: ulid.Make().String(), OccurredAt: time.Now().Add(-heartbeatAge)})
		database.DB.Create(&models.EventEnvelope{JobId: task.JobId, EventID: ulid.Make().String(), EventType: "task.started", OccurredAt: time.Now().Add(-5 * time.Minute), Producer: "worker"})
		t.Cleanup(func() {
			database.DB.Where("job_id = ?", task.JobId).Delete(&models.Task{})
			database.DB.Where("job_id = ?", task.JobId).Delete(&models.Attempt{})
			database.DB.Where("worker_id = ?", wid).Delete(&models.WorkerHeartbeat{})
			database.DB.Where("job_id = ?", task.JobId).Delete(&models.EventEnvelope{})
			database.DB.Where("subject_id = ?", task.JobId).Delete(&models.MonitoringAnnotation{})
		})
		if err := checkStuckTasks(context.Background()); err != nil {
			t.Fatal(err)
		}
		var n int64
		database.DB.Model(&models.MonitoringAnnotation{}).Where("subject_id = ? AND type = ?", task.JobId, "RUN_STUCK").Count(&n)
		return n
	}

	// a worker last heard from 3 minutes ago, silent run: with the 300s default the worker is alive -> RUN_STUCK
	if n := stuckWith(3 * time.Minute); n != 1 {
		t.Fatalf("default thresholds: %d RUN_STUCK annotations for a worker heard from 3 minutes ago, want 1", n)
	}
	// the operator says offline = 120s: the same worker is now offline, so this is not 'stuck on a live worker'
	if err := models.ConfigureHeartbeatThresholds(func(k string) string {
		return map[string]string{models.EnvHeartbeatDegradedAfter: "30", models.EnvHeartbeatOfflineAfter: "120"}[k]
	}); err != nil {
		t.Fatal(err)
	}
	if n := stuckWith(3 * time.Minute); n != 0 {
		t.Fatalf("offline=120s: %d RUN_STUCK annotations for a worker silent 3 minutes, want 0 (it is offline, not alive)", n)
	}
}
