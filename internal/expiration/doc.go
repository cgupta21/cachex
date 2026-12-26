// Package expiration manages key time-to-live (TTL) tracking, passive
// expiration checks, and active background expiration sweeps.
//
// Phase 01 establishes this package boundary only; expiration logic is deferred
// to a later phase.
package expiration
