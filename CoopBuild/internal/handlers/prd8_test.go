package handlers

import (
	"strconv"
	"testing"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func TestParseReplayCap(t *testing.T) {
	if n, err := ParseReplayCap(""); err != nil || n != 500 {
		t.Fatalf("blank is the default 500, got %d %v", n, err)
	}
	if n, err := ParseReplayCap(" 1200 "); err != nil || n != 1200 {
		t.Fatalf("got %d %v", n, err)
	}
	for _, bad := range []string{"abc", "9", "10001", "-1", "1.5"} {
		if _, err := ParseReplayCap(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

// PRD 8 (PRD s57): LIVE_REPLAY_CAP really changes where the replay gives up and asks for a resync.
func TestLiveReplayCap_SettingMovesTheResyncPoint(t *testing.T) {
	srv, stop := newLiveServer(t)
	defer stop()
	if err := ConfigureLiveReplay(func(string) string { return "10" }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ConfigureLiveReplay(func(string) string { return "" }) })

	seedN := func(n int) (string, uint) {
		cursor := maxEventID(t)
		subject := "q-p8cap-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		rows := make([]models.EventEnvelope, 0, n)
		for i := 0; i < n; i++ {
			rows = append(rows, models.EventEnvelope{
				JobId: subject, EventID: subject + "-" + strconv.Itoa(i), EventType: "queue.degraded",
				OccurredAt: time.Now().UTC(), IngestedAt: time.Now().UTC(), Producer: "test",
			})
		}
		if err := database.DB.CreateInBatches(&rows, 200).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { database.DB.Unscoped().Where("job_id = ?", subject).Delete(&models.EventEnvelope{}) })
		return srv.URL + "/live/activity?scope=queue:" + subject + "&after=" + strconv.FormatUint(uint64(cursor), 10), 0
	}

	url, _ := seedN(11) // 11 > the cap of 10: a resync, although far below the default 500
	frames := readFrames(t, url, "k-limited", 5*time.Second, func(f []sseFrame) bool { return f[len(f)-1].Event == "resync" })
	if last := frames[len(frames)-1]; last.Event != "resync" {
		t.Fatalf("11 events with a cap of 10 must ask for a resync, got %+v", last)
	}
	url, _ = seedN(10) // exactly the cap: replayed in full
	frames = readFrames(t, url, "k-limited", 5*time.Second, func(f []sseFrame) bool { return len(f) >= 10 })
	if len(frames) != 10 || frames[0].Event != "queue.degraded" {
		t.Fatalf("10 events with a cap of 10 must be replayed, got %d frames", len(frames))
	}
}
