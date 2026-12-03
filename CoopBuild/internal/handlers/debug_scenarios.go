package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	alerts "MTL_Scheduler_PII_Test/internal/alerting"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
	"MTL_Scheduler_PII_Test/internal/taskservice"
)

// Demo scenarios: one button, one behaviour, nothing to type.
//
// The rest of the debug menu is a set of forms (make a task, make a schedule, make an alert). This file is the opposite: each
// scenario is a named behaviour of the SYSTEM, and pressing it sets up everything that behaviour needs, through the same code
// paths a real caller would use. Nothing here is a new capability -- every scenario is composed of CreateTask_Direct, a direct
// row insert the debug menu already does, or an existing repair tool.
//
// Same gate as the rest of the debug surface: registered only when ENABLE_DEBUG_ENDPOINTS=true, and behind "debug.write".
//
// Two honesty rules, because these are shown to an audience:
//
//   - A scenario that FABRICATES a condition (the duplicate attempt, the corrupted projection, the notification row) says so in
//     its note, and the note is on screen while the demo runs. Claiming an injected row reproduced a real race would be a lie
//     about what the row means.
//   - A scenario that cannot be done from a button at all (stopping a worker, breaking the policy file) is still listed, marked
//     unavailable, with the manual steps. A demo menu that silently omits what it cannot do teaches the wrong thing about the
//     system.

// DemoScenario is one button. run is nil for a scenario that cannot be triggered from here.
type DemoScenario struct {
	ID      string   `json:"id"`
	Group   string   `json:"group"`
	Title   string   `json:"title"`
	Shows   string   `json:"shows"`            // the one sentence to say while it runs
	Watch   []string `json:"watch"`            // where to look, in order
	Seconds int      `json:"seconds"`          // roughly how long until there is something to see
	Caveat  string   `json:"caveat,omitempty"` // say this out loud: fabricated state, policy dependency, ...
	Manual  string   `json:"manual,omitempty"` // only for the unavailable ones
	Needs   string   `json:"needs,omitempty"`  // configuration this scenario depends on

	run func(ctx context.Context) (gin.H, error)
}

// Available reports whether this scenario can be run from the dashboard.
func (s DemoScenario) Available() bool { return s.run != nil }

// --- the sample data -----------------------------------------------------------
//
// One payload carrying four kinds of personal data, each handled by a different rule in the shipped policy: the card is masked,
// the phone and the national-style id are redacted, the email is masked keeping its domain. Deliberately a nested object, because
// a flat one would hide the bug described in the report: a finding's offsets are relative to the field it came from.

const (
	demoPayloadPII = `{"customer":{"email":"somchai.prasert@example.com","phone":"081-234-5678"},"payment":{"card":"4111-1111-1111-1111"},"note":"ref ssn 123-45-6789 for the refund"}`

	demoPayloadClean = `{"report":"monthly-summary","rows":120,"format":"csv"}`

	// Bad_Apple is the word a BLOCK rule is expected to carry in the demo policy. If the active policy has no BLOCK rule at all,
	// the scenario says so rather than pretending the job was refused for a reason it was not.
	demoPayloadBlock = `{"customer":{"email":"somchai.prasert@example.com"},"flag":"Bad_Apple","note":"Bad_Apple in the payload"}`

	// An unregistered task type, so the default handler runs it: six chunks of work, a progress event and a log line for each.
	demoTypeDefault = "demo_report_build"
)

// --- helpers ---------------------------------------------------------------------

// startDemoRun creates one run through the real submission path: the PII scan, the execution chain, the publish to Redis. It is
// the same call POST /tasks makes, so nothing a scenario shows is special-cased for demos.
func startDemoRun(ctx context.Context, name, taskType, payload string) (models.Task, error) {
	task := models.Task{
		TaskName:    name,
		TaskType:    taskType,
		Payload:     payload,
		TriggerType: models.TriggerAPI,
	}

	stored := taskservice.CreateTask_Direct(ctx, task)
	if stored.JobId == "" {
		return stored, errors.New("the run could not be created")
	}
	return stored, nil
}

// runRef is one created thing, for the panel's result list.
func runRef(kind, id, label string) gin.H {
	return gin.H{"kind": kind, "id": id, "label": label}
}

