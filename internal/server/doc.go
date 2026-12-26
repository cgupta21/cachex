// Package server manages the CACHEX process lifecycle and loopback-restricted
// TCP server integrating internal/protocol with internal/engine.
//
// Each client connection runs in its own goroutine, executing commands
// sequentially to preserve request and response ordering, with configurable
// connection limits, read/write deadlines, RESP2 limits, and graceful shutdown.
package server
