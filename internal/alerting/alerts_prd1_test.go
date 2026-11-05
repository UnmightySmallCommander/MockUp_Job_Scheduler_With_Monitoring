package alerts

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD 1 (rate-based backlog detection): the shipped rule fires for a queue whose backlog rises because arrivals beat finishes, and
// stays quiet for a queue that is merely busy.
func TestBacklogGrowingRule_FiresOnRisingBacklogAndNotOnASteadyOne(t *testing.T) {
	if os.Getenv("DB_HOST") == "" {
		t.Skip("no database configured")
	}
	if database.DB == nil {
		database.ConnectDatabase()
	}
	database.DB.AutoMigrate(&models.QueueHealth{})

	rules, err := LoadRules("rules.json")
	if err != nil {
		t.Fatalf("the shipped rules must load: %v", err)
	}
	var rule models.AlertRule
	for _, r := range rules.Spec.Rules {
		if r.AlertType == "QUEUE_BACKLOG_GROWING" {
			rule = r
		}
	}
	if rule.ID == "" || !rule.Enabled {
		t.Fatal("the shipped rules must contain an enabled QUEUE_BACKLOG_GROWING rule")
	}

	id := ulid.Make().String()
	growing, steady := "prd1-grow-"+id, "prd1-steady-"+id
	now := time.Now().UTC()
	seed := func(queue string, pending []int64, ingress, throughput float64) {
		for i, p := range pending { // newest first
			database.DB.Create(&models.QueueHealth{QueueName: queue, PendingCount: p, IngressPerMinute: ingress, ThroughputPerMinute: throughput, SampledAt: now.Add(-time.Duration(i) * 20 * time.Second)})
		}
	}
	seed(growing, []int64{40, 31, 22, 14}, 12, 3)
	seed(steady, []int64{40, 40, 41, 39}, 6, 6)
	t.Cleanup(func() {
		database.DB.Unscoped().Where("queue_name IN ?", []string{growing, steady}).Delete(&models.QueueHealth{})
	})

	samples, err := resolveQueueBacklogGrowth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fired := map[string]bool{}
	for _, s := range samples {
		if s.SubjectID == growing || s.SubjectID == steady {
			fired[s.SubjectID] = isBreaching(rule, s)
		}
	}
	if !fired[growing] {
		t.Error("a backlog rising 9 jobs per 20s with arrivals 12/min vs 3/min finishing must raise QUEUE_BACKLOG_GROWING")
	}
	if v, ok := fired[steady]; !ok || v {
		t.Errorf("a steady, balanced queue must be sampled but must not fire (sampled=%v fired=%v)", ok, v)
	}
}
