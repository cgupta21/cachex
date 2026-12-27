# CACHEX v1.0.0

[![CI](https://github.com/cgupta21/cachex/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/cgupta21/cachex/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/cgupta21/cachex?color=46E6B0)](https://github.com/cgupta21/cachex/releases/tag/v1.0.0)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

CACHEX is a Redis-inspired, in-memory key-value database built from scratch in **Go** (standard library only, zero external Go dependencies) with a React/TypeScript administration dashboard (`web/`).

<p align="center">
  <img src="docs/screenshots/desktop-overview.png" alt="CACHEX Database Control Room Dashboard Overview" width="100%">
</p>

## Architecture

```mermaid
flowchart LR
  subgraph Clients
    TCP["TCP / TLS Clients<br/>(cachex-cli, redis-cli)"]
    Browser["Admin Browser"]
  end

  subgraph Server["cachex-server (Go stdlib)"]
    RESP["RESP2 Parser / Encoder<br/>(internal/protocol)"]
    AUTH["AUTH / PBKDF2 / RBAC<br/>Rate Limiter & TLS<br/>(internal/security)"]
    ENG["Command Engine & TX<br/>(internal/engine, server)"]
    STORE["MemoryStore<br/>Strings, Lists, Hashes,<br/>Sets, ZSets (internal/storage)"]
    EXP["Min-Heap Expiration<br/>(internal/expiration)"]
    EVICT["8 Eviction Policies<br/>(internal/eviction)"]
    PERSIST["CXSNAP & CXAOF<br/>CRC32C Persistence<br/>(internal/persistence)"]
    REPL["Primary-Replica Sync<br/>Backlog & Resync<br/>(internal/replication)"]
    MGMT["Loopback HTTP API & SSE<br/>(internal/mgmt :6381)"]
    UI["React Dashboard<br/>(web/dist)"]
  end

  TCP --> RESP --> AUTH --> ENG --> STORE
  EXP --> STORE
  EVICT --> STORE
  STORE --> PERSIST
  STORE --> REPL
  REPL -->|"AUTH + TLS stream"| Replica["Read-Only Replica"]
  Browser --> UI --> MGMT --> ENG
  MGMT --> STORE
  MGMT --> PERSIST
  MGMT --> REPL
```

## Real-World Use Cases

- **Low-latency application caching:** Sub-millisecond key-value lookups with configurable TTLs and 8 eviction policies (`allkeys-lru`, `allkeys-lfu`, `volatile-ttl`, etc.).
- **Session & rate-limit stores:** Atomic `INCR`/`DECR`, `SET EX/PX/NX/XX`, and `MULTI`/`EXEC`/`WATCH` transactions.
- **Real-time event fan-out:** Binary-safe Pub/Sub channels and pattern subscriptions with bounded subscriber queues.
- **Leaderboards & queues:** Indexed skip-list Sorted Sets (`ZADD`/`ZRANGE`/`ZRANK`) and doubly-linked Lists (`LPUSH`/`RPUSH`/`LPOP`/`RPOP`).
- **Self-hosted observability:** Same-origin React **Database Control Room** dashboard exposing live SSE telemetry, key exploration across all 5 data types, latency percentiles, persistence status, and replication lag.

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

## Known Limitations & Compatibility

- **Partial Redis compatibility:** CACHEX implements a focused RESP2 command subset (57+ core, collection, expiration, persistence, transaction, Pub/Sub, security, `INFO`, and replication commands). It does not aim for 100% Redis feature parity (e.g., no RESP3, Lua scripting, Streams, or HyperLogLog).
- **Asynchronous replication:** Writes are acknowledged locally on the primary before streaming to replicas. Permanent primary failure before delivery can lose acknowledged writes, and replicas may serve stale reads up to `repl_lag`.
- **Distributed scope:** Automatic failover, Raft/consensus election, and sharded clustering are intentionally out of scope.
- **Windows timer granularity:** On Windows, `time.Now()` exhibits ~500 µs coarse timer resolution for sub-millisecond single-operation latencies.

## License

Licensed under the [MIT License](LICENSE) — Copyright (c) 2026 Chandan Kumar Gupta. Third-party frontend dependencies retain their respective licenses as declared in `web/package-lock.json`.
