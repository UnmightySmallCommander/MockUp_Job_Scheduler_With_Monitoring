package handlers

import (
	"strconv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/live"
	"MTL_Scheduler_PII_Test/internal/models"
)

// RFC-009 s1: the Queues page must not say "Healthy" for a queue that has work and no consumer.
func TestGetQueues_ANoConsumerQueueWithWorkWaitingIsDegraded(t *testing.T) {
	if err := database.DB.AutoMigrate(&models.QueueHealth{}); err != nil {
		t.Fatal(err)
	}
	name := "p9-noconsumer-" + ulid.Make().String()
	database.DB.Create(&models.QueueHealth{QueueName: name, ConsumerCount: 0, LagCount: 3, SampledAt: time.Now().UTC()})
	t.Cleanup(func() { database.DB.Unscoped().Where("queue_name = ?", name).Delete(&models.QueueHealth{}) })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/queues", GetQueues)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/queues", nil))
	var body struct {
		Queues []map[string]interface{} `json:"queues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, q := range body.Queues {
		if q["QueueName"] == name {
			reason, _ := q["health_reason"].(string)
			if q["health"] != "DEGRADED" || !strings.Contains(reason, "no consumers") {
				t.Fatalf("got %v %q", q["health"], reason)
			}
			return
		}
	}
	t.Fatal("queue not listed")
}

func overviewDegraded(t *testing.T) int64 {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/overview", GetOverview)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/overview", nil))
	var body struct {
		DegradedQueues int64 `json:"degraded_queues"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%v: %s", err, w.Body.String())
	}
	return body.DegradedQueues
}

// The overview count uses each queue's NEWEST sample and the one verdict function, so it agrees with the Queues page.
func TestOverview_DegradedQueuesCountsTheNewestSampleOfEachQueue(t *testing.T) {
	database.DB.AutoMigrate(&models.QueueHealth{})
	name := "p9-ovw-" + ulid.Make().String()
	t.Cleanup(func() { database.DB.Unscoped().Where("queue_name = ?", name).Delete(&models.QueueHealth{}) })
	before := overviewDegraded(t)

	now := time.Now().UTC()
	// two old degraded samples (would have counted twice before), newest sample degraded because nobody consumes
	database.DB.Create(&models.QueueHealth{QueueName: name, ConsumerCount: 1, PendingCount: models.QueueDegradedPendingThreshold + 5, SampledAt: now.Add(-3 * time.Minute)})
	database.DB.Create(&models.QueueHealth{QueueName: name, ConsumerCount: 1, PendingCount: models.QueueDegradedPendingThreshold + 5, SampledAt: now.Add(-2 * time.Minute)})
	database.DB.Create(&models.QueueHealth{QueueName: name, ConsumerCount: 0, LagCount: 2, SampledAt: now})
	if got := overviewDegraded(t); got != before+1 {
		t.Fatalf("one degraded queue adds exactly one: before %d, now %d", before, got)
	}

	// it recovers: the newest sample is healthy, so the old degraded samples no longer count
	database.DB.Create(&models.QueueHealth{QueueName: name, ConsumerCount: 1, PendingCount: 0, SampledAt: now.Add(time.Second)})
	if got := overviewDegraded(t); got != before {
		t.Fatalf("a recovered queue counts for nothing: before %d, now %d", before, got)
	}
}

// RFC-010 s2: the p95 delivery lag per category is scrapeable, with the target next to it.
func TestPrometheus_CarriesTheLiveDeliveryP95PerCategoryAndTheTarget(t *testing.T) {
	prd6Clean(t)
	live.ResetCategoryLags()
	t.Cleanup(live.ResetCategoryLags)
	for i := 0; i < 25; i++ {
		live.ObserveCategoryLag("alert.opened", 1500*time.Millisecond)
	}
	code, body, _ := prd6Get(t, "/metrics/prometheus")
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	if !strings.Contains(body, `realtime_delivery_lag_p95_seconds{category="alert"} 1.5`) {
		t.Fatalf("missing the per-category p95 series:\n%s", grepLines(body, "realtime_"))
	}
	if !strings.Contains(body, "realtime_p95_target_seconds 5") {
		t.Fatalf("missing the target:\n%s", grepLines(body, "realtime_"))
	}
}

func grepLines(s, sub string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// every event written to a live client has its delivery lag recorded under its category
func TestLiveStream_RecordsDeliveryLagPerCategory(t *testing.T) {
	srv, stop := newLiveServer(t)
	defer stop()
	live.ResetCategoryLags()
	t.Cleanup(live.ResetCategoryLags)
	subject := "q-p9lag-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	go func() {
		time.Sleep(500 * time.Millisecond) // after the client is connected
		live.GlobalHub.Publish(live.Event{ID: maxEventID(t) + 1000000, Type: "queue.degraded", Subject: subject, At: time.Now().UTC().Add(-2 * time.Second)})
	}()
	frames := readFrames(t, srv.URL+"/live/activity?scope=queue:"+subject, "k-limited", 5*time.Second, func(f []sseFrame) bool { return len(f) >= 1 })
	if len(frames) != 1 {
		t.Fatalf("expected the live event, got %d frames", len(frames))
	}
	for _, c := range live.CategoryLags() {
		if c.Category == "queue" && c.Samples >= 1 && c.P95Ms >= 2000 {
			return
		}
	}
	t.Fatalf("a 2 s old event must be recorded under queue with a lag of at least 2 s: %+v", live.CategoryLags())
}
