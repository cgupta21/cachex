import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  useReactTable,
  getCoreRowModel,
  flexRender,
  createColumnHelper,
} from '@tanstack/react-table'
import { RefreshCw, Trash2, Plus } from 'lucide-react'
import { apiRequest } from '../api'
import { ConfirmDialog } from '../components/ConfirmDialog'
import type { KeyDetail, KeySummary, Role } from '../types'

const colHelper = createColumnHelper<KeySummary>()

export function KeyExplorerPage({ role }: { role: Role }) {
  const canWrite = role === 'admin' || role === 'readwrite'
  const [prefix, setPrefix] = useState('')
  const [keys, setKeys] = useState<KeySummary[]>([])
  const [cursor, setCursor] = useState(0)
  const [nextCursor, setNextCursor] = useState(-1)
  const [selected, setSelected] = useState<KeyDetail | null>(null)
  const [newKey, setNewKey] = useState('')
  const [newVal, setNewVal] = useState('')
  const [newTTL, setNewTTL] = useState('')
  const [error, setError] = useState('')
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null)

  const loadKeys = useCallback(async (cur = 0, pfx = prefix) => {
    setError('')
    try {
      const qs = new URLSearchParams({ prefix: pfx, cursor: String(cur), limit: '25' })
      const data = await apiRequest<{ keys: KeySummary[]; next_cursor: number }>(`/api/v1/keys?${qs}`)
      setKeys(data.keys)
      setCursor(cur)
      setNextCursor(data.next_cursor)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load keys')
    }
  }, [prefix])

  useEffect(() => {
    void loadKeys(0, '')
  }, [loadKeys])

  async function inspectKey(key: string) {
    try {
      const detail = await apiRequest<KeyDetail>(`/api/v1/keys/${encodeURIComponent(key)}`)
      setSelected(detail)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to inspect key')
    }
  }

  async function handleSaveKey() {
    if (!newKey.trim()) return
    setError('')
    try {
      await apiRequest(`/api/v1/keys/${encodeURIComponent(newKey)}`, {
        method: 'PUT',
        body: JSON.stringify({
          value: newVal,
          ttl_seconds: newTTL ? Number(newTTL) : 0,
        }),
      })
      setNewKey('')
      setNewVal('')
      setNewTTL('')
      await loadKeys(cursor, prefix)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to write key')
    }
  }

  async function handleDelete(key: string) {
    setError('')
    try {
      await apiRequest(`/api/v1/keys/${encodeURIComponent(key)}`, { method: 'DELETE' })
      if (selected?.key === key) setSelected(null)
      await loadKeys(cursor, prefix)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete key')
    }
  }

  const columns = useMemo(
    () => [
      colHelper.accessor('key', {
        header: 'Key',
        cell: (info) => <span className="font-mono-data text-[#E9EDF0]">{info.getValue()}</span>,
      }),
      colHelper.accessor('type', {
        header: 'Type',
        cell: (info) => (
          <span className="px-1.5 py-0.5 text-[10px] uppercase font-mono-data rounded-[3px] border border-[#24303A] text-[#46E6B0]">
            {info.getValue()}
          </span>
        ),
      }),
      colHelper.accessor('ttl_ms', {
        header: 'TTL',
        cell: (info) => {
          const v = info.getValue()
          return <span className="font-mono-data text-[#8FA0AE]">{v < 0 ? 'none' : `${v}ms`}</span>
        },
      }),
    ],
    [],
  )

  const table = useReactTable({ data: keys, columns, getCoreRowModel: getCoreRowModel() })

  return (
    <div className="space-y-4">
      {error && (
        <div className="px-3 py-2 text-xs rounded-[4px] border border-[#EF5E66]/40 bg-[#EF5E66]/10 text-[#EF5E66]">
          {error}
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <input
          value={prefix}
          onChange={(e) => setPrefix(e.target.value)}
          placeholder="Filter by key prefix..."
          className="px-3 py-1.5 text-xs font-mono-data bg-[#151C22] border border-[#24303A] rounded-[4px] text-[#E9EDF0] focus:outline-none focus:border-[#46E6B0] w-60"
        />
        <button
          type="button"
          onClick={() => void loadKeys(0, prefix)}
          className="px-3 py-1.5 text-xs rounded-[4px] border border-[#24303A] bg-[#151C22] text-[#E9EDF0] hover:bg-[#1A232B] flex items-center gap-1.5"
        >
          <RefreshCw className="w-3.5 h-3.5" /> Refresh
        </button>
      </div>

      {canWrite && (
        <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-3 flex flex-wrap gap-2 items-center">
          <input
            value={newKey}
            onChange={(e) => setNewKey(e.target.value)}
            placeholder="Key"
            className="px-2.5 py-1.5 text-xs font-mono-data bg-[#0C1013] border border-[#24303A] rounded-[4px] w-40"
          />
          <input
            value={newVal}
            onChange={(e) => setNewVal(e.target.value)}
            placeholder="String value"
            className="px-2.5 py-1.5 text-xs font-mono-data bg-[#0C1013] border border-[#24303A] rounded-[4px] flex-1 min-w-[160px]"
          />
          <input
            value={newTTL}
            onChange={(e) => setNewTTL(e.target.value)}
            placeholder="TTL (sec)"
            type="number"
            min="0"
            className="px-2.5 py-1.5 text-xs font-mono-data bg-[#0C1013] border border-[#24303A] rounded-[4px] w-24"
          />
          <button
            type="button"
            onClick={() => void handleSaveKey()}
            className="px-3 py-1.5 text-xs font-medium rounded-[4px] bg-[#46E6B0] text-[#0C1013] flex items-center gap-1"
          >
            <Plus className="w-3.5 h-3.5" /> Set Key
          </button>
        </div>
      )}

      <div className="grid grid-cols-1 lg:grid-cols-3 gap-3">
        <div className="lg:col-span-2 bg-[#151C22] border border-[#24303A] rounded-[4px] overflow-hidden">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-[#24303A] text-[10px] uppercase tracking-wider text-[#8FA0AE]">
              {table.getHeaderGroups().map((hg) => (
                <tr key={hg.id}>
                  {hg.headers.map((header) => (
                    <th key={header.id} className="px-3 py-2 font-medium">
                      {flexRender(header.column.columnDef.header, header.getContext())}
                    </th>
                  ))}
                  {canWrite && <th className="px-3 py-2 w-12" />}
                </tr>
              ))}
            </thead>
            <tbody>
              {table.getRowModel().rows.length === 0 ? (
                <tr>
                  <td colSpan={4} className="px-3 py-6 text-center text-[#8FA0AE]">
                    No keys found.
                  </td>
                </tr>
              ) : (
                table.getRowModel().rows.map((row) => (
                  <tr
                    key={row.id}
                    onClick={() => void inspectKey(row.original.key)}
                    className="border-b border-[#24303A]/60 hover:bg-[#1A232B] cursor-pointer"
                  >
                    {row.getVisibleCells().map((cell) => (
                      <td key={cell.id} className="px-3 py-2">
                        {flexRender(cell.column.columnDef.cell, cell.getContext())}
                      </td>
                    ))}
                    {canWrite && (
                      <td className="px-3 py-2 text-right">
                        <button
                          type="button"
                          aria-label={`Delete ${row.original.key}`}
                          onClick={(e) => {
                            e.stopPropagation()
                            setDeleteTarget(row.original.key)
                          }}
                          className="p-1 text-[#8FA0AE] hover:text-[#EF5E66]"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </td>
                    )}
                  </tr>
                ))
              )}
            </tbody>
          </table>
          <div className="px-3 py-2 flex items-center justify-between text-[11px] text-[#8FA0AE] border-t border-[#24303A]">
            <span>Cursor: {cursor}</span>
            <div className="flex gap-2">
              <button
                type="button"
                disabled={cursor === 0}
                onClick={() => void loadKeys(Math.max(0, cursor - 25), prefix)}
                className="px-2 py-1 rounded-[3px] border border-[#24303A] disabled:opacity-40"
              >
                Prev
              </button>
              <button
                type="button"
                disabled={nextCursor < 0}
                onClick={() => void loadKeys(nextCursor, prefix)}
                className="px-2 py-1 rounded-[3px] border border-[#24303A] disabled:opacity-40"
              >
                Next
              </button>
            </div>
          </div>
        </div>

        <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-4">
          <div className="text-xs font-medium text-[#E9EDF0] mb-2">Key Inspector</div>
          {!selected ? (
            <p className="text-xs text-[#8FA0AE]">Select a key to inspect its type, TTL, and value.</p>
          ) : (
            <div className="space-y-2 text-xs font-mono-data">
              <div>
                <span className="text-[#8FA0AE]">key: </span>
                <span className="text-[#E9EDF0] break-all">{selected.key}</span>
              </div>
              <div>
                <span className="text-[#8FA0AE]">type: </span>
                <span className="text-[#46E6B0]">{selected.type}</span>
              </div>
              <div>
                <span className="text-[#8FA0AE]">ttl_ms: </span>
                <span>{selected.ttl_ms}</span>
              </div>
              <pre className="mt-2 p-2.5 bg-[#0C1013] border border-[#24303A] rounded-[4px] overflow-auto max-h-72 text-[11px] text-[#E9EDF0]">
                {JSON.stringify(selected.value, null, 2)}
              </pre>
            </div>
          )}
        </div>
      </div>

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Key"
        description={`Permanently delete "${deleteTarget ?? ''}" from CACHEX? This action cannot be undone.`}
        confirmLabel="Delete"
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        onConfirm={() => {
          if (deleteTarget) void handleDelete(deleteTarget)
        }}
      />
    </div>
  )
}
