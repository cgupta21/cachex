# CACHEX — Phase 06C Report (Targeted Durability Closure)

## Summary

Phase 06C closed the remaining targeted durability defects identified in Phase 06B: eliminating sequence-number collisions during concurrent oversized compaction, closing the compaction rename crash-loss window for `always` fsync writes, and enforcing fail-closed rejection *before* execution on subsequent mutating commands once a persistence error is latched (while allowing read-only inspection). No new database features were added.

## Confirmed Defects Fixed

1. **Sequence-number collision & rename crash-loss window during `CompactAOF()` (`internal/storage/store.go`, `internal/persistence/manager.go`)**
   - **Defect:** `Manager.CompactAOF()` released the store lock between `ExportSnapshot()` and `aof.CompactWithSeq(snap)`. Concurrent writes could obtain sequence numbers that collided with the chunk sequence numbers emitted by `CompactWithSeq`, and concurrent writes committed during rename relied on an in-memory buffer that created a brief crash-loss window even under `fsync=always`.
   - **Fix:** Added `MemoryStore.RunExclusive(fn func(snap SnapshotData) (uint64, error)) error`, which executes `ExportSnapshot` → snapshot save / `CompactWithSeq` → `mutationSeq` advance under the store's exclusive write lock. This guarantees strict sequence uniqueness/monotonicity, removes the compaction rename crash-loss window for acknowledged `always` writes, and eliminates the `compactBuffer` complexity. Compaction errors are now also latched into `lastAppendErr`.
2. **Latched persistence failure executed subsequent mutations in memory before returning `-ERR` (`internal/server/tcp.go`)**
   - **Defect:** `TCPServer.handleConn` only invoked `writeGuard` *after* `s.executor.Execute`, allowing subsequent mutating commands to diverge in-memory state from disk even though clients received `-ERR persistence error`.
   - **Fix:** Added `isReadOnlyCommand(name)` and check `writeGuard` **before** executing mutating commands (and again *after* so the command whose append/fsync failed also returns `-ERR persistence error`). Read-only commands (`PING`, `ECHO`, `GET`, `MGET`, `EXISTS`, `TYPE`, `DBSIZE`, `LRANGE`, `LLEN`, `LINDEX`, `HGET`, `HEXISTS`, `HGETALL`, `HLEN`, `HKEYS`, `HVALS`, `SISMEMBER`, `SMEMBERS`, `SCARD`, `SUNION`, `SINTER`, `SDIFF`, `ZSCORE`, `ZCARD`, `ZRANK`, `ZREVRANK`, `ZRANGE`, `ZREVRANGE`, `TTL`, `PTTL`, `LASTSAVE`) remain available for state inspection.

## Regression Tests Added / Updated

- `internal/persistence/closure_test.go`:
  - `TestSequenceUniquenessDuringOversizedCompactionAndConcurrentWrites` — concurrently writes 40 keys while running 6 compactions with `MaxRecordBytes=256`, asserts strictly increasing unique `Seq` across the entire AOF, and verifies zero lost writes on recovery.
  - `TestCompactionFailureLatchesLastError` — verifies injected compaction rename failure latches `mgr.LastError()`.
- `tests/durability_tcp_test.go`:
  - Extended `TestDurabilityFailurePreventsSilentTCPAck` to assert that after a latched persistence failure, reads (`GET ok`) succeed while rejected mutations (`SET fail 2`) do not mutate memory (`GET fail` returns `(nil)`).

## Verification Results

Verified on **Windows (`go1.27.5 windows/amd64`)**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 8 test packages passed (`cachex-cli`, `config`, `engine`, `persistence`, `protocol`, `server`, `storage`, `tests`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 8 test packages passed with zero data races detected. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |

## Remaining Limitations

- **Compaction pauses writes:** `RunExclusive` briefly blocks concurrent mutations during `CompactAOF()` to guarantee strict sequence uniqueness and zero rename-window loss under `fsync=always`.
- **Single-command failure rollback:** The single in-flight command whose `Append`/`Sync` triggers a *first* persistence failure has already updated in-memory state before latching `lastAppendErr`; it returns `-ERR persistence error`, and all *subsequent* mutations are blocked before executing in memory. Restarting from the durable AOF/snapshot reconciles state.
- **POSIX directory `fsync` & Linux runtime:** Not executed on Linux (host is `windows/amd64`); parent-directory `fsync` after `os.Rename` remains pending Linux verification.
- **Hardware write caches:** `fsync=always` durability depends on OS and storage hardware write-cache semantics.

## Status

**Phase 06C Status: Complete.**

No new features were implemented and Phase 07 was not started. Stopped after Phase 06C as requested.
