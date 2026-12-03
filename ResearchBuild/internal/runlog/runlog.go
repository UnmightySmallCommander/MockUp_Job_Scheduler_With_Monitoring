// Package runlog is how code on the run path writes a log line about ONE run (PRD s37 Log Handling).
//
// The PRD asks that logs associated with jobs carry run_id, attempt_id, worker_id and job_type. Instead of every call site spelling
// those keys by hand (and some forgetting one), a call site builds a Ctx once and logs through it; the four keys then come out the
// same way everywhere. A key whose value is not known yet (no attempt exists before one is claimed, a malformed delivery has no
// run) is left out rather than written empty, so a missing key means "not applicable here", never "blank".
//
// Values are ids and a job type, never free text, so nothing here can carry PII.
package runlog

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Ctx is what a log line about one run is stamped with.
type Ctx struct {
	RunID     string
	AttemptID string
	WorkerID  string
	JobType   string
}

// Key names, as they appear in the log line. They are the PRD's names.
const (
	KeyRunID     = "run_id"
	KeyAttemptID = "attempt_id"
	KeyWorkerID  = "worker_id"
	KeyJobType   = "job_type"
)

// Attrs returns the Ctx's non-empty fields as slog key/value pairs, in the PRD's order, followed by extra.
func (c Ctx) Attrs(extra ...any) []any {
	out := make([]any, 0, 8+len(extra))
	add := func(key, value string) {
		if value != "" {
			out = append(out, key, value)
		}
	}
	add(KeyRunID, c.RunID)
	add(KeyAttemptID, c.AttemptID)
	add(KeyWorkerID, c.WorkerID)
	add(KeyJobType, c.JobType)
	return append(out, extra...)
}

func (c Ctx) Info(msg string, extra ...any)  { slog.Info(msg, c.Attrs(extra...)...) }
func (c Ctx) Warn(msg string, extra ...any)  { slog.Warn(msg, c.Attrs(extra...)...) }
func (c Ctx) Error(msg string, extra ...any) { slog.Error(msg, c.Attrs(extra...)...) }

type ctxKey struct{}

// With returns a context that carries c, so code far below the place that knows the ids (a task handler's panic recovery) can still log
// with them.
func With(ctx context.Context, c Ctx) context.Context { return context.WithValue(ctx, ctxKey{}, c) }

// From returns the Ctx carried by ctx, or the zero Ctx.
func From(ctx context.Context) Ctx {
	c, _ := ctx.Value(ctxKey{}).(Ctx)
	return c
}

// Setup makes the process-wide logger use the named format: "text" (the default, also for "") or "json". JSON puts every field in its
// own key, which is what lets a log system filter on run_id without parsing a sentence. Any other value is an error naming the setting.
func Setup(format string, w io.Writer) error {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
		slog.SetDefault(slog.New(slog.NewTextHandler(w, nil)))
	case "json":
		slog.SetDefault(slog.New(slog.NewJSONHandler(w, nil)))
	default:
		return fmt.Errorf("LOG_FORMAT must be \"text\" or \"json\", got %q", format)
	}
	return nil
}
