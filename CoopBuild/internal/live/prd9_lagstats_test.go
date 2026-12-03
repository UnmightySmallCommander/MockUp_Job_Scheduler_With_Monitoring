package live

import (
	"testing"
	"time"
)

func TestCategoryOf(t *testing.T) {
	for in, want := range map[string]string{"task.failed": "task", "queue.degraded": "queue", "pii.finding": "pii", "alert": "alert", "": "other", ".x": ".x"} {
		if got := CategoryOf(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestNearestRank(t *testing.T) {
	vals := make([]int64, 100)
	for i := range vals {
		vals[i] = int64(i + 1) // 1..100
	}
	if got := nearestRank(vals, 0.95); got != 95 {
		t.Fatalf("p95 of 1..100 is 95, got %d", got)
	}
	ten := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if got := nearestRank(ten, 0.95); got != 10 {
		t.Fatalf("nearest rank rounds UP: p95 of 1..10 is 10, got %d", got)
	}
	if got := nearestRank([]int64{7}, 0.95); got != 7 {
		t.Fatalf("one sample is its own p95, got %d", got)
	}
	if got := nearestRank(nil, 0.95); got != 0 {
		t.Fatalf("no samples is 0, got %d", got)
	}
}

func TestCategoryLags_AreKeptPerCategoryAndOnlyTheNewestSamplesCount(t *testing.T) {
	ResetCategoryLags()
	t.Cleanup(ResetCategoryLags)
	for i := 0; i < 30; i++ {
		ObserveCategoryLag("task.failed", 100*time.Millisecond)
		ObserveCategoryLag("queue.degraded", 9*time.Second)
	}
	got := map[string]CategoryLag{}
	for _, c := range CategoryLags() {
		got[c.Category] = c
	}
	if got["task"].P95Ms != 100 || got["queue"].P95Ms != 9000 || got["task"].Samples != 30 {
		t.Fatalf("each category has its own figure: %+v", got)
	}
	// 500 slow samples push the old fast ones out of the ring
	for i := 0; i < lagRingSize; i++ {
		ObserveCategoryLag("task.failed", 7*time.Second)
	}
	for _, c := range CategoryLags() {
		if c.Category == "task" && (c.P95Ms != 7000 || c.Samples != lagRingSize) {
			t.Fatalf("the ring keeps only the newest %d: %+v", lagRingSize, c)
		}
	}
	ObserveCategoryLag("alert.opened", -5*time.Second)
	for _, c := range CategoryLags() {
		if c.Category == "alert" && c.P95Ms != 0 {
			t.Fatalf("clock skew counts as 0, got %d", c.P95Ms)
		}
	}
}

func TestOverTarget_NeedsEnoughSamplesAndFollowsTheSetting(t *testing.T) {
	ResetCategoryLags()
	t.Cleanup(func() { ResetCategoryLags(); _ = ConfigureP95Target(func(string) string { return "" }) })
	for i := 0; i < MinSamplesForP95-1; i++ {
		ObserveCategoryLag("worker.offline", 30*time.Second)
	}
	if len(OverTarget()) != 0 {
		t.Fatal("too few samples must not be judged")
	}
	ObserveCategoryLag("worker.offline", 30*time.Second)
	over := OverTarget()
	if len(over) != 1 || over[0].Category != "worker" {
		t.Fatalf("30 s p95 is over the default 5 s target: %+v", over)
	}
	if err := ConfigureP95Target(func(string) string { return "60" }); err != nil {
		t.Fatal(err)
	}
	if len(OverTarget()) != 0 {
		t.Fatal("a 60 s target makes a 30 s p95 fine")
	}
}

func TestParseP95Target(t *testing.T) {
	if v, err := ParseP95Target(""); err != nil || v != 5000 {
		t.Fatalf("blank is 5 s, got %d %v", v, err)
	}
	if v, err := ParseP95Target(" 12 "); err != nil || v != 12000 {
		t.Fatalf("got %d %v", v, err)
	}
	for _, bad := range []string{"0", "301", "-1", "abc", "1.5"} {
		if _, err := ParseP95Target(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}
