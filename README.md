# CACHEX v1.0.0

CACHEX is a Redis-inspired, in-memory key-value database built from scratch in **Go** (standard library only, zero external Go dependencies) with a React/TypeScript administration dashboard (`web/`).

## Features (Phases 01–12)

- **Core Engine & Data Types:** Thread-safe, binary-safe storage (`internal/storage`) supporting **Strings**, **Lists** (doubly-linked), **Hashes**, **Sets**, and **Sorted Sets** (indexed skip list + dict), with defensive copying and atomic mutations.
- **RESP2 Networking:** Standalone binary-safe RESP2 parser/encoder (`internal/protocol`), pipelining, bounded pre-allocation limits, loopback-by-default concurrent TCP listener (`127.0.0.1:6380`).
- **Expiration & Eviction:** Lazy + bounded min-heap background expiration (`EXPIRE`, `PEXPIRE`, `EXPIREAT`, `PEXPIREAT`, `TTL`, `PTTL`, `PERSIST`, `SET EX/PX/NX/XX/KEEPTTL`), incremental logical memory accounting, and all 8 eviction policies (`noeviction`, `allkeys-lru`, `allkeys-lfu`, `allkeys-random`, `volatile-lru`, `volatile-lfu`, `volatile-random`, `volatile-ttl`).
- **Persistence & Crash Recovery:** Versioned CRC32C binary snapshots (`CXSNAP`) and append-only log (`CXAOF`) with `always`, `everysec`, and `no` fsync policies, bounded compaction, atomic batch recovery, and fail-closed durability guards (`SAVE`, `BGSAVE`, `LASTSAVE`).
- **Transactions & Pub/Sub:** Connection-scoped `MULTI`/`EXEC`/`DISCARD`/`WATCH`/`UNWATCH` with optimistic version checking and atomic AOF batch persistence; binary-safe `SUBSCRIBE`/`PSUBSCRIBE`/`PUBLISH`/`PUBSUB` with bounded subscriber queues.
- **Security:** `AUTH` with `crypto/pbkdf2` (100,000 rounds), `admin`/`readwrite`/`readonly` RBAC (`ACL WHOAMI`, `ACL LIST`), constant-time verification, auth/request rate limiting, TLS 1.2+ / mTLS, and non-loopback guard requiring both AUTH and TLS.
- **Management API & Dashboard:** Separate loopback-only HTTP management server (`127.0.0.1:6381`) with `HttpOnly`/`SameSite=Strict` sessions, CSRF tokens, Host/Origin validation, SSE live telemetry, redacted config, and same-origin **Database Control Room** UI (`web/`).
- **Primary-Replica Replication:** Authenticated, TLS-capable asynchronous replication (`REPLICAOF`, `ROLE`, `INFO Replication`), race-free snapshot-to-stream handoff, bounded backlog partial resync with full-resync fallback, non-mutating read-only replicas, and replica persistence after full sync.
- **Observability:** 8-section `INFO` command (including `Replication`), bounded 1024-sample `LatencyTracker` (`P50`/`P95`/`P99`/`P99.9`), and reproducible TCP benchmark runner (`benchmarks/main.go`).

## Project Layout

