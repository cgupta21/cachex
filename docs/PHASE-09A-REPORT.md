# CACHEX — Phase 09A Report (Secure Management API)

## Summary

Phase 09A completed the targeted security closure items (salted iterated password KDF, CLI TLS/AUTH support, and auth rate-limit verification) and implemented CACHEX's separate, loopback-only HTTP Management API (`internal/mgmt`) on default port `6381` with session cookies, CSRF protection, Host/Origin validation, secure headers, SSE live metrics, role-based authorization, and redacted configuration. No frontend or replication was implemented.

## Implemented Changes

- **Security Closure**
  - `internal/security/auth.go`: Upgraded credential storage to per-user random 16-byte salt + 10,000-round iterated SHA-256 KDF (`derivePasswordHash`) with `subtle.ConstantTimeCompare` and dummy KDF comparison on unknown usernames.
  - `cmd/cachex-cli/client.go` & `cmd/cachex-cli/main.go`: Added `-tls`, `-tls-ca`, `-user`, and `-password` / `CACHEX_CLI_PASSWORD` support with TLS 1.2+ certificate verification and automatic `AUTH` handshake.
- **Storage & Config**
  - `internal/storage/store.go`: Added `ListKeys(prefix, offset, limit)` for deterministic paginated key exploration (skipping expired keys).
  - `internal/config/config.go`: Added `mgmt_enabled` (`CACHEX_MGMT_ENABLED`, default `false`), `mgmt_host` (`127.0.0.1`), and `mgmt_port` (`6381`) with validation.
- **HTTP Management API (`internal/mgmt/server.go`)**
  - Loopback-only HTTP server implementing `server.Component`, wired into `cmd/cachex-server/main.go`.
  - Secure response headers, Host/Origin validation, `http.MaxBytesReader` (1 MiB), `HttpOnly` + `SameSite=Strict` session cookies, constant-time `X-CSRF-Token` validation, role-based `CheckPermission`, and durability guard checks.
  - Implemented all 17 endpoints documented in `docs/MANAGEMENT-API.md`, including live SSE metrics (`/api/v1/events`).
- **Tests**
  - `internal/mgmt/server_test.go`: Loopback enforcement, security headers, Host DNS-rebinding rejection, cross-origin rejection, `401` unauthenticated, CSRF enforcement, RBAC (`ro` vs `admin`), paginated keys, redacted config, command execution, logout invalidation, and live SSE streaming/cleanup.

## Verification Results

Verified on **Windows (`go1.27.5 windows/amd64`)**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 11 test packages passed (`cachex-cli`, `config`, `engine`, `mgmt`, `persistence`, `protocol`, `pubsub`, `security`, `server`, `storage`, `tests`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 11 test packages passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `engine`: **94.8%**, `security`: **82.8%**, `protocol`: **82.3%**, `persistence`: **80.6%**, `server`: **76.6%**, `pubsub`: **72.4%**, `storage`: **69.6%**, `mgmt`: **67.1%**, `config`: **60.2%**, `cmd/cachex-cli`: **57.4%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |

## Remaining Limitations

- Iterated SHA-256 (10,000 rounds) is used via the Go standard library (zero external dependencies) instead of Argon2id/scrypt.
- `GET /api/v1/keys/{key}` returns string values directly; collection previews for lists/hashes/sets/zsets return metadata (`type`, `ttl_ms`).
- Frontend UI and replication remain deferred.

## Status

**Phase 09A Status: Complete.**

No frontend or replication was implemented. Stopped after Phase 09A as requested.
