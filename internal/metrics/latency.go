package metrics

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const latencyRingSize = 1024

// LatencySnapshot reports measured command latency percentiles in microseconds
// and cumulative throughput counters.
type LatencySnapshot struct {
	Samples    int
	P50Micros  float64
	P95Micros  float64
	P99Micros  float64
	P999Micros float64
	TotalOps   int64
}

// LatencyTracker records command durations in a bounded fixed-size ring buffer
// so percentile reporting stays O(1) memory with zero unbounded growth.
type LatencyTracker struct {
	mu      sync.Mutex
	samples [latencyRingSize]int64 // nanoseconds
	idx     int
	full    bool
	total   atomic.Int64
}

// NewLatencyTracker creates an empty bounded LatencyTracker.
func NewLatencyTracker() *LatencyTracker {
	return &LatencyTracker{}
}

// Record stores a single command execution duration.
func (l *LatencyTracker) Record(d time.Duration) {
	if l == nil {
		return
	}
	l.total.Add(1)
	ns := d.Nanoseconds()
	if ns < 0 {
		ns = 0
	}
	l.mu.Lock()
	l.samples[l.idx] = ns
	l.idx++
	if l.idx >= latencyRingSize {
		l.idx = 0
		l.full = true
	}
	l.mu.Unlock()
}

// Snapshot computes P50/P95/P99/P99.9 percentiles over the retained window.
func (l *LatencyTracker) Snapshot() LatencySnapshot {
	if l == nil {
		return LatencySnapshot{}
	}
	l.mu.Lock()
	n := l.idx
	if l.full {
		n = latencyRingSize
	}
	if n == 0 {
		l.mu.Unlock()
		return LatencySnapshot{TotalOps: l.total.Load()}
	}
	copied := make([]int64, n)
	copy(copied, l.samples[:n])
	l.mu.Unlock()

	sort.Slice(copied, func(i, j int) bool { return copied[i] < copied[j] })
	pct := func(p float64) float64 {
		pos := int(p * float64(n-1))
		if pos < 0 {
			pos = 0
		}
		if pos >= n {
			pos = n - 1
		}
		return float64(copied[pos]) / 1000.0
	}
	return LatencySnapshot{
		Samples:    n,
		P50Micros:  pct(0.50),
		P95Micros:  pct(0.95),
		P99Micros:  pct(0.99),
		P999Micros: pct(0.999),
		TotalOps:   l.total.Load(),
	}
}
