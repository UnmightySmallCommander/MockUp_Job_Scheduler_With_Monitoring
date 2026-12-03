package worker

// PRD Batch 7: cancel before start, and the retry delay.

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

func statusOf(t *testing.T, jobID string) string {
	t.Helper()
	var task models.Task
	if err := database.DB.Where("job_id = ?", jobID).First(&task).Error; err != nil {
		t.Fatal(err)
	}
	return task.Status
}

func TestCancelRun_OnlyBeforeItStarts(t *testing.T) {
	for status, wantCancelled := range map[string]bool{"Pending": true, "Queued": true, "Running": false, "Completed": false, "Failed": false, "Cancelled": false} {
		task := newRunnableTask(t, "Default", "n", `{}`)
		force(t, task.JobId, map[string]interface{}{"status": status})
		got := events.CancelRun(context.Background(), task.JobId)
		if got != wantCancelled {
			t.Errorf("%s: CancelRun=%v want %v", status, got, wantCancelled)
		}
		want := status
		if wantCancelled {
			want = "Cancelled"
		}
		if s := statusOf(t, task.JobId); s != want {
			t.Errorf("%s: status after = %s want %s", status, s, want)
		}
	}
}

func TestCancelRun_SetsFinishedAtAndWritesTheEvent(t *testing.T) {
	task := newRunnableTask(t, "Default", "n", `{}`)
	events.CancelRun(context.Background(), task.JobId)
	var got models.Task
	database.DB.Where("job_id = ?", task.JobId).First(&got)
	if got.FinishedAt.IsZero() {
		t.Error("a cancelled run has a finish time")
	}
	var n int64
	database.DB.Model(&models.EventEnvelope{}).Where("job_id = ? AND event_type = ?", task.JobId, "task.cancelled").Count(&n)
	if n != 1 {
		t.Errorf("want one task.cancelled event, got %d", n)
	}
}

func TestMarkRunQueuedAndRunning_NeverOverwriteCancelled(t *testing.T) {
	task := newRunnableTask(t, "Default", "n", `{}`)
	stale := task // what a scheduler or worker read before the cancel
	events.CancelRun(context.Background(), task.JobId)
	if events.MarkRunQueued(context.Background(), &stale) {
		t.Error("MarkRunQueued must refuse a cancelled run")
	}
	if events.MarkRunRunning(context.Background(), &stale) {
		t.Error("MarkRunRunning must refuse a cancelled run")
	}
	if s := statusOf(t, task.JobId); s != "Cancelled" {
		t.Errorf("status %s, want Cancelled", s)
	}
}

func TestProcessTask_SkipsACancelledRun(t *testing.T) {
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	task := newRunnableTask(t, "Default", "n", `{}`)
	force(t, task.JobId, map[string]interface{}{"status": "Queued"})
	events.CancelRun(context.Background(), task.JobId)

	ProcessTask(context.Background(), task.JobId, "cancel-w")

	var n int64
	database.DB.Model(&models.Attempt{}).Where("job_id = ?", task.JobId).Count(&n)
	if n != 0 || statusOf(t, task.JobId) != "Cancelled" {
		t.Fatalf("a cancelled run must not get an attempt or change status: attempts=%d status=%s", n, statusOf(t, task.JobId))
	}
}

func TestProcessTask_CancelLandingBetweenClaimAndStartStopsTheRun(t *testing.T) {
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	task := newRunnableTask(t, "Default", "n", `{}`)
	force(t, task.JobId, map[string]interface{}{"status": "Queued"})
	afterClaimForTest = func() { events.CancelRun(context.Background(), task.JobId) }
	t.Cleanup(func() { afterClaimForTest = nil })
	workerID := "cancel-w-" + ulid.Make().String()
	RegisterWorkerCounter(workerID)
	t.Cleanup(func() { DeleteWorkerCounter(workerID) })

	ProcessTask(context.Background(), task.JobId, workerID)

	if s := statusOf(t, task.JobId); s != "Cancelled" {
		t.Fatalf("the cancel won the race, the run must stay Cancelled, got %s", s)
	}
	var att []models.Attempt
	database.DB.Where("job_id = ?", task.JobId).Find(&att)
	if len(att) != 1 || att[0].Status != "Abandoned" {
		t.Fatalf("the claimed attempt must be closed as Abandoned: %+v", att)
	}
	if len(artifactsFor(t, task.JobId)) != 0 {
		t.Fatal("the handler must not have run")
	}
}

func TestQueueAndPublish_DoesNotPublishARunCancelledAfterItWasRead(t *testing.T) {
	task := newRunnableTask(t, "Default", "n", `{}`)
	read := task // the scheduler read it Pending...
	events.CancelRun(context.Background(), task.JobId)
	before, _ := cache.Client.XLen(context.Background(), cache.TaskStream).Result()

	queueAndPublish(context.Background(), []models.Task{read}) // ...and now acts on the stale copy

	after, _ := cache.Client.XLen(context.Background(), cache.TaskStream).Result()
	if after != before || statusOf(t, task.JobId) != "Cancelled" {
		t.Fatalf("nothing may be published for a cancelled run (stream %d -> %d, status %s)", before, after, statusOf(t, task.JobId))
	}
}

func TestRetry_ChildWaitsForTheConfiguredDelay(t *testing.T) {
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	old := models.RetryDelay
	models.RetryDelay = 5 * time.Minute // the PRD's example
	t.Cleanup(func() { models.RetryDelay = old })
	task := newRunnableTask(t, "fail_retryable", "n", `{}`)
	workerID := "retry-w-" + ulid.Make().String()
	RegisterWorkerCounter(workerID)
	t.Cleanup(func() { DeleteWorkerCounter(workerID) })

	ProcessTask(context.Background(), task.JobId, workerID)

	child := retryChildOf(t, task)
	var parent models.Task
	database.DB.Where("job_id = ?", task.JobId).First(&parent)
	gap := child.RunAt.Sub(parent.FinishedAt)
	if gap < 5*time.Minute-5*time.Second || gap > 5*time.Minute+5*time.Second {
		t.Fatalf("the retry run's run_at must be about 5 minutes after the failure, got %v", gap)
	}
}
