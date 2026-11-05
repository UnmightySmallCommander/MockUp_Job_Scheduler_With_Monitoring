package worker

// PRD s37: log lines on the run path carry run_id, attempt_id, worker_id and job_type.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	old := slog.Default()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func logLines(buf *bytes.Buffer) []map[string]any {
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func TestProcessTask_LogLinesCarryRunAttemptWorkerAndJobType(t *testing.T) {
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	task := newRunnableTask(t, "fail_retryable", "n", `{}`)
	workerID := "log-w-" + ulid.Make().String()
	RegisterWorkerCounter(workerID)
	t.Cleanup(func() { DeleteWorkerCounter(workerID) })
	buf := captureSlog(t)

	ProcessTask(context.Background(), task.JobId, workerID)

	var att models.Attempt
	if err := database.DB.Where("job_id = ?", task.JobId).First(&att).Error; err != nil {
		t.Fatal(err)
	}
	var started map[string]any
	for _, l := range logLines(buf) {
		if l["run_id"] == task.JobId && strings.Contains(l["msg"].(string), "started") {
			started = l
		}
	}
	if started == nil {
		t.Fatalf("no 'started' line for the run in:\n%s", buf.String())
	}
	if started["attempt_id"] != att.AttemptId || started["worker_id"] != workerID || started["job_type"] != task.TaskType {
		t.Fatalf("the started line must carry all four fields, got %v (attempt %s worker %s type %s)", started, att.AttemptId, workerID, task.TaskType)
	}
	for _, l := range logLines(buf) {
		if l["run_id"] == task.JobId && (l["worker_id"] != workerID || l["job_type"] != task.TaskType) {
			t.Errorf("a line about this run is missing worker_id or job_type: %v", l)
		}
	}
}
