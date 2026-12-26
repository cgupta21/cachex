// Package replication implements authenticated, TLS-capable primary-replica
// replication with consistent initial snapshot synchronization, ordered
// incremental mutation streaming, bounded backlog partial resync, and
// automatic reconnection with full-resync fallback.
package replication

import (
	"crypto/tls"
	"log/slog"
	"time"
)

// Role identifies the node's replication role.
type Role string

const (
	// RolePrimary accepts client writes and streams mutations to replicas.
	RolePrimary Role = "primary"
	// RoleReplica follows a primary read-only and never independently mutates
	// authoritative state via expiration or eviction.
	RoleReplica Role = "replica"
)

// SyncState describes the lifecycle state of a replica synchronization link.
type SyncState string

const (
	SyncDisconnected SyncState = "disconnected"
	SyncConnecting   SyncState = "connecting"
	SyncHandshake    SyncState = "handshake"
	SyncFull         SyncState = "full_sync"
	SyncPartial      SyncState = "partial_sync"
	SyncStreaming    SyncState = "streaming"
)

const (
	DefaultBacklogBytes      = 4 << 20 // 4 MiB
	DefaultBacklogMaxEntries = 4096
	DefaultReconnectInterval = 1 * time.Second
	DefaultHeartbeatInterval = 1 * time.Second
	DefaultSubscriberQueue   = 1024
	DefaultMaxRecordBytes    = 4 << 20
	DefaultMaxSnapshotBytes  = 64 << 20 // 64 MiB safety cap per full sync
)

// Options configures a replication Manager.
type Options struct {
	Role              Role
	PrimaryAddr       string
	AuthUsername      string
	AuthPassword      string
	TLSEnabled        bool
	TLSConfig         *tls.Config
	BacklogBytes      int
	BacklogMaxEntries int
	ReconnectInterval time.Duration
	HeartbeatInterval time.Duration
	MaxRecordBytes    int
	MaxSnapshotBytes  int
	Logger            *slog.Logger
}

// ReplicaInfo reports live status for one connected replica as seen by a primary.
type ReplicaInfo struct {
	ID            string `json:"id"`
	Addr          string `json:"addr"`
	State         string `json:"state"`
	Offset        uint64 `json:"offset"`
	Lag           uint64 `json:"lag"`
	ConnectedUnix int64  `json:"connected_unix"`
	LastAckUnix   int64  `json:"last_ack_unix"`
}

// Status is a point-in-time snapshot exposed to ROLE, INFO Replication, and
// the HTTP management dashboard.
type Status struct {
	Role               string        `json:"role"`
	RunID              string        `json:"run_id"`
	MasterReplOffset   uint64        `json:"master_repl_offset"`
	BacklogFirstOffset uint64        `json:"backlog_first_offset"`
	BacklogSize        int           `json:"backlog_size"`
	BacklogBytes       int           `json:"backlog_bytes"`
	BacklogMaxBytes    int           `json:"backlog_max_bytes"`
	ConnectedReplicas  []ReplicaInfo `json:"connected_replicas"`

	// Replica-specific fields.
	PrimaryAddr   string `json:"primary_addr"`
	PrimaryRunID  string `json:"primary_run_id"`
	LinkStatus    string `json:"link_status"`
	SyncState     string `json:"sync_state"`
	SyncProgress  int    `json:"sync_progress"`
	ReplOffset    uint64 `json:"repl_offset"`
	PrimaryOffset uint64 `json:"primary_offset"`
	Lag           uint64 `json:"lag"`
	FullSyncs     int64  `json:"full_syncs"`
	PartialSyncs  int64  `json:"partial_syncs"`
	Reconnects    int64  `json:"reconnects"`
	LastSyncUnix  int64  `json:"last_sync_unix"`
	LastError     string `json:"last_error,omitempty"`
}
