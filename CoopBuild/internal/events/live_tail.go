package events

import (
	"context"
	"fmt"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/live"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD s4 principle 4.2 (independent processes). The live stream is fed in memory: whichever process writes an event publishes it to
// ITS OWN hub. When the API runs in a different process from the workers, the browsers connected to the API would therefore never be
// told about a run that a worker finished. The tail closes that gap from the database, the one thing every process shares: it
// polls event_envelopes for rows newer than the last one it has seen and publishes the ones this process did not publish itself.
//
// It is only started when this process is NOT every role (see main.go): in a single process every event is already published locally.
// Limits, stated: an event arrives up to one poll late, and an event published by another process carries no severity (the envelope
// does not store one), so an alert opened elsewhere is ranked as an ordinary event rather than by its severity.

// liveTailBatch is the most rows one poll reads, so a burst is worked through in steps instead of one huge read.
const liveTailBatch = 500

// StartLiveTail polls every `every` until ctx ends. It starts from the newest event that exists now: history is replayed from the
// database by the live handler, never by the tail.
func StartLiveTail(ctx context.Context, every time.Duration) {
	cursor := newestEventID(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cursor, _ = tailOnce(ctx, live.GlobalHub, cursor)
		}
	}
}

func newestEventID(ctx context.Context) uint {
	var id uint
	if err := database.DB.WithContext(ctx).Model(&models.EventEnvelope{}).Select("COALESCE(MAX(id), 0)").Scan(&id).Error; err != nil {
		fmt.Println("live tail: could not read the newest event id:", err)
	}
	return id
}

// tailOnce publishes to hub every recorded, non-noise event with an id above cursor that the hub has not already seen, and returns the
// new cursor and how many it published. On a read error it returns the cursor unchanged, so the next poll retries the same range.
func tailOnce(ctx context.Context, hub *live.Hub, cursor uint) (uint, int) {
	var rows []models.EventEnvelope
	if err := database.DB.WithContext(ctx).Where("id > ?", cursor).Order("id ASC").Limit(liveTailBatch).Find(&rows).Error; err != nil {
		fmt.Println("live tail: read failed:", err)
		return cursor, 0
	}
	published := 0
	for _, e := range rows {
		cursor = e.ID
		if live.IsNoise(e.EventType) || hub.HasPublished(e.ID) {
			continue
		}
		hub.Publish(live.Event{ID: e.ID, Type: e.EventType, Subject: e.JobId, At: e.OccurredAt, ChainID: e.ExecutionChainID, AttemptID: e.AttemptID})
		published++
	}
	if published > 0 {
		live.NotifySummaryChanged()
	}
	return cursor, published
}
