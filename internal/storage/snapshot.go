package storage

// MutationOp identifies the deterministic mutation kind recorded for AOF replay.
type MutationOp uint8

const (
	MutationSet    MutationOp = 1
	MutationDelete MutationOp = 2
	MutationFlush  MutationOp = 3
	MutationBatch  MutationOp = 4
)

// Mutation describes a single committed state change emitted after the store
// has accepted it.
type Mutation struct {
	Seq       uint64
	Op        MutationOp
	Key       string
	Entry     Entry
	HasExpiry bool
	ExpiresAt int64      // Unix nanoseconds when HasExpiry is true
	Batch     []Mutation // Used when Op == MutationBatch for atomic multi-op records
}

// MutationHook receives committed mutations in sequence order.
// Implementations must not call back into the MemoryStore synchronously.
type MutationHook func(m Mutation)

// SnapshotRecord captures a single live key with its cloned Entry and optional
// absolute expiration timestamp.
type SnapshotRecord struct {
	Key       string
	Entry     Entry
	HasExpiry bool
	ExpiresAt int64 // Unix nanoseconds
}

// SnapshotData represents a consistent point-in-time export of a MemoryStore.
type SnapshotData struct {
	Sequence uint64
	Records  []SnapshotRecord
}
