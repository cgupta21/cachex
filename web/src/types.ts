export type Role = 'admin' | 'readwrite' | 'readonly'

export interface UserInfo {
  username: string
  role: Role
}

export interface TelemetryPoint {
  timestamp: number
  uptime_seconds: number
  keys: number
  expires_heap: number
  connected_clients: number
  logical_used_bytes: number
  cache_hits: number
  cache_misses: number
  expired_keys: number
  evicted_keys: number
  auth_failures: number
  cache_hit_ratio?: number
  total_ops?: number
  latency_p50_us?: number
  latency_p95_us?: number
  latency_p99_us?: number
  latency_p999_us?: number
}

export interface KeySummary {
  key: string
  type: 'string' | 'list' | 'hash' | 'set' | 'zset' | 'none'
  ttl_ms: number
}

export interface KeyDetail extends KeySummary {
  value: unknown
}

export interface MemoryInfo {
  logical_used_bytes: number
  max_memory_bytes: number
  eviction_policy: string
  evicted_keys: number
  expired_keys: number
  go_heap_alloc_bytes: number
  go_sys_bytes: number
}

export interface PersistenceInfo {
  aof_enabled: boolean
  aof_fsync: string
  snapshot_enabled: boolean
  last_save_time: number
  persistence_error_latched: boolean
}

export interface SecurityInfo {
  auth_enabled: boolean
  tls_enabled: boolean
  loopback_only: boolean
  auth_failures: number
  acl?: string[]
}

export interface ConfigInfo {
  host: string
  port: number
  mgmt_enabled: boolean
  mgmt_host: string
  mgmt_port: number
  log_level: string
  log_format: string
  max_connections: number
  max_memory_bytes: number
  eviction_policy: string
  aof_enabled: boolean
  aof_fsync: string
  snapshot_enabled: boolean
  tls_enabled: boolean
  auth_enabled: boolean
  max_requests_per_sec: number
  max_tx_queue_bytes: number
  max_response_bytes: number
  max_subscriptions: number
}

export interface ReplicaInfo {
  id: string
  addr: string
  state: string
  offset: number
  lag: number
  connected_unix: number
  last_ack_unix: number
}

export interface ReplicationStatus {
  role: 'primary' | 'replica' | string
  run_id: string
  master_repl_offset: number
  backlog_first_offset: number
  backlog_size: number
  backlog_bytes: number
  backlog_max_bytes: number
  connected_replicas: ReplicaInfo[]
  primary_addr: string
  primary_run_id: string
  link_status: string
  sync_state: string
  sync_progress: number
  repl_offset: number
  primary_offset: number
  lag: number
  full_syncs: number
  partial_syncs: number
  reconnects: number
  last_sync_unix: number
  last_error?: string
}

export type PageId =
  | 'overview'
  | 'keys'
  | 'terminal'
  | 'performance'
  | 'memory'
  | 'persistence'
  | 'clients'
  | 'security'
  | 'settings'
  | 'replication'
