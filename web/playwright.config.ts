import { defineConfig } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const localAppData = process.env.LOCALAPPDATA ?? ''
const findExe = (candidates: string[]) => candidates.find((p) => p && fs.existsSync(p))

const chromiumExe = findExe([
  path.join(localAppData, 'ms-playwright', 'chromium-1259', 'chrome-win64', 'chrome.exe'),
  path.join(localAppData, 'ms-playwright', 'chromium-1255', 'chrome-win64', 'chrome.exe'),
])
const firefoxExe = findExe([
  path.join(localAppData, 'ms-playwright', 'firefox-1586', 'firefox', 'firefox.exe'),
  path.join(localAppData, 'ms-playwright', 'firefox-1572', 'firefox', 'firefox.exe'),
])
const webkitExe = findExe([
  path.join(localAppData, 'ms-playwright', 'webkit-2405', 'Playwright.exe'),
  path.join(localAppData, 'ms-playwright', 'webkit-2388', 'Playwright.exe'),
])

const serverBin = process.platform === 'win32' ? 'cachex-server-e2e.exe' : 'cachex-server-e2e'
const serverExe = path.resolve(
  process.env.CACHEX_E2E_SERVER ?? path.join(process.cwd(), '..', 'bin', serverBin),
)
const dataDir = path.resolve(process.cwd(), 'e2e-data')

export default defineConfig({
  testDir: './tests',
  timeout: 30_000,
  retries: 0,
  workers: 1,
  reporter: 'list',
  use: {
    baseURL: 'http://127.0.0.1:16381',
    trace: 'off',
  },
  webServer: {
    command: serverExe,
    cwd: path.resolve(process.cwd(), '..'),
    url: 'http://127.0.0.1:16381/api/v1/health',
    reuseExistingServer: false,
    timeout: 15_000,
    env: {
      CACHEX_HOST: '127.0.0.1',
      CACHEX_PORT: '16380',
      CACHEX_MGMT_ENABLED: 'true',
      CACHEX_MGMT_HOST: '127.0.0.1',
      CACHEX_MGMT_PORT: '16381',
      CACHEX_DATA_DIR: dataDir,
      CACHEX_AOF_ENABLED: 'true',
      CACHEX_AOF_FSYNC: 'always',
      CACHEX_SNAPSHOT_ENABLED: 'true',
      CACHEX_AUTH_ADMIN_PASSWORD: 'e2e-admin-password-1234',
      CACHEX_AUTH_RW_PASSWORD: 'e2e-rw-password-1234',
      CACHEX_AUTH_RO_PASSWORD: 'e2e-ro-password-1234',
    },
  },
  projects: [
    {
      name: 'chromium',
      use: {
        browserName: 'chromium',
        launchOptions: chromiumExe ? { executablePath: chromiumExe } : {},
      },
    },
    {
      name: 'firefox',
      use: {
        browserName: 'firefox',
        launchOptions: firefoxExe ? { executablePath: firefoxExe } : {},
      },
    },
    {
      name: 'webkit',
      use: {
        browserName: 'webkit',
        launchOptions: webkitExe ? { executablePath: webkitExe } : {},
      },
    },
  ],
})
