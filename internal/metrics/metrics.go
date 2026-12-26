// Package metrics tracks operational counters for CACHEX using lock-free
// atomic operations.
package metrics

import "sync/atomic"

// Snapshot holds a point-in-time view of CACHEX runtime counters.
type Snapshot struct {
	ExpiredKeys        int64
	EvictedKeys        int64
	CacheHits          int64
	CacheMisses        int64
	LogicalMemoryBytes int64
}

// Metrics holds atomic counters updated by storage and expiration workers.
type Metrics struct {
	expiredKeys        atomic.Int64
	evictedKeys        atomic.Int64
	cacheHits          atomic.Int64
	cacheMisses        atomic.Int64
	logicalMemoryBytes atomic.Int64
}

// New creates a zero-initialized Metrics instance.
func New() *Metrics {
	return &Metrics{}
}

// IncExpired adds n to the expired-keys counter.
func (m *Metrics) IncExpired(n int64) {
	if m == nil || n == 0 {
		return
	}
	m.expiredKeys.Add(n)
}

// IncEvicted adds n to the evicted-keys counter.
func (m *Metrics) IncEvicted(n int64) {
	if m == nil || n == 0 {
		return
	}
	m.evictedKeys.Add(n)
}

// IncHit increments the cache-hit counter.
func (m *Metrics) IncHit() {
	if m == nil {
		return
	}
	m.cacheHits.Add(1)
}

// IncMiss increments the cache-miss counter.
func (m *Metrics) IncMiss() {
	if m == nil {
		return
	}
	m.cacheMisses.Add(1)
}

// SetMemoryBytes records the current logical memory usage in bytes.
func (m *Metrics) SetMemoryBytes(n int64) {
	if m == nil {
		return
	}
	m.logicalMemoryBytes.Store(n)
}

// Snapshot returns a copy of the current counter values.
func (m *Metrics) Snapshot() Snapshot {
	if m == nil {
		return Snapshot{}
	}
	return Snapshot{
		ExpiredKeys:        m.expiredKeys.Load(),
		EvictedKeys:        m.evictedKeys.Load(),
		CacheHits:          m.cacheHits.Load(),
		CacheMisses:        m.cacheMisses.Load(),
		LogicalMemoryBytes: m.logicalMemoryBytes.Load(),
	}
}
