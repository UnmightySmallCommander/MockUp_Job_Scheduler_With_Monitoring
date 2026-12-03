package integration_test

// Experiment harness for the cooperative education report, Chapter 5.
//
// Place this file at:  test/integration/experiments_test.go
// It replaces the earlier version of the same file.
//
// It reuses the TestMain already defined in test/integration/taskservice_test.go,
// so the database, Redis, the PII policy and the alert rules are all connected
// before anything here runs.
//
// Run it with:
//
//     go test ./test/integration -run TestExperiments -v -timeout 60m
//
// Everything it measures is printed once, at the end, between two marker lines.
//
// Knobs, all optional:
//     EXP_RECOVERY_TRIALS   number of worker-kill trials        (default 3)
//     EXP_BATCH             jobs per throughput configuration    (default 60)
//     EXP_ATTRIB_BATCH      jobs for the attribution experiment  (default 40)
//
// Experiment 4 waits out the real 120 second reclaimer threshold on every
// trial, so ten trials take roughly 22 minutes.
//
// Changes from the first version:
//   - Experiment 4 no longer starts a worker. The worker was claiming the
//     message before the abandoning consumer could, which is why every trial
//     reported "redis: nil". The reclaimer executes recovered work itself.
//   - Containment now reports the column a sentinel was found in, not just
//     the table, and it truncates every table first. testutil.ResetAll leaves
//     execution_artifacts and six other tables untouched, so residue from
//     earlier runs was being searched.
//   - Containment sentinels are split into values the detectors should find
//     and values they should correctly ignore.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/redis/go-redis/v9"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/taskservice"
	"MTL_Scheduler_PII_Test/internal/worker"
	"MTL_Scheduler_PII_Test/test/testutil"
)

// ---------------------------------------------------------------- handlers

func init() {
	worker.RegisterHandler("exp_fast", func(ctx context.Context, task models.Task, run *worker.HandlerRun) worker.HandlerResult {
		return run.Finish(worker.Success, "", "ok")
	})

	worker.RegisterHandler("exp_echo", func(ctx context.Context, task models.Task, run *worker.HandlerRun) worker.HandlerResult {
		run.Log("handler saw payload: " + task.Payload)
		return run.Finish(worker.Success, "", "echo of payload: "+task.Payload)
	})
}

// ---------------------------------------------------------------- helpers

var out []string

func say(format string, args ...interface{}) {
	line := fmt.Sprintf(format, args...)
	out = append(out, line)
	fmt.Println(line)
}

