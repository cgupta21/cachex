import { useEffect, useState } from 'react'
import { Save, Lock, AlertTriangle } from 'lucide-react'
import { apiRequest, formatBytes } from '../api'
import type { ConfigInfo, MemoryInfo, PersistenceInfo, ReplicationStatus, Role, SecurityInfo, TelemetryPoint } from '../types'

function KVRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-center justify-between py-2 border-b border-[#24303A]/60 text-xs">
      <span className="text-[#8FA0AE]">{label}</span>
      <span className="font-mono-data text-[#E9EDF0]">{value}</span>
    </div>
  )
}

export function PerformancePage({ latest }: { latest: TelemetryPoint | null }) {
  const ratio = ((latest?.cache_hit_ratio ?? 0) * 100).toFixed(1)
  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4 max-w-2xl">
      <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE] mb-3">
        Live Engine Telemetry &amp; Latency Percentiles
      </h2>
      <KVRow label="Uptime" value={`${latest?.uptime_seconds ?? 0} s`} />
      <KVRow label="Total Operations" value={String(latest?.total_ops ?? 0)} />
      <KVRow label="Cache Hit Ratio" value={`${ratio}%`} />
      <KVRow label="Cache Hits" value={String(latest?.cache_hits ?? 0)} />
      <KVRow label="Cache Misses" value={String(latest?.cache_misses ?? 0)} />
      <KVRow label="Latency P50" value={`${(latest?.latency_p50_us ?? 0).toFixed(1)} µs`} />
      <KVRow label="Latency P95" value={`${(latest?.latency_p95_us ?? 0).toFixed(1)} µs`} />
      <KVRow label="Latency P99" value={`${(latest?.latency_p99_us ?? 0).toFixed(1)} µs`} />
      <KVRow label="Latency P99.9" value={`${(latest?.latency_p999_us ?? 0).toFixed(1)} µs`} />
      <KVRow label="Keys" value={String(latest?.keys ?? 0)} />
      <KVRow label="Expiration Heap Entries" value={String(latest?.expires_heap ?? 0)} />
      <KVRow label="Expired Keys" value={String(latest?.expired_keys ?? 0)} />
      <KVRow label="Evicted Keys" value={String(latest?.evicted_keys ?? 0)} />
    </div>
  )
}

export function MemoryPage() {
  const [data, setData] = useState<MemoryInfo | null>(null)
  useEffect(() => {
    void apiRequest<MemoryInfo>('/api/v1/memory').then(setData).catch(() => {})
  }, [])
  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4 max-w-2xl">
      <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE] mb-3">Memory & Eviction</h2>
      <KVRow label="Logical Memory Used" value={formatBytes(data?.logical_used_bytes ?? 0)} />
      <KVRow label="Max Memory Limit" value={data?.max_memory_bytes ? formatBytes(data.max_memory_bytes) : 'unlimited'} />
      <KVRow label="Eviction Policy" value={data?.eviction_policy ?? '-'} />
      <KVRow label="Evicted Keys" value={String(data?.evicted_keys ?? 0)} />
      <KVRow label="Expired Keys" value={String(data?.expired_keys ?? 0)} />
      <KVRow label="Go Heap Alloc (runtime)" value={formatBytes(data?.go_heap_alloc_bytes ?? 0)} />
      <KVRow label="Go Sys Bytes (runtime)" value={formatBytes(data?.go_sys_bytes ?? 0)} />
    </div>
  )
}