```text
CACHEX/
├── cmd/
│   ├── cachex-server/     # Server entry point (TCP/TLS, persistence, replication, mgmt API)
│   └── cachex-cli/        # Interactive & single-command RESP2 CLI (TLS + AUTH capable)
├── internal/
│   ├── config/            # Config loading (defaults → JSON → CACHEX_* env), validation, slog
│   ├── engine/            # Case-insensitive extensible command registry & typed results
│   ├── storage/           # Thread-safe MemoryStore (5 data types, watches, snapshots)
│   ├── protocol/          # Binary-safe RESP2 reader/writer with pre-allocation bounds
│   ├── server/            # TCP/TLS server, transactions, INFO, lifecycle coordinator
│   ├── expiration/        # Versioned min-heap & background expiration worker
│   ├── eviction/          # 8 eviction policies & ErrOOM handling
│   ├── persistence/       # CXSNAP snapshots, CXAOF log, compaction, crash recovery
│   ├── pubsub/            # Binary-safe channel & pattern broker
│   ├── security/          # PBKDF2 auth, RBAC, rate limiters, TLS/mTLS loaders
│   ├── replication/       # Primary-replica streaming, backlog, resync manager
│   ├── metrics/           # Atomic counters & bounded LatencyTracker
│   └── mgmt/              # Loopback-only HTTP management API + SSE + static UI serving
├── web/                   # React 19 + TypeScript + Vite + Tailwind CSS v4 dashboard
├── benchmarks/            # Reproducible TCP benchmark runner
├── configs/               # Example configuration (cachex.json)
├── tests/                 # Cross-package integration & durability tests
├── docs/                  # Architecture, threat model, API spec, phase reports
├── Dockerfile             # Multi-stage non-root container build
├── docker-compose.yml     # Standalone persistent deployment
├── docker-compose.replication.yml  # Primary + read-only TLS replica deployment
└── .github/workflows/ci.yml        # Linux + Windows CI pipeline
```

## Quick Start (Local)

```powershell
# Run full Go checks & build
go fmt ./...
go vet ./...
go test -race -count=1 -cover ./...
go build ./...

# Start standalone server with dashboard
$env:CACHEX_AUTH_ADMIN_PASSWORD = "ChangeMe-Strong-Passphrase!"
$env:CACHEX_MGMT_ENABLED = "true"
go run ./cmd/cachex-server -config configs/cachex.json

# In another terminal, run CLI
go run ./cmd/cachex-cli -host 127.0.0.1 -port 6380 -user admin -password "ChangeMe-Strong-Passphrase!" PING
go run ./cmd/cachex-cli -host 127.0.0.1 -port 6380 -user admin -password "ChangeMe-Strong-Passphrase!" SET greeting "hello world"
go run ./cmd/cachex-cli -host 127.0.0.1 -port 6380 -user admin -password "ChangeMe-Strong-Passphrase!" GET greeting
```

## Frontend Dashboard & E2E Tests

```powershell
Set-Location web
npm ci
npm run typecheck
npm run lint
npm test
npm run build
npx playwright test
```

## Docker Deployment

```bash
# Standalone (loopback-bound with persistent volume)
CACHEX_AUTH_ADMIN_PASSWORD='ChangeMe-Strong-Passphrase!' docker compose up --build -d

# Primary + TLS Read-Only Replica (requires ./certs/{ca.crt,server.crt,server.key})
# Ensure production private keys remain mode 0600 owned by the container cachex user (never world-readable 0644).
CACHEX_AUTH_ADMIN_PASSWORD='ChangeMe-Strong-Passphrase!' docker compose -f docker-compose.replication.yml up --build -d
```

## Benchmarks

```powershell
go run ./benchmarks -clients=4 -requests=4000 -payload=64 -pipeline=1 -workload=set,get,mset,mget,incr,lpush,hset,sadd,zadd
```

## Key Documentation

- [Changelog](CHANGELOG.md)
- [Architecture](docs/ARCHITECTURE.md)
- [Management HTTP API](docs/MANAGEMENT-API.md)
- [Security Threat Model](docs/SECURITY-THREAT-MODEL.md)
- [Phase 10 Performance Report](docs/PHASE-10-REPORT.md)
- [Phase 11 Replication Report](docs/PHASE-11-REPORT.md)
- [Phase 12 Final Audit Report](docs/PHASE-12-FINAL-REPORT.md)
- [Phase 12C GitHub CI Report](docs/PHASE-12C-REPORT.md)
- [Phase 13 Release Report](docs/PHASE-13-RELEASE-REPORT.md)

## Known Limitations

- Replication is **asynchronous**: acknowledged writes on a primary can be lost if the primary fails permanently before streaming to replicas; replicas may serve stale reads up to `repl_lag`.
- Automatic failover, Raft/consensus election, and sharded clustering are intentionally out of scope.
- On Windows, `time.Now()` exhibits ~500 µs coarse timer resolution for sub-millisecond single-operation latencies.
