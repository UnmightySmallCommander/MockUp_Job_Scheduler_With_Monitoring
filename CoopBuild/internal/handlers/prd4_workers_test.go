package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func resetWorkerTables(t *testing.T) {
	t.Helper()
	database.DB.AutoMigrate(&models.Worker{}, &models.WorkerHeartbeat{}, &models.Attempt{}, &models.PolicyActivation{})
	database.DB.Exec("DELETE FROM workers")
	database.DB.Exec("DELETE FROM worker_heartbeats")
	database.DB.Exec("DELETE FROM attempts")
	t.Cleanup(func() {
		database.DB.Exec("DELETE FROM workers")
		database.DB.Exec("DELETE FROM worker_heartbeats")
		database.DB.Exec("DELETE FROM attempts")
	})
}

// seedWorker registers a worker whose newest heartbeat was `silent` ago.
func seedWorker(workerID string, w models.Worker, silent time.Duration) models.Worker {
	w.WorkerId = workerID
	if w.InstanceId == "" {
		w.InstanceId = ulid.Make().String()
	}
	if w.StartedAt.IsZero() {
		w.StartedAt = time.Now().UTC().Add(-2 * time.Hour)
	}
	database.DB.Create(&w)
	database.DB.Create(&models.WorkerHeartbeat{WorkerId: workerID, InstanceId: w.InstanceId, OccurredAt: time.Now().UTC().Add(-silent), Capacity: 4})
	return w
}

func seedAttempt(workerID, status string) {
	database.DB.Create(&models.Attempt{AttemptId: ulid.Make().String(), JobId: ulid.Make().String(), WorkerId: workerID, Status: status, StartedAt: time.Now().UTC()})
}

type workersBody struct {
	Workers []struct {
		WorkerId      string   `json:"WorkerId"`
		ComponentType string   `json:"component_type"`
		Health        string   `json:"health"`
		ProcessID     int      `json:"process_id"`
		Queues        []string `json:"queues"`
		UptimeSeconds int64    `json:"uptime_seconds"`
		HeldAttempts  int      `json:"held_attempts"`
		PolicyCurrent *bool    `json:"policy_current"`
	} `json:"workers"`
}

