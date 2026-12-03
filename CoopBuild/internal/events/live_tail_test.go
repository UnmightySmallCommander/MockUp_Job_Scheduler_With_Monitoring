package events

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/live"
	"MTL_Scheduler_PII_Test/internal/models"
)

// write puts an event row straight into the table, as ANOTHER process would have, and returns its id.
func write(t *testing.T, typ, subject string) uint {
	t.Helper()
	e := models.EventEnvelope{JobId: subject, EventID: ulid.Make().String(), EventType: typ, OccurredAt: time.Now().UTC(), IngestedAt: time.Now().UTC(), Producer: "other-process", SchemaVersion: "1"}
	if err := database.DB.Create(&e).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.DB.Unscoped().Delete(&e) })
	return e.ID
}

func drain(ch chan live.Event) []live.Event {
	var out []live.Event
	for {
		select {
		case e := <-ch:
			out = append(out, e)
		case <-time.After(50 * time.Millisecond):
			return out
		}
	}
}

func TestTailOnce_PublishesEventsAnotherProcessWrote(t *testing.T) {
	hub := live.NewHub()
	ch := hub.Subscribe()
	defer hub.Unsubscribe(ch)
	start := newestEventID(context.Background())

	id := write(t, "task.succeeded", "run-from-a-worker-process")
	cursor, n := tailOnce(context.Background(), hub, start)

	got := drain(ch)
	if n != 1 || len(got) != 1 || got[0].ID != id || got[0].Type != "task.succeeded" || got[0].Subject != "run-from-a-worker-process" {
		t.Fatalf("published %d, subscriber saw %+v; want the one event with id %d", n, got, id)
	}
	if cursor != id {
		t.Fatalf("cursor = %d, want %d", cursor, id)
	}
	// polling again from the new cursor finds nothing new: an event is never published twice
	if _, n2 := tailOnce(context.Background(), hub, cursor); n2 != 0 {
		t.Fatalf("second poll published %d events", n2)
	}
}

func TestTailOnce_SkipsWhatThisProcessAlreadyPublished(t *testing.T) {
	hub := live.NewHub()
	ch := hub.Subscribe()
	defer hub.Unsubscribe(ch)
	start := newestEventID(context.Background())

	local := write(t, "task.created", "written-here")
	hub.Publish(live.Event{ID: local, Type: "task.created", Subject: "written-here"}) // what LogEvent does for its own events
	remote := write(t, "task.started", "written-elsewhere")
	drain(ch)

	cursor, n := tailOnce(context.Background(), hub, start)
	got := drain(ch)
	if n != 1 || len(got) != 1 || got[0].ID != remote {
		t.Fatalf("published %d: %+v; want only the event written elsewhere (%d), not the local one (%d)", n, got, remote, local)
	}
	if cursor != remote {
		t.Fatalf("cursor = %d, want %d: it must move past the skipped event too", cursor, remote)
	}
}

func TestTailOnce_NeverStreamsNoise(t *testing.T) {
	hub := live.NewHub()
	ch := hub.Subscribe()
	defer hub.Unsubscribe(ch)
	start := newestEventID(context.Background())

	write(t, "attempt.heartbeat", "run-x")
	last := write(t, "task.progress", "run-x")
	cursor, n := tailOnce(context.Background(), hub, start)
	if n != 0 || len(drain(ch)) != 0 {
		t.Fatalf("noise was streamed (%d)", n)
	}
	if cursor != last {
		t.Fatalf("cursor = %d, want %d: noise must still be stepped over", cursor, last)
	}
}

func TestTailOnce_PublishesInIdOrder(t *testing.T) {
	hub := live.NewHub()
	ch := hub.Subscribe()
	defer hub.Unsubscribe(ch)
	start := newestEventID(context.Background())
	a := write(t, "task.created", "r1")
	b := write(t, "task.started", "r2")
	c := write(t, "task.succeeded", "r3")

	tailOnce(context.Background(), hub, start)
	got := drain(ch)
	if len(got) != 3 || got[0].ID != a || got[1].ID != b || got[2].ID != c {
		t.Fatalf("order: %+v, want %d %d %d", got, a, b, c)
	}
}

func TestTailOnce_StartsAfterTheNewestEventSoHistoryIsNotReplayed(t *testing.T) {
	hub := live.NewHub()
	ch := hub.Subscribe()
	defer hub.Unsubscribe(ch)
	write(t, "task.created", "old-history")
	cursor := newestEventID(context.Background())
	if _, n := tailOnce(context.Background(), hub, cursor); n != 0 || len(drain(ch)) != 0 {
		t.Fatal("events from before the tail started were published")
	}
}