export function PersistencePage({ role }: { role: Role }) {
  const [data, setData] = useState<PersistenceInfo | null>(null)
  const [msg, setMsg] = useState('')
  const load = () => void apiRequest<PersistenceInfo>('/api/v1/persistence').then(setData).catch(() => {})
  useEffect(load, [])

  async function triggerSnapshot() {
    setMsg('')
    try {
      await apiRequest('/api/v1/persistence/snapshot', { method: 'POST' })
      setMsg('Snapshot saved successfully.')
      load()
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Snapshot failed')
    }
  }

  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4 max-w-2xl space-y-3">
      <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE]">Persistence Status</h2>
      <KVRow label="AOF Enabled" value={String(data?.aof_enabled ?? false)} />
      <KVRow label="AOF Fsync Policy" value={data?.aof_fsync ?? '-'} />
      <KVRow label="Snapshot Enabled" value={String(data?.snapshot_enabled ?? false)} />
      <KVRow label="Last Save Unix" value={String(data?.last_save_time ?? 0)} />
      <KVRow label="Persistence Error Latched" value={String(data?.persistence_error_latched ?? false)} />
      {role === 'admin' && (
        <button
          type="button"
          onClick={() => void triggerSnapshot()}
          className="px-3 py-1.5 text-xs font-medium rounded-[4px] bg-[#46E6B0] text-[#0C1013] flex items-center gap-1.5"
        >
          <Save className="w-3.5 h-3.5" /> Save Snapshot Now
        </button>
      )}
      {msg && <p className="text-xs font-mono-data text-[#F2B84B]">{msg}</p>}
    </div>
  )
}

export function ClientsPage() {
  const [data, setData] = useState<{ connected_clients: number; max_connections: number } | null>(null)
  useEffect(() => {
    void apiRequest<{ connected_clients: number; max_connections: number }>('/api/v1/clients').then(setData).catch(() => {})
  }, [])
  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4 max-w-2xl">
      <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE] mb-3">Client Connections</h2>
      <KVRow label="Connected Clients" value={String(data?.connected_clients ?? 0)} />
      <KVRow label="Max Connections" value={String(data?.max_connections ?? 0)} />
    </div>
  )
}

