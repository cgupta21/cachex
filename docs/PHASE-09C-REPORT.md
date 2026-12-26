# CACHEX — Phase 09C Report (UI & Integration Verification)

## Summary

Phase 09C installed and configured **`@playwright/test` (`1.66.1`)** in `web/` and executed end-to-end verification across **Chromium, Firefox, and WebKit** against the live compiled Go server (`bin/cachex-server-e2e.exe`) serving `web/dist/` with an isolated test database, AOF/snapshot persistence, and temporary credentials. Two real defects were caught and fixed during verification. No replication or Phase 10 features were implemented.

## Confirmed Defects Found & Fixed

1. **CSP blocked inlined `@fontsource` woff2/woff data-URI fonts (`internal/mgmt/server.go`)**
   - **Defect:** Vite inlined small IBM Plex Sans / JetBrains Mono subsets as `data:font/woff2;base64,...`, which triggered CSP console errors in Chromium, Firefox, and WebKit under `font-src 'self'`.
   - **Fix:** Updated the non-API Content-Security-Policy header to `font-src 'self' data:` while keeping API responses strictly locked to `default-src 'none'`.
2. **Vitest attempted to execute Playwright E2E specs (`web/vitest.config.ts`)**
   - **Defect:** `npm test` picked up `tests/dashboard.spec.ts`, failing with `Playwright Test did not expect test.beforeAll() to be called here`.
   - **Fix:** Added `exclude: ['tests/**', 'node_modules/**', 'dist/**']` in `web/vitest.config.ts`.
3. **Playwright `webServer` wiped `test-results/` before launching the server binary (`web/playwright.config.ts`)**
   - **Fix:** Moved the E2E server binary to `bin/cachex-server-e2e.exe` (already `.gitignore`d) and isolated test data in `web/e2e-data/` (added to `.gitignore`).

## Verification Results

Verified on **Windows (`windows/amd64`)**, **Go `go1.27.5`**, **GCC `16.2.0`**, **Node `v26.15.0`**, and **`@playwright/test 1.66.1`** using pre-installed browser binaries (`chromium-1259`, `firefox-1586`, `webkit-2405`).

| Check | Status | Details |
| :--- | :--- | :--- |
| Playwright `chromium` | **Passed (4.4s)** | Zero console errors; auth, RBAC, CSRF, SSE, Key Explorer CRUD, Radix confirm dialog, persistence snapshot, 6 viewports (`320`–`1920px`), reduced motion, logout. |
| Playwright `firefox` | **Passed (6.9s)** | Zero console errors; full suite passed. |
| Playwright `webkit` | **Passed (3.6s)** | Zero console errors; full suite passed. |
| `web`: `npm run typecheck` | **Passed (exit 0)** | Zero TypeScript errors. |
| `web`: `npm run lint` | **Passed (exit 0)** | Zero ESLint errors. |
| `web`: `npm test` (Vitest) | **Passed (exit 0)** | `src/api.test.ts` (2/2 tests passed). |
| `web`: `npm run build` | **Passed (exit 0)** | Production bundle built cleanly. |
| `go fmt ./...` / `go vet ./...` / `go build ./...` | **Passed (exit 0)** | Clean across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 11 test packages passed. |
| `go test -race -count=1 ./internal/mgmt ./internal/security ./internal/server` | **Passed (exit 0)** | Zero data races detected. |

## Screenshots Captured (`docs/screenshots/`)

- Desktop (`1440×900`): `desktop-login.png`, `desktop-overview.png`, `desktop-keys.png`, `desktop-terminal.png`, `desktop-performance.png`, `desktop-memory.png`, `desktop-persistence.png`, `desktop-clients.png`, `desktop-security.png`, `desktop-settings.png`, `desktop-replication.png`
- Mobile (`375×812`): `mobile-overview.png`, `mobile-nav.png`

## Remaining Limitations

- **Collection editing in UI:** String keys support full UI create/update/delete; non-string collections (`list`, `hash`, `set`, `zset`) are inspected in Key Explorer and mutated via the Command Terminal.
- **Bundle chunk size:** Vite warns that `dist/assets/index-*.js` is ~1.7 MB minified (ECharts + xterm.js).
- **Playwright executable pinning:** `web/playwright.config.ts` auto-detects the pre-installed browser revisions (`chromium-1259`, `firefox-1586`, `webkit-2405`) to avoid redownloading binaries on this host.
- **Replication:** Intentionally unavailable until Phase 11.

## Status

**Phase 09C Status: Complete.**

No replication, unrelated features, or Phase 10 work was started. Stopped after Phase 09C as requested.
