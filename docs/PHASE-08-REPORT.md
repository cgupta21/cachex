# CACHEX — Phase 08 Report (Security & Reliability)

## Summary

Phase 08 implements role-based authentication and authorization (`AUTH`, `ACL WHOAMI`, `ACL LIST` with `admin`, `readwrite`, and `readonly` roles), constant-time credential verification with brute-force rate limiting, TLS 1.2+ / optional mTLS support, non-loopback enforcement requiring both AUTH and TLS, per-client request rate limiting, transaction byte/response/subscription limits, and the 8-section `INFO` command exposing live metrics with zero fabricated values or secrets. All code uses only the Go standard library and preserves Phase 01–07 functionality.

## Implemented Changes

- **Security (`internal/security`)**
  - `auth.go`: `AuthManager` with `RoleAdmin`, `RoleReadWrite`, `RoleReadOnly`, SHA-256 hashed credentials, `subtle.ConstantTimeCompare`, dummy comparison for unknown usernames, per-client failed-attempt rate limiting, generic `WRONGPASS`, redacted `ACLList()`, and `CheckPermission()`.
  - `ratelimit.go`: Per-client fixed-window `RateLimiter`.
  - `tls.go`: `LoadTLSConfig()` enforcing TLS 1.2+ and optional mTLS (`RequireAndVerifyClientCert`).
- **Configuration (`internal/config/config.go`)**
  - Added TLS (`tls_enabled`, `tls_cert_file`, `tls_key_file`, `tls_client_ca_file`), env-only credentials (`CACHEX_AUTH_ADMIN_PASSWORD`, `CACHEX_AUTH_RW_PASSWORD`, `CACHEX_AUTH_RO_PASSWORD` tagged `json:"-"`), `max_auth_attempts`, `auth_window`, `max_requests_per_sec`, `max_tx_queue_bytes`, `max_response_bytes`, and `max_subscriptions`.
- **Server, ACL & INFO (`internal/server`)**
  - `info.go`: Implemented `INFO [section]` with all 8 live sections: `Server`, `Clients`, `Memory`, `Persistence`, `Stats`, `CPU`, `Keyspace`, `Security`.
  - `tcp.go` & `tx_pubsub.go`: Enforced `NOAUTH`, `CheckPermission` (across direct commands, `MULTI` queue, `EXEC`, and Pub/Sub), per-client rate limiting, `max_tx_queue_bytes`, `max_response_bytes`, `max_subscriptions`, and non-loopback restriction requiring both AUTH and TLS.
  - `cmd/cachex-server/main.go`: Wired `AuthManager`, optional `tls.Config`, `SetDurabilityCheck`, and `SetLastSaveFunc`.
- **Tests & Benchmarks**
  - `internal/security/security_test.go`: Auth roles, constant-time generic errors, rate limiting, redaction, self-signed ECDSA TLS + mTLS loading, and `BenchmarkAuthenticate`.
  - `internal/server/security_info_test.go`: End-to-end TCP `AUTH`/`ACL WHOAMI`/`ACL LIST`, `INFO` (all 8 sections + redaction), real TLS handshake test, non-loopback guard, and resource limits (`max_response_bytes`, `max_requests_per_sec`, `max_subscriptions`).
- **Documentation**
  - Updated `docs/ARCHITECTURE.md` and created `docs/SECURITY-THREAT-MODEL.md`.

## Verification Results

Verified on **Windows (`go1.27.5 windows/amd64`)**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 10 test packages passed (fixed one test limit constant in `TestTCPResourceLimits` where `max_response_bytes=20` truncated the 26-byte rate-limit error message). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 10 test packages passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `engine`: **94.8%**, `protocol`: **82.3%**, `security`: **81.2%**, `persistence`: **80.6%**, `server`: **76.6%**, `pubsub`: **72.4%**, `storage`: **71.5%**, `cmd/cachex-cli`: **67.7%**, `config`: **62.2%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |
| `BenchmarkAuthenticate-12` (`-benchtime=200ms`) | **Passed** | `836,178` ops, **292.9 ns/op**, `64 B/op`, `1 allocs/op`. |

## Remaining Limitations

- Passwords use unsalted SHA-256 digests in memory (env-provisioned strong secrets assumed; see `docs/SECURITY-THREAT-MODEL.md`).
- TLS certificate rotation requires server restart.
- `AUTH` rate limiting is keyed per remote IP address.
- Frontend, HTTP management API, and replication remain deferred.

## Status

**Phase 08 Status: Complete.**

No frontend, HTTP management API, or replication was implemented. Stopped after Phase 08 as requested.
