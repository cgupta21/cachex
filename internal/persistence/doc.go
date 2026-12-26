// Package persistence implements versioned, checksummed binary snapshots
// (CXSNAP), binary-safe append-only logging (CXAOF) with configurable fsync
// policies, deterministic crash recovery, and safe AOF compaction using only
// the Go standard library.
package persistence
