package runlog

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestAttrs_OmitsEmptyKeysAndKeepsPRDOrder(t *testing.T) {
	got := Ctx{RunID: "r1", WorkerID: "w1", JobType: "email"}.Attrs("k", "v")
	want := []any{"run_id", "r1", "worker_id", "w1", "job_type", "email", "k", "v"}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if n := len(Ctx{}.Attrs()); n != 0 {
		t.Fatalf("an empty Ctx must add nothing, got %d", n)
	}
}

func TestSetup_JSONPutsEveryFieldInItsOwnKey(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	var buf bytes.Buffer
	if err := Setup("json", &buf); err != nil {
		t.Fatal(err)
	}
	Ctx{RunID: "r1", AttemptID: "a1", WorkerID: "w1", JobType: "email"}.Info("hello")
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not JSON: %v: %s", err, buf.String())
	}
	for k, v := range map[string]string{"run_id": "r1", "attempt_id": "a1", "worker_id": "w1", "job_type": "email"} {
		if line[k] != v {
			t.Fatalf("%s = %v, want %s in %s", k, line[k], v, buf.String())
		}
	}
}

func TestSetup_TextAndDefaultAndInvalid(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	for _, f := range []string{"", "text", " TEXT "} {
		var buf bytes.Buffer
		if err := Setup(f, &buf); err != nil {
			t.Fatalf("%q: %v", f, err)
		}
		Ctx{RunID: "r9"}.Warn("w")
		if !strings.Contains(buf.String(), "run_id=r9") {
			t.Fatalf("%q: %s", f, buf.String())
		}
	}
	err := Setup("xml", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "LOG_FORMAT") {
		t.Fatalf("want an error naming LOG_FORMAT, got %v", err)
	}
}

func TestWithFrom_RoundTripAndZero(t *testing.T) {
	c := Ctx{RunID: "r", AttemptID: "a"}
	if got := From(With(context.Background(), c)); got != c {
		t.Fatalf("got %+v", got)
	}
	if got := From(context.Background()); got != (Ctx{}) {
		t.Fatalf("got %+v", got)
	}
}
