import { useMemo } from 'react'
import { formatBytes } from '../api'
import { Chart } from '../components/Chart'
import type { TelemetryPoint } from '../types'

interface OverviewPageProps {
  history: TelemetryPoint[]
  latest: TelemetryPoint | null
}

function KPI({ label, value, accent }: { label: string; value: string; accent?: string }) {
  return (
    <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] px-4 py-3">
      <div className="text-[11px] uppercase tracking-wider text-[#8FA0AE]">{label}</div>
      <div className={`mt-1 text-xl font-semibold font-mono-data ${accent ?? 'text-[#E9EDF0]'}`}>{value}</div>
    </div>
  )
}

export function OverviewPage({ history, latest }: OverviewPageProps) {
  const memOption = useMemo(
    () => ({
      backgroundColor: 'transparent',
      grid: { left: 48, right: 16, top: 20, bottom: 24 },
      tooltip: { trigger: 'axis' as const },
      xAxis: {
        type: 'category' as const,
        data: history.map((p) => new Date(p.timestamp).toLocaleTimeString()),
        axisLabel: { color: '#8FA0AE', fontSize: 10 },
        axisLine: { lineStyle: { color: '#24303A' } },
      },
      yAxis: {
        type: 'value' as const,
        axisLabel: { color: '#8FA0AE', fontSize: 10 },
        splitLine: { lineStyle: { color: '#1F2A33' } },
      },
      series: [
        {
          name: 'Logical Bytes',
          type: 'line' as const,
          smooth: false,
          showSymbol: false,
          lineStyle: { color: '#46E6B0', width: 2 },
          data: history.map((p) => p.logical_used_bytes),
        },
      ],
    }),
    [history],
  )

  const hitsOption = useMemo(
    () => ({
      backgroundColor: 'transparent',
      grid: { left: 48, right: 16, top: 20, bottom: 24 },
      tooltip: { trigger: 'axis' as const },
      legend: { top: 0, textStyle: { color: '#8FA0AE', fontSize: 10 } },
      xAxis: {
        type: 'category' as const,
        data: history.map((p) => new Date(p.timestamp).toLocaleTimeString()),
        axisLabel: { color: '#8FA0AE', fontSize: 10 },
        axisLine: { lineStyle: { color: '#24303A' } },
      },
      yAxis: {
        type: 'value' as const,
        axisLabel: { color: '#8FA0AE', fontSize: 10 },
        splitLine: { lineStyle: { color: '#1F2A33' } },
      },
      series: [
        {
          name: 'Hits',
          type: 'line' as const,
          showSymbol: false,
          lineStyle: { color: '#46E6B0', width: 2 },
          data: history.map((p) => p.cache_hits),
        },
        {
          name: 'Misses',
          type: 'line' as const,
          showSymbol: false,
          lineStyle: { color: '#F2B84B', width: 2 },
          data: history.map((p) => p.cache_misses),
        },
      ],
    }),
    [history],
  )

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <KPI label="Total Keys" value={String(latest?.keys ?? 0)} accent="text-[#46E6B0]" />
        <KPI label="Logical Memory" value={formatBytes(latest?.logical_used_bytes ?? 0)} />
        <KPI label="Connected Clients" value={String(latest?.connected_clients ?? 0)} />
        <KPI
          label="Auth Failures"
          value={String(latest?.auth_failures ?? 0)}
          accent={(latest?.auth_failures ?? 0) > 0 ? 'text-[#F2B84B]' : 'text-[#E9EDF0]'}
        />
      </div>

      <div className="grid grid-cols-1 xl:grid-cols-2 gap-3">
        <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4">
          <div className="text-xs font-medium text-[#E9EDF0] mb-2">Logical Memory Usage (bytes)</div>
          <Chart option={memOption} />
        </div>
        <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4">
          <div className="text-xs font-medium text-[#E9EDF0] mb-2">Cache Hits vs Misses</div>
          <Chart option={hitsOption} />
        </div>
      </div>

      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <KPI label="Expired Keys" value={String(latest?.expired_keys ?? 0)} />
        <KPI label="Evicted Keys" value={String(latest?.evicted_keys ?? 0)} />
        <KPI label="Expiration Heap" value={String(latest?.expires_heap ?? 0)} />
        <KPI label="Uptime" value={`${latest?.uptime_seconds ?? 0}s`} />
      </div>
    </div>
  )
}
