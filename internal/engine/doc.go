// Package engine implements the CACHEX command registry, typed results,
// structured errors, and core Phase 02 database commands.
//
// Command execution is decoupled from any wire protocol (such as RESP2) and
// delegates all state access to the storage.Store interface.
package engine
