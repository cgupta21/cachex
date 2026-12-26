import { useEffect, useState } from 'react'
import {
  Activity,
  Database,
  HardDrive,
  KeyRound,
  LayoutDashboard,
  Lock,
  LogOut,
  Menu,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  Settings,
  Terminal,
  Users,
  X,
} from 'lucide-react'
import { apiRequest, logout, setUnauthorizedHandler } from './api'
import { CachexLogo, MemoryPulse } from './components/Logo'
import { LoginPage } from './pages/LoginPage'
import { OverviewPage } from './pages/OverviewPage'
import { KeyExplorerPage } from './pages/KeyExplorerPage'
import { TerminalPage } from './pages/TerminalPage'
import {
  ClientsPage,
  MemoryPage,
  PerformancePage,
  PersistencePage,
  ReplicationPage,
  SecurityPage,
  SettingsPage,
} from './pages/OperationsPages'
import type { PageId, TelemetryPoint, UserInfo } from './types'

const MAX_HISTORY = 60

const NAV_ITEMS: Array<{ id: PageId; label: string; icon: typeof LayoutDashboard }> = [
  { id: 'overview', label: 'Overview', icon: LayoutDashboard },
  { id: 'keys', label: 'Key Explorer', icon: KeyRound },
  { id: 'terminal', label: 'Terminal', icon: Terminal },
  { id: 'performance', label: 'Performance', icon: Activity },
  { id: 'memory', label: 'Memory', icon: Database },
  { id: 'persistence', label: 'Persistence', icon: HardDrive },
  { id: 'clients', label: 'Clients', icon: Users },
  { id: 'security', label: 'Security', icon: Lock },
  { id: 'settings', label: 'Settings', icon: Settings },
  { id: 'replication', label: 'Replication', icon: Network },
]

