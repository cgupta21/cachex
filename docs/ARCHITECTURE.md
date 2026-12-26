# CACHEX Architecture (Phase 08)

This document defines the modular architecture, package boundaries, storage/engine contracts, RESP2 wire protocol, loopback/TLS TCP server, CLI, typed data structures, expiration, memory management, eviction policies, metrics/INFO, persistence/recovery, transactions, Pub/Sub, security/ACL, and lifecycle design through Phase 08.

## Design Principles

- **Standard library first:** Minimize external dependencies; Phase 01 uses only Go's standard library (`encoding/json`, `flag`, `log/slog`, `net`, `os/signal`, `sync`, `time`, etc.).
- **Explicit boundaries:** Subsystems live under `internal/` so external callers cannot couple to internal implementation details.
- **Fail-fast configuration:** Unknown config keys, invalid ports, invalid log settings, and out-of-range timeouts fail before startup.
- **Deterministic lifecycle:** Subsystems start in registration order, roll back on startup failure, and shut down in reverse order within a bounded deadline.
- **Non-conflicting defaults:** Default network address is `127.0.0.1:6380` to avoid colliding with the conventional Redis port (`6379`).

## Package Responsibilities

| Package | Status | Responsibility |
| :--- | :--- | :--- |
| `cmd/cachex-server` | Implemented (Phase 03) | Parses flags, loads/validates config, initializes structured logging, wires `storage.MemoryStore`, `engine.Engine`, and `server.TCPServer` into `server.Lifecycle` with OS signal handling (`SIGINT`/`SIGTERM`). |
| `cmd/cachex-cli` | Implemented (Phase 03) | Interactive command terminal and single-command TCP client using `internal/protocol`, with configurable `-host`/`-port`, quoted arguments/escapes, readable RESP2 output formatting, and graceful exit. |
| `internal/config` | Implemented | Default config (`127.0.0.1:6380`), JSON file decoding (`DisallowUnknownFields`), `CACHEX_*` env overrides (including TCP timeouts, connection limit, and RESP2 limits), validation, and `log/slog` logger construction. |
| `internal/server` | Implemented (Phase 08) | `Component` interface, `Lifecycle` state machine, loopback/TLS `TCPServer`, role-based `AUTH`/`ACL`, per-client rate limiting, transaction queue/response/subscription limits, `INFO` (8 sections), transactions, Pub/Sub delivery loop with serialized writes, persistence failure guard, and RESP2 mapping. |
| `internal/security` | Implemented (Phase 08) | Role-based authentication/authorization (`admin`, `readwrite`, `readonly`), SHA-256 + `subtle.ConstantTimeCompare`, AUTH attempt rate limiting, per-client request rate limiter, and TLS 1.2+ / optional mTLS configuration helper. |
| `internal/pubsub` | Implemented (Phase 07) | Standalone binary-safe Publish/Subscribe broker with exact channel and glob pattern subscriptions, bounded subscriber queues, non-blocking slow-client drop tracking, and automatic cleanup. Messages are ephemeral and never persisted. |
| `internal/engine` | Implemented (Phase 05) | Extensible case-insensitive command `Registry`, `Executor` interface, typed `Result`, structured `CommandError`, and **54 commands** across strings (with `SET EX/PX/NX/XX/KEEPTTL`), lists, hashes, sets, sorted sets, expiration, and server utilities. |
| `internal/storage` | Implemented (Phase 05) | `Store` interface and `MemoryStore` (`sync.RWMutex`) with binary-safe `string`, `List`, `Hash`, `Set`, and indexed skip-list `ZSet`, plus integrated lazy/active expiration, incremental logical memory accounting, 8 eviction policies, and hit/miss metrics. |
| `internal/protocol` | Implemented (Phase 03) | Standalone binary-safe RESP2 parser and encoder (`+`, `-`, `:`, `$`, `$-1`, `*`, `*-1`) with pre-allocation request, bulk-string, array, and nesting limits. Zero dependency on `internal/engine` or `internal/storage`. |
| `internal/expiration` | Implemented (Phase 05) | Versioned `MinHeap` expiration scheduler (`container/heap`) and lifecycle-managed bounded background `Worker`. |
| `internal/eviction` | Implemented (Phase 05) | Eviction `Policy` constants/parser (`noeviction`, `allkeys-{lru,lfu,random}`, `volatile-{lru,lfu,random,ttl}`) and `ErrOOM`. |
| `internal/persistence` | Implemented (Phase 06) | Versioned CRC32C-checksummed binary snapshots (`CXSNAP`) and append-only log (`CXAOF`) with configurable `always`/`everysec`/`no` fsync, deterministic mutation replay (no conditional re-execution), atomic replacement, safe compaction, and crash recovery integrated with `server.Lifecycle`. |
| `internal/metrics` | Implemented (Phase 05) | Lock-free atomic counters (`ExpiredKeys`, `EvictedKeys`, `CacheHits`, `CacheMisses`, `LogicalMemoryBytes`). |

