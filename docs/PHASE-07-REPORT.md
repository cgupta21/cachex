# CACHEX — Phase 07 Report (Transactions & Publish/Subscribe)

## Summary

Phase 07 implements Redis-inspired connection-scoped **Transactions** (`MULTI`, `EXEC`, `DISCARD`, `WATCH`, `UNWATCH`) with optimistic concurrency control, atomic execution, and single-batch AOF persistence, plus a standalone binary-safe **Publish/Subscribe** broker (`SUBSCRIBE`, `UNSUBSCRIBE`, `PSUBSCRIBE`, `PUNSUBSCRIBE`, `PUBLISH`, `PUBSUB CHANNELS`, `PUBSUB NUMSUB`, `PUBSUB NUMPAT`) with bounded subscriber queues, slow-client backpressure, serialized socket writes, and automatic cleanup. All code uses only the Go standard library and preserves Phase 01–06C behavior and durability guarantees.

## Implemented Changes

- **Storage Support (`internal/storage/store.go`)**
  - Added per-connection optimistic watch tracking (`WatchKeys`, `UnwatchConn`, `IsWatchDirty`, `CheckAndClearWatch`). Invalidations fire on mutation, expiration, eviction, deletion, and `FLUSHDB` (including A-B-A missing → created → deleted cycles).
  - Added `BeginTxBatch()` and `CommitTxBatch()` so all committed mutations inside `EXEC` emit a single atomic `MutationBatch` (or single record if 1 mutation) to the persistence hook.
- **Publish/Subscribe Broker (`internal/pubsub/broker.go`)**
  - Standalone binary-safe broker supporting exact channels and glob patterns (`*`, `?`, `[abc]`, `[^abc]`, `\` escapes).
  - Bounded per-subscriber queue (`DefaultQueueSize = 64`); slow clients drop excess messages (`Subscriber.Dropped` counter) without blocking publishers or other subscribers.
  - Introspection APIs: `Channels(pattern)`, `NumSub(channels...)`, `NumPat()`.
  - `RemoveSubscriber(sub)` cleans up all channel/pattern subscriptions and closes the queue safely.
  - Zero dependency on `internal/storage`, `internal/engine`, or `internal/persistence`; Pub/Sub messages are never persisted.
- **TCP Server Integration (`internal/server/tx_pubsub.go`, `internal/server/tcp.go`)**
  - Added `connState` per connection with `writeMu sync.Mutex` serializing all synchronous command replies and async Pub/Sub delivery writes.
  - Implemented `MULTI`, `EXEC`, `DISCARD`, `WATCH`, `UNWATCH` with bounded queue (`DefaultMaxTxQueueLen = 128`), queue-time validation (`EXECABORT` on prior errors), runtime error isolation (sibling commands execute normally), and exclusive `txMu.Lock()` during `EXEC` so other clients never interleave reads or writes.
  - Preserved latched persistence failure guards: mutating transactions are rejected *before* executing in memory when `writeGuard` reports a latched error.
  - Implemented `SUBSCRIBE`, `UNSUBSCRIBE`, `PSUBSCRIBE`, `PUNSUBSCRIBE`, `PUBLISH`, and `PUBSUB CHANNELS/NUMSUB/NUMPAT`, enforcing Redis Pub/Sub command restrictions while actively subscribed.
  - Automatic `WATCH` and Pub/Sub subscription cleanup on disconnect and server shutdown.
- **Tests, Fuzz Tests & Benchmarks**
  - `internal/pubsub/broker_test.go`: Pattern matching, binary safety, introspection, slow-client backpressure/drop count, cleanup, `FuzzMatchPattern`, and `BenchmarkPublish`.
  - `internal/server/tx_pubsub_test.go`: `MULTI`/`EXEC`/`DISCARD`, `EXECABORT`, runtime error isolation, `WATCH`/`UNWATCH` invalidation (mutation, delete, `FLUSHDB`), concurrent transaction atomicity (zero torn reads), and end-to-end TCP Pub/Sub with binary payloads and disconnect cleanup.
  - `tests/tx_persistence_test.go`: Verified `MULTI`/`EXEC` persists as one atomic `MutationBatch` AOF record and recovers completely, while Pub/Sub messages are not persisted.
- **Documentation**
  - Updated `docs/ARCHITECTURE.md` with Phase 07 architecture, transaction/Pub/Sub semantics, and deferred scope.

## Verification Results

Verified on **Windows (`go1.27.5 windows/amd64`)**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 9 test packages passed (`cachex-cli`, `config`, `engine`, `persistence`, `protocol`, `pubsub`, `server`, `storage`, `tests`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 9 test packages passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `engine`: **94.8%**, `protocol`: **82.3%**, `persistence`: **80.6%**, `server`: **72.7%**, `pubsub`: **72.4%**, `storage`: **71.5%**, `cmd/cachex-cli`: **67.7%**, `config`: **66.1%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |
| `FuzzMatchPattern` (`-fuzztime=2s`) | **Passed (exit 0)** | `431,214` execs (`196,712/sec`), 94 new interesting inputs, 0 panics. |
| `BenchmarkPublish-12` (`-benchtime=200ms`) | **Passed** | `1,000,000` ops, **218.7 ns/op**, `24 B/op`, `1 allocs/op`. |

## Intentional Redis Compatibility Limitations

- **Runtime errors inside `EXEC`:** Match Redis semantics — failing commands return errors in their array slot while sibling commands continue to execute (no automatic rollback of prior commands in the same transaction).
- **Pub/Sub slow clients:** Excess messages beyond the bounded per-subscriber queue (`64`) are dropped and counted via `Subscriber.Dropped` rather than disconnecting the client immediately (Redis disconnects after output buffer limits).
- **Transaction queue size:** Capped at `DefaultMaxTxQueueLen = 128` commands to prevent unbounded memory growth.
- **`PUBLISH` inside `MULTI`:** Executes during `EXEC` like normal commands, matching Redis.
- **No `SSUBSCRIBE` / sharded Pub/Sub:** Deferred (cluster mode is out of scope).

## Status

**Phase 07 Status: Complete.**

No replication, frontend, or new authentication features were implemented. Stopped after Phase 07 as requested.
