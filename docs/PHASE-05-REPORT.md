# CACHEX — Phase 05 Report

## Summary

Phase 05 implements key expiration (lazy + bounded min-heap background worker with stale-entry version protection), incremental logical memory accounting across all five data types, all eight eviction policies (`noeviction`, `allkeys-{lru,lfu,random}`, `volatile-{lru,lfu,random,ttl}`), extended `SET` options (`EX`, `PX`, `NX`, `XX`, `KEEPTTL`), operational metrics, and lifecycle integration using only the Go standard library. All Phase 01–04 behavior is preserved.

## Implemented Changes

- **Metrics (`internal/metrics/metrics.go`)**
  - Lock-free atomic counters: `ExpiredKeys`, `EvictedKeys`, `CacheHits`, `CacheMisses`, and `LogicalMemoryBytes` with `Snapshot()`.
- **Expiration (`internal/expiration`)**
  - `heap.go`: `container/heap`-backed `MinHeap` ordered by earliest `ExpiresAt` (Unix nanoseconds) carrying monotonic per-key `Version`.
  - `worker.go`: Lifecycle-managed `Worker` running bounded `PurgeExpired(batchSize)` sweeps on a configurable ticker interval with clean shutdown.
- **Eviction (`internal/eviction/policy.go`)**
  - Defined `Policy` constants (`noeviction`, `allkeys-lru`, `allkeys-lfu`, `allkeys-random`, `volatile-lru`, `volatile-lfu`, `volatile-random`, `volatile-ttl`), `ParsePolicy()`, `IsVolatileOnly()`, and `ErrOOM`.
- **Configuration (`internal/config/config.go`)**
  - Added defaults, JSON fields, `CACHEX_*` environment overrides, and validation for:
    - `max_memory_bytes` (`CACHEX_MAX_MEMORY_BYTES`, default `0` = unlimited)
    - `eviction_policy` (`CACHEX_EVICTION_POLICY`, default `"noeviction"`)
    - `expiration_interval` (`CACHEX_EXPIRATION_INTERVAL`, default `100ms`)
    - `expiration_batch_size` (`CACHEX_EXPIRATION_BATCH_SIZE`, default `64`)
- **Storage (`internal/storage`)**
  - `memory.go`: Explicit logical memory overhead constants and `EstimateEntryMemory()` across `string`, `list`, `hash`, `set`, `zset`, and optional expiration metadata.
  - `list.go`, `hash.go`, `set.go`, `zset.go`: Added O(1) incremental `dataBytes` / `MemBytes()` tracking.
  - `store.go`: Integrated injectable `Clock`, lazy expiration across all read/write/size/exists/type/delete/update/mutate paths, atomic `lastAccess`/`freq` metadata for lock-free read-path LRU/LFU updates, `SetWithOptions`, `SetExpire`, `TTL`, `Persist`, `PurgeExpired`, `MemoryUsage`, `CheckMemory`, `Now`, and atomic victim-planning eviction (never evicts on unresolvable OOM).
- **Commands (`internal/engine`)**
  - `cmd_expire.go`: Added `EXPIRE`, `PEXPIRE`, `EXPIREAT`, `PEXPIREAT`, `TTL`, `PTTL`, `PERSIST` (54 total commands registered).
  - `commands.go`: Extended `SET` with `EX`, `PX`, `NX`, `XX`, `KEEPTTL`, and mutually-exclusive/invalid-TTL validation.
  - `errors.go`: Added `CodeOOM` / `ErrOOM`.
- **Server & Lifecycle (`internal/server/resp.go`, `cmd/cachex-server/main.go`)**
  - Mapped `CodeOOM` to RESP2 `OOM ...` error frames.
  - Wired `metrics.New()`, `storage.NewMemoryStoreWithOptions`, and `expiration.NewWorker` into `server.NewLifecycle`.
- **Tests**
  - `internal/storage/expiry_memory_test.go`: Deterministic clock expiration across all 5 types, stale heap protection on overwrite/`PERSIST`, `Worker` lifecycle, exact memory accounting invariant checks (`assertMemoryAccounting`), all 8 eviction policies, atomic oversized OOM rejection, and concurrent expiration/eviction test.
  - `internal/engine/expire_test.go`: Expiration commands, `SET` options (`EX`/`PX`/`NX`/`XX`/`KEEPTTL`), invalid option rejection, and `CodeOOM`.
  - `internal/engine/engine_test.go`: Updated command registry count to 54 and updated `SET` invalid-option assertion.
  - `internal/server/tcp_test.go`: Updated `startTestTCPServer` to forward memory/eviction config and added `TestTCPServerExpirationAndOOM`.

## Verification Results

Verified with **Go `go1.27.5 windows/amd64`**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | Formatted `internal/config/config.go`; all Go files clean. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 6 packages with tests passed (`cachex-cli`, `config`, `engine`, `protocol`, `server`, `storage`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 6 packages with tests passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `server`: **84.5%**, `protocol`: **82.3%**, `engine`: **77.1%**, `storage`: **70.8%**, `config`: **70.5%**, `cmd/cachex-cli`: **67.7%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |

### Bounded Benchmarks (`-benchtime=200ms -benchmem -run=^$`)

CPU: `AMD Ryzen 7 7445HS w/ Radeon 740M Graphics` (`windows/amd64`)

| Benchmark | Iterations | Latency | Bytes/op | Allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkMemoryStoreSet-12` | 952,304 | 398.6 ns/op | 64 B/op | 2 allocs/op |
| `BenchmarkMemoryStoreGet-12` | 2,822,672 | 86.55 ns/op | 16 B/op | 1 allocs/op |
| `BenchmarkMemoryStoreSetMany-12` | 404,121 | 695.0 ns/op | 552 B/op | 9 allocs/op |
| `BenchmarkMemoryStoreGetMany-12` | 506,702 | 482.0 ns/op | 328 B/op | 5 allocs/op |
| `BenchmarkMemoryStoreUpdate-12` | 1,768,153 | 133.9 ns/op | 16 B/op | 2 allocs/op |
| `BenchmarkEngineSet-12` | 940,534 | 227.0 ns/op | 96 B/op | 4 allocs/op |
| `BenchmarkEngineGet-12` | 1,435,891 | 195.3 ns/op | 48 B/op | 3 allocs/op |

## Documented Limitations

- **Logical memory vs. Go heap:** Incremental logical accounting models key, value, collection-node, and expiration metadata overhead; it is intentionally distinct from Go's GC heap footprint.
- **Standalone package unit tests:** `internal/eviction`, `internal/expiration`, and `internal/metrics` are exercised through `internal/storage` tests rather than dedicated package-local `*_test.go` files (reported as `0.0%` by `go test -cover ./...`).
- **Metrics exposure:** Counters are available via `metrics.Metrics.Snapshot()`; no `INFO` command or HTTP endpoint is implemented yet.
- **Collection pre-flight limits:** `SET` and `Update` enforce `max_memory_bytes` atomically before committing; batch `MSET` pre-flight memory enforcement is deferred.

## Status & Next Steps

**Phase 05 Status: Complete.**

No persistence, transactions, replication, or frontend was implemented. Stopped after Phase 05 as requested.