## Intended Dependency Direction

Dependencies flow inward from entry points and orchestration layers toward focused domain packages. Cycles are prohibited.

```mermaid
flowchart TD
    ServerCmd["cmd/cachex-server"] --> Config["internal/config"]
    ServerCmd --> Server["internal/server"]
    CLICmd["cmd/cachex-cli"] --> Config
    CLICmd --> Protocol["internal/protocol"]

    Server --> Config
    Server --> Protocol
    Server --> Engine["internal/engine"]

    Engine --> Storage["internal/storage"]
    Engine -.-> Expiration["internal/expiration (planned)"]
    Engine -.-> Eviction["internal/eviction (planned)"]
    Engine -.-> Persistence["internal/persistence (planned)"]
    Engine -.-> Metrics["internal/metrics (planned)"]
```

## Graceful Shutdown Lifecycle

1. `cachex-server` creates a cancellable context bound to `os.Interrupt` and `syscall.SIGTERM` via `signal.NotifyContext`.
2. `Lifecycle.Run(ctx)` starts each registered `Component` sequentially in registration order.
3. If any component fails during `Start`, previously started components are stopped in reverse order using a bounded rollback context before returning the joined error.
4. Once running, `Run` blocks until `ctx.Done()` fires.
5. `Lifecycle.Shutdown(shutdownCtx)` stops started components in reverse (LIFO) order using a fresh timeout context bounded by `cfg.ShutdownTimeout`.
6. Repeated `Shutdown` calls after stopping (or while idle) are safe no-ops.

## Command Semantics & Intentional Redis Compatibility Limitations (Phase 02)

- **Case-insensitive dispatch:** Command names are normalized to uppercase (`strings.ToUpper(strings.TrimSpace(name))`).
- **Binary safety:** Keys are arbitrary Go strings (raw byte sequences, including `\x00` and invalid UTF-8); values are defensively copied `[]byte`.
- **Wire-protocol independence:** Handlers return typed `engine.Result` (`null`, `simple_string`, `bulk_string`, `integer`, `array`) and structured `*engine.CommandError` values with `Code`, `Command`, `Message`, and unwrappable sentinel `Cause`.
- **Atomic operations:**
  - `MSET` validates even argument count before calling `store.SetMany`, which applies all writes under a single write lock (last value wins on duplicate keys).
  - `MGET` executes `store.GetMany` under a single read lock for a consistent snapshot.
  - `INCR` and `DECR` execute via `store.Update` under an exclusive write lock, treating missing keys as `0` and enforcing strict signed 64-bit integer bounds (`math.MinInt64`..`math.MaxInt64`).
- **Strict integer parsing:** `INCR`/`DECR` accept optional leading `-` followed by ASCII digits only; whitespace, leading `+`, decimals, empty strings, and out-of-range values return `ERR_NOT_INTEGER`.
- **Intentional Redis limitations in Phase 02:**
  - `SET` accepts exactly 2 arguments (`key`, `value`); options such as `EX`, `PX`, `EXAT`, `PXAT`, `NX`, `XX`, `KEEPTTL`, and `GET` are rejected as `ERR_WRONG_ARITY` because TTL and conditional writes are deferred.
  - `FLUSHDB` accepts 0 arguments; `ASYNC`/`SYNC` flags are not implemented.
  - Only the `string` logical value type is implemented; `TYPE` returns `"string"` or `"none"`.
  - No `SELECT` / multi-database indexing yet; a single store instance backs `DBSIZE` and `FLUSHDB`.
  - `EXISTS` counts each matching argument occurrence (matching Redis behavior, e.g., `EXISTS k k` returns `2` when `k` exists).
  - `MGET` returns `null` for both missing keys and non-string entries (matching Redis behavior), whereas `GET` returns `ERR_WRONG_TYPE` for non-string entries.

