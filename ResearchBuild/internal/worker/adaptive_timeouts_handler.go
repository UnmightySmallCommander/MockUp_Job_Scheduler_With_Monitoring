package worker

// Everything the adaptive-recovery study adds to the worker's execution path
// lives in this file. Nothing else in internal/worker was changed to support
// it, so §5.5 can point at one file when it says what was modified in the
// system under measurement.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

// AdaptiveTimeoutsTaskType is the task type the research workload is submitted
// under. Registered in RegisterBuiltinHandlers.
//
// The spelling is preserved deliberately: it is already in submitted payloads,
// and it lives in exactly one place, so it can be corrected in one edit if the
// generator is ever re-run from scratch.
const AdaptiveTimeoutsTaskType = "adaptive_timeouts_test"

// Instruction is one unit of simulated work.
//
// ProcessTimeS is a pointer so that an absent field is an error while 0 stays
// legal: an instant step is a useful thing for the load generator to emit, and
// it must not be confused with a step that forgot to declare a duration.
//
// Hang marks a step that never completes. It is an explicit flag rather than a
// negative duration, because a negative duration is malformed input and should
// be rejected as such; overloading it would put a pathology in a field whose
// job is to be validated. A hang step produces the third injected condition
// from the experiment design — a worker that is alive and heartbeating while
// its job makes no progress — without needing a separate handler.
type Instruction struct {
	Name         string `json:"name"`
	ProcessTimeS *int   `json:"process_time_s"`
	Hang         bool   `json:"hang"`
}

// Plan is the parsed payload of a research task.
//
// The payload declares work as a list of steps rather than one total duration,
// so progress is emitted per completed step. That matters: progress on a fixed
// timer beside the work would be a second heartbeat, and would report progress
// for a job making none.
//
// There is deliberately no total-duration field. The total is the sum of the
// steps, so there is no second source of truth to disagree with them.
type Plan struct {
	Instructions []Instruction `json:"instructions"`
}

// ParsePlan reads and validates the steps in a task payload.
//
// All validation happens here, before any work starts. A bad step at index 3
// must not be discovered after steps 1 and 2 have already slept and emitted
// progress, because that makes the failure's timing depend on where the bad
// value sits.
func ParsePlan(payload string) (Plan, error) {
	var p Plan
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return Plan{}, fmt.Errorf("payload is not JSON: %w", err)
	}
	if len(p.Instructions) == 0 {
		return Plan{}, errors.New("payload has no instructions")
	}
	for i, ins := range p.Instructions {
		if ins.ProcessTimeS == nil {
			return Plan{}, fmt.Errorf("instruction %d (%q) has no process_time_s", i, ins.Name)
		}
		if *ins.ProcessTimeS < 0 {
			return Plan{}, fmt.Errorf("instruction %d (%q) has a negative process_time_s (%d); "+
				"use \"hang\": true for a step that never completes", i, ins.Name, *ins.ProcessTimeS)
		}
	}
	return p, nil
}

// TotalSeconds is the declared duration: the sum of the steps. Hanging steps
// contribute nothing, so a plan containing one reports the time before it.
func (p Plan) TotalSeconds() int {
	total := 0
	for _, ins := range p.Instructions {
		if ins.Hang {
			continue
		}
		total += *ins.ProcessTimeS
	}
	return total
}

// adaptiveTimeoutsHandler runs one research task: it walks the declared steps,
// taking the declared time over each, and reports progress as each one
// completes.
//
// Progress is emitted AFTER a step finishes, never before. Announcing intent is
// something a hung handler does too, so only completion is evidence.
func adaptiveTimeoutsHandler(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
	plan, err := ParsePlan(task.Payload)
	if err != nil {
		return run.Finish(NonRetryableFailure, models.FailureInvalidInput,
			"adaptive timeouts payload rejected: "+err.Error())
	}

	total := len(plan.Instructions)

	for i, ins := range plan.Instructions {
		step := strconv.Itoa(i+1) + "/" + strconv.Itoa(total)

		// The hung-handler injection. The process stays alive and keeps
		// emitting attempt.heartbeat on its own timer; this job simply never
		// progresses and never returns. ctx.Done is still honoured so that
		// shutting the worker down does not require killing the process.
		if ins.Hang {
			run.Log("step " + step + " (" + ins.Name + ") is hanging deliberately: no progress from here")
			<-ctx.Done()
			return run.Finish(RetryableFailure, "", "hung step cancelled at shutdown")
		}

		// time.Duration(n) alone is NANOSECONDS. The multiplication is load
		// bearing: without it every step finishes instantly and the detection
		// numbers come out meaningless with nothing obviously wrong.
		d := time.Duration(*ins.ProcessTimeS) * time.Second

		select {
		case <-time.After(d):
			events.LogEvent(ctx, task.JobId, "task.progress", "worker")
			run.Log("completed step " + step + ": " + ins.Name +
				" (" + strconv.Itoa(*ins.ProcessTimeS) + "s)")

		case <-ctx.Done():
			// RFC-004 §10: shutdown must not wait for the whole plan. The
			// shutdown phase in main.go allows 40s for background workers, and
			// a plan may legitimately run longer than that.
			return run.Finish(RetryableFailure, "",
				"cancelled during step "+step+" ("+ins.Name+")")
		}
	}

	return run.Finish(Success, "",
		"completed "+task.TaskName+" ("+task.TaskType+") in "+
			strconv.Itoa(plan.TotalSeconds())+"s across "+strconv.Itoa(total)+" steps")
}
