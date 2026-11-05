package models

import (
	"time"

	"gorm.io/gorm"
)

type QueueHealth struct {
	gorm.Model

	QueueName               string
	StreamLength            int64
	PendingCount            int64
	OldestPendingAgeSeconds int64
	ConsumerCount           int
	SampledAt               time.Time

	// RFC-005 §7 Queue Projection "throughput estimates": runs that finished (completed or failed) per minute over the last
	// five minutes, counted from the event log when the sample is taken.
	ThroughputPerMinute float64

	// PRD 1 (queue numbers): how many jobs are waiting and have never been handed to a worker (stream entries after the
	// group's last-delivered id, capped at LagCap), the highest delivery count among pending jobs (>1 means redelivery),
	// how many runs are executing right now, and per-minute rates over the last five minutes counted from the event log.
	LagCount         int64
	MaxDeliveryCount int64
	RunningCount     int64
	IngressPerMinute float64 // task.published
	FailedPerMinute  float64 // task.failed
	RetriesPerMinute float64 // task.retry_scheduled
}
