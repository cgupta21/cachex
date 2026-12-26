# Changelog

All notable changes to CACHEX are documented in this file.

## [1.0.0] - 2026-12-26

Initial production-candidate release of **CACHEX**, a Redis-inspired in-memory key-value database built from scratch in Go (standard library only, zero external Go dependencies) with an integrated React/TypeScript administration dashboard.

### Verified Features
- **Core Engine & 5 Data Types:** Thread-safe, binary-safe storage (`internal/storage`) with defensive copying and atomic mutations for **Strings**, **Lists** (doubly-linked), **Hashes**, **Sets**, and **Sorted Sets** (indexed skip list + lookup map).
- **RESP2 Protocol & TCP/TLS Server:** Binary-safe RESP2 parser/encoder (`internal/protocol`), pipelining, bounded pre-allocation limits, loopback-by-default concurrent TCP listener (`127.0.0.1:6380`), and interactive/single-command CLI (`cachex-cli`).
- **Expiration & Memory Management:** Lazy + bounded min-heap background expiration (`EXPIRE`, `PEXPIRE`, `EXPIREAT`, `PEXPIREAT`, `TTL`, `PTTL`, `PERSIST`, `SET EX/PX/NX/XX/KEEPTTL`), incremental logical memory accounting, and all 8 eviction policies.
- **Persistence & Crash Recovery:** Versioned CRC32C binary snapshots (`CXSNAP`) and append-only log (`CXAOF`) with `always`, `everysec`, and `no` fsync policies, bounded compaction, atomic batch recovery, and fail-closed durability guards (`SAVE`, `BGSAVE`, `LASTSAVE`).
- **Transactions & Pub/Sub:** Connection-scoped `MULTI`/`EXEC`/`DISCARD`/`WATCH`/`UNWATCH` with optimistic version checking and atomic AOF batch persistence; binary-safe `SUBSCRIBE`/`PSUBSCRIBE`/`PUBLISH`/`PUBSUB` with bounded subscriber queues.
- **Security & Observability:** PBKDF2 (`crypto/pbkdf2`, 100,000 rounds) `AUTH`, `admin`/`readwrite`/`readonly` RBAC (`ACL WHOAMI`, `ACL LIST`), rate limiting, TLS 1.2+ / mTLS, 8-section `INFO`, and bounded 1024-sample `LatencyTracker` (`P50`/`P95`/`P99`/`P99.9`).
- **Management HTTP API & Administration Dashboard:** Separate loopback-only HTTP management API (`127.0.0.1:6381`) with `HttpOnly`/`SameSite=Strict` sessions, CSRF protection, Host/Origin validation, SSE live telemetry, redacted config, and same-origin React **Database Control Room** dashboard (`web/`).
- **Primary-Replica Replication:** Authenticated, TLS-capable asynchronous replication (`REPLICAOF`, `ROLE`, `INFO Replication`), race-free snapshot-to-stream handoff, bounded backlog partial resync with full-resync fallback, non-mutating read-only replicas, and replica persistence after full synchronization.
- **Release Infrastructure & CI:** Multi-stage non-root `Dockerfile`, `docker-compose.yml`, `docker-compose.replication.yml`, and GitHub Actions CI (`.github/workflows/ci.yml`) verified green across Ubuntu Linux Go (`-race`), Windows Go (`-race`), Frontend + Playwright E2E (Chromium/Firefox/WebKit), and Docker (standalone persistence recovery, `redis-cli` interop, primary-replica TLS + replica restart recovery).

### Benchmark Conditions & Measured Highlights
- **Host:** `AMD Ryzen 7 7445HS w/ Radeon 740M Graphics`, `windows/amd64`, `go1.27.5`
- **1,000,000 keys** (`storage.MemoryStore`, 16 B values): inserted in `1.106s` (`904,048 writes/s`), `100,000` reads in `36.555 ms` (`100%` hits), `logical_bytes = 87.9 MB`, `go_heap_alloc = 337.3 MB`.
- **1,000 simultaneous TCP connections:** `PING` + `SET` + `GET` (3,000 commands) completed in `50.713 ms` with `0` errors and `ActiveConnections()=0` after close.
- **Sustained pipelined TCP (`clients=32`, `pipe=8`, `payload=64 B`, `aof=none`):** `set` `548,469.3 ops/s`, `get` `678,299.5 ops/s`, `incr` `609,491.3 ops/s`, `mset` `370,050.9 ops/s`, `mget` `381,985.6 ops/s`.

### Known Limitations
- Replication is **asynchronous**: acknowledged writes on a primary can be lost if the primary fails permanently before streaming to replicas; replicas may serve stale reads up to `repl_lag`.
- Automatic failover, Raft/consensus election, and sharded clustering are intentionally out of scope.
- On Windows, `time.Now()` exhibits ~500 µs coarse timer resolution in tight loops, causing sub-millisecond single-operation P50 timings to register as `0.0 µs`.
- Production TLS private keys must remain mode `0600` owned by the `cachex` container user (the `chmod 644` step in `.github/workflows/ci.yml` applies strictly to ephemeral CI-only test certificates deleted in `if: always()`).
