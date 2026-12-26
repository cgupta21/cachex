# CACHEX Security Threat Model (Phase 08)

## Assets Protected

- In-memory key-value datasets across all five data types (`string`, `list`, `hash`, `set`, `zset`).
- Persisted snapshots (`CXSNAP`) and append-only logs (`CXAOF`).
- Provisioned account credentials (`admin`, `readwrite`, `readonly`).
- Server availability (CPU, memory, file descriptors, network buffers).

## Trust Boundaries

1. **Network boundary (`TCPServer`):** Unauthenticated or authenticated TCP/TLS clients sending RESP2 frames.
2. **Persistence boundary (`internal/persistence`):** Local filesystem storage for `CXSNAP` and `CXAOF`.
3. **Configuration boundary (`internal/config`):** Optional JSON config file and `CACHEX_*` environment variables (secrets are env-only with `json:"-"`).

## Threats & Mitigations

| Threat | Mitigation |
| :--- | :--- |
| Unauthorized network exposure | Listener defaults to `127.0.0.1:6380` and refuses non-loopback binds unless **both** `AUTH` and `TLS` are enabled. |
| Credential theft in transit | Optional TLS 1.2+ server encryption and optional mutual TLS (`RequireAndVerifyClientCert`). |
| Timing side-channel on password / username check | SHA-256 digest comparison with `crypto/subtle.ConstantTimeCompare`; always runs comparison even for unknown usernames; returns generic `WRONGPASS`. |
| Brute-force `AUTH` attempts | Per-client sliding-window attempt limit (`max_auth_attempts` per `auth_window`, default `5 / 1m`). |
| Credential leakage | Passwords are env-only (`json:"-"`), hashed immediately on startup, never logged, never persisted to AOF/snapshots, and omitted from `ACL LIST` and `INFO`. |
| Privilege escalation | Role-based `CheckPermission` enforced on direct commands, `MULTI` queue-time validation, `EXEC`, `ACL LIST`, `INFO`, and Pub/Sub. |
| CRLF injection in RESP2 headers | Protocol writer rejects `\r`/`\n` in simple strings and errors; server sanitizes error/header text before encoding. |
| Memory exhaustion / oversized frames | Pre-allocation limits on `max_request_bytes`, `max_bulk_bytes`, `max_array_elements`, `max_nesting_depth`, `max_memory_bytes`, `max_tx_queue_bytes`, `max_response_bytes`, `max_subscriptions`, and `max_persist_record_bytes`. |
| Slowloris / connection exhaustion | `max_connections` cap, per-command `read_timeout` and `write_timeout`, bounded Pub/Sub delivery queues with non-blocking drop counting. |
| Request flooding | Per-client fixed-window `RateLimiter` (`max_requests_per_sec`). |
| Silent data loss on persistence failure | Latched `lastAppendErr` fails closed: subsequent mutations are rejected before executing in memory while reads remain allowed. |

## Known Remaining Risks & Limitations

- Password storage uses unsalted SHA-256 digests in memory (sufficient for high-throughput in-memory constant-time comparison when strong random secrets are provisioned via environment variables; not intended as a user-chosen password store like bcrypt/Argon2).
- `AUTH` rate limiting is keyed by remote IP; distributed brute-force attacks across many IPs require upstream firewall/network controls.
- Full-disk encryption and filesystem permissions for `data_dir` and TLS private keys are the operator's responsibility.
- Non-loopback TLS verification uses standard Go `crypto/tls`; certificate rotation requires server restart.
