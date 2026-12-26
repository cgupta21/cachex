# CACHEX Phase 13 Report — Official v1.0.0 Release

**Date:** 2026-12-26
**Release:** [`v1.0.0`](https://github.com/cgupta21/cachex/releases/tag/v1.0.0)
**Tagged commit:** `c0b0583` (`chore(release): prepare CACHEX v1.0.0 metadata and changelog`)
**Repository:** `https://github.com/cgupta21/cachex` (**visibility:** `PRIVATE`, **default branch:** `main`)
**CI Run:** [`51988716649`](https://github.com/cgupta21/cachex/actions/runs/51988716649) — **4/4 jobs PASSED**

---

## 1. Pre-Release Checks

- **Branch sync:** Confirmed local `main` and `origin/main` matched at `ac027ac84d24d99b83c4b7bde60ffc68a0954e18`.
- **Diff since CI-approved `e6cb43f`:** Documentation-only (`docs/PHASE-12C-REPORT.md`, 1 file changed).
- **TLS key permission policy:** Confirmed `chmod 644` in [`.github/workflows/ci.yml`](file:///c:/CG_PROJECT/CACHEX/.github/workflows/ci.yml) applies strictly to ephemeral CI-only test certificates deleted in `if: always()`. Documented in both [`README.md`](file:///c:/CG_PROJECT/CACHEX/README.md) and [`CHANGELOG.md`](file:///c:/CG_PROJECT/CACHEX/CHANGELOG.md) that production private keys must remain mode `0600` owned by the `cachex` container user.

---

## 2. Release Metadata & Documentation

- [`internal/server/info.go`](file:///c:/CG_PROJECT/CACHEX/internal/server/info.go): `cachex_version:1.0.0`, `phase:13`.
- [`web/package.json`](file:///c:/CG_PROJECT/CACHEX/web/package.json): `"version": "1.0.0"`.
- [`README.md`](file:///c:/CG_PROJECT/CACHEX/README.md): Updated title to `CACHEX v1.0.0`, added `CHANGELOG.md` and Phase 12C/13 links, and added production TLS private-key permission guidance.
- [`CHANGELOG.md`](file:///c:/CG_PROJECT/CACHEX/CHANGELOG.md): Created with verified features, benchmark conditions, measured highlights, and known limitations.
- Zero new features added; license policy and private repository visibility preserved.

---

## 3. Final Release Candidate CI Results — Run [`51988716649`](https://github.com/cgupta21/cachex/actions/runs/51988716649)

| Job | Result | Duration |
| --- | --- | ---: |
| `Go (ubuntu-latest)` (`gofmt`, `vet`, `-race -count=1 -cover`, `build`) | **PASSED** | `1m43s` |
| `Go (windows-latest)` (`gofmt`, `vet`, `-race -count=1 -cover`, `build`) | **PASSED** | `2m51s` |
| `Frontend & Playwright E2E` (`typecheck`, `lint`, `test`, `build`, Chromium/Firefox/WebKit) | **PASSED** | `2m21s` |
| `Docker, Persistence Recovery & redis-cli Interop` (image build, Compose validation, standalone restart persistence, `redis-cli` interop, primary-replica TLS + `READONLY` + replica restart recovery) | **PASSED** | `1m17s` |

---

## 4. Tag & Published Release Verification

- **Annotated tag:** `v1.0.0` pushed to `origin` (`c0b0583`).
- **GitHub Release:** `CACHEX v1.0.0` (`tagName: v1.0.0`, `isDraft: false`, `isPrerelease: false`, `targetCommitish: main`) at `https://github.com/cgupta21/cachex/releases/tag/v1.0.0`.
- **Repository state:** `visibility: PRIVATE`, `defaultBranchRef: main`.
- **No public deployment** performed.

---

## 5. Non-Blocking Maintenance Notes

- GitHub Actions logs note Node.js 20 deprecation warnings for `actions/checkout@v4`, `actions/setup-go@v5`, and `actions/setup-node@v4` (scheduled for upgrade in a future maintenance release).
