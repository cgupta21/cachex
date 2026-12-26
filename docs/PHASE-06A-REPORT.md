# CACHEX — Phase 06A Report (Persistence Hardening)

## Summary

Phase 06A audited and hardened the Phase 06 persistence subsystem across mutation ordering, atomic multi-key/eviction logging, standalone and snapshot-paired AOF compaction, concurrent write buffering during compaction, bounded decoding, fsync/rename failure handling, and real OS subprocess crash-and-restart recovery. No new database features, transactions, replication, or frontend were added.

## Audit Findings & Confirmed Defects Fixed

1. **Standalone AOF compaction dropped records 2..N on replay (`internal/persistence/aof.go`)**
   - **Defect:** When `SnapshotEnabled=false`, `AOFWriter.Compact()` wrote every live key as a separate `MutationSet` sharing the same `snap.Sequence`. On replay, the first record advanced `store.mutationSeq = snap.Sequence`, causing `ApplyReplayMutation` to skip all remaining records.
   - **Fix:** Added `storage.MutationBatch` and updated `AOFWriter.Compact()` to emit a single atomic `Flush + Set...` batch record at `snap.Sequence`. Standalone compaction now replays all live keys cleanly and deterministically with zero dropped records.
2. **Multi-key writes (`MSET`) and writes triggering eviction were not crash-atomic (`internal/storage/store.go`, `internal/persistence/aof.go`)**
   - **Defect:** `SetMany` emitted separate `MutationSet` records per key, and `SetWithOptions` emitted separate `MutationDelete` records for evicted keys before the new `MutationSet`. A mid-operation crash could leave half-applied `MSET` state or evicted keys without the replacement write.
   - **Fix:** Added `MutationBatch` encoding/decoding with CRC32C framing in `CXAOF`, updated `SetMany` to emit a single atomic batch record, and updated `SetWithOptions` to emit eviction deletions + the new write inside one atomic `MutationBatch` record via `ensureMemoryCollectLocked`.
3. **Concurrent writes during `CompactAOF()` could be lost (`internal/persistence/manager.go`)**
   - **Defect:** Writes committed between `ExportSnapshot()` and `aof.Compact()` renaming the compacted file could be overwritten and lost.
   - **Fix:** Added deadlock-free mutation buffering (`bufMu`, `compacting`, `compactBuffer`) around `CompactAOF()`. Any concurrent mutations arriving during compaction with `mut.Seq > snap.Sequence` are drained and appended to the newly compacted AOF immediately after rename.
4. **Tighter pre-allocation bounds in binary record decoding (`internal/persistence/codec.go`)**
   - **Hardening:** Tightened element-count checks against remaining bytes before slice/collection allocation (`count*4` for lists/sets, `count*8` for hashes, `count*12` for sorted sets).
5. **Deterministic fsync and file-replacement failure testing (`internal/persistence/aof.go`, `internal/persistence/snapshot.go`)**
   - **Hardening:** Added internal `syncFn` and `renameFn` hooks (defaulting to `(*os.File).Sync` and `os.Rename`) so failed fsync and failed atomic replacement paths can be tested cleanly without flaky OS tricks. Confirmed temp files are removed on rename failure and original files remain intact.

## New Hardening Tests

- `internal/persistence/hardening_test.go`:
  - `TestStandaloneAOFCompactionPreservesAllKeys`
  - `TestAtomicBatchReplayAndTruncatedBatch`
  - `TestFailedFsyncAndFailedRename`
  - `TestConcurrentWritesDuringCompaction`
  - `TestBoundedDecodeRejectsHugeCollectionCounts`
  - `TestSubprocessCrashAndRestart` (real child OS process via `os/exec` terminating abruptly with `os.Exit(99)` across `always`, `everysec`, and `no` fsync policies)
- `internal/storage/edge_test.go`: Nil-receiver safety, out-of-range/empty-range clamping, lazy expiration across `ReadKey`/`ReadKeys`/`GetMany`/`Exists`/`Type`/`Delete`/`TTL`/`Persist`, immediate-expiry `SetWithOptions`/`SetExpire`, replay edge cases, and `CheckMemory` OOM.
- `internal/engine/edge_test.go`: Registry validation, `SAVE`/`BGSAVE`/`LASTSAVE` (nil & stub controllers + error propagation), expiration command edge cases, missing-key & `WRONGTYPE` coverage across collection commands, `SET PX`/syntax errors.
- `internal/persistence/edge_test.go`: Invalid fsync policy, idempotent `Start`/`Stop`, clean/dirty `Sync`, disabled manager errors, bad magic/version/short snapshot/AOF, unknown opcodes/flags.

## Verification Results

Verified with **Go `go1.27.5 windows/amd64`**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 7 packages with tests passed (`cachex-cli`, `config`, `engine`, `persistence`, `protocol`, `server`, `storage`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 7 packages with tests passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `internal/engine`: **94.8%** (target met), `internal/server`: **84.1%**, `internal/protocol`: **82.3%**, `internal/persistence`: **80.5%** (up from 72.7%), `internal/storage`: **77.4%** (up from 65.2%), `cmd/cachex-cli`: **67.7%**, `internal/config`: **66.1%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |
| `FuzzReplayAOF` (`-fuzztime=2s`) | **Passed (exit 0)** | 25 execs (disk I/O-bound on Windows NTFS temp files), 0 panics/failures. |
| `TestSubprocessCrashAndRestart` | **Passed** | Real child process abrupt exit (`os.Exit(99)`) recovered cleanly for `always`, `everysec`, and `no`. |

### Bounded Benchmarks (`-bench=. -benchmem -benchtime=200ms -run=^$`)

CPU: `AMD Ryzen 7 7445HS w/ Radeon 740M Graphics` (`windows/amd64`)

| Benchmark | Iterations | Latency | Bytes/op | Allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkAOFSyncNo-12` | 75,570 | 2,996 ns/op | 128 B/op | 2 allocs/op |
| `BenchmarkSnapshotSaveLoad-12` | 68 | 3,465,935 ns/op | 28,893 B/op | 629 allocs/op |

## Remaining Durability Limitations

- **OS/platform verification:** Subprocess crash-and-restart and atomic `os.Rename` replacement were verified on **Windows (`windows/amd64`)**. Linux directory-`fsync` after `os.Rename` is not yet explicitly invoked (on POSIX filesystems, syncing the parent directory ensures rename durability across power loss).
- **Standalone AOF compaction size bound:** When `SnapshotEnabled=false`, the compacted `MutationBatch` must fit within `MaxRecordBytes` (default `4 MiB`). For larger datasets, enabling both snapshots and AOF is recommended.
- **Coverage target:** `internal/engine` reached **94.8%** (exceeding 85%). `internal/persistence` reached **80.5%** and `internal/storage` reached **77.4%**; remaining uncovered lines are primarily defensive OS-error branches (`os.MkdirAll`, `f.Write`, `f.Stat`) and duplicate lock-upgrade paths.
- **Power-loss / hardware cache guarantees:** `always` calls `(*os.File).Sync()` per record; actual durability on sudden power loss still depends on OS and storage-device write-cache behavior.

## Status

**Phase 06A Status: Complete.**

No new database features, transactions, replication, or frontend were added. Stopped after Phase 06A as requested.
