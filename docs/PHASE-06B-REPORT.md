# CACHEX — Phase 06B Report (Final Durability Verification)

## Summary

Phase 06B completed the final durability audit of CACHEX persistence, fixing silent-acknowledgement risks on AOF append/fsync failures, enabling bounded multi-chunk standalone AOF compaction for datasets exceeding `MaxRecordBytes`, and adding high-throughput in-memory persistence decoder fuzzing. No new database features, transactions, replication, or frontend were added.

## Confirmed Defects Found & Fixed

1. **AOF append/fsync failures could silently return `+OK` to TCP clients (`internal/server/tcp.go`, `cmd/cachex-server/main.go`)**
   - **Defect:** `persistence.Manager` latched write/fsync errors into `lastAppendErr`, but `TCPServer` never checked it before sending `+OK`.
   - **Fix:** Added `TCPServer.SetDurabilityCheck(fn func() error)` and wired `persistMgr.LastError` in `cmd/cachex-server/main.go`. Once a persistence failure is latched, the server returns `-ERR persistence error: ...` instead of silently acknowledging writes.
2. **Standalone AOF compaction failed when dataset exceeded `MaxRecordBytes` (`internal/persistence/aof.go`, `internal/persistence/manager.go`)**
   - **Defect:** Packing the entire database into a single `MutationBatch` returned `ErrRecordTooLarge` whenever total live data exceeded `MaxRecordBytes` (default `4 MiB`).
   - **Fix:** Implemented `AOFWriter.CompactWithSeq(snap)` to emit an initial `MutationFlush` at a strictly advancing sequence followed by `MutationBatch` chunks each bounded strictly by `maxRecordBytes`. `Manager.CompactAOF()` advances `store.mutationSeq` via `AdvanceSeq(lastSeq)` so subsequent writes stay strictly ordered.
3. **Disk-bound fuzzing limited decoder test throughput (`internal/persistence/aof.go`, `internal/persistence/snapshot.go`)**
   - **Fix:** Extracted pure in-memory `ReplayAOFBytes(data, maxRecordBytes)` and `LoadSnapshotBytes(data, maxRecordBytes)` helpers, enabling fast fuzzing of `FuzzReplayAOFBytes`, `FuzzLoadSnapshotBytes`, and `FuzzDecodeRecord` with zero disk I/O.
4. **Test-package import cycle (`tests/durability_tcp_test.go`)**
   - **Fix:** Placed the TCP + persistence integration test (`TestDurabilityFailurePreventsSilentTCPAck`) in `package tests` so `internal/persistence` stays free of `internal/config` and `internal/server` dependencies.

## Verification Results

Verified on **Windows (`go1.27.5 windows/amd64`)**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 8 test packages passed (`cachex-cli`, `config`, `engine`, `persistence`, `protocol`, `server`, `storage`, `tests`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 8 test packages passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `engine`: **94.8%**, `server`: **83.1%**, `protocol`: **82.3%**, `persistence`: **81.1%**, `storage`: **77.4%**, `cmd/cachex-cli`: **67.7%**, `config`: **66.1%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |
| `TestOversizedStandaloneCompactionSplitsIntoBoundedChunks` | **Passed** | 20 keys (>800 B) compacted cleanly with `MaxRecordBytes=256`; deleted keys stayed gone and post-compaction writes survived recovery. |
| `TestDurabilityFailurePreventsSilentTCPAck` | **Passed** | Verified injected persistence failure returns `-ERR persistence error` over TCP instead of `+OK`. |
| `FuzzReplayAOFBytes` (`-fuzztime=2s`) | **Passed (exit 0)** | `148,460` execs (`71,010/sec`), 8 new interesting inputs, 0 panics. |
| `FuzzLoadSnapshotBytes` (`-fuzztime=2s`) | **Passed (exit 0)** | `23,399` execs (`7,797/sec`), 5 new interesting inputs, 0 panics. |
| `FuzzDecodeRecord` (`-fuzztime=2s`) | **Passed (exit 0)** | `223,616` execs (`106,358/sec`), 32 new interesting inputs, 0 panics. |
| Linux verification | **Unavailable (env limitation)** | Host OS is `windows/amd64` with no Linux runtime/WSL environment configured; Linux-specific behavior was not executed here. |

## Remaining Durability Limitations

1. **Compaction rename crash-loss window:** During `CompactAOF()`, concurrent mutations are written to the old AOF and buffered in `compactBuffer`. If a hard crash occurs *after* `os.Rename(tmpPath, aofPath)` but *before* `compactBuffer` finishes draining into the newly opened AOF, mutations committed in that brief window could be lost.
2. **POSIX directory `fsync`:** Parent-directory `fsync` after `os.Rename` is not invoked; on Linux filesystems, adding a POSIX directory sync would strengthen power-loss rename durability.
3. **Single-entry / single-batch size ceiling:** Individual keys/values or a single atomic `MSET` / eviction `MutationBatch` must still fit within `MaxRecordBytes` (default `4 MiB`).
4. **Hardware write caches:** `fsync=always` calls `(*os.File).Sync()` per record; true power-loss durability depends on OS and storage hardware write-cache semantics.
5. **No Linux execution on this host:** Linux verification remains pending execution in a Linux environment.

## Status

**Phase 06B Status: Complete.**

No new features were introduced and Phase 07 was not started. Stopped after Phase 06B as requested.
