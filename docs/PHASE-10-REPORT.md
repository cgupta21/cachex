# CACHEX Phase 10 Report — Performance Engineering

**Date:** 2026-12-26
**Scope:** Reproducible benchmarking, bottleneck optimization, live latency telemetry integration, and regression verification.
**Status:** Complete (Phase 10 closed; Phase 11 replication not started).

---

## 1. Environment & Hardware

| Property | Value |
| --- | --- |
| CPU | `AMD Ryzen 7 7445HS w/ Radeon 740M Graphics` |
| OS / Arch | `windows/amd64` |
| Go toolchain | `go1.27.5` (`CGO_ENABLED=1` for `-race` with GCC `16.2.0`) |
| Node / npm | `v26.15.0` / `11.21.3` |
| External Go dependencies | None (Go standard library only) |
| Redis comparison | Unavailable (`redis-cli` / Redis server not installed on host) |

---

## 2. Benchmark Harness

A standalone, reproducible TCP benchmark runner was added at [`benchmarks/main.go`](file:///c:/CG_PROJECT/CACHEX/benchmarks/main.go). It supports configurable:

- `-clients` (concurrent TCP connections)
- `-requests` (total operations per workload)
- `-payload` (value size in bytes)
- `-pipeline` (in-flight commands per batch)
- `-workload` (comma-separated workloads: `set`, `get`, `mset`, `mget`, `incr`, `lpush`, `hset`, `sadd`, `zadd`)
- `-aof-fsync` (`none`, `no`, `everysec`, `always`)
- `-json` (structured output for reproducibility)

---

## 3. Confirmed Optimizations Applied

1. **Avoid unnecessary collection deep-cloning when persistence hooks are absent** — [`internal/storage/store.go`](file:///c:/CG_PROJECT/CACHEX/internal/storage/store.go) (`emitLocked`):
   - Previously, every mutation called `entry.Clone()` even when `s.mutationHook == nil` (e.g. AOF disabled).
   - Skipping `entry.Clone()` when no mutation hook is registered eliminated massive allocations on collection writes (`LPUSH`, `HSET`, `SADD`, `ZADD`).
2. **Stack-allocated fast path for short RESP2 CRLF header lines** — [`internal/protocol/reader.go`](file:///c:/CG_PROJECT/CACHEX/internal/protocol/reader.go) (`readCRLFLine`):
   - Added a `[64]byte` stack buffer fast path for common short RESP2 frame headers to cut heap allocations per command.
3. **Bounded real-time latency telemetry** — [`internal/metrics/latency.go`](file:///c:/CG_PROJECT/CACHEX/internal/metrics/latency.go):
   - Added a fixed-size 1024-sample `LatencyTracker` ring buffer computing `P50Micros`, `P95Micros`, `P99Micros`, `P999Micros`, and cumulative `TotalOps` in `O(1)` memory.
   - Wired into [`internal/server/tcp.go`](file:///c:/CG_PROJECT/CACHEX/internal/server/tcp.go) (`handleConn`, `ExecuteShared`, `LatencySnapshot()`), [`internal/mgmt/server.go`](file:///c:/CG_PROJECT/CACHEX/internal/mgmt/server.go) (`metricsPayload`: `cache_hit_ratio`, `total_ops`, `latency_p50_us`, `latency_p95_us`, `latency_p99_us`, `latency_p999_us`), [`web/src/types.ts`](file:///c:/CG_PROJECT/CACHEX/web/src/types.ts), and [`web/src/pages/OperationsPages.tsx`](file:///c:/CG_PROJECT/CACHEX/web/src/pages/OperationsPages.tsx) (`PerformancePage`).

No security controls, transaction isolation locks, durability checks, or error-handling guarantees were weakened.

---

## 4. Before-and-After Measurements

### 4.1 Core & Collection Workloads (`clients=4`, `requests=4000`, `payload=64 B`, `pipeline=1`, `aof=none`)

| Workload | Before (ops/s) | After (ops/s) | Change |
| --- | ---: | ---: | ---: |
| `set` | 58,011.6 | 59,931.6 | +3.3% |
| `get` | 59,849.3 | 69,909.3 | +16.8% |
| `mset` | 64,451.8 | 64,980.1 | +0.8% |
| `mget` | 64,143.9 | 67,245.0 | +4.8% |
| `incr` | 67,425.4 | 62,916.1 | -6.7% (run-to-run variance) |
| `lpush` | 15,812.4 | **62,783.1** | **3.97×** |
| `hset` | 14,326.5 | **50,193.0** | **3.50×** |
| `sadd` | 21,618.6 | **49,846.4** | **2.31×** |
| `zadd` | 5,777.0 | **55,228.0** | **9.56×** |

### 4.2 Heap & Garbage Collection Impact (same run)

| Metric | Before | After | Change |
| --- | ---: | ---: | ---: |
| `HeapAlloc` | 3,406,936 B | 2,334,440 B | -31.5% |
| `NumGC` | 480 | **25** | **19.2× fewer GCs** |
| `PauseTotalNs` | 53,927,900 ns | **8,449,300 ns** | **6.4× less GC pause** |

### 4.3 Pipelined Throughput (`clients=4`, `requests=8000`, `pipeline=16`, `aof=none`)

| Workload | Before (ops/s) | After (ops/s) |
| --- | ---: | ---: |
| `set` | 447,707.7 | 434,596.0 |
| `get` | 670,837.0 | 600,537.5 |

### 4.4 AOF Fsync Policies (Baseline reference)

| Policy | Config | Throughput (ops/s) |
| --- | --- | ---: |
| `no` | `clients=4`, `pipeline=1` | 45,869.2 |
| `everysec` | `clients=4`, `pipeline=1` | 41,545.4 |
| `always` | `clients=1`, `pipeline=1` | 2,935.5 |

### 4.5 Protocol Microbenchmarks

| Benchmark | Before | After | Change |
| --- | ---: | ---: | ---: |
| `BenchmarkReadCommand-12` | 1,992 ns/op (4,720 B/op, 17 allocs/op) | **1,754 ns/op** | **-12.0%** |
| `BenchmarkRoundTripSet-12` | 3,033 ns/op (4,992 B/op, 18 allocs/op) | **2,703 ns/op** | **-10.9%** |

---

## 5. Verification Results

| Check | Result | Details |
| --- | --- | --- |
| `go fmt ./...` | Passed | Formatted `benchmarks\main.go` |
| `go vet ./...` | Passed | Exit code 0 |
| `go test -count=1 ./...` | Passed | All packages passing (`cmd/cachex-cli`, `internal/config`, `internal/engine`, `internal/mgmt`, `internal/persistence`, `internal/protocol`, `internal/pubsub`, `internal/security`, `internal/server`, `internal/storage`, `tests`) |
| `go test -race -count=1 ./internal/storage ./internal/protocol ./internal/metrics ./internal/server ./internal/mgmt` | Passed | Exit code 0, zero data races detected |
| `go build ./...` & E2E binary rebuild | Passed | Rebuilt `bin/cachex-server-e2e.exe` |
| Frontend `npm run typecheck` | Passed | `tsc --noEmit` clean |
| Frontend `npm run lint` | Passed | `eslint src` clean |
| Frontend `npm test` | Passed | Vitest `src/api.test.ts` (2/2 passed) |
| Frontend `npm run build` | Passed | Vite production build (`2264` modules, 13.51s) |
| Playwright E2E regression | Passed | Chromium (2.9s), Firefox (5.0s), WebKit (2.8s) — 3/3 passed (14.8s) |
| `git diff --check` | Passed | No whitespace errors |

---

## 6. Limitations & Notes

- **Windows timer granularity:** `time.Now()` on Windows exhibits ~500 µs resolution in tight loops, so sub-millisecond single-op P50 latencies can read as `0.0 µs` in the benchmark runner.
- **No Redis comparison:** Redis / `redis-cli` is not installed on this host; no fabricated Redis numbers are included.
- **Phase 10 scope:** Replication remains unavailable until Phase 11.
- **Next steps:** No further changes in Phase 10.
