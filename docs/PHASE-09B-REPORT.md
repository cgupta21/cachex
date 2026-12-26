# CACHEX — Phase 09B Report (Administration Dashboard)

## Summary

Phase 09B completed backend acceptance hardening (upgrading password hashing to Go standard library **`crypto/pbkdf2`** PBKDF2-HMAC-SHA256 at 100,000 rounds, unifying HTTP/TCP transaction locking via `TCPServer.ExecuteShared`, extending `GET /api/v1/keys/{key}` to preview all five data types, and serving `web/dist` same-origin through the Go management server) and implemented the **Database Control Room** dashboard in `web/` using React 19, TypeScript, Vite, Tailwind CSS v4, Radix UI, Apache ECharts, TanStack Table, xterm.js, Lucide icons, and locally hosted IBM Plex Sans and JetBrains Mono fonts. No replication or Phase 10 features were added.

## Implemented Changes

- **Backend Acceptance & Integration**
  - `go.mod`: Upgraded Go directive to `go 1.24` (enabling stdlib `crypto/pbkdf2`).
  - `internal/security/auth.go`: Replaced custom iterated SHA-256 with vetted stdlib **PBKDF2-HMAC-SHA256** (`100,000` iterations, random 16-byte per-user salt, `subtle.ConstantTimeCompare`).
  - `internal/server/tcp.go`: Added `ExecuteShared(name, args)` so HTTP management commands share `txMu.RLock()`, `totalCommands`, and the latched persistence `writeGuard` with TCP clients.
  - `internal/mgmt/server.go`:
    - Routes `PUT`/`DELETE /api/v1/keys/{key}` and `POST /api/v1/commands` through `TCPServer.ExecuteShared`.
    - Extended `GET /api/v1/keys/{key}` to return previews for `string`, `list`, `hash`, `set`, and `zset`.
    - Added same-origin `staticHandler` serving `web/dist` with SPA fallback and split CSP (`default-src 'none'` on `/api/*`, `'self'` on dashboard assets).
  - `cmd/cachex-server/main.go`: Configured `StaticDir: "web/dist"`.
- **Frontend (`web/`) — Database Control Room**
  - Palette: Canvas `#0C1013`, Surface `#151C22`, Accent `#46E6B0`, Text `#E9EDF0`, Warning `#F2B84B`.
  - Typography: Locally hosted `@fontsource/ibm-plex-sans` and `@fontsource/jetbrains-mono` (no external font CDN requests).
  - Branding: Stacked-memory SVG `CachexLogo` + `MemoryPulse` init indicator with `prefers-reduced-motion` support.
  - Shell: Collapsible desktop sidebar, responsive mobile drawer, persistent SSE status bar, in-memory CSRF token (zero `localStorage` / `sessionStorage` credential or token storage), session expiration handling (`401` redirects to Login).
  - Pages: **Login**, **Overview** (live KPIs + bounded 60-point Apache ECharts telemetry via SSE with auto-reconnect), **Key Explorer** (TanStack Table, prefix filter, pagination, inspect all 5 types, Radix UI destructive delete confirmation, RBAC write controls), **Command Terminal** (xterm.js + `AUTH` password redaction in history), **Performance**, **Memory**, **Persistence** (admin-only manual `SAVE`), **Clients**, **Security** (redacted ACL), **Settings** (redacted config), and **Replication** (marked unavailable until Phase 11).

## Verification Results

Verified on **Windows (`windows/amd64`)**, **Go `go1.27.5`**, **GCC `16.2.0`**, **Node `v26.15.0`**, and **npm `11.21.3`**.

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` / `go vet ./...` / `go build ./...` | **Passed (exit 0)** | All Go packages compile and vet cleanly. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 11 test packages passed. |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 11 test packages passed with zero data races detected. |
| `web`: `npm run typecheck` | **Passed (exit 0)** | `tsc --noEmit` reported zero errors. |
| `web`: `npm run lint` | **Passed (exit 0)** | `eslint src` reported zero errors. |
| `web`: `npm test` (Vitest) | **Passed (exit 0)** | `src/api.test.ts` (2/2 tests passed). |
| `web`: `npm run build` | **Passed (exit 0)** | Production bundle built cleanly into `web/dist/` (fonts bundled locally). |
| Live Go server serving `web/dist` | **Passed** | `GET /` → HTTP `200` (478 B), `GET /api/v1/health` → HTTP `200`, unauthenticated `GET /api/v1/overview` → HTTP `401`. |
| Playwright E2E (Chromium/Firefox/WebKit) & screenshots | **Skipped (not installed)** | Browser binaries exist in `C:\Users\gupta\AppData\Local\ms-playwright`, but `@playwright/test` is not installed in `web/package.json`. Not marked as passed. |

## Remaining Limitations

- **Playwright E2E & screenshots:** Install `@playwright/test` in `web/` and add `web/tests/` specs to run automated Chromium/Firefox/WebKit checks and capture desktop/mobile screenshots.
- **Bundle chunk warning:** Vite noted `dist/assets/index-*.js` is ~1.7 MB minified (primarily ECharts + xterm.js); lazy-loading page routes can split chunks further if desired.
- **Collection editing in UI:** String keys support full UI create/update/delete; non-string collections (`list`, `hash`, `set`, `zset`) are inspected in the Key Explorer and mutated via the Command Terminal.
- **Replication:** Intentionally marked unavailable until Phase 11.

## Status

**Phase 09B Status: Complete** (with Playwright E2E & screenshots explicitly noted as skipped because `@playwright/test` is not installed).

Stopped after Phase 09B as requested.