export function App() {
  const [initializing, setInitializing] = useState(true)
  const [user, setUser] = useState<UserInfo | null>(null)
  const [notice, setNotice] = useState('')
  const [page, setPage] = useState<PageId>('overview')
  const [collapsed, setCollapsed] = useState(false)
  const [mobileOpen, setMobileOpen] = useState(false)
  const [history, setHistory] = useState<TelemetryPoint[]>([])
  const [sseState, setSseState] = useState<'connected' | 'reconnecting' | 'disconnected'>('disconnected')

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setUser(null)
      setNotice('Session expired. Please sign in again.')
    })
    void apiRequest<UserInfo>('/api/v1/auth/me')
      .then((me) => setUser(me))
      .catch(() => setUser(null))
      .finally(() => setInitializing(false))
    return () => setUnauthorizedHandler(null)
  }, [])

  useEffect(() => {
    if (!user) {
      setSseState('disconnected')
      return
    }
    let active = true
    let es: EventSource | null = null
    let timer: ReturnType<typeof setTimeout> | null = null

    const connect = () => {
      if (!active) return
      es = new EventSource('/api/v1/events', { withCredentials: true })
      es.addEventListener('metrics', (ev) => {
        if (!active) return
        setSseState('connected')
        const pt = JSON.parse((ev as MessageEvent).data) as TelemetryPoint
        setHistory((prev) => [...prev.slice(-(MAX_HISTORY - 1)), pt])
      })
      es.onerror = () => {
        es?.close()
        if (!active) return
        setSseState('reconnecting')
        timer = setTimeout(connect, 2000)
      }
    }

    connect()
    return () => {
      active = false
      es?.close()
      if (timer) clearTimeout(timer)
    }
  }, [user])

  if (initializing) {
    return <MemoryPulse />
  }

  if (!user) {
    return (
      <LoginPage
        notice={notice}
        onSuccess={(u) => {
          setNotice('')
          setUser(u)
        }}
      />
    )
  }

  const latest = history.length > 0 ? history[history.length - 1] : null

  return (
    <div className="h-screen flex flex-col bg-[#0C1013] text-[#E9EDF0]">
      <div className="flex flex-1 min-h-0">
        {/* Desktop Sidebar */}
        <aside
          className={`hidden md:flex flex-col bg-[#151C22] border-r border-[#24303A] transition-[width] duration-150 ${
            collapsed ? 'w-14' : 'w-52'
          }`}
        >
          <div className="h-12 px-3 flex items-center justify-between border-b border-[#24303A]">
            <div className="flex items-center gap-2 overflow-hidden">
              <CachexLogo size={22} />
              {!collapsed && (
                <span className="text-xs font-semibold tracking-wider uppercase font-mono-data">CACHEX</span>
              )}
            </div>
            <button
              type="button"
              aria-label="Toggle sidebar"
              onClick={() => setCollapsed((c) => !c)}
              className="text-[#8FA0AE] hover:text-[#E9EDF0]"
            >
              {collapsed ? <PanelLeftOpen className="w-4 h-4" /> : <PanelLeftClose className="w-4 h-4" />}
            </button>
          </div>
          <nav className="flex-1 overflow-y-auto p-2 space-y-0.5">
            {NAV_ITEMS.map(({ id, label, icon: Icon }) => {
              const active = page === id
              return (
                <button
                  key={id}
                  type="button"
                  onClick={() => setPage(id)}
                  className={`w-full flex items-center gap-2.5 px-2.5 py-2 rounded-[4px] text-xs transition-colors ${
                    active
                      ? 'bg-[#46E6B0]/14 text-[#46E6B0] border border-[#46E6B0]/30'
                      : 'text-[#8FA0AE] hover:text-[#E9EDF0] hover:bg-[#1A232B] border border-transparent'
                  }`}
                >
                  <Icon className="w-4 h-4 shrink-0" />
                  {!collapsed && <span className="truncate">{label}</span>}
                </button>
              )
            })}
          </nav>
        </aside>

        {/* Mobile Drawer */}
        {mobileOpen && (
          <div className="fixed inset-0 z-50 md:hidden flex">
            <div className="w-60 bg-[#151C22] border-r border-[#24303A] flex flex-col">
              <div className="h-12 px-3 flex items-center justify-between border-b border-[#24303A]">
                <div className="flex items-center gap-2">
                  <CachexLogo size={20} />
                  <span className="text-xs font-semibold font-mono-data">CACHEX</span>
                </div>
                <button type="button" aria-label="Close menu" onClick={() => setMobileOpen(false)}>
                  <X className="w-4 h-4 text-[#8FA0AE]" />
                </button>
              </div>
              <nav className="p-2 space-y-0.5">
                {NAV_ITEMS.map(({ id, label, icon: Icon }) => (
                  <button
                    key={id}
                    type="button"
                    onClick={() => {
                      setPage(id)
                      setMobileOpen(false)
                    }}
                    className={`w-full flex items-center gap-2.5 px-2.5 py-2 rounded-[4px] text-xs ${
                      page === id
                        ? 'bg-[#46E6B0]/14 text-[#46E6B0]'
                        : 'text-[#8FA0AE] hover:text-[#E9EDF0]'
                    }`}
                  >
                    <Icon className="w-4 h-4" />
                    <span>{label}</span>
                  </button>
                ))}
              </nav>
            </div>
            <div className="flex-1 bg-black/60" onClick={() => setMobileOpen(false)} />
          </div>
        )}

        {/* Main Content */}
        <div className="flex-1 flex flex-col min-w-0">
          <header className="h-12 px-4 bg-[#151C22] border-b border-[#24303A] flex items-center justify-between">
            <div className="flex items-center gap-3">
              <button
                type="button"
                aria-label="Open menu"
                className="md:hidden text-[#8FA0AE]"
                onClick={() => setMobileOpen(true)}
              >
                <Menu className="w-4 h-4" />
              </button>
              <h1 className="text-sm font-semibold tracking-tight capitalize">
                {NAV_ITEMS.find((n) => n.id === page)?.label}
              </h1>
            </div>
            <div className="flex items-center gap-3 text-xs">
              <span className="font-mono-data text-[#8FA0AE]">
                {user.username} <span className="text-[#46E6B0]">({user.role})</span>
              </span>
              <button
                type="button"
                onClick={() => {
                  void logout().then(() => setUser(null))
                }}
                className="px-2.5 py-1 rounded-[4px] border border-[#24303A] text-[#8FA0AE] hover:text-[#E9EDF0] flex items-center gap-1"
              >
                <LogOut className="w-3.5 h-3.5" /> Logout
              </button>
            </div>
          </header>

          <main className="flex-1 overflow-auto p-4">
            {page === 'overview' && <OverviewPage history={history} latest={latest} />}
            {page === 'keys' && <KeyExplorerPage role={user.role} />}
            {page === 'terminal' && <TerminalPage />}
            {page === 'performance' && <PerformancePage latest={latest} />}
            {page === 'memory' && <MemoryPage />}
            {page === 'persistence' && <PersistencePage role={user.role} />}
            {page === 'clients' && <ClientsPage />}
            {page === 'security' && <SecurityPage />}
            {page === 'settings' && <SettingsPage />}
            {page === 'replication' && <ReplicationPage />}
          </main>
        </div>
      </div>

      {/* Persistent Status Bar */}
      <footer className="h-7 px-3 bg-[#151C22] border-t border-[#24303A] flex items-center justify-between text-[11px] font-mono-data text-[#8FA0AE]">
        <div className="flex items-center gap-3">
          <span className="flex items-center gap-1.5">
            <span
              className={`w-2 h-2 rounded-full ${
                sseState === 'connected'
                  ? 'bg-[#46E6B0]'
                  : sseState === 'reconnecting'
                    ? 'bg-[#F2B84B]'
                    : 'bg-[#8FA0AE]'
              }`}
            />
            SSE: {sseState}
          </span>
          <span>KEYS: {latest?.keys ?? 0}</span>
          <span>CLIENTS: {latest?.connected_clients ?? 0}</span>
        </div>
        <span>CACHEX v0.9 • LOOPBACK CONTROL ROOM</span>
      </footer>
    </div>
  )
}
