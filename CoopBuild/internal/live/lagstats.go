package live

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RFC-010 s2 (PRD 9): "operational near-real-time ... p95 target <= 5 seconds, the exact SLO is configurable".
//
// Every event written to a live client has its lag measured (event time -> written to the client). The lags are kept per CATEGORY
// (the part of the event type before the first dot: task, attempt, queue, worker, schedule, alert, pii, monitoring, component ...)
// in a small ring of the newest samples, so the p95 of each category can be read at any time, in the gateway component's health and
// in the Prometheus output. LIVE_P95_TARGET_SECONDS sets the target (default 5).
//
// Honest limit: this is server-side, from the moment the event happened to the moment it was written to the client's connection, in
// the one process that serves the client. It leaves out the browser's own render time, and a category only has a figure while a client
// is connected and receiving it.

const (
	lagRingSize        = 500
	MinSamplesForP95   = 20 // fewer samples than this are too few to judge, so health ignores them
	DefaultP95TargetMs = 5000
)

type lagRing struct {
	vals [lagRingSize]int64
	n    int // total written, the ring keeps the newest lagRingSize
}

var (
	lagMu    sync.Mutex
	lagRings = map[string]*lagRing{}
	p95Target = int64(DefaultP95TargetMs)
)

// CategoryOf is the lag category of an event type: the text before the first dot ("task.failed" -> "task").
func CategoryOf(eventType string) string {
	if i := strings.IndexByte(eventType, '.'); i > 0 {
		return eventType[:i]
	}
	if eventType == "" {
		return "other"
	}
	return eventType
}

// ObserveCategoryLag records one delivery lag for the event type's category. A negative value (clock skew) counts as 0.
func ObserveCategoryLag(eventType string, d time.Duration) {
	ms := d.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	cat := CategoryOf(eventType)
	lagMu.Lock()
	r := lagRings[cat]
	if r == nil {
		r = &lagRing{}
		lagRings[cat] = r
	}
	r.vals[r.n%lagRingSize] = ms
	r.n++
	lagMu.Unlock()
}

// CategoryLag is one category's delivery-lag figure.
type CategoryLag struct {
	Category string `json:"category"`
	P95Ms    int64  `json:"p95_ms"`
	Samples  int    `json:"samples"`
}

// nearestRank returns the p-quantile (0..1) of vals by nearest rank.
func nearestRank(vals []int64, p float64) int64 {
	if len(vals) == 0 {
		return 0
	}
	s := append([]int64(nil), vals...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	rank := int(p*float64(len(s)) + 0.9999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(s) {
		rank = len(s)
	}
	return s[rank-1]
}

// CategoryLags returns the p95 delivery lag of every category that has samples, sorted by category.
func CategoryLags() []CategoryLag {
	lagMu.Lock()
	defer lagMu.Unlock()
	out := make([]CategoryLag, 0, len(lagRings))
	for cat, r := range lagRings {
		count := r.n
		if count > lagRingSize {
			count = lagRingSize
		}
		out = append(out, CategoryLag{Category: cat, P95Ms: nearestRank(r.vals[:count], 0.95), Samples: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Category < out[j].Category })
	return out
}

// ResetCategoryLags clears the figures (tests, and nothing else).
func ResetCategoryLags() {
	lagMu.Lock()
	lagRings = map[string]*lagRing{}
	lagMu.Unlock()
}

// ParseP95Target validates LIVE_P95_TARGET_SECONDS: blank is 5, otherwise a whole number from 1 to 300.
func ParseP95Target(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultP95TargetMs, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 300 {
		return 0, fmt.Errorf("LIVE_P95_TARGET_SECONDS %q must be a whole number from 1 to 300", raw)
	}
	return int64(n) * 1000, nil
}

// ConfigureP95Target reads LIVE_P95_TARGET_SECONDS once at start. A bad value is an error and changes nothing.
func ConfigureP95Target(getenv func(string) string) error {
	ms, err := ParseP95Target(getenv("LIVE_P95_TARGET_SECONDS"))
	if err != nil {
		return err
	}
	lagMu.Lock()
	p95Target = ms
	lagMu.Unlock()
	return nil
}

// P95TargetMs is the target in force.
func P95TargetMs() int64 {
	lagMu.Lock()
	defer lagMu.Unlock()
	return p95Target
}

// OverTarget returns the categories whose p95 is above the target, judged only when a category has MinSamplesForP95 samples.
func OverTarget() []CategoryLag {
	target := P95TargetMs()
	var over []CategoryLag
	for _, c := range CategoryLags() {
		if c.Samples >= MinSamplesForP95 && c.P95Ms > target {
			over = append(over, c)
		}
	}
	return over
}