## Advanced Data Structures & Time Complexities (Phase 04)

| Type | Internal Representation | Key Commands | Time Complexity |
| :--- | :--- | :--- | :--- |
| `string` | Binary-safe `[]byte` | `SET`, `GET`, `INCR`, `DECR`, `MSET`, `MGET` | O(1) / O(K) for multi-key |
| `list` | Doubly-linked list (`head`/`tail`/`length`) | `LPUSH`, `RPUSH`, `LPOP`, `RPOP`, `LRANGE`, `LLEN`, `LINDEX`, `LSET` | O(1) push/pop/len; O(N) index/set/range |
| `hash` | `map[string][]byte` | `HSET`, `HGET`, `HDEL`, `HEXISTS`, `HGETALL`, `HLEN`, `HKEYS`, `HVALS`, `HINCRBY` | O(1) field ops; O(N) full scans |
| `set` | `map[string]struct{}` | `SADD`, `SREM`, `SISMEMBER`, `SMEMBERS`, `SCARD`, `SUNION`, `SINTER`, `SDIFF` | O(1) member ops; O(N) scans/set algebra |
| `zset` | Indexed skip list (max level 32, p=0.25, `span`, `backward`) + `map[string]float64` | `ZADD`, `ZREM`, `ZSCORE`, `ZCARD`, `ZRANK`, `ZREVRANK`, `ZRANGE`, `ZREVRANGE`, `ZINCRBY` | O(1) score/card; O(log N) add/rem/rank/incr; O(log N + M) range |

- **Empty collection removal:** `LPOP`, `RPOP`, `HDEL`, `SREM`, and `ZREM` automatically remove the parent key when the collection becomes empty.
- **Deterministic sorted-set ordering:** Ascending by `float64` score (`-0.0` normalized to `+0.0`), ties broken lexicographically by member bytes. `NaN` scores/deltas/results are rejected.
- **Lock-scoped mutations:** `ReadKey`, `ReadKeys`, and `MutateKey` allow O(1)/O(log N) collection operations and atomic multi-key set algebra (`SUNION`, `SINTER`, `SDIFF`) without cloning entire collections while still defensively copying every byte slice returned to callers.
- **Intentional Redis compatibility limitations (Phase 04):**
  - `ZADD` does not yet support `NX`, `XX`, `GT`, `LT`, `CH`, or `INCR` flags.
  - `ZRANGE`/`ZREVRANGE` support optional `WITHSCORES` only (no `BYSCORE`/`BYLEX`/`LIMIT`/`REV` modifiers on `ZRANGE`).
  - `HGETALL`, `HKEYS`, `HVALS`, and `SMEMBERS` return unordered map iterations, matching Redis semantics.
  - Blocking list/zset commands (`BLPOP`, `BRPOP`, `BZPOPMIN`) are not implemented.

## Expiration, Logical Memory Accounting & Eviction (Phase 05)

- **Versioned min-heap expiration:** Each scheduled expiry carries a monotonic `version` counter. Overwrites, `PERSIST`, `SET` (without `KEEPTTL`), and deletions bump or clear the key's version so stale heap entries never delete newer key state.
- **Lazy & active expiration:** Every storage read/write/size/exists/type check enforces lazy expiration across all five data types. A bounded background `expiration.Worker` pops at most `expiration_batch_size` items per `expiration_interval` tick and shuts down gracefully via `server.Lifecycle`.
- **Logical memory accounting vs. Go heap:** `MemoryStore` incrementally tracks key bytes, value/collection payload bytes, fixed per-entry/per-node overhead constants (`internal/storage/memory.go`), and expiry metadata (`MemExpiryOverhead`). This logical estimate is deterministic and intentionally distinct from actual Go runtime heap / GC memory usage.
- **Atomic eviction & OOM guarantee:** Eviction selects eligible victims under the write lock before committing mutations. If evicting every eligible victim still cannot satisfy `max_memory_bytes`, the write fails with `OOM` **without evicting any keys or mutating existing data**.
- **Documented limitations (Phase 05):**
  - Collection growth commands (`LPUSH`, `RPUSH`, `HSET`, `SADD`, `ZADD`) rely on `store.CheckMemory` for pre-flight budget checks rather than rollback of in-place mutations; `SET` and `Update` enforce memory limits atomically before committing.
  - `MSET` updates logical memory accounting and clears TTLs atomically, while `max_memory_bytes` enforcement for batch `MSET` is not yet pre-flighted.
  - Metrics counters are exposed programmatically via `metrics.Metrics.Snapshot()` (no `INFO` command or HTTP exporter yet).

