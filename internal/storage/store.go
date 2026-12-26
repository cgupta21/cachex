package storage

import (
	"math/rand"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"cachex/internal/eviction"
	"cachex/internal/expiration"
	"cachex/internal/metrics"
)

// StoreOptions configures optional expiration, memory management, eviction, and
// metrics behavior on MemoryStore.
type StoreOptions struct {
	Clock          func() time.Time
	MaxMemoryBytes int64
	Policy         eviction.Policy
	Metrics        *metrics.Metrics
}

// SetOptions controls conditional writes and expiration behavior for SET.
type SetOptions struct {
	NX        bool
	XX        bool
	KeepTTL   bool
	HasExpiry bool
	ExpiresAt time.Time
}

// Store defines the thread-safe key-value storage contract independent of
// command execution and wire protocols.
type Store interface {
	Get(key string) (Entry, bool)
	GetMany(keys []string) []GetResult
	Set(key string, entry Entry)
	SetWithOptions(key string, entry Entry, opts SetOptions) (bool, error)
	SetMany(items []KeyValue)
	Delete(keys ...string) int64
	Exists(keys ...string) int64
	Type(key string) ValueType
	Size() int64
	Flush() int64
	Update(key string, fn UpdateFunc) error
	ReadKey(key string, fn func(entry Entry, exists bool))
	ReadKeys(keys []string, fn func(results []GetResult))
	MutateKey(key string, fn MutateFunc) error

	SetExpire(key string, expiresAt time.Time) bool
	TTL(key string) (d time.Duration, hasExpiry bool, exists bool)
	Persist(key string) bool
	PurgeExpired(limit int) int
	MemoryUsage() int64
	CheckMemory(excludeKey string, delta int64) error
	Metrics() *metrics.Metrics
	Now() time.Time
}

type entryMeta struct {
	expiresAt  int64
	hasExpiry  bool
	version    uint64
	memBytes   int64
	lastAccess atomic.Uint64
	freq       atomic.Uint64
}

// MemoryStore is an in-memory Store backed by a Go map guarded by sync.RWMutex
// with integrated lazy/active expiration, logical memory accounting, and
// configurable eviction policies.
type MemoryStore struct {
	mu           sync.RWMutex
	data         map[string]Entry
	meta         map[string]*entryMeta
	expHeap      *expiration.MinHeap
	clock        func() time.Time
	maxMemory    int64
	policy       eviction.Policy
	memUsed      int64
	nextVersion  uint64
	accessSeq    atomic.Uint64
	rng          *rand.Rand
	metrics      *metrics.Metrics
	mutationSeq  uint64
	mutationHook MutationHook
	replHook     MutationHook
	isReplica    atomic.Bool

	batching   bool
	txBatch    []Mutation
	watchMu    sync.Mutex
	keyWatches map[string]map[uint64]struct{}
	connKeys   map[uint64]map[string]struct{}
	dirtyConns map[uint64]bool
}

// NewMemoryStore creates an empty MemoryStore with unlimited memory, no
// eviction, and the system clock.
func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithOptions(StoreOptions{})
}

// NewMemoryStoreWithOptions creates a MemoryStore configured with opts.
func NewMemoryStoreWithOptions(opts StoreOptions) *MemoryStore {
	clock := opts.Clock
	if clock == nil {
		clock = time.Now
	}
	policy := opts.Policy
	if policy == "" {
		policy = eviction.PolicyNoEviction
	}
	m := opts.Metrics
	if m == nil {
		m = metrics.New()
	}
	return &MemoryStore{
		data:       make(map[string]Entry),
		meta:       make(map[string]*entryMeta),
		expHeap:    expiration.NewMinHeap(),
		clock:      clock,
		maxMemory:  opts.MaxMemoryBytes,
		policy:     policy,
		rng:        rand.New(rand.NewSource(1)),
		metrics:    m,
		keyWatches: make(map[string]map[uint64]struct{}),
		connKeys:   make(map[uint64]map[string]struct{}),
		dirtyConns: make(map[uint64]bool),
	}
}

// WatchKeys registers connID to be notified if any of keys is mutated, expired,
// evicted, deleted, or flushed before the next EXEC/UNWATCH/DISCARD.
func (s *MemoryStore) WatchKeys(connID uint64, keys ...string) {
	now := s.clock().UnixNano()
	s.mu.Lock()
	for _, k := range keys {
		s.expireKeyLocked(k, now)
	}
	s.mu.Unlock()

	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	ck := s.connKeys[connID]
	if ck == nil {
		ck = make(map[string]struct{})
		s.connKeys[connID] = ck
	}
	for _, k := range keys {
		ck[k] = struct{}{}
		kw := s.keyWatches[k]
		if kw == nil {
			kw = make(map[uint64]struct{})
			s.keyWatches[k] = kw
		}
		kw[connID] = struct{}{}
	}
}

// UnwatchConn clears all WATCH registrations and dirty state for connID.
func (s *MemoryStore) UnwatchConn(connID uint64) {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	for k := range s.connKeys[connID] {
		if kw := s.keyWatches[k]; kw != nil {
			delete(kw, connID)
			if len(kw) == 0 {
				delete(s.keyWatches, k)
			}
		}
	}
	delete(s.connKeys, connID)
	delete(s.dirtyConns, connID)
}

// IsWatchDirty reports whether any key watched by connID was invalidated.
func (s *MemoryStore) IsWatchDirty(connID uint64) bool {
	s.watchMu.Lock()
	dirty := s.dirtyConns[connID]
	s.watchMu.Unlock()
	return dirty
}

