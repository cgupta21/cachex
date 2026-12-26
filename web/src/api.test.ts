import { describe, expect, it } from 'vitest'
import { formatBytes, redactCommand } from './api'

describe('api helpers', () => {
  it('formats bytes cleanly', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(512)).toBe('512 B')
    expect(formatBytes(1024)).toBe('1.0 KiB')
    expect(formatBytes(1024 * 1024)).toBe('1.0 MiB')
  })

  it('redacts AUTH passwords from command history', () => {
    expect(redactCommand('AUTH admin super-secret')).toBe('AUTH admin [REDACTED]')
    expect(redactCommand('auth ro another-secret')).toBe('auth ro [REDACTED]')
    expect(redactCommand('SET key value')).toBe('SET key value')
  })
})