## Persistence & Durability Guarantees (Phase 06)

- **Versioned binary formats:**
  - `CXSNAP` (v1): Magic header, format version, committed `Sequence` number, record count, binary-safe typed records (all 5 data types + absolute UnixNano expiration timestamps), and trailing CRC32C checksum. Written atomically via synced temp file + `os.Rename`.
  - `CXAOF` (v1): Magic header, version, and framed records (`uint32` len + `seq` + `op` + payload + CRC32C). Records deterministic state changes (`MutationSet`, `MutationDelete`, `MutationFlush`) emitted only *after* a mutation commits — including expiration and eviction deletions — so conditional commands (`SET NX`/`XX`) and failed commands are never re-executed or mis-replayed.
- **No duplicate replay:** `SnapshotData.Sequence` records the exact committed sequence number captured in a snapshot. On recovery, expired keys are skipped and only AOF records with `seq > snapSeq` are applied.
- **Fsync durability guarantees:**
  - `always`: Synchronous `fsync` per appended record. Strongest durability; acknowledged writes survive process and OS crash (within hardware write-cache guarantees).
  - `everysec`: Background `fsync` once per second when dirty. Up to ~1 second of acknowledged writes may be lost on OS crash or power loss.
  - `no`: No explicit `fsync`; relies on OS page cache. Highest throughput; acknowledged writes may be lost on OS crash.
- **Crash recovery & corruption handling:** Partial trailing AOF records from sudden mid-write crashes are detected and safely truncated back to the last valid record offset. Mid-file CRC mismatches, unknown versions, and invalid records fail loudly (`ErrCorruptAOF`, `ErrCorruptSnapshot`, `ErrUnsupportedVersion`).
- **Expiration heap bounding:** `MemoryStore` compacts stale entries when `expHeap.Size() > len(meta)*2 + 64`, keeping memory usage bounded under repeated TTL updates.

## Transactions & Publish/Subscribe (Phase 07)

- **Transactions (`MULTI`, `EXEC`, `DISCARD`, `WATCH`, `UNWATCH`):**
  - Connection-scoped state (`inMulti`, `txDirty`, bounded `txQueue` defaulting to `128` commands).
  - Queue-time validation rejects unknown commands, bad arity, nested `MULTI`, `WATCH`/`(P)SUBSCRIBE`/`(P)UNSUBSCRIBE` inside `MULTI`, and queue overflow, setting `txDirty` so `EXEC` returns `EXECABORT`.
  - Runtime errors inside `EXEC` do not roll back or abort sibling commands (matching Redis semantics).
  - `WATCH` invalidation is tracked per connection across mutations, expiration, eviction, deletion, and `FLUSHDB` (including A-B-A cycles). `EXEC` always clears watched keys whether it executes or aborts.
  - `EXEC` runs exclusively under `TCPServer.txMu.Lock()` (no interleaving from other clients) and persists all committed mutations as a single atomic `MutationBatch` AOF record via `BeginTxBatch()`/`CommitTxBatch()`.
  - Latched persistence failures reject mutating transactions before execution while allowing reads.
- **Publish/Subscribe (`SUBSCRIBE`, `UNSUBSCRIBE`, `PSUBSCRIBE`, `PUNSUBSCRIBE`, `PUBLISH`, `PUBSUB CHANNELS/NUMSUB/NUMPAT`):**
  - Binary-safe channels, patterns, and payloads using a standalone glob matcher (`*`, `?`, `[abc]`, `[^abc]`, `\` escapes).
  - Bounded per-subscriber queue (default `64`); slow clients drop excess messages (tracked via `Subscriber.Dropped`) without blocking publishers or other subscribers.
  - All socket writes (sync replies and async delivery goroutine) serialize on `connState.writeMu`.
  - Active subscribers are restricted to `(P)SUBSCRIBE`, `(P)UNSUBSCRIBE`, `PING`, and `QUIT`. Subscriptions are automatically cleaned up on disconnect and shutdown.
  - Pub/Sub messages are ephemeral and are never persisted.

## Deferred Scope (Beyond Phase 08)

- No replication or cluster mode.
- No frontend or HTTP management API.
- No Redis or external database dependencies.