// CheckAndClearWatch lazily expires any watched keys, returns whether any
// watched key was dirty, and clears all WATCH state for connID (Redis EXEC
// always unwatches keys whether it executes or aborts).
func (s *MemoryStore) CheckAndClearWatch(connID uint64) bool {
	s.watchMu.Lock()
	keys := make([]string, 0, len(s.connKeys[connID]))
	for k := range s.connKeys[connID] {
		keys = append(keys, k)
	}
	alreadyDirty := s.dirtyConns[connID]
	s.watchMu.Unlock()

	if !alreadyDirty && len(keys) > 0 {
		now := s.clock().UnixNano()
		s.mu.Lock()
		for _, k := range keys {
			s.expireKeyLocked(k, now)
		}
		s.mu.Unlock()
	}

	s.watchMu.Lock()
	dirty := s.dirtyConns[connID]
	s.watchMu.Unlock()

	s.UnwatchConn(connID)
	return dirty
}

// BeginTxBatch buffers emitted mutations into a single atomic batch until
// CommitTxBatch is called. Callers must serialize concurrent transactions.
func (s *MemoryStore) BeginTxBatch() {
	s.mu.Lock()
	s.batching = true
	s.txBatch = nil
	s.mu.Unlock()
}

// CommitTxBatch ends transaction batching and emits all buffered mutations as a
// single atomic MutationBatch (or single record if len == 1) to the persistence
// hook.
func (s *MemoryStore) CommitTxBatch() {
	s.mu.Lock()
	batch := s.txBatch
	s.txBatch = nil
	s.batching = false
	if len(batch) > 0 {
		if len(batch) == 1 {
			sub := batch[0]
			s.mutationSeq++
			if s.mutationHook != nil || s.replHook != nil {
				sub.Seq = s.mutationSeq
				s.dispatchHooksLocked(sub)
			}
		} else {
			s.mutationSeq++
			if s.mutationHook != nil || s.replHook != nil {
				s.dispatchHooksLocked(Mutation{
					Seq:   s.mutationSeq,
					Op:    MutationBatch,
					Batch: batch,
				})
			}
		}
	}
	s.mu.Unlock()
}

func (s *MemoryStore) markKeyDirty(key string) {
	s.watchMu.Lock()
	for connID := range s.keyWatches[key] {
		s.dirtyConns[connID] = true
	}
	s.watchMu.Unlock()
}

func (s *MemoryStore) markAllDirty() {
	s.watchMu.Lock()
	for connID := range s.connKeys {
		s.dirtyConns[connID] = true
	}
	s.watchMu.Unlock()
}

// Metrics returns the metrics collector bound to this store.
func (s *MemoryStore) Metrics() *metrics.Metrics {
	return s.metrics
}

// SetMutationHook registers a callback invoked after every committed mutation
// in strict sequence order. Passing nil clears the hook.
func (s *MemoryStore) SetMutationHook(hook MutationHook) {
	s.mu.Lock()
	s.mutationHook = hook
	s.mu.Unlock()
}

// SetReplicationHook registers a callback invoked after every committed
// mutation in strict sequence order for primary-to-replica streaming.
func (s *MemoryStore) SetReplicationHook(hook MutationHook) {
	s.mu.Lock()
	s.replHook = hook
	s.mu.Unlock()
}

// SetReplicaMode toggles read-only replica mode. When enabled, the store will
// not independently mutate authoritative state through expiration or eviction.
func (s *MemoryStore) SetReplicaMode(enabled bool) {
	s.isReplica.Store(enabled)
}

// IsReplica reports whether the store is currently in read-only replica mode.
func (s *MemoryStore) IsReplica() bool {
	return s.isReplica.Load()
}

// MutationSeq returns the latest committed mutation sequence number.
func (s *MemoryStore) MutationSeq() uint64 {
	s.mu.RLock()
	seq := s.mutationSeq
	s.mu.RUnlock()
	return seq
}

func (s *MemoryStore) dispatchHooksLocked(m Mutation) {
	if s.mutationHook != nil {
		s.mutationHook(m)
	}
	if s.replHook != nil {
		s.replHook(m)
	}
}

// ExportSnapshot captures a consistent point-in-time copy of all live
// (non-expired) keys along with the committed mutation sequence number.
func (s *MemoryStore) ExportSnapshot() SnapshotData {
	now := s.clock().UnixNano()
	s.mu.RLock()
	records := make([]SnapshotRecord, 0, len(s.data))
	for key, entry := range s.data {
		m := s.meta[key]
		if m != nil && m.hasExpiry && m.expiresAt <= now {
			continue
		}
		rec := SnapshotRecord{
			Key:   key,
			Entry: entry.Clone(),
		}
		if m != nil && m.hasExpiry {
			rec.HasExpiry = true
			rec.ExpiresAt = m.expiresAt
		}
		records = append(records, rec)
	}
	seq := s.mutationSeq
	s.mu.RUnlock()
	return SnapshotData{
		Sequence: seq,
		Records:  records,
	}
}

// RestoreSnapshot replaces store contents with snap, skipping keys that have
// already expired relative to the store's clock.
func (s *MemoryStore) RestoreSnapshot(snap SnapshotData) int {
	return s.restoreSnapshot(snap, false)
}

// ForceRestoreSnapshot replaces store contents and resets the mutation sequence
// counter to snap.Sequence (used during replica full resynchronization).
func (s *MemoryStore) ForceRestoreSnapshot(snap SnapshotData) int {
	return s.restoreSnapshot(snap, true)
}

