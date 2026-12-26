import type { UserInfo } from './types'

// CSRF token lives strictly in JS memory — never persisted in browser storage.
let csrfToken = ''
let onUnauthorized: (() => void) | null = null

export function setCSRFToken(token: string) {
  csrfToken = token
}

export function setUnauthorizedHandler(fn: (() => void) | null) {
  onUnauthorized = fn
}

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

export async function apiRequest<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers)
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json')
  }
  const method = (init.method ?? 'GET').toUpperCase()
  if ((method === 'POST' || method === 'PUT' || method === 'DELETE') && csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }

  const res = await fetch(path, {
    ...init,
    credentials: 'same-origin',
    headers,
  })

  if (res.status === 401 && path !== '/api/v1/auth/login') {
    csrfToken = ''
    onUnauthorized?.()
    throw new ApiError(401, 'Session expired. Please sign in again.')
  }

  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new ApiError(res.status, (data as { error?: string }).error ?? `Request failed (${res.status})`)
  }
  return data as T
}

export async function login(username: string, password: string): Promise<UserInfo> {
  const res = await apiRequest<{ username: string; role: UserInfo['role']; csrf_token: string }>(
    '/api/v1/auth/login',
    {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    },
  )
  setCSRFToken(res.csrf_token)
  return { username: res.username, role: res.role }
}

export async function logout(): Promise<void> {
  try {
    await apiRequest('/api/v1/auth/logout', { method: 'POST' })
  } finally {
    setCSRFToken('')
  }
}

export function formatBytes(bytes: number): string {
  if (bytes === 0) return '0 B'
  const units = ['B', 'KiB', 'MiB', 'GiB']
  const i = Math.min(Math.floor(Math.log(Math.abs(bytes)) / Math.log(1024)), units.length - 1)
  return `${(bytes / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

export function redactCommand(cmd: string): string {
  return cmd.replace(/^(\s*auth\s+\S+)\s+.+$/i, '$1 [REDACTED]')
}
