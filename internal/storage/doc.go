// Package storage provides the thread-safe, binary-safe in-memory key-value
// store and typed data structures (string, list, hash, set, and indexed
// skip-list sorted set) used by CACHEX.
//
// Keys are arbitrary Go strings (byte sequences), values are defensively copied
// across API boundaries, and all operations are synchronized with a
// sync.RWMutex. This package has no dependency on internal/engine or any wire
// protocol.
package storage