func (s *MemoryStore) restoreSnapshot(snap SnapshotData, forceSeq bool) int {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	clear(s.data)
	clear(s.meta)
	s.expHeap.Clear()
	s.memUsed = 0
	if forceSeq || snap.Sequence > s.mutationSeq {
		s.mutationSeq = snap.Sequence
	}

	restored := 0
	for _, rec := range snap.Records {
		if rec.HasExpiry && rec.ExpiresAt <= now {
			continue
		}
		copied := rec.Entry.Clone()
		memBytes := EstimateEntryMemory(rec.Key, copied, rec.HasExpiry)
		s.nextVersion++
		m := &entryMeta{
			expiresAt: rec.ExpiresAt,
			hasExpiry: rec.HasExpiry,
			version:   s.nextVersion,
			memBytes:  memBytes,
		}
		s.touchLocked(m)
		s.data[rec.Key] = copied
		s.meta[rec.Key] = m
		s.memUsed += memBytes
		if rec.HasExpiry {
			s.expHeap.PushItem(expiration.Item{
				Key:       rec.Key,
				ExpiresAt: rec.ExpiresAt,
				Version:   m.version,
			})
		}
		restored++
	}
	s.metrics.SetMemoryBytes(s.memUsed)
	return restored
}

// ApplyReplayMutation applies a deterministic AOF record with seq > current
// sequence during crash recovery, skipping already-applied or expired entries.
func (s *MemoryStore) ApplyReplayMutation(m Mutation) bool {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	if m.Seq <= s.mutationSeq {
		return false
	}
	s.mutationSeq = m.Seq

	applied := false
	switch m.Op {
	case MutationFlush:
		clear(s.data)
		clear(s.meta)
		s.expHeap.Clear()
		s.memUsed = 0
		s.metrics.SetMemoryBytes(0)
		applied = true

	case MutationBatch:
		for _, sub := range m.Batch {
			s.applyReplaySubLocked(sub, now)
		}
		applied = true

	case MutationDelete:
		s.deleteKeyLockedNoEmit(m.Key, false, false)
		applied = true

	case MutationSet:
		applied = s.applyReplaySubLocked(m, now)
	default:
		return false
	}
	if s.mutationHook != nil {
		s.mutationHook(m)
	}
	return applied
}

func (s *MemoryStore) applyReplaySubLocked(m Mutation, now int64) bool {
	switch m.Op {
	case MutationFlush:
		clear(s.data)
		clear(s.meta)
		s.expHeap.Clear()
		s.memUsed = 0
		s.metrics.SetMemoryBytes(0)
		return true

	case MutationDelete:
		s.deleteKeyLockedNoEmit(m.Key, false, false)
		return true

	case MutationSet:
		if m.HasExpiry && m.ExpiresAt <= now {
			s.deleteKeyLockedNoEmit(m.Key, false, false)
			return false
		}
		copied := m.Entry.Clone()
		newBytes := EstimateEntryMemory(m.Key, copied, m.HasExpiry)
		var oldBytes int64
		if oldMeta, ok := s.meta[m.Key]; ok {
			oldBytes = oldMeta.memBytes
		}
		s.nextVersion++
		meta := &entryMeta{
			expiresAt: m.ExpiresAt,
			hasExpiry: m.HasExpiry,
			version:   s.nextVersion,
			memBytes:  newBytes,
		}
		s.touchLocked(meta)
		s.data[m.Key] = copied
		s.meta[m.Key] = meta
		s.memUsed += newBytes - oldBytes
		s.metrics.SetMemoryBytes(s.memUsed)
		if m.HasExpiry {
			s.expHeap.PushItem(expiration.Item{
				Key:       m.Key,
				ExpiresAt: m.ExpiresAt,
				Version:   meta.version,
			})
			s.maybeCompactHeapLocked()
		}
		return true
	default:
		return false
	}
}

// AdvanceSeq advances the store's mutation sequence counter if seq is greater
// than the current value and returns the new sequence number.
func (s *MemoryStore) AdvanceSeq(seq uint64) uint64 {
	s.mu.Lock()
	if seq > s.mutationSeq {
		s.mutationSeq = seq
	}
	cur := s.mutationSeq
	s.mu.Unlock()
	return cur
}

// RunExclusive executes fn while holding the store's exclusive write lock with
// a consistent SnapshotData. This guarantees strict sequence uniqueness and
// eliminates crash-loss windows during AOF compaction. Callbacks must not call
// back into the MemoryStore synchronously.
func (s *MemoryStore) RunExclusive(fn func(snap SnapshotData) (uint64, error)) error {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	records := make([]SnapshotRecord, 0, len(s.data))
	for key, entry := range s.data {
		m := s.meta[key]
		if m != nil && m.hasExpiry && m.expiresAt <= now {
			continue
		}
		rec := SnapshotRecord{
			Key:   key,
			Entry: entry.Clone(),
		}
		if m != nil && m.hasExpiry {
			rec.HasExpiry = true
			rec.ExpiresAt = m.expiresAt
		}
		records = append(records, rec)
	}

	nextSeq, err := fn(SnapshotData{
		Sequence: s.mutationSeq,
		Records:  records,
	})
	if err != nil {
		return err
	}
	if nextSeq > s.mutationSeq {
		s.mutationSeq = nextSeq
	}
	return nil
}