func envInt(name string, def int) int {
	if raw := strings.TrimSpace(os.Getenv(name)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// resetEverything truncates every table in the public schema except the two
// that hold the policy, then flushes Redis. testutil.ResetAll covers fifteen
// tables and leaves execution_artifacts, audit_records, notifications and the
// schedule tables behind, which would otherwise be searched for sentinels.
func resetEverything(ctx context.Context) int {
	keep := map[string]bool{"policy_revisions": true, "policy_activations": true}
	var tables []string
	database.DB.Raw(`
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
		ORDER BY table_name`).Scan(&tables)

	cleared := 0
	for _, table := range tables {
		if keep[table] {
			continue
		}
		if err := database.DB.Exec(fmt.Sprintf(`TRUNCATE TABLE %q RESTART IDENTITY CASCADE`, table)).Error; err == nil {
			cleared++
		}
	}
	cache.Client.FlushAll(ctx)
	return cleared
}

func makeTask(t *testing.T, taskType, payload string) models.Task {
	t.Helper()
	return taskservice.CreateTask_Direct(context.Background(), models.Task{
		JobId:    ulid.Make().String(),
		TaskName: "experiment",
		TaskType: taskType,
		Payload:  payload,
		Status:   "Pending",
		RunAt:    time.Now().UTC(),
	})
}

func countCompleted(jobIDs []string) int {
	var n int64
	database.DB.Model(&models.Task{}).
		Where("job_id IN ? AND status = ?", jobIDs, "Completed").
		Count(&n)
	return int(n)
}

func waitForCompletion(jobIDs []string, limit time.Duration) (int, time.Duration) {
	start := time.Now()
	deadline := start.Add(limit)
	for time.Now().Before(deadline) {
		if done := countCompleted(jobIDs); done == len(jobIDs) {
			return done, time.Since(start)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return countCompleted(jobIDs), time.Since(start)
}

func startWorkers(n int, prefix string) (context.CancelFunc, []string) {
	ctx, cancel := context.WithCancel(context.Background())
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%s-%d", prefix, i+1)
		ids = append(ids, id)
		worker.RegisterWorkerCounter(id)
		go worker.SetupWorker(ctx, id)
	}
	time.Sleep(2 * time.Second)
	return cancel, ids
}

// ---------------------------------------------------------------- the test

func TestExperiments_PrintEverything(t *testing.T) {
	out = nil
	ctx := context.Background()

	say("")
	say("================ COPY FROM HERE ================")
	say("run at              %s", time.Now().UTC().Format(time.RFC3339))
	say("")

	environment(t)
	experiment3Containment(t, ctx) // first, so nothing else has written rows yet
	experiment2Attribution(t, ctx)
	experiment6Throughput(t, ctx)
	experiment4Recovery(t, ctx) // last, because it is the slow one

	say("")
	say("================ COPY TO HERE ==================")
	say("")

	t.Log("\n" + strings.Join(out, "\n"))
}

// ---------------------------------------------------------------- Table 5.1

func environment(t *testing.T) {
	say("---- TABLE 5.1  environment ----")

	var pgVersion string
	database.DB.Raw("SHOW server_version").Scan(&pgVersion)
	say("postgres version    %s", strings.TrimSpace(pgVersion))

	redisVersion := "unknown"
	if info, err := cache.Client.Info(context.Background(), "server").Result(); err == nil {
		for _, line := range strings.Split(info, "\n") {
			if strings.HasPrefix(line, "redis_version:") {
				redisVersion = strings.TrimSpace(strings.TrimPrefix(line, "redis_version:"))
			}
		}
	}
	say("redis version       %s", redisVersion)
	say("MAX_CONCURRENCY     %q (empty means the default of 1)", os.Getenv("MAX_CONCURRENCY"))
	say("QUEUES              %q (empty means the single default queue)", os.Getenv("QUEUES"))
	say("heartbeat emit      %s", models.HeartbeatEmitInterval)
	say("heartbeat degraded  %s", models.HeartbeatDegradedAfter)
	say("heartbeat offline   %s", models.HeartbeatOfflineAfter)
	say("")
}

// TestExperiment3_Containment runs the containment experiment on its own, so
// the one remaining table can be filled without sitting through the 22 minutes
// that Experiment 4 takes.
//
//	go test ./test/integration -run TestExperiment3_Containment -v -timeout 10m
func TestExperiment3_Containment(t *testing.T) {
	out = nil
	say("")
	say("================ COPY FROM HERE ================")
	say("run at              %s", time.Now().UTC().Format(time.RFC3339))
	say("")
	experiment3Containment(t, context.Background())
	say("================ COPY TO HERE ==================")
	say("")
	t.Log("\n" + strings.Join(out, "\n"))
}

// ---------------------------------------------------------------- Table 5.3

func experiment3Containment(t *testing.T, ctx context.Context) {
	say("---- TABLE 5.3  experiment 3, containment of raw values ----")

	cleared := resetEverything(ctx)
	say("tables truncated before the run  %d", cleared)

	// Values the detectors are expected to find and act on.
	positive := map[string]string{
		"email":       "sentinel.email.9f3a@example.com",
		"phone_th":    "0812345678",
		"phone_intl":  "+66812345679",
		"national_id": "1103704312344", // valid Thai check digit
		"credit_card": "4111-1111-1111-1111",
		"ip":          "203.0.113.47",
		"passport":    "AB1234567",
	}

	// Values the detectors are expected to leave alone. These are controls.
	// If they survive, that is the correct outcome and not a leak.
	negative := map[string]string{
		"ctl_bad_national_id": "1103704312345", // same digits, wrong check digit
		"ctl_undashed_card":   "4111111111111111",
		"ctl_order_number":    "ORD-2026-0098231",
	}

	payload := map[string]interface{}{
		"email":       positive["email"],
		"phone":       positive["phone_th"],
		"contact":     map[string]interface{}{"mobile": positive["phone_intl"]},
		"national_id": positive["national_id"],
		"card":        positive["credit_card"],
		"client_ip":   positive["ip"],
		"passport_no": positive["passport"],
		"nested": []interface{}{
			map[string]interface{}{"note": "call " + positive["phone_th"]},
		},
		"not_an_id":    negative["ctl_bad_national_id"],
		"not_a_card":   negative["ctl_undashed_card"],
		"order_number": negative["ctl_order_number"],
	}
	raw, _ := json.Marshal(payload)

	task := makeTask(t, "exp_echo", string(raw))
	stop, _ := startWorkers(1, "expC")
	worker.PublishToStream(ctx, task.JobId)
	done, _ := waitForCompletion([]string{task.JobId}, 90*time.Second)
	stop()
	time.Sleep(1 * time.Second)

	say("job id              %s", task.JobId)
	say("job reached Completed            %v", done == 1)

	var stored models.Task
	database.DB.Where("job_id = ?", task.JobId).First(&stored)
	say("scan status         %s", stored.ScanStatus)

	var findings []map[string]interface{}
	database.DB.Raw(`SELECT type, source, policy_action, detector_id FROM pii_records
		WHERE job_id = ? ORDER BY source, type`, task.JobId).Scan(&findings)
	say("findings recorded   %d", len(findings))
	for _, f := range findings {
		say("    %-14v %-16v %-10v %v", f["type"], f["source"], f["policy_action"], f["detector_id"])
	}
	say("")

	all := map[string]string{}
	for k, v := range positive {
		all[k] = v
	}
	for k, v := range negative {
		all[k] = v
	}

	var tables []string
	database.DB.Raw(`
		SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
		ORDER BY table_name`).Scan(&tables)

	say("%-30s %-7s %s", "DATABASE TABLE", "ROWS", "SENTINELS FOUND (table.column)")
	leaks := 0
	controls := 0
	for _, table := range tables {
		var rows []map[string]interface{}
		if err := database.DB.Raw(fmt.Sprintf(`SELECT * FROM %q`, table)).Scan(&rows).Error; err != nil {
			say("%-30s %-7s error: %v", table, "?", err)
			continue
		}
		hits := map[string]bool{}
		for _, row := range rows {
			for column, value := range row {
				text := fmt.Sprintf("%v", value)
				if blob, err := json.Marshal(value); err == nil {
					text = text + " " + string(blob)
				}
				for name, sentinel := range all {
					if strings.Contains(text, sentinel) {
						hits[column+" -> "+name] = true
						if strings.HasPrefix(name, "ctl_") {
							controls++
						} else if table != "pii_vaults" {
							leaks++
						}
					}
				}
			}
		}
		found := "none"
		if len(hits) > 0 {
			parts := make([]string, 0, len(hits))
			for h := range hits {
				parts = append(parts, h)
			}
			found = strings.Join(parts, ", ")
		}
		say("%-30s %-7d %s", table, len(rows), found)
	}
	say("")

	keys, _ := cache.Client.Keys(ctx, "*").Result()
	say("%-30s %-8s %s", "REDIS KEY", "TYPE", "SENTINELS FOUND")
	for _, key := range keys {
		kind, _ := cache.Client.Type(ctx, key).Result()
		text := ""
		if kind == "stream" {
			if entries, err := cache.Client.XRangeN(ctx, key, "-", "+", 2000).Result(); err == nil {
				blob, _ := json.Marshal(entries)
				text = string(blob)
			}
		}
		hits := []string{}
		for name, sentinel := range all {
			if text != "" && strings.Contains(text, sentinel) {
				hits = append(hits, name)
				if strings.HasPrefix(name, "ctl_") {
					controls++
				} else {
					leaks++
				}
			}
		}
		found := "none"
		if len(hits) > 0 {
			found = strings.Join(hits, ", ")
		}
		if kind != "stream" {
			found += " (not a stream, contents not searched)"
		}
		say("%-30s %-8s %s", key, kind, found)
	}

	say("")
	say("LEAKS   detected values found outside the vault: %d   (expected 0)", leaks)
	say("CONTROL ignored values found, which is correct:  %d", controls)
	say("")
	say("The three control values are a wrongly check-summed Thai identity number,")
	say("a card number written without dashes, and an order number. The detector")
	say("set is expected to leave all three alone, so finding them is the result")
	say("the experiment wants, not a failure.")
	say("")
}

// ---------------------------------------------------------------- Table 5.2

func experiment2Attribution(t *testing.T, ctx context.Context) {
	say("---- TABLE 5.2  experiment 2, two workers sharing one queue ----")

	testutil.ResetAll(ctx)
	n := envInt("EXP_ATTRIB_BATCH", 40)

	jobIDs := make([]string, 0, n)
	for i := 0; i < n; i++ {
		jobIDs = append(jobIDs, makeTask(t, "exp_fast", "attribution").JobId)
	}

	stop, ids := startWorkers(2, "expA")
	for _, id := range jobIDs {
		worker.PublishToStream(ctx, id)
	}
	done, elapsed := waitForCompletion(jobIDs, 3*time.Minute)
	stop()
	time.Sleep(1 * time.Second)

	say("jobs submitted      %d", n)
	say("jobs completed      %d  (in %s)", done, elapsed.Round(time.Millisecond))

	type row struct {
		WorkerId string
		N        int64
	}
	var rows []row
	database.DB.Model(&models.Attempt{}).
		Select("worker_id, count(*) as n").
		Where("job_id IN ? AND status = ?", jobIDs, "Succeeded").
		Group("worker_id").Scan(&rows)
	for _, r := range rows {
		say("completed by %-10s %d", r.WorkerId, r.N)
	}
	for _, id := range ids {
		seen := false
		for _, r := range rows {
			if r.WorkerId == id {
				seen = true
			}
		}
		if !seen {
			say("completed by %-10s 0", id)
		}
	}

	var twice int64
	database.DB.Raw(`
		SELECT count(*) FROM (
			SELECT job_id FROM attempts
			WHERE job_id IN ? AND status = 'Succeeded'
			GROUP BY job_id HAVING count(*) > 1
		) AS t`, jobIDs).Scan(&twice)
	say("jobs succeeded more than once   %d", twice)
	say("jobs not completed  %d", n-done)
	say("")
}

// ---------------------------------------------------------------- Table 5.6

func experiment6Throughput(t *testing.T, ctx context.Context) {
	say("---- TABLE 5.6  experiment 6, throughput ----")

	batch := envInt("EXP_BATCH", 60)
	original := os.Getenv("MAX_CONCURRENCY")
	defer os.Setenv("MAX_CONCURRENCY", original)

	grid := []struct{ workers, concurrency int }{
		{1, 1}, {1, 4}, {2, 1}, {2, 4}, {4, 4},
	}

	say("%-9s %-13s %-7s %-12s %s", "WORKERS", "CONCURRENCY", "BATCH", "ELAPSED", "JOBS/SEC")
	for _, cfg := range grid {
		testutil.ResetAll(ctx)
		os.Setenv("MAX_CONCURRENCY", strconv.Itoa(cfg.concurrency))

		jobIDs := make([]string, 0, batch)
		for i := 0; i < batch; i++ {
			jobIDs = append(jobIDs, makeTask(t, "exp_fast", "throughput").JobId)
		}

		stop, _ := startWorkers(cfg.workers, fmt.Sprintf("expT%dx%d", cfg.workers, cfg.concurrency))
		start := time.Now()
		for _, id := range jobIDs {
			worker.PublishToStream(ctx, id)
		}
		done, _ := waitForCompletion(jobIDs, 5*time.Minute)
		elapsed := time.Since(start)
		stop()
		time.Sleep(1 * time.Second)

		rate := 0.0
		if elapsed.Seconds() > 0 {
			rate = float64(done) / elapsed.Seconds()
		}
		note := ""
		if done != batch {
			note = fmt.Sprintf("  (only %d of %d completed)", done, batch)
		}
		say("%-9d %-13d %-7d %-12s %.2f%s",
			cfg.workers, cfg.concurrency, batch, elapsed.Round(time.Millisecond), rate, note)
	}
	say("")
}

// ---------------------------------------------------------------- Table 5.4

func experiment4Recovery(t *testing.T, ctx context.Context) {
	trials := envInt("EXP_RECOVERY_TRIALS", 3)
	say("---- TABLE 5.4  experiment 4, recovery after worker loss ----")
	say("trials              %d", trials)
	say("note                each trial waits out the real 120 s idle threshold")
	say("")

	testutil.ResetAll(ctx)

	// No worker is started. A running worker would claim the message before
	// the abandoning consumer could, which is what broke the first version of
	// this experiment. The reclaimer runs the recovered work itself.
	reclaimCtx, stopReclaimer := context.WithCancel(context.Background())
	go worker.StartReclaimer(reclaimCtx, "exp-reclaimer")
	defer stopReclaimer()
	time.Sleep(1 * time.Second)

	say("%-7s %-13s %-16s %-10s %s", "TRIAL", "TOTAL (s)", "AFTER ELIGIBLE", "ATTEMPTS", "SUCCEEDED")

	var totals []float64
	twiceCount := 0
	skipped := 0

	for i := 1; i <= trials; i++ {
		task := makeTask(t, "exp_fast", "recovery")
		worker.PublishToStream(ctx, task.JobId)

		// claim it with a consumer that never acknowledges: a worker that
		// took the job and died
		var claimed []redis.XStream
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			claimed, err = cache.Client.XReadGroup(ctx, &redis.XReadGroupArgs{
				Group:    worker.WorkerGroupA,
				Consumer: fmt.Sprintf("exp-abandoner-%d", i),
				Streams:  []string{cache.TaskStream, ">"},
				Count:    1,
				Block:    3 * time.Second,
			}).Result()
			if err == nil && len(claimed) > 0 && len(claimed[0].Messages) > 0 {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err != nil || len(claimed) == 0 || len(claimed[0].Messages) == 0 {
			say("trial %d: nothing to claim (%v), skipped", i, err)
			skipped++
			continue
		}

		t0 := time.Now()
		done, _ := waitForCompletion([]string{task.JobId}, 6*time.Minute)
		if done != 1 {
			say("%-7d %-13s %-16s %-10s %s", i, "not recovered", "-", "-", "-")
			continue
		}

		var attempts, succeeded int64
		database.DB.Model(&models.Attempt{}).Where("job_id = ?", task.JobId).Count(&attempts)
		database.DB.Model(&models.Attempt{}).
			Where("job_id = ? AND status = ?", task.JobId, "Succeeded").Count(&succeeded)
		if succeeded > 1 {
			twiceCount++
		}

		total := time.Since(t0)
		totals = append(totals, total.Seconds())
		say("%-7d %-13.1f %-16.1f %-10d %d",
			i, total.Seconds(), total.Seconds()-120.0, attempts, succeeded)
	}

	if len(totals) > 0 {
		sum, worst, best := 0.0, 0.0, totals[0]
		for _, v := range totals {
			sum += v
			if v > worst {
				worst = v
			}
			if v < best {
				best = v
			}
		}
		say("")
		say("trials recorded      %d  (skipped %d)", len(totals), skipped)
		say("mean total recovery  %.1f s", sum/float64(len(totals)))
		say("fastest / slowest    %.1f s / %.1f s", best, worst)
	}
	say("jobs that succeeded twice  %d", twiceCount)
	say("")
	say("(AFTER ELIGIBLE subtracts the 120 s idle threshold, so it is the delay")
	say(" added by the reclaimer's own 15 s scan interval plus re-execution.)")
	say("")
}