func getWorkersBody(t *testing.T) workersBody {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/workers", nil)
	GetWorkers(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var b workersBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func find(t *testing.T, b workersBody, id string) int {
	t.Helper()
	for i, w := range b.Workers {
		if w.WorkerId == id {
			return i
		}
	}
	t.Fatalf("worker %s not in the response", id)
	return -1
}

func TestWorkerItemFor_ReportsProcessQueuesUptimeAndHeld(t *testing.T) {
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	w := models.Worker{WorkerId: "w1", ComponentType: "Worker", StartedAt: now.Add(-3 * time.Hour), ProcessID: 4242, Queues: "tasks:stream, other"}
	hb := &models.WorkerHeartbeat{OccurredAt: now.Add(-time.Hour)} // an hour silent: OFFLINE under the defaults

	item := workerItemFor(w, hb, 3, "", now)
	if item.ProcessID != 4242 || item.ComponentType != "Worker" {
		t.Errorf("identity: %+v", item)
	}
	if len(item.Queues) != 2 || item.Queues[0] != "tasks:stream" || item.Queues[1] != "other" {
		t.Errorf("queues = %v, want the two trimmed names", item.Queues)
	}
	if item.Health != "OFFLINE" {
		t.Fatalf("health = %s, want OFFLINE", item.Health)
	}
	if item.UptimeSeconds != int64((2 * time.Hour).Seconds()) {
		t.Errorf("uptime = %ds, want 2h (3h since start minus the 1h it has been silent)", item.UptimeSeconds)
	}
	if item.HeldAttempts != 3 {
		t.Errorf("held = %d, want 3 for an OFFLINE worker", item.HeldAttempts)
	}

	// stopped on purpose: it was up until it stopped (2h), not until its last heartbeat (1h50m)
	stoppedAt := now.Add(-time.Hour)
	ws := w
	ws.StoppedAt = &stoppedAt
	stopped := workerItemFor(ws, &models.WorkerHeartbeat{OccurredAt: now.Add(-70 * time.Minute)}, 0, "", now)
	if stopped.UptimeSeconds != int64((2 * time.Hour).Seconds()) {
		t.Errorf("a worker that stopped on purpose: uptime = %ds, want 2h (start to stop)", stopped.UptimeSeconds)
	}

	// the same worker heard from a moment ago holds attempts, but they are just its running work
	live := workerItemFor(w, &models.WorkerHeartbeat{OccurredAt: now.Add(-5 * time.Second)}, 3, "", now)
	if live.HeldAttempts != 0 {
		t.Errorf("a live worker reported %d held attempts", live.HeldAttempts)
	}
	if live.UptimeSeconds != int64((3 * time.Hour).Seconds()) {
		t.Errorf("live uptime = %d, want 3h", live.UptimeSeconds)
	}
}

func TestWorkerItemFor_NoQueuesIsAnEmptyListNotNull(t *testing.T) {
	item := workerItemFor(models.Worker{WorkerId: "sched", ComponentType: "Scheduler"}, nil, 0, "", time.Now())
	if item.Queues == nil || len(item.Queues) != 0 {
		t.Fatalf("queues = %#v, want an empty non-nil slice", item.Queues)
	}
	raw, _ := json.Marshal(item)
	var m map[string]json.RawMessage
	json.Unmarshal(raw, &m)
	if string(m["queues"]) != "[]" {
		t.Fatalf("queues serialised as %s, want []", m["queues"])
	}
}

func TestWorkerItemFor_PolicyCurrent(t *testing.T) {
	now := time.Now().UTC()
	fresh := &models.WorkerHeartbeat{OccurredAt: now}
	old := models.Worker{WorkerId: "w", StartedAt: now.Add(-time.Hour), PolicyChecksum: "old"}

	if got := workerItemFor(old, fresh, 0, "new", now).PolicyCurrent; got == nil || *got {
		t.Errorf("a live worker on an older policy: %v, want false", got)
	}
	cur := old
	cur.PolicyChecksum = "new"
	if got := workerItemFor(cur, fresh, 0, "new", now).PolicyCurrent; got == nil || !*got {
		t.Errorf("a live worker on the current policy: %v, want true", got)
	}
	if got := workerItemFor(old, &models.WorkerHeartbeat{OccurredAt: now.Add(-time.Hour)}, 0, "new", now).PolicyCurrent; got != nil {
		t.Errorf("an OFFLINE worker was compared (%v); a process that is gone is not 'out of date'", *got)
	}
	if got := workerItemFor(models.Worker{WorkerId: "w", StartedAt: now}, fresh, 0, "new", now).PolicyCurrent; got != nil {
		t.Errorf("a worker that recorded no checksum was compared")
	}
	if got := workerItemFor(old, fresh, 0, "", now).PolicyCurrent; got != nil {
		t.Errorf("compared against an unknown current policy")
	}
}

func TestGetWorkers_ReportsHeldAttemptsOnlyForOfflineWorkers(t *testing.T) {
	resetWorkerTables(t)
	seedWorker("dead-worker", models.Worker{ComponentType: "Worker", ProcessID: 111, Queues: "tasks:stream"}, 20*time.Minute)
	seedAttempt("dead-worker", "Started")
	seedAttempt("dead-worker", "Claimed")
	seedAttempt("dead-worker", "Succeeded") // finished: not held
	seedAttempt("dead-worker", "Failed")
	seedWorker("live-worker", models.Worker{ComponentType: "Worker", ProcessID: 222, Queues: "tasks:stream"}, 5*time.Second)
	seedAttempt("live-worker", "Started")

	b := getWorkersBody(t)
	dead, live := b.Workers[find(t, b, "dead-worker")], b.Workers[find(t, b, "live-worker")]
	if dead.Health != "OFFLINE" || dead.HeldAttempts != 2 {
		t.Errorf("dead worker: health %s held %d, want OFFLINE and 2 (Started + Claimed; not the finished ones)", dead.Health, dead.HeldAttempts)
	}
	if live.Health != "HEALTHY" || live.HeldAttempts != 0 {
		t.Errorf("live worker: health %s held %d, want HEALTHY and 0", live.Health, live.HeldAttempts)
	}
	if dead.ProcessID != 111 || live.ProcessID != 222 || len(dead.Queues) != 1 || dead.Queues[0] != "tasks:stream" {
		t.Errorf("process/queues not reported: %+v %+v", dead, live)
	}
	if dead.UptimeSeconds < int64((100*time.Minute).Seconds()) || dead.UptimeSeconds > int64((101*time.Minute).Seconds()) {
		t.Errorf("dead worker uptime = %ds, want about 100 minutes (2h minus the 20 minutes it has been silent)", dead.UptimeSeconds)
	}
	if live.UptimeSeconds < int64((2*time.Hour).Seconds()) || live.UptimeSeconds > int64((2*time.Hour+time.Minute).Seconds()) {
		t.Errorf("live worker uptime = %ds, want about 2h", live.UptimeSeconds)
	}
}

func TestGetWorkers_ComparesEachLiveProcessWithTheCurrentPolicy(t *testing.T) {
	resetWorkerTables(t)
	database.DB.Create(&models.PolicyActivation{PolicyName: "p", Checksum: "sum-new", ActivatedAt: time.Now().UTC().Add(time.Hour), Result: "SUCCESS"})
	t.Cleanup(func() { database.DB.Where("checksum = ?", "sum-new").Delete(&models.PolicyActivation{}) })
	seedWorker("stale-proc", models.Worker{ComponentType: "Worker", PolicyChecksum: "sum-old"}, time.Second)
	seedWorker("fresh-proc", models.Worker{ComponentType: "Worker", PolicyChecksum: "sum-new"}, time.Second)

	b := getWorkersBody(t)
	stale, fresh := b.Workers[find(t, b, "stale-proc")], b.Workers[find(t, b, "fresh-proc")]
	if stale.PolicyCurrent == nil || *stale.PolicyCurrent {
		t.Errorf("stale-proc policy_current = %v, want false", stale.PolicyCurrent)
	}
	if fresh.PolicyCurrent == nil || !*fresh.PolicyCurrent {
		t.Errorf("fresh-proc policy_current = %v, want true", fresh.PolicyCurrent)
	}
}

func TestGetWorkers_UsesTheConfiguredHeartbeatThresholds(t *testing.T) {
	resetWorkerTables(t)
	d0, o0 := models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter
	t.Cleanup(func() { models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter = d0, o0 })
	seedWorker("w-30s", models.Worker{ComponentType: "Worker"}, 30*time.Second)
	seedWorker("w-50s", models.Worker{ComponentType: "Worker"}, 50*time.Second)

	b := getWorkersBody(t)
	if h := b.Workers[find(t, b, "w-30s")].Health; h != "HEALTHY" {
		t.Fatalf("with the defaults a 30s-old heartbeat is %s, want HEALTHY", h)
	}

	if err := models.ConfigureHeartbeatThresholds(func(k string) string {
		return map[string]string{models.EnvHeartbeatDegradedAfter: "20", models.EnvHeartbeatOfflineAfter: "40"}[k]
	}); err != nil {
		t.Fatal(err)
	}
	b = getWorkersBody(t)
	if h := b.Workers[find(t, b, "w-30s")].Health; h != "DEGRADED" {
		t.Errorf("degraded=20s offline=40s: a 30s-old heartbeat is %s, want DEGRADED", h)
	}
	if h := b.Workers[find(t, b, "w-50s")].Health; h != "OFFLINE" {
		t.Errorf("degraded=20s offline=40s: a 50s-old heartbeat is %s, want OFFLINE", h)
	}
}

func TestGetWorkerDetail_HasHealthHeldAttemptsAndTheNewestInstance(t *testing.T) {
	resetWorkerTables(t)
	// the same worker id registered twice (a restart); the detail must describe the NEWER process
	seedWorker("restarted", models.Worker{ComponentType: "Worker", ProcessID: 1, StartedAt: time.Now().UTC().Add(-5 * time.Hour)}, 30*time.Minute)
	seedWorker("restarted", models.Worker{ComponentType: "Worker", ProcessID: 2, StartedAt: time.Now().UTC().Add(-1 * time.Hour)}, 30*time.Minute)
	seedAttempt("restarted", "Started")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/workers/restarted", nil)
	c.Params = gin.Params{{Key: "worker_id", Value: "restarted"}}
	GetWorkerDetail(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Worker struct {
			Health        string `json:"health"`
			ProcessID     int    `json:"process_id"`
			HeldAttempts  int    `json:"held_attempts"`
			HeldByOffline []struct {
				WorkerId string
				Status   string
			} `json:"held_by_offline"`
			ActiveAttempts []json.RawMessage `json:"active_attempts"`
		} `json:"worker"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Worker.Health != "OFFLINE" {
		t.Errorf("detail health = %q, want OFFLINE (the detail used to send none)", body.Worker.Health)
	}
	if body.Worker.ProcessID != 2 {
		t.Errorf("detail describes process %d, want the newer instance (2)", body.Worker.ProcessID)
	}
	if len(body.Worker.HeldByOffline) != 1 || body.Worker.HeldByOffline[0].Status != "Started" || body.Worker.HeldAttempts != 1 {
		t.Errorf("held_by_offline = %+v held_attempts = %d, want the one Started attempt", body.Worker.HeldByOffline, body.Worker.HeldAttempts)
	}
}

func TestGetWorkerDetail_ALiveWorkerHasNoHeldByOffline(t *testing.T) {
	resetWorkerTables(t)
	seedWorker("alive", models.Worker{ComponentType: "Worker"}, time.Second)
	seedAttempt("alive", "Started")

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/workers/alive", nil)
	c.Params = gin.Params{{Key: "worker_id", Value: "alive"}}
	GetWorkerDetail(c)
	var body struct {
		Worker struct {
			HeldByOffline  []json.RawMessage `json:"held_by_offline"`
			ActiveAttempts []json.RawMessage `json:"active_attempts"`
		} `json:"worker"`
	}
	json.Unmarshal(w.Body.Bytes(), &body)
	if body.Worker.HeldByOffline == nil || len(body.Worker.HeldByOffline) != 0 || len(body.Worker.ActiveAttempts) != 1 {
		t.Errorf("held_by_offline = %v (want [] not null), active_attempts = %d (want 1)", body.Worker.HeldByOffline, len(body.Worker.ActiveAttempts))
	}
}

func TestGetOverview_CountsAWorkerSilentForHoursAsOffline(t *testing.T) {
	resetWorkerTables(t)
	database.DB.Exec("DELETE FROM tasks")
	seedWorker("gone-for-hours", models.Worker{ComponentType: "Worker"}, 3*time.Hour)
	seedWorker("fine", models.Worker{ComponentType: "Worker"}, 2*time.Second)
	// registered, never sent a heartbeat: also counted (unchanged)
	database.DB.Create(&models.Worker{WorkerId: "never-beat", InstanceId: ulid.Make().String(), StartedAt: time.Now().UTC()})
	// a heartbeat row with no timestamp is no evidence of life either (unchanged)
	database.DB.Create(&models.Worker{WorkerId: "zero-beat", InstanceId: ulid.Make().String(), StartedAt: time.Now().UTC()})
	database.DB.Create(&models.WorkerHeartbeat{WorkerId: "zero-beat", InstanceId: "z", OccurredAt: time.Time{}})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/overview", nil)
	GetOverview(c)
	var body struct {
		OfflineWorkers int64 `json:"offline_workers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.OfflineWorkers != 3 {
		t.Fatalf("offline_workers = %d, want 3 (silent for 3 hours, never beat, and a zero-time heartbeat); it used to ignore the age", body.OfflineWorkers)
	}
}