// ExpHeapSize returns the current number of entries queued in the expiration
// heap (including any stale entries not yet purged or compacted).
func (s *MemoryStore) ExpHeapSize() int {
	s.mu.RLock()
	n := s.expHeap.Size()
	s.mu.RUnlock()
	return n
}

func (s *MemoryStore) emitLocked(op MutationOp, key string, entry Entry, hasExpiry bool, expiresAt int64) {
	if op == MutationFlush {
		s.markAllDirty()
	} else if key != "" {
		s.markKeyDirty(key)
	}
	if !s.batching {
		s.mutationSeq++
		if s.mutationHook == nil && s.replHook == nil {
			return
		}
		m := Mutation{
			Seq:       s.mutationSeq,
			Op:        op,
			Key:       key,
			HasExpiry: hasExpiry,
			ExpiresAt: expiresAt,
		}
		if op == MutationSet {
			m.Entry = entry.Clone()
		}
		s.dispatchHooksLocked(m)
		return
	}
	m := Mutation{
		Op:        op,
		Key:       key,
		HasExpiry: hasExpiry,
		ExpiresAt: expiresAt,
	}
	if op == MutationSet && (s.mutationHook != nil || s.replHook != nil) {
		m.Entry = entry.Clone()
	}
	s.txBatch = append(s.txBatch, m)
}

func (s *MemoryStore) maybeCompactHeapLocked() {
	limit := len(s.meta)*2 + 64
	if s.expHeap.Size() <= limit {
		return
	}
	s.expHeap.Clear()
	for key, m := range s.meta {
		if m.hasExpiry {
			s.expHeap.PushItem(expiration.Item{
				Key:       key,
				ExpiresAt: m.expiresAt,
				Version:   m.version,
			})
		}
	}
}

// Now returns the current time from the store's configured clock.
func (s *MemoryStore) Now() time.Time {
	return s.clock()
}

// MemoryUsage returns the current incremental logical memory usage in bytes.
func (s *MemoryStore) MemoryUsage() int64 {
	s.mu.RLock()
	used := s.memUsed
	s.mu.RUnlock()
	return used
}

// Get returns a defensive copy of the entry stored at key, if present and not
// expired.
func (s *MemoryStore) Get(key string) (Entry, bool) {
	now := s.clock().UnixNano()
	s.mu.RLock()
	entry, ok := s.data[key]
	if !ok {
		s.mu.RUnlock()
		s.metrics.IncMiss()
		return Entry{}, false
	}
	m := s.meta[key]
	if m != nil && m.hasExpiry && m.expiresAt <= now {
		s.mu.RUnlock()
		s.deleteIfExpired(key, now)
		s.metrics.IncMiss()
		return Entry{}, false
	}
	if m != nil {
		s.touchLocked(m)
	}
	copied := entry.Clone()
	s.mu.RUnlock()
	s.metrics.IncHit()
	return copied, true
}

// GetMany returns a consistent snapshot of all requested keys under a single
// read lock (upgrading to remove expired keys if encountered).
func (s *MemoryStore) GetMany(keys []string) []GetResult {
	now := s.clock().UnixNano()
	results := make([]GetResult, len(keys))
	var expiredKeys []string

	s.mu.RLock()
	for i, key := range keys {
		entry, ok := s.data[key]
		if !ok {
			s.metrics.IncMiss()
			continue
		}
		m := s.meta[key]
		if m != nil && m.hasExpiry && m.expiresAt <= now {
			expiredKeys = append(expiredKeys, key)
			s.metrics.IncMiss()
			continue
		}
		if m != nil {
			s.touchLocked(m)
		}
		results[i] = GetResult{
			Entry: entry.Clone(),
			Found: true,
		}
		s.metrics.IncHit()
	}
	s.mu.RUnlock()

	if len(expiredKeys) > 0 {
		s.deleteExpiredList(expiredKeys, now)
	}
	return results
}

// Set stores a defensive copy of entry at key, clearing any previous TTL.
func (s *MemoryStore) Set(key string, entry Entry) {
	_, _ = s.SetWithOptions(key, entry, SetOptions{})
}

// SetWithOptions stores entry at key according to NX/XX/KeepTTL/expiry options
// and atomically enforces max_memory_bytes and the configured eviction policy.
func (s *MemoryStore) SetWithOptions(key string, entry Entry, opts SetOptions) (bool, error) {
	now := s.clock().UnixNano()
	copied := entry.Clone()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.expireKeyLocked(key, now)

	oldMeta, exists := s.meta[key]
	if opts.NX && exists {
		return false, nil
	}
	if opts.XX && !exists {
		return false, nil
	}

	hasExpiry := false
	expiresAt := int64(0)
	switch {
	case opts.KeepTTL && exists && oldMeta != nil && oldMeta.hasExpiry:
		hasExpiry = true
		expiresAt = oldMeta.expiresAt
	case opts.HasExpiry:
		hasExpiry = true
		expiresAt = opts.ExpiresAt.UnixNano()
		if expiresAt <= now {
			// Setting an already-expired value removes the key immediately.
			if exists {
				s.deleteKeyLocked(key, false, false)
			}
			return true, nil
		}
	}

	newBytes := EstimateEntryMemory(key, copied, hasExpiry)
	var oldBytes int64
	if exists && oldMeta != nil {
		oldBytes = oldMeta.memBytes
	}
	delta := newBytes - oldBytes

	evicted, err := s.ensureMemoryCollectLocked(key, delta, now)
	if err != nil {
		return false, err
	}

	s.nextVersion++
	m := &entryMeta{
		expiresAt: expiresAt,
		hasExpiry: hasExpiry,
		version:   s.nextVersion,
		memBytes:  newBytes,
	}
	s.touchLocked(m)

	s.data[key] = copied
	s.meta[key] = m
	s.memUsed += delta
	s.metrics.SetMemoryBytes(s.memUsed)

	if hasExpiry {
		s.expHeap.PushItem(expiration.Item{
			Key:       key,
			ExpiresAt: expiresAt,
			Version:   m.version,
		})
		s.maybeCompactHeapLocked()
	}
	if len(evicted) > 0 {
		batch := make([]Mutation, 0, len(evicted)+1)
		for _, ek := range evicted {
			batch = append(batch, Mutation{Op: MutationDelete, Key: ek})
		}
		batch = append(batch, Mutation{Op: MutationSet, Key: key, Entry: copied.Clone(), HasExpiry: hasExpiry, ExpiresAt: expiresAt})
		s.emitBatchLocked(batch)
	} else {
		s.emitLocked(MutationSet, key, copied, hasExpiry, expiresAt)
	}
	return true, nil
}

