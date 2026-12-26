import { useState, type FormEvent } from 'react'
import { ShieldCheck } from 'lucide-react'
import { CachexLogo } from '../components/Logo'
import { login } from '../api'
import type { UserInfo } from '../types'

interface LoginPageProps {
  onSuccess: (user: UserInfo) => void
  notice?: string
}

export function LoginPage({ onSuccess, notice }: LoginPageProps) {
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function handleSubmit(e: FormEvent) {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      const user = await login(username, password)
      setPassword('')
      onSuccess(user)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Authentication failed')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="min-h-screen flex items-center justify-center bg-[#0C1013] p-4">
      <div className="w-full max-w-sm bg-[#151C22] border border-[#24303A] rounded-[6px] p-6">
        <div className="flex items-center gap-3 mb-5">
          <CachexLogo size={28} />
          <div>
            <h1 className="text-base font-semibold tracking-tight text-[#E9EDF0]">CACHEX</h1>
            <p className="text-[11px] uppercase tracking-wider text-[#8FA0AE] font-mono-data">
              Database Control Room
            </p>
          </div>
        </div>

        {notice && (
          <div className="mb-3 px-3 py-2 text-xs rounded-[4px] border border-[#F2B84B]/40 bg-[#F2B84B]/10 text-[#F2B84B]">
            {notice}
          </div>
        )}

        {error && (
          <div
            role="alert"
            className="mb-3 px-3 py-2 text-xs rounded-[4px] border border-[#EF5E66]/40 bg-[#EF5E66]/10 text-[#EF5E66]"
          >
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-3">
          <div>
            <label htmlFor="cx-user" className="block text-[11px] uppercase tracking-wider text-[#8FA0AE] mb-1">
              Username
            </label>
            <input
              id="cx-user"
              type="text"
              autoComplete="username"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className="w-full px-3 py-2 text-xs font-mono-data bg-[#0C1013] border border-[#24303A] rounded-[4px] text-[#E9EDF0] focus:outline-none focus:border-[#46E6B0]"
              required
            />
          </div>
          <div>
            <label htmlFor="cx-pass" className="block text-[11px] uppercase tracking-wider text-[#8FA0AE] mb-1">
              Password
            </label>
            <input
              id="cx-pass"
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="w-full px-3 py-2 text-xs font-mono-data bg-[#0C1013] border border-[#24303A] rounded-[4px] text-[#E9EDF0] focus:outline-none focus:border-[#46E6B0]"
              required
            />
          </div>
          <button
            type="submit"
            disabled={busy}
            className="w-full mt-2 px-3 py-2 text-xs font-semibold rounded-[4px] bg-[#46E6B0] text-[#0C1013] hover:opacity-90 disabled:opacity-50"
          >
            {busy ? 'Authenticating...' : 'Sign In'}
          </button>
        </form>

        <div className="mt-4 pt-3 border-t border-[#24303A] flex items-center gap-2 text-[11px] text-[#8FA0AE]">
          <ShieldCheck className="w-3.5 h-3.5 text-[#46E6B0] shrink-0" />
          <span>Loopback-only session. Credentials are never stored in browser storage.</span>
        </div>
      </div>
    </div>
  )
}
