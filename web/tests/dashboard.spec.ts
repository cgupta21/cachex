import { expect, test } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const ADMIN_PASS = 'e2e-admin-password-1234'
const RO_PASS = 'e2e-ro-password-1234'
const SCREENSHOT_DIR = path.resolve(process.cwd(), '..', 'docs', 'screenshots')

test.beforeAll(() => {
  fs.mkdirSync(SCREENSHOT_DIR, { recursive: true })
})

test('full dashboard auth, RBAC, keys, pages, SSE, responsive & screenshots', async ({
  page,
  browserName,
}) => {
  const consoleErrors: string[] = []
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      const txt = msg.text()
      // Ignore expected 401/403 negative test responses logged by browsers.
      if (!txt.includes('401') && !txt.includes('403')) {
        consoleErrors.push(txt)
      }
    }
  })

  // 1. Login page & reduced motion.
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'CACHEX' })).toBeVisible()

  if (browserName === 'chromium') {
    await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'desktop-login.png') })
  }

  // Wrong password rejected.
  await page.fill('#cx-user', 'admin')
  await page.fill('#cx-pass', 'wrong-password')
  await page.click('button[type="submit"]')
  await expect(page.getByRole('alert')).toContainText('WRONGPASS')

  // Valid admin login.
  await page.fill('#cx-pass', ADMIN_PASS)
  await page.click('button[type="submit"]')
  await expect(page.getByText('SSE: connected')).toBeVisible({ timeout: 10_000 })

  // Verify credentials/tokens are NEVER stored in browser storage.
  const storageKeys = await page.evaluate(() => ({
    local: Object.keys(localStorage),
    session: Object.keys(sessionStorage),
  }))
  expect(storageKeys.local).toHaveLength(0)
  expect(storageKeys.session).toHaveLength(0)

  if (browserName === 'chromium') {
    await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'desktop-overview.png') })
  }

  // 2. Navigate all pages & verify zero horizontal overflow on desktop.
  const pages = [
    { label: 'Key Explorer', shot: 'desktop-keys.png' },
    { label: 'Terminal', shot: 'desktop-terminal.png' },
    { label: 'Performance', shot: 'desktop-performance.png' },
    { label: 'Memory', shot: 'desktop-memory.png' },
    { label: 'Persistence', shot: 'desktop-persistence.png' },
    { label: 'Clients', shot: 'desktop-clients.png' },
    { label: 'Security', shot: 'desktop-security.png' },
    { label: 'Settings', shot: 'desktop-settings.png' },
    { label: 'Replication', shot: 'desktop-replication.png' },
  ]
  for (const p of pages) {
    await page.getByRole('button', { name: p.label, exact: true }).click()
    await expect(page.getByRole('heading', { name: p.label, exact: true })).toBeVisible()
    if (p.label === 'Security' || p.label === 'Settings') {
      const text = await page.locator('main').innerText()
      expect(text).not.toContain(ADMIN_PASS)
      expect(text).not.toContain(RO_PASS)
    }
    if (p.label === 'Replication') {
      await expect(page.getByText('Topology & Role')).toBeVisible()
      await expect(page.getByText('Connected Replicas', { exact: true }).first()).toBeVisible()
    }
    if (browserName === 'chromium') {
      await page.screenshot({ path: path.join(SCREENSHOT_DIR, p.shot) })
    }
  }

  // 3. Key Explorer CRUD + ConfirmDialog + binary-safe/collection types.
  await page.getByRole('button', { name: 'Key Explorer', exact: true }).click()
  await page.fill('input[placeholder="Key"]', 'e2e-str')
  await page.fill('input[placeholder="String value"]', 'hello control room')
  await page.getByRole('button', { name: 'Set Key' }).click()
  await expect(page.getByText('e2e-str')).toBeVisible()

  await page.getByText('e2e-str').click()
  await expect(page.getByText('hello control room')).toBeVisible()

  // Delete via Radix UI confirmation dialog.
  await page.getByRole('button', { name: 'Delete e2e-str' }).click()
  await expect(page.getByText('Permanently delete "e2e-str"')).toBeVisible()
  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page.getByText('e2e-str')).toHaveCount(0)

  // 4. Persistence snapshot trigger.
  await page.getByRole('button', { name: 'Persistence', exact: true }).click()
  await page.getByRole('button', { name: 'Save Snapshot Now' }).click()
  await expect(page.getByText('Snapshot saved successfully.')).toBeVisible()

  // 5. Responsive viewport sweep (320, 375, 768, 1024, 1440, 1920).
  await page.getByRole('button', { name: 'Overview', exact: true }).click()
  for (const width of [320, 375, 768, 1024, 1440, 1920]) {
    await page.setViewportSize({ width, height: 812 })
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    )
    expect(overflow, `horizontal overflow at width ${width}`).toBeLessThanOrEqual(2)
  }

  if (browserName === 'chromium') {
    await page.setViewportSize({ width: 375, height: 812 })
    await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'mobile-overview.png') })
    await page.getByRole('button', { name: 'Open menu' }).click()
    await page.screenshot({ path: path.join(SCREENSHOT_DIR, 'mobile-nav.png') })
    await page.getByRole('button', { name: 'Close menu' }).click()
  }

  // 6. Logout and verify RBAC as readonly user.
  await page.getByRole('button', { name: 'Logout' }).click()
  await expect(page.getByRole('button', { name: 'Sign In' })).toBeVisible()

  await page.setViewportSize({ width: 1440, height: 900 })
  await page.fill('#cx-user', 'ro')
  await page.fill('#cx-pass', RO_PASS)
  await page.click('button[type="submit"]')
  await expect(page.getByText('(readonly)')).toBeVisible()

  await page.getByRole('button', { name: 'Key Explorer', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Set Key' })).toHaveCount(0)

  await page.getByRole('button', { name: 'Persistence', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Save Snapshot Now' })).toHaveCount(0)

  // Verify CSRF protection blocks state-changing API call without header.
  const csrfStatus = await page.evaluate(async () => {
    const res = await fetch('/api/v1/commands', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ command: 'PING', args: [] }),
    })
    return res.status
  })
  expect(csrfStatus).toBe(403)

  expect(consoleErrors).toEqual([])
})