// SetMany atomically stores all key-value pairs as TypeString entries under a
// single write lock, clearing any existing TTLs.
func (s *MemoryStore) SetMany(items []KeyValue) {
	if len(items) == 0 {
		return
	}

	now := s.clock().UnixNano()
	copied := make([]struct {
		key   string
		entry Entry
	}, len(items))
	for i, item := range items {
		copied[i].key = item.Key
		copied[i].entry = StringEntry(item.Value)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	batch := make([]Mutation, 0, len(copied))
	for _, item := range copied {
		s.expireKeyLocked(item.key, now)
		oldMeta, exists := s.meta[item.key]
		newBytes := EstimateEntryMemory(item.key, item.entry, false)
		var oldBytes int64
		if exists && oldMeta != nil {
			oldBytes = oldMeta.memBytes
		}

		s.nextVersion++
		m := &entryMeta{
			version:  s.nextVersion,
			memBytes: newBytes,
		}
		s.touchLocked(m)
		s.data[item.key] = item.entry
		s.meta[item.key] = m
		s.memUsed += newBytes - oldBytes
		batch = append(batch, Mutation{Op: MutationSet, Key: item.key, Entry: item.entry.Clone()})
	}
	s.metrics.SetMemoryBytes(s.memUsed)
	if len(batch) == 1 {
		s.emitLocked(MutationSet, batch[0].Key, batch[0].Entry, false, 0)
	} else if len(batch) > 1 {
		s.emitBatchLocked(batch)
	}
}

// Delete atomically removes the given keys and returns how many live keys
// existed.
func (s *MemoryStore) Delete(keys ...string) int64 {
	if len(keys) == 0 {
		return 0
	}

	now := s.clock().UnixNano()
	var deleted int64
	s.mu.Lock()
	for _, key := range keys {
		if s.expireKeyLocked(key, now) {
			continue
		}
		if s.deleteKeyLocked(key, false, false) {
			deleted++
		}
	}
	s.mu.Unlock()
	return deleted
}

// Exists returns the number of times the requested live keys exist in the store
// under a single read lock. Duplicate keys in the input are counted each time
// they exist, matching Redis EXISTS semantics.
func (s *MemoryStore) Exists(keys ...string) int64 {
	if len(keys) == 0 {
		return 0
	}

	now := s.clock().UnixNano()
	var count int64
	var expiredKeys []string
	s.mu.RLock()
	for _, key := range keys {
		if _, ok := s.data[key]; !ok {
			continue
		}
		m := s.meta[key]
		if m != nil && m.hasExpiry && m.expiresAt <= now {
			expiredKeys = append(expiredKeys, key)
			continue
		}
		count++
	}
	s.mu.RUnlock()

	if len(expiredKeys) > 0 {
		s.deleteExpiredList(expiredKeys, now)
	}
	return count
}

// Type returns the ValueType of key, or TypeNone if missing or expired.
func (s *MemoryStore) Type(key string) ValueType {
	now := s.clock().UnixNano()
	s.mu.RLock()
	entry, ok := s.data[key]
	if !ok {
		s.mu.RUnlock()
		return TypeNone
	}
	m := s.meta[key]
	if m != nil && m.hasExpiry && m.expiresAt <= now {
		s.mu.RUnlock()
		s.deleteIfExpired(key, now)
		return TypeNone
	}
	s.mu.RUnlock()
	return entry.Type
}

// Size returns the number of live (non-expired) keys currently stored.
func (s *MemoryStore) Size() int64 {
	now := s.clock().UnixNano()
	s.mu.Lock()
	var expired []string
	for key, m := range s.meta {
		if m.hasExpiry && m.expiresAt <= now {
			expired = append(expired, key)
		}
	}
	for _, key := range expired {
		s.deleteKeyLocked(key, true, false)
	}
	n := int64(len(s.data))
	s.mu.Unlock()
	return n
}

// ListKeys returns up to limit live keys matching prefix starting at offset in
// deterministic sorted order, plus nextOffset (-1 when no more pages remain).
func (s *MemoryStore) ListKeys(prefix string, offset, limit int) ([]string, int) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}

	now := s.clock().UnixNano()
	s.mu.RLock()
	keys := make([]string, 0, len(s.data))
	for k := range s.data {
		if m := s.meta[k]; m != nil && m.hasExpiry && m.expiresAt <= now {
			continue
		}
		if prefix != "" && len(k) < len(prefix) {
			continue
		}
		if prefix != "" && k[:len(prefix)] != prefix {
			continue
		}
		keys = append(keys, k)
	}
	s.mu.RUnlock()

	sort.Strings(keys)
	if offset >= len(keys) {
		return []string{}, -1
	}
	end := offset + limit
	next := end
	if end >= len(keys) {
		end = len(keys)
		next = -1
	}
	return keys[offset:end], next
}

