// Package protocol implements a binary-safe RESP2 parser and encoder from
// scratch using only the Go standard library.
//
// It supports simple strings (+), errors (-), integers (:), bulk strings ($),
// null bulk strings ($-1), arrays (*), and null arrays (*-1), while enforcing
// configurable request, bulk-string, array, and nesting limits before
// allocation. This package has no dependency on internal/engine or
// internal/storage.
package protocol
