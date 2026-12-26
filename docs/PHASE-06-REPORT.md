# CACHEX — Phase 06 Report

## Summary

Phase 06 implements versioned, CRC32C-checksummed binary snapshots (`CXSNAP`), a binary-safe append-only log (`CXAOF`) with configurable `always`/`everysec`/`no` fsync policies, deterministic sequence-ordered crash recovery, safe AOF compaction, expiration heap compaction under repeated TTL updates, manual/automatic snapshot commands (`SAVE`, `BGSAVE`, `LASTSAVE`), and graceful shutdown integration using only the Go standard library. All Phase 01–05 functionality is preserved.

## Implemented Changes

- **Storage Hooks, Snapshot Export/Restore & Heap Compaction (`internal/storage`)**
  - `snapshot.go`: Defined `MutationOp` (`MutationSet`, `MutationDelete`, `MutationFlush`), `Mutation`, `MutationHook`, `SnapshotRecord`, and `SnapshotData`.
  - `store.go`:
    - Added monotonic `mutationSeq` and `SetMutationHook()` emitting only committed mutations (including expiration and eviction deletes; never failed or no-op conditional commands).
    - Added `ExportSnapshot()`, `RestoreSnapshot()` (skips already-expired keys), `ApplyReplayMutation()` (skips `seq <= mutationSeq` and expired entries), and `ExpHeapSize()`.
    - Added `maybeCompactHeapLocked()` rebuilding the min-heap whenever `expHeap.Size() > len(meta)*2 + 64` so repeated TTL updates cannot grow the heap unbounded.
- **Persistence Package (`internal/persistence`)**
  - `codec.go`: Shared binary-safe encoder/decoder for all 5 data types (`string`, `list`, `hash`, `set`, `zset`) with absolute UnixNano expiration timestamps, bounded `MaxRecordBytes`, and CRC32C helpers.
  - `snapshot.go`: Atomic `CXSNAP` v1 writer (temp file + `Sync()` + `Close()` + `os.Rename`) and checksum-validated loader (`LoadSnapshot`).
  - `aof.go`: `CXAOF` v1 writer (`OpenAOFWriter`) supporting `always`, `everysec`, and `no` fsync policies, bounded record size, `Compact()`, and `ReplayAOF()` (truncates partial trailing crash records cleanly; fails safely on mid-file CRC corruption or invalid opcodes).
  - `manager.go`: `Manager` implementing `server.Component` (`Name`, `Start`, `Stop`), `Recover()`, `Save()`, `BGSave()`, `LastSave()`, `CompactAOF()`, and automatic snapshot loop. Calls `Recover()` during `Start()` before opening the AOF writer and hooking mutations.
- **Configuration (`internal/config/config.go`)**
  - Added defaults, JSON fields, `CACHEX_*` env overrides, and validation for:
    - `data_dir` (`CACHEX_DATA_DIR`, default `""`)
    - `aof_enabled` (`CACHEX_AOF_ENABLED`, default `false`)
    - `aof_fsync` (`CACHEX_AOF_FSYNC`, default `"everysec"`)
    - `snapshot_enabled` (`CACHEX_SNAPSHOT_ENABLED`, default `false`)
    - `snapshot_interval` (`CACHEX_SNAPSHOT_INTERVAL`, default `5m`)
    - `max_persist_record_bytes` (`CACHEX_MAX_PERSIST_RECORD_BYTES`, default `4 MiB`)
- **Commands & Server Lifecycle**
  - `internal/engine/cmd_persist.go`: Added `PersistenceController` interface and `RegisterPersistenceCommands()` registering `SAVE`, `BGSAVE`, and `LASTSAVE` (57 total commands registered in `cachex-server`).
  - `cmd/cachex-server/main.go`: Wired `persistence.Manager` as the **first** lifecycle component (`persistMgr` → `expWorker` → `tcpServer`) so recovery finishes before expiration sweeps and TCP accepts, and shutdown drains TCP clients and workers before final `fsync` and AOF close.
- **Tests, Fuzz Tests & Benchmarks**
  - `internal/persistence/persistence_test.go`: All-type binary-safe snapshot round-trip + TTL preservation + expired key non-resurrection + CRC corruption detection, all 3 fsync policies + compaction + snapshot/AOF deduplication, truncated tail recovery + mid-file corruption failure, eviction + abrupt crash recovery without calling `Stop()`, concurrent writes + `BGSAVE` + `SAVE`/`LASTSAVE`, record size limit + disk failure handling, `FuzzReplayAOF`, and 2 persistence benchmarks.
  - `internal/storage/heap_bound_test.go`: Verified `ExpHeapSize()` stays `<= 66` across 2,000 repeated TTL updates on a single key.
- **Bug Found & Fixed During Verification**
  - `TestAOFPoliciesReplayCompactionAndDeduplication` caught a real recovery bug: when `CompactAOF()` rewrote the AOF with only live keys after a prior snapshot existed, deleted keys (`b`) from the older snapshot reappeared on recovery because no `OpDeleteKey` remained in the compacted AOF. Fixed `Manager.CompactAOF()` to atomically save a fresh snapshot at `snap.Sequence` (when snapshotting is enabled) before compacting the AOF to records strictly after `snap.Sequence`.

## Verification Results

Verified with **Go `go1.27.5 windows/amd64`**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 7 packages with tests passed (`cachex-cli`, `config`, `engine`, `persistence`, `protocol`, `server`, `storage`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 7 packages with tests passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `server`: **84.1%**, `protocol`: **82.3%**, `engine`: **75.4%**, `persistence`: **72.7%**, `cmd/cachex-cli`: **67.7%**, `config`: **66.1%**, `storage`: **65.2%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |
| `FuzzReplayAOF` (`-fuzztime=2s`) | **Passed (exit 0)** | 0 panics or unexpected errors (disk-bound on Windows temp file creation: 19 execs). |

### Bounded Benchmarks (`-bench=. -benchmem -benchtime=200ms -run=^$`)

CPU: `AMD Ryzen 7 7445HS w/ Radeon 740M Graphics` (`windows/amd64`)

| Benchmark | Iterations | Latency | Bytes/op | Allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkAOFSyncNo-12` | 39,819 | 5,437 ns/op | 128 B/op | 2 allocs/op |
| `BenchmarkSnapshotSaveLoad-12` | 45 | 5,330,516 ns/op | 28,910 B/op | 629 allocs/op |

## Durability Guarantees & Limitations

- **`always`:** Synchronous `fsync` per appended record; strongest durability against process and OS crashes (subject to storage hardware write-cache behavior).
- **`everysec`:** Background `fsync` every second when dirty; up to ~1 second of acknowledged writes may be lost on OS crash or power loss.
- **`no`:** No explicit `fsync`; relies on OS page cache. Highest throughput; acknowledged writes may be lost on OS crash.
- **Standalone AOF compaction without snapshots:** When `snapshot_enabled=false`, `CompactAOF()` writes records with the same `snap.Sequence`; enabling both AOF and snapshots is recommended for production compaction deduplication.
- **Fuzzing throughput:** `FuzzReplayAOF` exercises real temp files on disk, so throughput is I/O-bound on Windows NTFS.
- **No transactions/replication:** Multi-command transactions (`MULTI`/`EXEC`), replication, and frontend remain deferred.

## Status & Next Steps

**Phase 06 Status: Complete.**

No transactions, replication, or frontend was implemented. Stopped after Phase 06 as requested.