// Flush removes all keys from the store and returns the number of keys removed.
func (s *MemoryStore) Flush() int64 {
	s.mu.Lock()
	removed := int64(len(s.data))
	clear(s.data)
	clear(s.meta)
	s.expHeap.Clear()
	s.memUsed = 0
	s.metrics.SetMemoryBytes(0)
	s.emitLocked(MutationFlush, "", Entry{}, false, 0)
	s.mu.Unlock()
	return removed
}

// Update performs an atomic read-modify-write for key under the exclusive write
// lock, preserving any existing TTL and enforcing memory limits.
func (s *MemoryStore) Update(key string, fn UpdateFunc) error {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	s.expireKeyLocked(key, now)

	current, exists := s.data[key]
	oldMeta := s.meta[key]
	var currentCopy Entry
	if exists {
		currentCopy = current.Clone()
	}

	next, write, err := fn(currentCopy, exists)
	if err != nil {
		return err
	}
	if !write {
		return nil
	}

	hasExpiry := exists && oldMeta != nil && oldMeta.hasExpiry
	expiresAt := int64(0)
	if hasExpiry {
		expiresAt = oldMeta.expiresAt
	}

	copied := next.Clone()
	newBytes := EstimateEntryMemory(key, copied, hasExpiry)
	var oldBytes int64
	if exists && oldMeta != nil {
		oldBytes = oldMeta.memBytes
	}
	delta := newBytes - oldBytes

	if err := s.ensureMemoryLocked(key, delta, now); err != nil {
		return err
	}

	if exists && oldMeta != nil {
		oldMeta.memBytes = newBytes
		s.touchLocked(oldMeta)
	} else {
		s.nextVersion++
		m := &entryMeta{
			expiresAt: expiresAt,
			hasExpiry: hasExpiry,
			version:   s.nextVersion,
			memBytes:  newBytes,
		}
		s.touchLocked(m)
		s.meta[key] = m
	}

	s.data[key] = copied
	s.memUsed += delta
	s.metrics.SetMemoryBytes(s.memUsed)
	s.emitLocked(MutationSet, key, copied, hasExpiry, expiresAt)
	return nil
}

// ReadKey invokes fn under a shared read lock without cloning collection
// payloads. Expired keys are treated as missing and lazily removed.
func (s *MemoryStore) ReadKey(key string, fn func(entry Entry, exists bool)) {
	now := s.clock().UnixNano()
	s.mu.RLock()
	entry, exists := s.data[key]
	if !exists {
		s.metrics.IncMiss()
		fn(Entry{}, false)
		s.mu.RUnlock()
		return
	}
	m := s.meta[key]
	if m != nil && m.hasExpiry && m.expiresAt <= now {
		s.mu.RUnlock()
		s.deleteIfExpired(key, now)
		s.metrics.IncMiss()
		s.mu.RLock()
		fn(Entry{}, false)
		s.mu.RUnlock()
		return
	}
	if m != nil {
		s.touchLocked(m)
	}
	s.metrics.IncHit()
	fn(entry, true)
	s.mu.RUnlock()
}

// ReadKeys invokes fn under a single shared read lock for atomic multi-key
// reads (such as SUNION, SINTER, SDIFF), hiding expired keys.
func (s *MemoryStore) ReadKeys(keys []string, fn func(results []GetResult)) {
	now := s.clock().UnixNano()
	results := make([]GetResult, len(keys))
	var expiredKeys []string

	s.mu.RLock()
	for i, key := range keys {
		entry, ok := s.data[key]
		if !ok {
			continue
		}
		m := s.meta[key]
		if m != nil && m.hasExpiry && m.expiresAt <= now {
			expiredKeys = append(expiredKeys, key)
			continue
		}
		if m != nil {
			s.touchLocked(m)
		}
		results[i] = GetResult{Entry: entry, Found: true}
	}
	fn(results)
	s.mu.RUnlock()

	if len(expiredKeys) > 0 {
		s.deleteExpiredList(expiredKeys, now)
	}
}

// MutateKey invokes fn under the exclusive write lock for O(1)/O(log N)
// in-place collection updates, lazy expiration, memory accounting updates, and
// atomic empty-collection removal.
func (s *MemoryStore) MutateKey(key string, fn MutateFunc) error {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	s.expireKeyLocked(key, now)

	current, exists := s.data[key]
	oldMeta := s.meta[key]

	next, write, deleteKey, err := fn(current, exists)
	if err != nil {
		return err
	}
	if deleteKey {
		s.deleteKeyLocked(key, false, false)
		return nil
	}

	targetEntry := current
	if write {
		targetEntry = next
		s.data[key] = next
	}
	if !exists && !write {
		return nil
	}

	hasExpiry := exists && oldMeta != nil && oldMeta.hasExpiry
	newBytes := EstimateEntryMemory(key, targetEntry, hasExpiry)
	var oldBytes int64
	if exists && oldMeta != nil {
		oldBytes = oldMeta.memBytes
	}

	if oldMeta == nil {
		s.nextVersion++
		oldMeta = &entryMeta{
			version:  s.nextVersion,
			memBytes: newBytes,
		}
		s.meta[key] = oldMeta
	} else {
		oldMeta.memBytes = newBytes
	}
	s.touchLocked(oldMeta)

	s.memUsed += newBytes - oldBytes
	s.metrics.SetMemoryBytes(s.memUsed)
	expiresAt := int64(0)
	if hasExpiry && oldMeta != nil {
		expiresAt = oldMeta.expiresAt
	}
	s.emitLocked(MutationSet, key, targetEntry, hasExpiry, expiresAt)
	return nil
}

