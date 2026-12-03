package cache

import (
	"strings"
	"testing"
)

func TestParseQueues(t *testing.T) {
	got, err := ParseQueues("")
	if err != nil || len(got) != 1 || got[0] != TaskStream {
		t.Fatalf("blank must mean the single historic queue, got %v %v", got, err)
	}
	got, err = ParseQueues(" tasks:stream , billing ,reports.v2 ")
	if err != nil || strings.Join(got, "|") != "tasks:stream|billing|reports.v2" {
		t.Fatalf("a valid list keeps its order, got %v %v", got, err)
	}
	bad := []string{"a,,b", "a,a", "bad name", "-lead", strings.Repeat("x", 65)}
	for _, b := range bad {
		if _, err := ParseQueues(b); err == nil {
			t.Errorf("%q must be rejected", b)
		}
	}
	many := make([]string, 17)
	for i := range many {
		many[i] = "q" + string(rune('a'+i))
	}
	if _, err := ParseQueues(strings.Join(many, ",")); err == nil {
		t.Error("17 queues must be rejected")
	}
}

func TestConfigureQueues_DefaultAndFallback(t *testing.T) {
	t.Cleanup(func() { _ = ConfigureQueues(func(string) string { return "" }) })
	env := func(v string) func(string) string { return func(string) string { return v } }

	if err := ConfigureQueues(env("billing,tasks:stream")); err != nil {
		t.Fatal(err)
	}
	if DefaultQueue() != "billing" || !ValidQueue("tasks:stream") || ValidQueue("other") {
		t.Fatalf("first entry is the default, only listed names are valid: %v", AllowedQueues())
	}
	if QueueOrDefault("tasks:stream") != "tasks:stream" || QueueOrDefault("") != "billing" || QueueOrDefault("nope") != "billing" {
		t.Fatal("a listed queue is kept, anything else becomes the default")
	}
	if err := ConfigureQueues(env("bad name")); err == nil {
		t.Fatal("a bad QUEUES value must be reported")
	}
	if got := AllowedQueues(); len(got) != 1 || got[0] != TaskStream {
		t.Fatalf("a bad value falls back to the default queue, got %v", got)
	}
}
