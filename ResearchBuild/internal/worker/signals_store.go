package worker

import (
	"context"
	"sync"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// signalHistoryDepth is how many past samples per worker are kept in memory for
// a scorer to look back over. Enough for a rolling window at the sweep interval
// without the map growing without bound.
const signalHistoryDepth = 64

// signalHistory holds recent samples per worker id, newest last.
//
// In memory on purpose, and not a column on models.Worker. The workers table is
// one row per process start, an append-only registration record, and mutating
// it per sweep would both rewrite history and make the detector depend on
// database writes succeeding — which is the failure it exists to detect.
//
// The durable copy goes to worker_signal_samples, for analysis after the fact.
// That write failing must never stop a sweep.
var (
	signalHistoryMu sync.RWMutex
	signalHistory   = map[string][]models.WorkerSignalSample{}
)

// rememberSample appends one sample to a worker's in-memory history.
func rememberSample(s models.WorkerSignalSample) {
	signalHistoryMu.Lock()
	defer signalHistoryMu.Unlock()
	h := append(signalHistory[s.WorkerId], s)
	if len(h) > signalHistoryDepth {
		h = h[len(h)-signalHistoryDepth:]
	}
	signalHistory[s.WorkerId] = h
}

// SignalHistory returns a copy of a worker's recent samples, newest last. The
// copy matters: a scorer must not be able to mutate what the next sweep reads.
func SignalHistory(workerID string) []models.WorkerSignalSample {
	signalHistoryMu.RLock()
	defer signalHistoryMu.RUnlock()
	h := signalHistory[workerID]
	out := make([]models.WorkerSignalSample, len(h))
	copy(out, h)
	return out
}

// ForgetWorkerSignals drops a worker's in-memory history. Nothing calls this
// yet; it is here so that a scorer resetting a worker to a conservative state
// after a recovery has somewhere obvious to do it.
func ForgetWorkerSignals(workerID string) {
	signalHistoryMu.Lock()
	defer signalHistoryMu.Unlock()
	delete(signalHistory, workerID)
}

// persistSamples writes a sweep's samples in one batch.
//
// Returns the error rather than handling it: the caller logs and carries on. A
// sweep that stopped because its analysis table was unavailable would be a
// research artifact breaking the system it is observing.
func persistSamples(ctx context.Context, samples []models.WorkerSignalSample) error {
	if len(samples) == 0 {
		return nil
	}
	return database.DB.WithContext(ctx).CreateInBatches(samples, 100).Error
}