// CheckMemory verifies (and if configured, evicts eligible keys) so that
// adding delta bytes to excludeKey fits within max_memory_bytes. Callers must
// invoke CheckMemory before mutating in-place collections so OOM failures never
// cause partial writes or unintended evictions.
func (s *MemoryStore) CheckMemory(excludeKey string, delta int64) error {
	if s.maxMemory <= 0 || delta <= 0 {
		return nil
	}
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireKeyLocked(excludeKey, now)
	return s.ensureMemoryLocked(excludeKey, delta, now)
}

// SetExpire assigns an expiration timestamp to an existing key. If expiresAt is
// in the past or equal to now, the key is deleted immediately and true is
// returned.
func (s *MemoryStore) SetExpire(key string, expiresAt time.Time) bool {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.expireKeyLocked(key, now) {
		return false
	}
	m, exists := s.meta[key]
	if !exists {
		return false
	}

	expNano := expiresAt.UnixNano()
	if expNano <= now {
		s.deleteKeyLocked(key, false, false)
		return true
	}

	if !m.hasExpiry {
		m.memBytes += MemExpiryOverhead
		s.memUsed += MemExpiryOverhead
		s.metrics.SetMemoryBytes(s.memUsed)
	}
	s.nextVersion++
	m.hasExpiry = true
	m.expiresAt = expNano
	m.version = s.nextVersion

	s.expHeap.PushItem(expiration.Item{
		Key:       key,
		ExpiresAt: expNano,
		Version:   m.version,
	})
	s.maybeCompactHeapLocked()
	if entry, ok := s.data[key]; ok {
		s.emitLocked(MutationSet, key, entry, true, expNano)
	}
	return true
}

// TTL returns the remaining lifetime for key, whether it has an expiration, and
// whether it exists (and is not expired).
func (s *MemoryStore) TTL(key string) (time.Duration, bool, bool) {
	now := s.clock().UnixNano()
	s.mu.RLock()
	m, exists := s.meta[key]
	if !exists {
		s.mu.RUnlock()
		return 0, false, false
	}
	if m.hasExpiry && m.expiresAt <= now {
		s.mu.RUnlock()
		s.deleteIfExpired(key, now)
		return 0, false, false
	}
	if !m.hasExpiry {
		s.mu.RUnlock()
		return 0, false, true
	}
	rem := time.Duration(m.expiresAt - now)
	s.mu.RUnlock()
	return rem, true, true
}

// Persist removes any expiration from key and increments its version so stale
// heap entries cannot delete it later.
func (s *MemoryStore) Persist(key string) bool {
	now := s.clock().UnixNano()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.expireKeyLocked(key, now) {
		return false
	}
	m, exists := s.meta[key]
	if !exists || !m.hasExpiry {
		return false
	}

	s.nextVersion++
	m.hasExpiry = false
	m.expiresAt = 0
	m.version = s.nextVersion
	m.memBytes -= MemExpiryOverhead
	s.memUsed -= MemExpiryOverhead
	s.metrics.SetMemoryBytes(s.memUsed)
	if entry, ok := s.data[key]; ok {
		s.emitLocked(MutationSet, key, entry, false, 0)
	}
	return true
}

// PurgeExpired removes up to limit expired keys from the min-heap, skipping
// stale entries from overwritten, deleted, or persisted keys.
func (s *MemoryStore) PurgeExpired(limit int) int {
	if limit <= 0 || s.isReplica.Load() {
		return 0
	}

	now := s.clock().UnixNano()
	removed := 0
	s.mu.Lock()
	defer s.mu.Unlock()

	for removed < limit {
		top, ok := s.expHeap.Peek()
		if !ok || top.ExpiresAt > now {
			break
		}
		item, _ := s.expHeap.PopItem()
		m, exists := s.meta[item.Key]
		if !exists || !m.hasExpiry || m.version != item.Version || m.expiresAt != item.ExpiresAt {
			// Stale heap entry; ignore cleanly.
			continue
		}
		if s.deleteKeyLocked(item.Key, true, false) {
			removed++
		}
	}
	return removed
}

func (s *MemoryStore) touchLocked(m *entryMeta) {
	m.lastAccess.Store(s.accessSeq.Add(1))
	m.freq.Add(1)
}

func (s *MemoryStore) deleteIfExpired(key string, now int64) {
	s.mu.Lock()
	s.expireKeyLocked(key, now)
	s.mu.Unlock()
}

func (s *MemoryStore) deleteExpiredList(keys []string, now int64) {
	s.mu.Lock()
	for _, key := range keys {
		s.expireKeyLocked(key, now)
	}
	s.mu.Unlock()
}

func (s *MemoryStore) expireKeyLocked(key string, now int64) bool {
	if s.isReplica.Load() {
		return false
	}
	m, exists := s.meta[key]
	if !exists || !m.hasExpiry || m.expiresAt > now {
		return false
	}
	return s.deleteKeyLocked(key, true, false)
}