// blockRules returns the ids of every BLOCK rule in the ACTIVE policy. A demo of blocking depends entirely on the policy that is
// loaded right now, so the scenario reads it rather than assuming.
func blockRules() []string {
	var ids []string
	for _, rule := range pii.GetLoadedPolicy().Spec.Rules {
		if strings.EqualFold(rule.Action.Type, "BLOCK") {
			ids = append(ids, rule.ID)
		}
	}
	return ids
}

// waitForProjection polls for a run's projection row, which is written when its first event is applied. Bounded: the caller gets
// an error rather than a request that hangs.
func waitForProjection(ctx context.Context, jobID string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		var count int64
		database.DB.WithContext(ctx).Model(&models.RunProjection{}).Where("job_id = ?", jobID).Count(&count)
		if count > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the run's projection was not written in time")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// injectDuplicateWhenRunning waits for a run to reach Running and then inserts a second Claimed attempt for it.
//
// The timing matters and is the reason this is not a plain insert: inject it before the worker claims the job and the worker's own
// duplicate guard treats every delivery as a repeat, so the run never executes at all. It runs on its own context, not the
// request's, because the request has returned long before.
func injectDuplicateWhenRunning(jobID string, limit time.Duration) {
	ctx := context.Background()
	deadline := time.Now().Add(limit)

	for time.Now().Before(deadline) {
		var task models.Task
		if err := database.DB.WithContext(ctx).Where("job_id = ?", jobID).First(&task).Error; err == nil && task.Status == "Running" {
			var highest models.Attempt
			database.DB.WithContext(ctx).Where("job_id = ?", jobID).Order("attempt_number DESC").First(&highest)

			attempt := models.Attempt{
				AttemptId:     ulid.Make().String(),
				JobId:         jobID,
				WorkerId:      "demo-injected-worker",
				Status:        "Claimed",
				AttemptNumber: highest.AttemptNumber + 1,
				ClaimedAt:     time.Now().UTC(),
			}
			if err := database.DB.WithContext(ctx).Create(&attempt).Error; err != nil {
				fmt.Println("[demo] could not inject the duplicate attempt:", err)
			}
			return
		}
		time.Sleep(time.Second)
	}

	fmt.Println("[demo] the run never reached Running, so no duplicate attempt was injected:", jobID)
}

// --- the scenarios -----------------------------------------------------------------

func demoScenarios() []DemoScenario {
	return []DemoScenario{
		// ---- the job's own path ----
		{
			ID:      "normal_run",
			Group:   "Job execution",
			Title:   "An ordinary run, start to finish",
			Shows:   "A task type nobody registered runs on the default handler: six chunks of work, each with a progress event and a log line.",
			Watch:   []string{"Runs: Pending, then Queued, then Running, then Completed", "Run detail: the timeline fills in as it goes", "Run detail: six log lines, one per chunk"},
			Seconds: 30,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: ordinary run", demoTypeDefault, demoPayloadClean)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "ordinary run")},
					"note":    "Roughly thirty seconds of work, so there is time to open the run and watch it move.",
				}, nil
			},
		},
		{
			ID:      "retry_chain",
			Group:   "Job execution",
			Title:   "A retry chain",
			Shows:   "A retryable failure is never retried in place: the failed run stays failed and a NEW run is created, linked to it, until the retry budget is spent.",
			Watch:   []string{"Runs: the first run ends Failed", "A second run appears with retry index 1 and the same chain id", "Run detail: the chain summary lists every run in the chain"},
			Seconds: 20,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: retry chain", "fail_retryable", demoPayloadClean)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "first run of the chain")},
					"note":    "Each retry is its own row. Nothing anywhere counts attempts on the original run.",
				}, nil
			},
		},
		{
			ID:      "failure_categories",
			Group:   "Job execution",
			Title:   "Four kinds of failure",
			Shows:   "Timeout, permanent, dependency and infrastructure failures are stored as different categories, and each maps to its own state name.",
			Watch:   []string{"Runs: four runs, all Failed", "Each run detail shows a different failure category", "Filter the run list by failure category to see them apart"},
			Seconds: 20,
			run: func(ctx context.Context) (gin.H, error) {
				kinds := []struct{ typ, label string }{
					{"fail_timeout", "timeout"},
					{"fail_permanent", "permanent"},
					{"fail_dependency", "dependency"},
					{"fail_infrastructure", "infrastructure"},
				}

				created := make([]gin.H, 0, len(kinds))
				for _, k := range kinds {
					task, err := startDemoRun(ctx, "Demo: "+k.label+" failure", k.typ, demoPayloadClean)
					if err != nil {
						return nil, err
					}
					created = append(created, runRef("run", task.JobId, k.label))
				}

				return gin.H{"created": created, "note": "Four runs, four categories, one shared failure path."}, nil
			},
		},

		// ---- personal data ----
		{
			ID:      "pii_payload",
			Group:   "Personal data",
			Title:   "Personal data in the payload",
			Shows:   "An email, a phone number, a card number and an identifier are found before the job is stored. The card is masked, the rest are redacted, and the payload saved to the database is already safe.",
			Watch:   []string{"Run detail: the stored payload, with the values gone", "PII findings: one row per finding, with a fingerprint and the policy version", "PII findings: no raw value anywhere on the screen"},
			Seconds: 30,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: personal data in the payload", demoTypeDefault, demoPayloadPII)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "scanned at intake")},
					"note":    "The payload is nested on purpose: each finding's position is recorded against the field it came from, not the whole document.",
					"scan":    task.ScanStatus,
				}, nil
			},
		},
		{
			ID:      "pii_task_name",
			Group:   "Personal data",
			Title:   "Personal data in the job's own name",
			Shows:   "The name a caller gives a job is scanned on its own path, separately from the payload, and the run's final scan status is the worse of the two.",
			Watch:   []string{"Runs: the name itself is redacted in the list", "Run detail: the scan status reflects the metadata finding", "PII findings: the finding's source is the job metadata, not the payload"},
			Seconds: 30,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: refund for somchai.prasert@example.com", demoTypeDefault, demoPayloadClean)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "name scanned separately")},
					"note":    "The payload here is clean, so everything you see came from the name alone.",
					"scan":    task.ScanStatus,
				}, nil
			},
		},
		{
			ID:      "error_output_scan",
			Group:   "Personal data",
			Title:   "Personal data in the error message",
			Shows:   "A handler that puts the payload into its error text does not leak it: the result, the error message and the log lines are all scanned after execution, and only the safe version is stored.",
			Watch:   []string{"Run detail: the stored error output, with the values already gone", "Run detail: the artifact's source is the error message", "PII findings: findings whose source is the error message, not the payload"},
			Seconds: 20,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: personal data in the error output", "fail_invalid_input", demoPayloadPII)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "output scanned after execution")},
					"note":    "This handler deliberately echoes the payload into its failure message. One scan at the front door would have missed it entirely.",
				}, nil
			},
		},
		{
			ID:      "pii_block_before",
			Group:   "Personal data",
			Title:   "Blocked before it ever runs",
			Shows:   "When the policy says block, the job is refused at submission: it is stored for the record as Blocked, it is never published, and no worker ever sees it.",
			Watch:   []string{"Runs: the run sits at Blocked and never moves", "Run detail: no attempt was ever created", "PII findings: the finding exists even though the job did not run"},
			Seconds: 5,
			Caveat:  "Depends on the active policy carrying a BLOCK rule.",
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: blocked at submission", demoTypeDefault, demoPayloadBlock)
				if err != nil {
					return nil, err
				}

				rules := blockRules()
				note := "Stored as " + task.Status + ", scan status " + task.ScanStatus + "."
				if len(rules) == 0 {
					note = "The active policy has no BLOCK rule, so this run was stored and will execute normally. Add a BLOCK rule for the demo word to the policy file and reload before showing this one."
				}

				return gin.H{
					"created":     []gin.H{runRef("run", task.JobId, "blocked at submission")},
					"note":        note,
					"block_rules": rules,
					"status":      task.Status,
				}, nil
			},
		},
		{
			ID:      "pii_block_after",
			Group:   "Personal data",
			Title:   "Blocked after it has already run",
			Shows:   "The strongest one. The job passes the first scan, runs, and puts something the policy blocks into its output. Nothing can un-run it, so the output is stored redacted and the run is marked as a policy violation.",
			Watch:   []string{"Run detail: the run really executed, with an attempt and logs", "Run detail: the stored artifact is redacted, not withheld", "Run detail: the scan outcome records the violation"},
			Seconds: 20,
			Caveat:  "Depends on the active policy carrying a BLOCK rule.",
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: blocked after execution", "fail_invalid_input", demoPayloadBlock)
				if err != nil {
					return nil, err
				}

				rules := blockRules()
				note := "The handler echoes the payload into its error output, which is where the blocked value turns up."
				if len(rules) == 0 {
					note = "The active policy has no BLOCK rule, so the output will be stored but not marked as a violation. Add one to the policy file and reload before showing this."
				}

				return gin.H{
					"created":     []gin.H{runRef("run", task.JobId, "blocked in its output")},
					"note":        note,
					"block_rules": rules,
				}, nil
			},
		},

		// ---- scheduling and monitoring ----
		{
			ID:      "schedule_60s",
			Group:   "Scheduling",
			Title:   "A schedule that fires every minute",
			Shows:   "A schedule runs nothing itself. It creates an ordinary run for each occurrence, and every occurrence it passes over is written down as skipped rather than run later.",
			Watch:   []string{"Schedules: the new schedule, with its next run time moving forward", "Runs: one run per occurrence, each carrying the schedule's id", "Debug menu, Manage tab: turn it off when you are done"},
			Seconds: 60,
			run: func(ctx context.Context) (gin.H, error) {
				sched := models.ScheduleDefinition{
					ScheduleId:      ulid.Make().String(),
					TaskName:        "Demo: minute schedule",
					TaskType:        demoTypeDefault,
					Payload:         demoPayloadClean,
					IntervalSeconds: 60,
					NextRunAt:       time.Now(),
					Enabled:         true,
				}
				if err := database.DB.WithContext(ctx).Create(&sched).Error; err != nil {
					return nil, errors.New("the schedule could not be created")
				}
				return gin.H{
					"created": []gin.H{runRef("schedule", sched.ScheduleId, "every 60 seconds, due now")},
					"note":    "Due immediately, so the first run appears on the scheduler's next pass. Remember to turn it off afterwards.",
				}, nil
			},
		},
		{
			ID:      "stuck_then_resolves",
			Group:   "Monitoring",
			Title:   "A run goes quiet, and is noticed",
			Shows:   "Monitoring never asks a run how it is doing. It reads how long the run has been silent, writes down a conclusion, and withdraws it on its own when the run finishes.",
			Watch:   []string{"Runs: the run sits in Running and says nothing", "Monitoring: a stuck annotation appears after the silence threshold", "The annotation resolves itself once the run completes"},
			Seconds: 90,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: silent run", "slow_silent", demoPayloadClean)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "works silently, then finishes")},
					"note":    "This is the one task type that reports no progress at all. Every other type is noisy enough that it is never silent long enough to be noticed.",
				}, nil
			},
		},
		{
			ID:      "duplicate_suspected",
			Group:   "Monitoring",
			Title:   "The same job appears to be running twice",
			Shows:   "Two unfinished attempts for one job is the shape monitoring looks for. The worker's own guard makes this impossible to reach by using the system, so the state is injected.",
			Watch:   []string{"Run detail: a second attempt appears while the first is still running", "Monitoring: a duplicate-execution annotation on that run", "Delete the injected attempt from the debug menu to watch it resolve"},
			Seconds: 45,
			Caveat:  "The second attempt is fabricated. It is the state the detector looks for, not a real race that happened.",
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: duplicate execution", "slow_silent", demoPayloadClean)
				if err != nil {
					return nil, err
				}

				go injectDuplicateWhenRunning(task.JobId, 60*time.Second)

				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "a duplicate attempt is added once it starts")},
					"note":    "The injection waits until the run is actually Running: added any earlier, the worker's duplicate guard would refuse every delivery and the run would never execute.",
				}, nil
			},
		},
		{
			ID:      "rebuild_report",
			Group:   "Monitoring",
			Title:   "A number disagrees with the history",
			Shows:   "Every count on the dashboard is derived from the event log, so any of them can be thrown away and worked out again. This corrupts one deliberately and asks the rebuild what it finds.",
			Watch:   []string{"The report below: one run counted as wrong", "Runs: that run now shows a nonsense status and attempt count", "Then run the repair scenario and look again"},
			Seconds: 10,
			Caveat:  "The damage is written on purpose. A real projection only goes wrong through a crash part-way through a write or a bug in the reducer.",
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: rebuild", demoTypeDefault, demoPayloadClean)
				if err != nil {
					return nil, err
				}
				if err := waitForProjection(ctx, task.JobId, 6*time.Second); err != nil {
					return nil, err
				}

				res := database.DB.WithContext(ctx).
					Model(&models.RunProjection{}).
					Where("job_id = ?", task.JobId).
					Updates(map[string]interface{}{
						"current_status":    "Corrupted",
						"attempt_count":     999,
						"pii_finding_count": 999,
					})
				if res.Error != nil {
					return nil, errors.New("the projection could not be corrupted")
				}

				report, err := events.RebuildRunProjections(ctx, false)
				if err != nil {
					return nil, errors.New("the rebuild could not finish")
				}

				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "its projection is now wrong")},
					"report":  gin.H{"examined": report.Examined, "missing": report.Missing, "wrong": report.Wrong, "junk": report.Junk},
					"note":    "Report only: nothing has been repaired yet, which is the point. The damage is proven before anything is written.",
				}, nil
			},
		},
		{
			ID:      "rebuild_apply",
			Group:   "Monitoring",
			Title:   "Rebuild every number from the event log",
			Shows:   "The repair reads the event log, works every count out again, and writes them back. Run it twice and the second run finds nothing, because it is the log that is authoritative.",
			Watch:   []string{"The report below: what it repaired", "Runs: the corrupted run reads correctly again", "Press it a second time: nothing left to fix"},
			Seconds: 10,
			run: func(ctx context.Context) (gin.H, error) {
				report, err := events.RebuildRunProjections(ctx, true)
				if err != nil {
					return nil, errors.New("the rebuild could not finish")
				}
				return gin.H{
					"report": gin.H{"examined": report.Examined, "missing": report.Missing, "wrong": report.Wrong, "junk": report.Junk},
					"note":   "Applied. Every projection now agrees with the events behind it.",
				}, nil
			},
		},

		// ---- alerts and delivery ----
		{
			ID:      "alert_open",
			Group:   "Alerts",
			Title:   "An alert a person can acknowledge",
			Shows:   "An alert is a message to a person, so it can be acknowledged. The conclusion underneath an alert cannot: that one goes only when the condition clears.",
			Watch:   []string{"Alerts: the new alert, open", "Acknowledge it and watch the status change", "The run or subject it names is a link to the evidence"},
			Seconds: 5,
			Caveat:  "Inserted directly, so no monitoring conclusion sits underneath it and nothing will resolve it on its own.",
			run: func(ctx context.Context) (gin.H, error) {
				alert := models.Alert{
					AlertID:     ulid.Make().String(),
					AlertType:   "RUN_STUCK",
					Severity:    "WARNING",
					Status:      "OPEN",
					OpenedAt:    time.Now(),
					SubjectType: "RUN",
					SubjectID:   "demo-subject",
					RuleID:      "demo-scenario",
					RuleVersion: 1,
					Evidence:    `{"source":"demo scenario","note":"inserted directly, not raised by a rule"}`,
					Summary:     "Demo alert: a run has stopped making progress",
				}
				if err := database.DB.WithContext(ctx).Create(&alert).Error; err != nil {
					return nil, errors.New("the alert could not be created")
				}
				return gin.H{
					"created": []gin.H{runRef("alert", alert.AlertID, "open, waiting to be acknowledged")},
					"note":    "Acknowledging records that a person has seen it. It does not touch any conclusion underneath.",
				}, nil
			},
		},
		{
			ID:      "notification_outbox",
			Group:   "Alerts",
			Title:   "A notification waiting to be sent",
			Shows:   "A notification is written down as pending beside its alert BEFORE anything is sent, so the thing that found the problem never waits on somebody else's web server, and a failure is retried rather than forgotten.",
			Watch:   []string{"Alerts: the alert this notification belongs to", "The notification row moves from pending to sent, or to failed with its reason", "The attempt count goes up before the send is tried, not after"},
			Seconds: 30,
			Caveat:  "The row is inserted directly. With no webhook configured it will fail, which is the failure path rather than the happy one.",
			run: func(ctx context.Context) (gin.H, error) {
				alert := models.Alert{
					AlertID:     ulid.Make().String(),
					AlertType:   "QUEUE_BACKLOG",
					Severity:    "CRITICAL",
					Status:      "OPEN",
					OpenedAt:    time.Now(),
					SubjectType: "QUEUE",
					SubjectID:   "demo-queue",
					RuleID:      "demo-scenario",
					RuleVersion: 1,
					Evidence:    `{"source":"demo scenario"}`,
					Summary:     "Demo alert: a queue is backing up",
				}
				if err := database.DB.WithContext(ctx).Create(&alert).Error; err != nil {
					return nil, errors.New("the alert could not be created")
				}

				channel, target := "WEBHOOK", ""
				configured := false
				for name, adapter := range alerts.NotificationAdapters {
					channel, target, configured = name, adapter.Target(), true
					break
				}

				notification := models.Notification{
					NotificationID: ulid.Make().String(),
					AlertID:        alert.AlertID,
					Channel:        channel,
					Status:         "PENDING",
					Target:         target,
				}
				if err := database.DB.WithContext(ctx).Create(&notification).Error; err != nil {
					return nil, errors.New("the notification row could not be created")
				}

				note := "No notification channel is configured on this process, so the next sweep will fail this one and give up at once rather than retrying forever."
				if configured {
					note = "A channel is configured, so the next sweep will try to deliver it and record the outcome on the row."
				}

				return gin.H{
					"created": []gin.H{
						runRef("alert", alert.AlertID, "critical alert"),
						runRef("notification", notification.NotificationID, "pending, waiting for the sweep"),
					},
					"note":            note,
					"channel":         channel,
					"adapter_present": configured,
				}, nil
			},
		},
		{
			ID:      "live_update",
			Group:   "Live updates",
			Title:   "Two screens, no refresh",
			Shows:   "The dashboard holds one connection the server keeps writing to. Open this page in a second tab before pressing it, and both move at the same time without either one asking.",
			Watch:   []string{"Open a second tab on the Runs screen first", "Both tabs show the new run appear", "Both tabs follow it through to Completed"},
			Seconds: 30,
			run: func(ctx context.Context) (gin.H, error) {
				task, err := startDemoRun(ctx, "Demo: live update", demoTypeDefault, demoPayloadClean)
				if err != nil {
					return nil, err
				}
				return gin.H{
					"created": []gin.H{runRef("run", task.JobId, "watch it in both tabs")},
					"note":    "The stream carries ids and a type, never the contents of a job. Each tab reads the detail from the database itself.",
				}, nil
			},
		},

		// ---- policy ----
		{
			ID:      "policy_reload",
			Group:   "Personal data",
			Title:   "Reload the policy from its file",
			Shows:   "What counts as sensitive, and what happens to it, is a file rather than code. Reloading re-reads it, checks its checksum and every rule, and refuses the whole file if anything is wrong.",
			Watch:   []string{"The version and checksum below", "PII policy screen: the active policy and its revision history", "A finding made after this carries the new version"},
			Seconds: 5,
			run: func(ctx context.Context) (gin.H, error) {
				policy, err := pii.ActivatePolicyAs(ctx, pii.DefaultPolicyPath, "MANUAL_RELOAD", "demo-scenario", "demo-scenario")
				if err != nil {
					return nil, errors.New("the policy was refused: " + err.Error())
				}
				return gin.H{
					"note":     "Activated. A policy that does not add up would have been refused here, leaving the previous one in force.",
					"policy":   policy.Metadata.Name,
					"version":  policy.Metadata.Version,
					"checksum": policy.Metadata.Checksum,
				}, nil
			},
		},

		// ---- the ones a button cannot do ----
		{
			ID:     "worker_offline",
			Group:  "Not from a button",
			Title:  "A worker goes offline, or drains",
			Shows:  "A worker that stops is noticed by the age of its last heartbeat, and one that is shutting down says it is draining so a clean restart does not look like a crash.",
			Watch:  []string{"Workers: the status changes on its own", "Monitoring: the transition is written down once, not repeatedly"},
			Manual: "Stop a worker process (Ctrl+C for draining, kill -9 for a crash) and watch the Workers screen. Nothing in the API can stop a process, so there is no button for this.",
		},
		{
			ID:     "crash_recovery",
			Group:  "Not from a button",
			Title:  "A worker dies mid-job and the work is recovered",
			Shows:  "The reclaimer never asks the dead worker anything. It reads the delivery the queue is still holding, weighs the evidence that worker left behind, closes its attempt as abandoned and hands the work back to the normal path.",
			Watch:  []string{"Run detail: the first attempt ends Abandoned", "A new attempt on another worker finishes the job"},
			Manual: "Start a long run (the silent run scenario), then kill -9 the worker process while it is Running. Wait out the reclaim threshold and watch the attempt list.",
		},
		{
			ID:     "scan_error",
			Group:  "Not from a button",
			Title:  "A scan that cannot be trusted",
			Shows:  "When the scan itself fails, the body is withheld entirely rather than stored unchecked, and the outcome outranks every other scan status so a fail-closed block never reads as a clean one.",
			Manual: "Put a detector with a broken pattern into the policy file and reload. The engine refuses the file outright, which is the first half of the behaviour; the second half needs a detector that fails at match time.",
		},
		{
			ID:     "checksum_fail_closed",
			Group:  "Not from a button",
			Title:  "A policy file that does not add up",
			Shows:  "A checksum that does not match, an unknown detector name, or two rules claiming the same priority stop the service from starting. There is no half-loaded policy.",
			Manual: "Edit policies/default.json so its checksum no longer matches, then restart the process. It refuses to start and names the setting, never its value.",
		},
		{
			ID:     "policy_rollback",
			Group:  "Not from a button",
			Title:  "Roll a policy back to an earlier revision",
			Shows:  "Every activation is kept as an immutable revision, and a rollback re-validates the stored revision, rewrites the file atomically and activates it as a new audited entry.",
			Manual: "Change the policy file, reload it, then POST /pii/policy/rollback with the checksum of the earlier revision from GET /pii/policy/revisions. It needs a second revision to exist, so it cannot be one button from a fresh database.",
			Needs:  "pii.policy.activate",
		},
		{
			ID:     "notification_real_send",
			Group:  "Not from a button",
			Title:  "A notification that actually arrives",
			Shows:  "The webhook carries the alert and its evidence, which is ids, counts and ages, and never a job's contents.",
			Manual: "Set ALERT_WEBHOOK_URL to a receiver you can watch and restart the process. Without it no adapter is registered, so a real alert creates no notification row at all.",
			Needs:  "ALERT_WEBHOOK_URL",
		},
	}
}

