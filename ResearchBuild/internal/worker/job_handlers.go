package worker

import (
	"MTL_Scheduler_PII_Test/internal/runlog"
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

// RFC-004 §11: what runs a task is registered by task type, not hard-wired into one switch.

// HandlerRun collects what a handler logs and builds its result. ProcessTask scans the logs as the STRUCTURED_LOG artifact.
type HandlerRun struct {
	logs []string
}

// Log records one line.
func (r *HandlerRun) Log(line string) { r.logs = append(r.logs, line) }

// Finish ends the run: it adds the closing log line and returns the result.
func (r *HandlerRun) Finish(outcome ExecutionOutcome, category string, output string) HandlerResult {
	r.logs = append(r.logs, "handler finished: "+output)
	return HandlerResult{Outcome: outcome, Category: category, Output: output, Logs: r.logs}
}

// FinishWithCode is Finish for a failure that has its own short error code (PRD s19), e.g. "PAYMENT_DECLINED". The code is stored on the
// attempt after being cleaned (models.NormalizeErrorCode); anything that is not a clean identifier is dropped in favour of the category.
func (r *HandlerRun) FinishWithCode(outcome ExecutionOutcome, category, errorCode, output string) HandlerResult {
	result := r.Finish(outcome, category, output)
	result.ErrorCode = errorCode
	return result
}

// Handler runs one task. ctx is the worker's, task is the stored run, run collects the logs and builds the result.
type Handler func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult

var (
	handlersMu  sync.RWMutex
	handlers    = map[string]Handler{}
	builtinOnce sync.Once
)

// RegisterHandler makes h the handler for taskType. Registering the same type twice, an empty type or a nil handler PANICS: it is
// a programming mistake that must show up at start-up, not as a task running the wrong code later. Safe for concurrent use.
func RegisterHandler(taskType string, h Handler) {
	if taskType == "" || h == nil {
		panic("worker: RegisterHandler needs a task type and a handler")
	}
	handlersMu.Lock()
	defer handlersMu.Unlock()
	if _, exists := handlers[taskType]; exists {
		panic(fmt.Sprintf("worker: a handler for task type %q is already registered", taskType))
	}
	handlers[taskType] = h
}

func lookupHandler(taskType string) (Handler, bool) {
	handlersMu.RLock()
	defer handlersMu.RUnlock()
	h, ok := handlers[taskType]
	return h, ok
}

// RegisterBuiltinHandlers registers the handlers that ship with the worker. It runs once, however often it is called, and is
// called explicitly by runHandlerFull, so nothing depends on init() ordering.
func RegisterBuiltinHandlers() {
	builtinOnce.Do(func() {
		fail := func(outcome ExecutionOutcome, category, output string) Handler {
			return func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
				return run.Finish(outcome, category, output)
			}
		}
		RegisterHandler("fail_retryable", fail(RetryableFailure, "", "handler reported a transient failure and asked to be retried"))
		RegisterHandler("fail_invalid_input", func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
			return run.Finish(NonRetryableFailure, models.FailureInvalidInput, "payload rejected by handler validation: "+task.Payload)
		})
		RegisterHandler("fail_dependency", fail(NonRetryableFailure, models.FailureDependencyError, "a dependency the handler needed was unavailable"))
		RegisterHandler("fail_timeout", fail(NonRetryableFailure, models.FailureTimeout, "handler exceeded its time budget"))
		RegisterHandler("fail_permanent", fail(NonRetryableFailure, models.FailureApplicationError, "handler failed permanently and will not be retried"))
		RegisterHandler("fail_infrastructure", fail(NonRetryableFailure, models.FailureInfrastructureError, "handler could not reach required infrastructure"))

		// The research workload. Its handler and payload format live in
		// adaptive_timeouts_handler.go, so everything this study added to the
		// worker sits in one file.
		RegisterHandler(AdaptiveTimeoutsTaskType, adaptiveTimeoutsHandler)

		// slow_silent is the only way to produce a stuck run on purpose. defaultHandler reports progress every few seconds, so a
		// run using it is never silent long enough for checkStuckTasks to notice; this one works for a long time and says nothing
		// until it finishes, crosses the silence threshold, and then completes so the annotation resolves on its own.
		RegisterHandler("slow_silent", func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
			run.Log("working silently: no progress events until this finishes")
			select {
			case <-time.After(SlowSilentDuration):
				return run.Finish(Success, "", "silent run finished after "+SlowSilentDuration.String())
			case <-ctx.Done():
				return run.Finish(RetryableFailure, "", "silent run was cancelled before it finished")
			}
		})
	})
}

// SlowSilentDuration is how long the slow_silent handler works without reporting. It must exceed the silence threshold
// (RUN_SILENT_AFTER_SECONDS, 60s by default) for a stuck run to be raised, and stay short enough that the annotation also
// resolves while someone is watching. A var so a demo can shorten it.
var SlowSilentDuration = 90 * time.Second

// defaultHandler is what runs for every task type nobody registered: it works in chunks, reports progress for each, and succeeds.
func defaultHandler(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
	for i := 0; i < progressChunkCount; i++ {
		time.Sleep(progressChunkDuration)
		events.LogEvent(ctx, task.JobId, "task.progress", "worker")
		run.Log("processed chunk " + strconv.Itoa(i+1) + " of " + strconv.Itoa(progressChunkCount))
	}
	return run.Finish(Success, "", "completed "+task.TaskName+" ("+task.TaskType+")")
}

// invokeHandler runs h and turns a PANIC into a failed run. A handler bug must fail ITS run, not kill the worker (and with it every
// other run on that worker). The panic value is not put in the result or the log: it can contain whatever the handler was holding.
func invokeHandler(ctx context.Context, task models.Task, run *HandlerRun, h Handler) (result HandlerResult) {
	defer func() {
		if r := recover(); r != nil {
			rl := runlog.From(ctx)
			if rl.RunID == "" {
				rl.RunID = task.JobId
			}
			if rl.JobType == "" {
				rl.JobType = task.TaskType
			}
			rl.Error("a task handler panicked; the run is failed and the worker continues", "panic_type", fmt.Sprintf("%T", r))
			result = run.Finish(NonRetryableFailure, models.FailureUnknown, "handler panicked")
		}
	}()
	return h(ctx, task, run)
}
