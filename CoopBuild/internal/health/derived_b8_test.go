package health

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// Batch 8 (RFC-009 §25, RFC-010 §8): the Scheduler and Workers rows are judged by the server, not rolled up in the browser.

func TestDerived_SchedulerIsJudgedByOpenMissedAlerts(t *testing.T) {
	for n, want := range map[int]string{0: "HEALTHY", 1: "DEGRADED", 4: "DEGRADED", 5: "UNHEALTHY", 9: "UNHEALTHY"} {
		in := baseInputs()
		in.OpenScheduleMissed = n
		c := byKind(t, DerivedComponents(in), "SCHEDULER")
		if c.Status != want || c.DisplayName != "Scheduler" {
			t.Errorf("%d open missed alerts: got %s (%s), want %s", n, c.Status, c.DisplayName, want)
		}
	}
}

func TestDerived_WorkersRollUpToTheWorstAndSilenceIsUnknown(t *testing.T) {
	cases := map[string]struct {
		in   []string
		want string
	}{
		"nobody has ever reported":       {nil, "UNKNOWN"},
		"all healthy":                    {[]string{"HEALTHY", "HEALTHY"}, "HEALTHY"},
		"one degraded":                   {[]string{"HEALTHY", "DEGRADED"}, "DEGRADED"},
		"unknown is worse than degraded": {[]string{"DEGRADED", "UNKNOWN"}, "UNKNOWN"},
		"offline beats everything":       {[]string{"HEALTHY", "UNKNOWN", "OFFLINE", "DEGRADED"}, "OFFLINE"},
	}
	for name, tc := range cases {
		in := baseInputs()
		in.WorkerHealths = tc.in
		c := byKind(t, DerivedComponents(in), "WORKERS")
		if c.Status != tc.want || c.DisplayName != "Workers" {
			t.Errorf("%s: got %s, want %s", name, c.Status, tc.want)
		}
	}
	in := baseInputs()
	in.WorkerHealths = []string{"OFFLINE", "DEGRADED", "HEALTHY"}
	ev := byKind(t, DerivedComponents(in), "WORKERS").Evidence
	if ev["total"] != 3 || ev["offline"] != 1 || ev["degraded"] != 1 {
		t.Errorf("evidence must carry the counts: %v", ev)
	}
}

// The server reads its own evidence: the newest instance of each worker judged by its newest heartbeat, and the open missed alerts.
func TestGatherDerivedInputs_ReadsWorkersAndMissedAlerts(t *testing.T) {
	if err := database.DB.AutoMigrate(&models.Worker{}, &models.WorkerHeartbeat{}, &models.Alert{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	baseline := gatherDerivedInputs(context.Background(), now)
	count := func(in DerivedInputs, h string) int {
		n := 0
		for _, x := range in.WorkerHealths {
			if x == h {
				n++
			}
		}
		return n
	}
	tag := "b8-" + ulid.Make().String()
	fresh, gone := tag+"-fresh", tag+"-gone"
	database.DB.Create(&models.Worker{WorkerId: fresh, InstanceId: "i1", StartedAt: now.Add(-time.Hour)})
	database.DB.Create(&models.Worker{WorkerId: gone, InstanceId: "i1", StartedAt: now.Add(-2 * time.Hour)})
	database.DB.Create(&models.Worker{WorkerId: gone, InstanceId: "i0", StartedAt: now.Add(-3 * time.Hour)}) // an older run of the same worker
	database.DB.Create(&models.WorkerHeartbeat{WorkerId: fresh, OccurredAt: now.Add(-2 * time.Second)})
	database.DB.Create(&models.WorkerHeartbeat{WorkerId: gone, OccurredAt: now.Add(-2 * time.Hour)})
	database.DB.Create(&models.WorkerHeartbeat{WorkerId: fresh, OccurredAt: now.Add(-3 * time.Hour)}) // an old beat must not hide the new one
	database.DB.Create(&models.Alert{AlertID: tag, AlertType: "SCHEDULE_MISSED", Severity: "WARNING", Status: "OPEN", OpenedAt: now, SubjectType: "SCHEDULE", SubjectID: tag, RuleID: tag})
	t.Cleanup(func() {
		database.DB.Unscoped().Where("worker_id IN ?", []string{fresh, gone}).Delete(&models.Worker{})
		database.DB.Unscoped().Where("worker_id IN ?", []string{fresh, gone}).Delete(&models.WorkerHeartbeat{})
		database.DB.Unscoped().Where("rule_id = ?", tag).Delete(&models.Alert{})
	})

	after := gatherDerivedInputs(context.Background(), now)
	if after.OpenScheduleMissed != baseline.OpenScheduleMissed+1 {
		t.Errorf("the open schedule-missed alert must be counted: %d then %d", baseline.OpenScheduleMissed, after.OpenScheduleMissed)
	}
	// "gone" has two runs, "fresh" has two heartbeats: exactly two more workers, not three or four
	if d := len(after.WorkerHealths) - len(baseline.WorkerHealths); d != 2 {
		t.Errorf("a worker with several runs must count once: %d more workers, want 2", d)
	}
	if d := count(after, "HEALTHY") - count(baseline, "HEALTHY"); d != 1 {
		t.Errorf("the fresh worker is HEALTHY: %d more, want 1", d)
	}
	if d := count(after, "OFFLINE") - count(baseline, "OFFLINE"); d != 1 {
		t.Errorf("the worker silent for 2h is OFFLINE (judged by its NEWEST heartbeat, not an older one): %d more, want 1", d)
	}
}
