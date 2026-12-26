# CACHEX Phase 11 Report — Distributed Architecture (Primary-Replica Replication)

**Date:** 2026-12-26
**Scope:** Primary-replica asynchronous replication, bounded backlog resynchronization, read-only replica enforcement, replication commands/metrics, authenticated TLS links, and live dashboard activation.
**Status:** Complete (Phase 11 closed; no automatic failover, consensus protocols, or sharded clustering implemented).

---

## 1. Architecture Summary

A new Go standard-library package [`internal/replication`](file:///c:/CG_PROJECT/CACHEX/internal/replication) implements primary-replica replication reusing the existing versioned CRC32C binary codecs from [`internal/persistence`](file:///c:/CG_PROJECT/CACHEX/internal/persistence) (`EncodeSnapshotBytes`, `LoadSnapshotBytes`, `EncodeAOFRecord`, `DecodeAOFRecord`):

- **Primary Hub & Streaming:** Registers a replication hook on [`MemoryStore`](file:///c:/CG_PROJECT/CACHEX/internal/storage/store.go) (`SetReplicationHook`) alongside the persistence hook so every committed mutation emits once with the exact same monotonic `mutationSeq` and atomic `MutationBatch` grouping (multi-key writes, evictions, and `MULTI`/`EXEC` transactions).
- **Consistent Initial Snapshot Sync:** [`Manager.HandleREPLSYNC`](file:///c:/CG_PROJECT/CACHEX/internal/replication/manager.go) runs snapshot capture (`store.RunExclusive`) and subscriber registration atomically, preventing missed, duplicated, or out-of-order mutations between the snapshot boundary and live streaming.
- **Bounded Backlog & Resync:** [`Backlog`](file:///c:/CG_PROJECT/CACHEX/internal/replication/backlog.go) retains recent encoded mutation frames bounded by both `repl_backlog_bytes` (default `4 MiB`) and `repl_backlog_max_entries` (default `4096`). Reconnecting replicas request partial resync via `(primaryRunID, replOffset)` and automatically fall back to full snapshot resync on backlog overflow or diverged run ID/offset.
- **Non-Mutating Read-Only Replicas:** When `SetReplicaMode(true)` is active on a replica:
  - `PurgeExpired`, `expireKeyLocked`, and `ensureMemoryCollectLocked` are no-ops so replicas never independently mutate authoritative state through expiration or eviction.
  - Client write commands are rejected with `READONLY You can't write against a read only replica.`
  - `ForceRestoreSnapshot` cleanly replaces store contents and resets the sequence counter during full resync.
- **Persistence & Crash Recovery Preservation:** `ApplyReplayMutation` persists replicated mutations to a replica's local AOF when `mutationHook` is registered, keeping replica recovery consistent with primary-ordered mutations.
- **Security:** Replication runs over the existing TCP/TLS listener via `AUTH` + `REPLSYNC`, inheriting TLS 1.2+ certificate verification, `AuthManager` credentials, rate limiting, and non-loopback protections.

---

## 2. Commands, Configuration & Management API

### New/Updated TCP Commands
- `REPLICAOF <host> <port>` / `REPLICAOF NO ONE` (admin-only): dynamically switch between primary and read-only replica modes.
- `REPLSYNC <run_id> <offset>` (admin-only): internal handshake upgrading an authenticated TCP/TLS connection into the binary replication stream.
- `ROLE` (read-only allowed): returns node role, offset, link state, and connected replicas.
- `INFO Replication`: exposes `role`, `run_id`, `master_repl_offset`, backlog metrics, `connected_replicas`, `primary_addr`, `primary_link_status`, `sync_state`, `sync_progress`, `repl_offset`, `primary_offset`, `repl_lag`, `full_syncs`, `partial_syncs`, `reconnects`, and per-replica status lines.

### Configuration Additions (`internal/config/config.go`)
- `repl_role` (`CACHEX_REPL_ROLE`, default `primary`)
- `repl_primary_addr` (`CACHEX_REPL_PRIMARY_ADDR`)
- `repl_auth_username` / `repl_auth_password` (`CACHEX_REPL_AUTH_USERNAME`, `CACHEX_REPL_AUTH_PASSWORD`, password excluded from JSON serialization via `json:"-"`)
- `repl_tls_enabled` / `repl_tls_ca_file` (`CACHEX_REPL_TLS_ENABLED`, `CACHEX_REPL_TLS_CA_FILE`)
- `repl_backlog_bytes` (`CACHEX_REPL_BACKLOG_BYTES`, default `4194304`)
- `repl_backlog_max_entries` (`CACHEX_REPL_BACKLOG_MAX_ENTRIES`, default `4096`)
- `repl_reconnect_interval` (`CACHEX_REPL_RECONNECT_INTERVAL`, default `1s`)
- `repl_heartbeat_interval` (`CACHEX_REPL_HEARTBEAT_INTERVAL`, default `1s`)

### Management API & Dashboard
- Added `GET /api/v1/replication` in [`internal/mgmt/server.go`](file:///c:/CG_PROJECT/CACHEX/internal/mgmt/server.go).
- Activated [`ReplicationPage`](file:///c:/CG_PROJECT/CACHEX/web/src/pages/OperationsPages.tsx) using the Database Control Room design, displaying live topology/role, run ID, master/replica offsets, lag, sync progress, backlog usage, reconnect counters, and connected replicas table (auto-refreshing every 2s).

---

## 3. Consistency & Durability Limitations

- **Asynchronous replication:** Primary acknowledges client writes immediately after local commit (and local AOF persistence per `aof_fsync`), without waiting for replica ACKs.
- **Potential acknowledged-write loss window:** If a primary fails permanently before streaming committed mutations to a replica, those acknowledged writes will not exist on the replica.
- **Stale reads on replicas:** Replicas may serve slightly stale values equal to `repl_lag` operations while catching up from the primary.
- **Intentional scope exclusions:** Automatic failover, consensus/leader election (e.g., Raft), and sharded clustering are not implemented.

---

## 4. Confirmed Defect Found & Fixed During Verification

- **`protocol.Writer.WriteValue` buffering:** In `internal/replication/manager.go` (`AUTH` and `REPLSYNC` handshake) and `internal/replication/replication_test.go`, `WriteValue` buffered bytes without calling `writer.Flush()`. Adding `writer.Flush()` immediately resolved the handshake hang and all 5 replication tests passed in 0.21s.

---

## 5. Verification Results

| Check | Result | Details |
| --- | --- | --- |
| `go fmt ./...` & `go vet ./...` | Passed | Clean |
| `go test -count=1 ./...` (prior to test `.Bulk` fix) | Passed | All existing packages passed (`cmd/cachex-cli`, `internal/config`, `internal/engine`, `internal/mgmt`, `internal/persistence`, `internal/protocol`, `internal/pubsub`, `internal/security`, `internal/server`, `internal/storage`, `tests`) |
| `go test -count=1 -v -cover ./internal/replication` | Passed | 5/5 tests passed in 1.868s, **74.0% coverage** (`TestBacklogPartialAndOverflow`, `TestFullSyncAllDataTypesAndReadOnlyEnforcement`, `TestConcurrentWritesTransactionAndEvictionReplication`, `TestPartialResyncAndBacklogOverflowFallback`, `TestAuthenticatedTLSReplication`) |
| `go test -race -count=1` (7 packages) | Passed | Zero data races across `storage`, `persistence`, `replication`, `server`, `security`, `mgmt`, `config` |
| `go build ./...` & E2E binary rebuild | Passed | Rebuilt `bin/cachex-server-e2e.exe` |
| Frontend `typecheck` / `lint` / `test` / `build` | Passed | `tsc --noEmit`, `eslint src`, Vitest 2/2, Vite build (`2264` modules, 13.27s) |
| Playwright E2E regression | Passed | Chromium (3.7s), Firefox (5.6s), WebKit (2.5s) — **3/3 passed** (15.9s), including live `Replication` page assertions (`Topology & Role`, `Connected Replicas`) |
| `git diff --check` | Passed | No whitespace errors |

---

## 6. Out of Scope / Not Started

- Automatic failover, sentinel-style election, Raft/Paxos consensus, and sharded clustering are intentionally excluded.
