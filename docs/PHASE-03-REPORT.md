# CACHEX — Phase 03 Report

## Summary

Phase 03 implements the binary-safe RESP2 wire protocol (`internal/protocol`), a loopback-restricted concurrent TCP server integrated with the existing database engine and graceful shutdown lifecycle (`internal/server`, `cmd/cachex-server`), and an interactive/single-command CLI (`cmd/cachex-cli`). All code uses only the Go standard library and preserves all Phase 01 and Phase 02 behavior.

## Implemented Changes

- **Configuration (`internal/config/config.go`)**
  - Added defaults, JSON fields, `CACHEX_*` environment overrides, and positive-bound validation for:
    - `max_connections` (`CACHEX_MAX_CONNECTIONS`, default `128`)
    - `read_timeout` (`CACHEX_READ_TIMEOUT`, default `30s`)
    - `write_timeout` (`CACHEX_WRITE_TIMEOUT`, default `10s`)
    - `max_request_bytes` (`CACHEX_MAX_REQUEST_BYTES`, default `1048576` / 1 MiB)
    - `max_bulk_bytes` (`CACHEX_MAX_BULK_BYTES`, default `524288` / 512 KiB)
    - `max_array_elements` (`CACHEX_MAX_ARRAY_ELEMENTS`, default `1024`)
    - `max_nesting_depth` (`CACHEX_MAX_NESTING_DEPTH`, default `8`)
  - Kept `DefaultHost` (`127.0.0.1`) and `DefaultPort` (`6380`) unchanged and preserved full compatibility with existing `configs/cachex.json` and Phase 01 config tests.
- **RESP2 Protocol (`internal/protocol`)**
  - `doc.go`: Updated package documentation for Phase 03.
  - `types.go`: Defined `Type` (`+`, `-`, `:`, `$`, `*`), `Value` constructors (`SimpleString`, `ErrorValue`, `Integer`, `BulkString`, `NullBulkString`, `Array`, `NullArray`), `Limits` / `DefaultLimits()`, sentinel errors, and structured `*ProtocolError`.
  - `reader.go`: Implemented `Reader` (`ReadValue`, `ReadCommand`, `Buffered`) supporting fragmented reads, pipelined commands, strict CRLF line endings, strict lengths/integers, binary-safe bulk payloads, and pre-allocation enforcement of `MaxRequestBytes`, `MaxBulkBytes`, `MaxArrayElements`, `MaxNestingDepth`, and impossible array element counts (`count * 3 > remaining`).
  - `writer.go`: Implemented `Writer` (`WriteValue`, `WriteCommand`, `Flush`) with CRLF injection protection for simple strings and errors.
  - Zero dependency on `internal/engine` or `internal/storage`.
- **TCP Server & Result Mapping (`internal/server`, `cmd/cachex-server`)**
  - `doc.go`: Updated package documentation.
  - `resp.go`: Added `ResultToValue` and `ErrorToValue` mapping `engine.Result` and `*engine.CommandError` to RESP2 frames (`WRONGTYPE ` prefix for `CodeWrongType`, `ERR ` prefix otherwise) with CR/LF sanitization.
  - `tcp.go`: Implemented `TCPServer` as a `Component` integrated with `Lifecycle`:
    - Enforces loopback-only binding (`ensureLoopbackHost`) until authentication is implemented.
    - Handles concurrent clients in goroutines while executing commands sequentially per connection to preserve order.
    - Supports pipelined responses (flushing when `reader.Buffered() == 0`).
    - Enforces `MaxConnections` (responding with `-ERR max number of clients reached`), per-command `ReadTimeout`/`WriteTimeout`, isolated client cleanup on malformed frames/limits, and coordinated graceful shutdown with connection draining.
  - `cmd/cachex-server/main.go`: Wired `storage.NewMemoryStore()`, `engine.NewEngine(store)`, and `server.NewTCPServer(cfg, logger, eng)` into `server.NewLifecycle`.
- **CLI (`cmd/cachex-cli`)**
  - `client.go`: Implemented `executeOnce` (single-command mode), `runInteractive` (REPL with prompt, `quit`/`exit`, EOF handling), `splitArgs` (single/double quotes and `\n`, `\r`, `\t`, `\\`, `\"`, `\'`, `\xHH` escapes), and `formatValue` (readable Redis-like output).
  - `main.go`: Preserved `-config`, `-host`, and `-port` flags; routes positional args to single-command execution and no positional args to interactive mode.
