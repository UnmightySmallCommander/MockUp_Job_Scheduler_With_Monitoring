package events

import (
	"context"
	"sort"
	"sync/atomic"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/models"
)

var producerInstance = ulid.Make().String()
var producerSeq atomic.Int64

// nextProducerStamp returns a producer ID and its next sequence number.
func nextProducerStamp(producer string) (string, int64) {
	return producer + ":" + producerInstance, producerSeq.Add(1)
}

type streamPositionKey struct{}

// WithStreamPosition adds a Redis stream message ID to the context.
func WithStreamPosition(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, streamPositionKey{}, id)
}

func streamPositionFrom(ctx context.Context) string {
	id, _ := ctx.Value(streamPositionKey{}).(string)
	return id
}

// EventLess orders by occurrence time, producer ID, producer sequence, then database ID.
// Projections use ReduceRun instead of relying on this display order.
func EventLess(a, b models.EventEnvelope) bool {
	if !a.OccurredAt.Equal(b.OccurredAt) {
		return a.OccurredAt.Before(b.OccurredAt)
	}
	if a.ProducerID != b.ProducerID {
		return a.ProducerID < b.ProducerID
	}
	if a.ProducerSequence != b.ProducerSequence {
		return a.ProducerSequence < b.ProducerSequence
	}
	return a.ID < b.ID
}

// SortEvents sorts events in place using EventLess.
func SortEvents(events []models.EventEnvelope) {
	sort.SliceStable(events, func(i, j int) bool {
		return EventLess(events[i], events[j])
	})
}