func (s *MemoryStore) deleteKeyLocked(key string, expired, evicted bool) bool {
	if !s.deleteKeyLockedNoEmit(key, expired, evicted) {
		return false
	}
	s.emitLocked(MutationDelete, key, Entry{}, false, 0)
	return true
}

func (s *MemoryStore) deleteKeyLockedNoEmit(key string, expired, evicted bool) bool {
	m, exists := s.meta[key]
	if !exists {
		return false
	}
	delete(s.data, key)
	delete(s.meta, key)
	s.memUsed -= m.memBytes
	if s.memUsed < 0 {
		s.memUsed = 0
	}
	s.metrics.SetMemoryBytes(s.memUsed)
	if expired {
		s.metrics.IncExpired(1)
	}
	if evicted {
		s.metrics.IncEvicted(1)
	}
	return true
}

func (s *MemoryStore) emitBatchLocked(batch []Mutation) {
	for _, sub := range batch {
		if sub.Op == MutationFlush {
			s.markAllDirty()
		} else if sub.Key != "" {
			s.markKeyDirty(sub.Key)
		}
	}
	if s.batching {
		s.txBatch = append(s.txBatch, batch...)
		return
	}
	s.mutationSeq++
	if s.mutationHook == nil && s.replHook == nil {
		return
	}
	s.dispatchHooksLocked(Mutation{
		Seq:   s.mutationSeq,
		Op:    MutationBatch,
		Batch: batch,
	})
}

func (s *MemoryStore) ensureMemoryLocked(excludeKey string, delta int64, now int64) error {
	_, err := s.ensureMemoryCollectLocked(excludeKey, delta, now)
	return err
}

func (s *MemoryStore) ensureMemoryCollectLocked(excludeKey string, delta int64, now int64) ([]string, error) {
	if s.isReplica.Load() || s.maxMemory <= 0 || delta <= 0 {
		return nil, nil
	}
	if s.memUsed+delta <= s.maxMemory {
		return nil, nil
	}

	// Reclaim expired keys first before resorting to eviction.
	s.purgeExpiredLocked(64, now)
	if s.memUsed+delta <= s.maxMemory {
		return nil, nil
	}

	if s.policy == eviction.PolicyNoEviction {
		return nil, eviction.ErrOOM
	}

	need := (s.memUsed + delta) - s.maxMemory
	victims := s.selectVictimsLocked(excludeKey, need)
	var reclaimed int64
	for _, v := range victims {
		reclaimed += v.bytes
	}
	// Atomic guarantee: if evicting every eligible victim still cannot fit the
	// mutation, return OOM without evicting a single key.
	if reclaimed < need {
		return nil, eviction.ErrOOM
	}

	evicted := make([]string, 0, len(victims))
	for _, v := range victims {
		if s.deleteKeyLockedNoEmit(v.key, false, true) {
			evicted = append(evicted, v.key)
		}
	}
	return evicted, nil
}

func (s *MemoryStore) purgeExpiredLocked(limit int, now int64) {
	removed := 0
	for removed < limit {
		top, ok := s.expHeap.Peek()
		if !ok || top.ExpiresAt > now {
			break
		}
		item, _ := s.expHeap.PopItem()
		m, exists := s.meta[item.Key]
		if !exists || !m.hasExpiry || m.version != item.Version || m.expiresAt != item.ExpiresAt {
			continue
		}
		if s.deleteKeyLocked(item.Key, true, false) {
			removed++
		}
	}
}

type victimCandidate struct {
	key        string
	bytes      int64
	lastAccess uint64
	freq       uint64
	expiresAt  int64
}

func (s *MemoryStore) selectVictimsLocked(excludeKey string, need int64) []victimCandidate {
	volatileOnly := s.policy.IsVolatileOnly()
	candidates := make([]victimCandidate, 0, len(s.meta))
	for key, m := range s.meta {
		if key == excludeKey {
			continue
		}
		if volatileOnly && !m.hasExpiry {
			continue
		}
		candidates = append(candidates, victimCandidate{
			key:        key,
			bytes:      m.memBytes,
			lastAccess: m.lastAccess.Load(),
			freq:       m.freq.Load(),
			expiresAt:  m.expiresAt,
		})
	}
	if len(candidates) == 0 {
		return nil
	}

	switch s.policy {
	case eviction.PolicyAllKeysLRU, eviction.PolicyVolatileLRU:
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].lastAccess != candidates[j].lastAccess {
				return candidates[i].lastAccess < candidates[j].lastAccess
			}
			return candidates[i].key < candidates[j].key
		})
	case eviction.PolicyAllKeysLFU, eviction.PolicyVolatileLFU:
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].freq != candidates[j].freq {
				return candidates[i].freq < candidates[j].freq
			}
			if candidates[i].lastAccess != candidates[j].lastAccess {
				return candidates[i].lastAccess < candidates[j].lastAccess
			}
			return candidates[i].key < candidates[j].key
		})
	case eviction.PolicyVolatileTTL:
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].expiresAt != candidates[j].expiresAt {
				return candidates[i].expiresAt < candidates[j].expiresAt
			}
			return candidates[i].key < candidates[j].key
		})
	case eviction.PolicyAllKeysRandom, eviction.PolicyVolatileRandom:
		s.rng.Shuffle(len(candidates), func(i, j int) {
			candidates[i], candidates[j] = candidates[j], candidates[i]
		})
	}

	var (
		chosen    []victimCandidate
		reclaimed int64
	)
	for _, c := range candidates {
		chosen = append(chosen, c)
		reclaimed += c.bytes
		if reclaimed >= need {
			break
		}
	}
	return chosen
}