- **Tests, Fuzz Tests & Benchmarks**
  - `internal/protocol/protocol_test.go`: Round-trip tests for all RESP2 types, byte-by-byte fragmented reads, pipelining, malformed inputs, invalid command frames, pre-allocation limit checks, CRLF writer guard, `FuzzReadValue`, `FuzzBulkRoundTrip`, and 3 benchmarks.
  - `internal/server/tcp_test.go`: Result/error mapping, loopback restriction, all-command binary-safe TCP integration, fragmented and pipelined TCP tests, connection limit rejection, malformed-peer isolation, concurrent client `INCR` consistency, and 2 TCP benchmarks.
  - `cmd/cachex-cli/client_test.go`: `splitArgs`, `formatValue`, single-command execution, and interactive REPL tests against a live local `TCPServer`.
- **Documentation**
  - Updated `docs/ARCHITECTURE.md` with Phase 03 component statuses, dependency graph, and deferred scope.

## Verification Results

Verified with **Go `go1.27.5 windows/amd64`**, **GCC `16.2.0`** (`C:\msys64\ucrt64\bin`), and **`CGO_ENABLED=1`** (race test run outside the sandbox so `gcc.exe` was accessible; all other checks run inside the sandbox).

| Check | Status | Details |
| :--- | :--- | :--- |
| `go fmt ./...` | **Passed (exit 0)** | All Go files properly formatted. |
| `go vet ./...` | **Passed (exit 0)** | Zero diagnostics across all packages. |
| `go test -count=1 ./...` | **Passed (exit 0)** | All 6 packages with tests passed (`cachex-cli`, `config`, `engine`, `protocol`, `server`, `storage`). |
| `go test -race -count=1 ./...` | **Passed (exit 0)** | All 6 packages with tests passed with zero data races detected. |
| `go test -cover ./...` | **Passed (exit 0)** | `storage`: **96.4%**, `engine`: **87.7%**, `server`: **84.0%**, `protocol`: **82.3%**, `config`: **74.6%**, `cmd/cachex-cli`: **67.7%**. |
| `go build ./...` | **Passed (exit 0)** | All packages and binaries compile cleanly. |
| `FuzzReadValue` (`-fuzztime=2s`) | **Passed (exit 0)** | `162,595` execs (`54,191/sec`), 24 new interesting inputs, 0 failures. |
| `FuzzBulkRoundTrip` (`-fuzztime=2s`) | **Passed (exit 0)** | `108,163` execs (`35,840/sec`), 3 new interesting inputs, 0 failures. |
| `redis-cli` interoperability | **Skipped (env limitation)** | `redis-cli` is not installed on this machine. |

### Bounded Benchmarks (`-bench=. -benchmem -benchtime=200ms -run=^$`)

CPU: `AMD Ryzen 7 7445HS w/ Radeon 740M Graphics` (`windows/amd64`)

| Benchmark | Iterations | Latency | Bytes/op | Allocs/op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkReadCommand-12` | 135,872 | 1,944 ns/op | 4,720 B/op | 17 allocs/op |
| `BenchmarkWriteValue-12` | 7,577,694 | 28.88 ns/op | 0 B/op | 0 allocs/op |
| `BenchmarkRoundTripSet-12` | 139,287 | 2,508 ns/op | 4,992 B/op | 18 allocs/op |
| `BenchmarkTCPPing-12` | 3,526 | 66,364 ns/op | 272 B/op | 11 allocs/op |
| `BenchmarkTCPSetGet-12` | 1,756 | 145,702 ns/op | 1,376 B/op | 39 allocs/op |

## Architecture Decisions & Limitations

- **Loopback-only listener:** `TCPServer.Start` rejects non-loopback addresses (`0.0.0.0`, `::`, LAN/public IPs) with `ErrNonLoopbackHost` until authentication is implemented. `config.Validate()` intentionally still accepts valid IP/host syntax so Phase 01 tests remain intact.
- **Standalone `internal/protocol`:** Protocol parsing/encoding has zero dependency on `internal/engine` or `internal/storage`; mapping between `engine.Result`/errors and RESP2 lives in `internal/server/resp.go`.
- **Single-line pipeline batching:** Commands flush immediately when `reader.Buffered() == 0`, preserving strict response ordering and low latency for interactive requests while batching buffered pipelines.
- **Zero-allocation writer path:** `BenchmarkWriteValue-12` encodes bulk strings with `0 B/op` and `0 allocs/op`.

## Status & Next Steps

**Phase 03 Status: Complete** (with `redis-cli` interoperability noted as skipped because `redis-cli` is not installed).

No TTL expiration, eviction, persistence, replication, or frontend was implemented. Stopped after Phase 03 as requested.