export function SecurityPage() {
  const [data, setData] = useState<SecurityInfo | null>(null)
  useEffect(() => {
    void apiRequest<SecurityInfo>('/api/v1/security').then(setData).catch(() => {})
  }, [])
  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4 max-w-2xl space-y-3">
      <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE] flex items-center gap-2">
        <Lock className="w-3.5 h-3.5 text-[#46E6B0]" /> Security Status
      </h2>
      <KVRow label="Authentication Enabled" value={String(data?.auth_enabled ?? false)} />
      <KVRow label="TLS Enabled" value={String(data?.tls_enabled ?? false)} />
      <KVRow label="Loopback Only" value={String(data?.loopback_only ?? true)} />
      <KVRow label="Auth Failures" value={String(data?.auth_failures ?? 0)} />
      {data?.acl && (
        <div>
          <div className="text-[11px] uppercase tracking-wider text-[#8FA0AE] mb-1">Redacted ACL</div>
          <ul className="bg-[#0C1013] border border-[#24303A] rounded-[4px] p-2.5 text-xs font-mono-data space-y-1">
            {data.acl.map((entry) => (
              <li key={entry}>{entry}</li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}

export function SettingsPage() {
  const [cfg, setCfg] = useState<ConfigInfo | null>(null)
  useEffect(() => {
    void apiRequest<ConfigInfo>('/api/v1/config').then(setCfg).catch(() => {})
  }, [])
  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4 max-w-2xl">
      <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE] mb-3">
        Active Configuration (Redacted)
      </h2>
      {cfg &&
        Object.entries(cfg).map(([k, v]) => <KVRow key={k} label={k} value={String(v)} />)}
    </div>
  )
}

export function ReplicationPage() {
  const [status, setStatus] = useState<ReplicationStatus | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    const load = () => {
      void apiRequest<ReplicationStatus>('/api/v1/replication')
        .then((data) => {
          if (active) {
            setStatus(data)
            setError(null)
          }
        })
        .catch((err: unknown) => {
          if (active) {
            setError(err instanceof Error ? err.message : 'Failed to load replication status')
          }
        })
    }
    load()
    const id = window.setInterval(load, 2000)
    return () => {
      active = false
      window.clearInterval(id)
    }
  }, [])

  if (error) {
    return (
      <div className="bg-[#151C22] border border-[#F2B84B]/40 rounded-[4px] p-4 max-w-xl flex items-start gap-3">
        <AlertTriangle className="w-5 h-5 text-[#F2B84B] shrink-0 mt-0.5" />
        <div className="text-xs text-[#E9EDF0]">{error}</div>
      </div>
    )
  }

  const isReplica = status?.role === 'replica'
  const backlogPct =
    status && status.backlog_max_bytes > 0
      ? Math.min(100, Math.round((status.backlog_bytes / status.backlog_max_bytes) * 100))
      : 0

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4">
          <div className="flex items-center justify-between mb-3">
            <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE]">
              Topology & Role
            </h2>
            <span
              className={`px-2 py-0.5 text-[11px] font-mono rounded-[4px] border ${
                isReplica
                  ? 'border-[#F2B84B]/40 text-[#F2B84B] bg-[#F2B84B]/10'
                  : 'border-[#46E6B0]/40 text-[#46E6B0] bg-[#46E6B0]/10'
              }`}
            >
              {(status?.role ?? 'primary').toUpperCase()}
            </span>
          </div>
          {status && (
            <>
              <KVRow label="Run ID" value={status.run_id || '—'} />
              <KVRow label="Master Offset" value={status.master_repl_offset.toLocaleString()} />
              <KVRow label="Connected Replicas" value={String(status.connected_replicas.length)} />
              <KVRow
                label="Backlog Usage"
                value={`${status.backlog_bytes.toLocaleString()} / ${status.backlog_max_bytes.toLocaleString()} B (${backlogPct}%)`}
              />
              <KVRow label="Backlog Entries" value={String(status.backlog_size)} />
              <KVRow label="Backlog First Offset" value={status.backlog_first_offset.toLocaleString()} />
            </>
          )}
        </div>

        <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4">
          <div className="flex items-center justify-between mb-3">
            <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE]">
              Synchronization & Lag
            </h2>
            <span className="text-[11px] font-mono text-[#46E6B0]">
              {status ? status.sync_state.toUpperCase() : '—'}
            </span>
          </div>
          {status && (
            <>
              <KVRow label="Primary Address" value={status.primary_addr || 'none (self)'} />
              <KVRow label="Link Status" value={status.link_status} />
              <KVRow label="Sync Progress" value={`${status.sync_progress}%`} />
              <KVRow label="Replica Offset" value={status.repl_offset.toLocaleString()} />
              <KVRow label="Primary Offset" value={status.primary_offset.toLocaleString()} />
              <KVRow label="Replication Lag" value={`${status.lag.toLocaleString()} ops`} />
              <KVRow label="Full / Partial Syncs" value={`${status.full_syncs} / ${status.partial_syncs}`} />
              <KVRow label="Reconnects" value={String(status.reconnects)} />
              {status.last_error && <KVRow label="Last Error" value={status.last_error} />}
            </>
          )}
        </div>
      </div>

      <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4">
        <h2 className="text-xs font-semibold uppercase tracking-wider text-[#8FA0AE] mb-3">
          Connected Replicas
        </h2>
        {!status || status.connected_replicas.length === 0 ? (
          <p className="text-xs text-[#8FA0AE]">No replicas currently connected to this node.</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-xs font-mono">
              <thead>
                <tr className="text-left text-[#8FA0AE] border-b border-[#24303A]">
                  <th className="py-1.5 pr-3">ID</th>
                  <th className="py-1.5 pr-3">Address</th>
                  <th className="py-1.5 pr-3">State</th>
                  <th className="py-1.5 pr-3">Offset</th>
                  <th className="py-1.5 pr-3">Lag</th>
                  <th className="py-1.5">Last ACK</th>
                </tr>
              </thead>
              <tbody>
                {status.connected_replicas.map((rep) => (
                  <tr key={rep.id} className="border-b border-[#24303A]/50 text-[#E9EDF0]">
                    <td className="py-1.5 pr-3 text-[#46E6B0]">{rep.id}</td>
                    <td className="py-1.5 pr-3">{rep.addr}</td>
                    <td className="py-1.5 pr-3">{rep.state}</td>
                    <td className="py-1.5 pr-3">{rep.offset.toLocaleString()}</td>
                    <td className="py-1.5 pr-3">{rep.lag.toLocaleString()}</td>
                    <td className="py-1.5">
                      {rep.last_ack_unix ? new Date(rep.last_ack_unix * 1000).toLocaleTimeString() : '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}