// --- endpoints ----------------------------------------------------------------------

// GetDebugScenarios lists every scenario, the runnable ones and the ones that need a terminal.
func GetDebugScenarios(c *gin.Context) {
	all := demoScenarios()
	out := make([]gin.H, 0, len(all))
	for _, s := range all {
		out = append(out, gin.H{
			"id":        s.ID,
			"group":     s.Group,
			"title":     s.Title,
			"shows":     s.Shows,
			"watch":     s.Watch,
			"seconds":   s.Seconds,
			"caveat":    s.Caveat,
			"manual":    s.Manual,
			"needs":     s.Needs,
			"available": s.Available(),
		})
	}
	c.JSON(http.StatusOK, gin.H{"scenarios": out})
}

// PostDebugScenario runs one scenario by id.
func PostDebugScenario(c *gin.Context) {
	id := c.Param("scenario_id")

	for _, s := range demoScenarios() {
		if s.ID != id {
			continue
		}
		if s.run == nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":  "this scenario cannot be triggered from here",
				"manual": s.Manual,
			})
			return
		}

		result, err := s.run(c.Request.Context())
		if err != nil {
			fmt.Println("[demo] scenario", id, "failed:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		result["scenario"] = s.ID
		result["title"] = s.Title
		result["watch"] = s.Watch
		result["seconds"] = s.Seconds
		if s.Caveat != "" {
			result["caveat"] = s.Caveat
		}
		c.JSON(http.StatusOK, result)
		return
	}

	c.JSON(http.StatusNotFound, gin.H{"error": "no scenario with that id"})
}
