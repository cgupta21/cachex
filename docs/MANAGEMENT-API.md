# CACHEX Management HTTP API (Phase 09A)

The Management API is a separate, loopback-only HTTP server defaulting to `127.0.0.1:6381` (enabled via `mgmt_enabled: true` or `CACHEX_MGMT_ENABLED=true`).

## Security Controls

- **Loopback-only listener:** Refuses non-loopback `mgmt_host` values.
- **Host & Origin validation:** Rejects non-loopback `Host` headers (DNS rebinding defense) and cross-origin `Origin` headers on state-changing requests (`POST`, `PUT`, `DELETE`).
- **Response headers:** Sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`, and `Content-Security-Policy: default-src 'none'` on every response.
- **Sessions & CSRF:** `POST /api/v1/auth/login` sets an `HttpOnly`, `SameSite=Strict` session cookie (30-minute TTL, 256-bit `crypto/rand` ID) and returns a `csrf_token`. Every state-changing endpoint (except login) requires a matching `X-CSRF-Token` header verified in constant time.
- **Request limits:** Bodies capped at `1 MiB` (`http.MaxBytesReader`).
- **Authorization & durability reuse:** Commands and mutations reuse `security.CheckPermission`, `engine.Execute`, and `persistence.Manager.LastError()`.

## Endpoints

| Method & Path | Auth | CSRF | Role | Description |
| :--- | :--- | :--- | :--- | :--- |
| `GET /api/v1/health` | No | No | Any | Liveness/readiness (`status`, `uptime_seconds`, `persistence_error_latched`). |
| `POST /api/v1/auth/login` | No | No | Any | Authenticate `{ "username", "password" }`, set session cookie, return `csrf_token`. |
| `POST /api/v1/auth/logout` | Yes | Yes | Any | Destroy session and clear cookie. |
| `GET /api/v1/auth/me` | Yes | No | Any | Current authenticated username and role. |
| `GET /api/v1/overview` | Yes | No | Any | Real-time summary snapshot of keys, memory, clients, cache stats, and auth failures. |
| `GET /api/v1/events` | Yes | No | Any | Live Server-Sent Events (`text/event-stream`, event `metrics`). |
| `GET /api/v1/keys?prefix=&cursor=&limit=` | Yes | No | Any | Paginated key listing with `type`, `ttl_ms`, and `next_cursor` (`-1` when done). |
| `GET /api/v1/keys/{key}` | Yes | No | `readonly+` | Inspect key metadata and string value. |
| `PUT /api/v1/keys/{key}` | Yes | Yes | `readwrite+` | Set string key `{ "value", "ttl_seconds" }` (checks persistence guard). |
| `DELETE /api/v1/keys/{key}` | Yes | Yes | `readwrite+` | Delete key (checks persistence guard). |
| `POST /api/v1/commands` | Yes | Yes | Per-cmd | Execute `{ "command": "...", "args": [...] }` through `engine.Execute`. |
| `GET /api/v1/memory` | Yes | No | Any | Logical memory, `max_memory_bytes`, eviction policy, evicted/expired keys, Go heap stats. |
| `GET /api/v1/persistence` | Yes | No | Any | AOF/snapshot flags, fsync policy, `last_save_time`, latched error status. |
| `POST /api/v1/persistence/snapshot` | Yes | Yes | `admin` | Trigger synchronous snapshot (`SAVE`). |
| `GET /api/v1/clients` | Yes | No | Any | Connected TCP client count and `max_connections`. |
| `GET /api/v1/security` | Yes | No | Any | Auth/TLS/loopback status, `auth_failures`, and redacted ACL list (admin only). |
| `GET /api/v1/config` | Yes | No | Any | Redacted active configuration (no passwords or secrets). |
