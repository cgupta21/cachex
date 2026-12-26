package replication

import "sync"

type backlogEntry struct {
	seq   uint64
	frame []byte
}

// Backlog retains a bounded window of recent encoded mutation frames ordered by
// strictly ascending sequence number so temporarily disconnected replicas can
// perform partial resynchronization without a full snapshot transfer.
type Backlog struct {
	mu         sync.RWMutex
	entries    []backlogEntry
	maxBytes   int
	maxEntries int
	curBytes   int
	lastSeq    uint64
}

// NewBacklog creates a bounded Backlog.
func NewBacklog(maxBytes, maxEntries int) *Backlog {
	if maxBytes <= 0 {
		maxBytes = DefaultBacklogBytes
	}
	if maxEntries <= 0 {
		maxEntries = DefaultBacklogMaxEntries
	}
	return &Backlog{
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
	}
}

// Append adds an encoded frame at seq, evicting oldest entries when the byte
// or entry limit is exceeded.
func (b *Backlog) Append(seq uint64, frame []byte) {
	if len(frame) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if seq > b.lastSeq {
		b.lastSeq = seq
	}

	// If a single frame exceeds the total backlog budget, clear older entries
	// so partial resync cleanly falls back to full sync rather than serving gaps.
	if len(frame) > b.maxBytes {
		b.entries = nil
		b.curBytes = 0
		return
	}

	copied := make([]byte, len(frame))
	copy(copied, frame)
	b.entries = append(b.entries, backlogEntry{seq: seq, frame: copied})
	b.curBytes += len(copied)

	drop := 0
	for drop < len(b.entries) && (len(b.entries)-drop > b.maxEntries || b.curBytes > b.maxBytes) {
		b.curBytes -= len(b.entries[drop].frame)
		drop++
	}
	if drop > 0 {
		remaining := make([]backlogEntry, len(b.entries)-drop)
		copy(remaining, b.entries[drop:])
		b.entries = remaining
	}
}

// RangeSince returns all frames with seq > lastSeq if the backlog holds an
// unbroken contiguous range starting at lastSeq+1.
// Returns ok=false when lastSeq is too old (backlog overflow) or ahead of
// the primary's sequence (diverged), signaling that full sync is required.
func (b *Backlog) RangeSince(lastSeq uint64) (frames [][]byte, ok bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if lastSeq == b.lastSeq {
		return nil, true
	}
	if lastSeq > b.lastSeq || len(b.entries) == 0 {
		return nil, false
	}

	firstSeq := b.entries[0].seq
	if lastSeq+1 < firstSeq {
		return nil, false
	}

	out := make([][]byte, 0, len(b.entries))
	for _, e := range b.entries {
		if e.seq > lastSeq {
			out = append(out, e.frame)
		}
	}
	return out, true
}

// Stats returns (firstOffset, entryCount, usedBytes, maxBytes, lastSeq).
func (b *Backlog) Stats() (uint64, int, int, int, uint64) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	var first uint64
	if len(b.entries) > 0 {
		first = b.entries[0].seq
	}
	return first, len(b.entries), b.curBytes, b.maxBytes, b.lastSeq
}
