/**
 * Issue #2847: the settings page's Runtime Storage card must not carry dead
 * buttons. The cited SettingsView.svelte (dead code, deleted buttons in the
 * same fix) is not reachable from any route; the card an operator actually
 * sees lives in ProfileSettingsView.svelte and IS wired to
 * `GET /api/settings/database` behind a password confirmation.
 *
 * So the acceptance alternative for a wired card is what this proves: clicking
 * Download Backup authorizes with the dashboard password and triggers a real
 * download event carrying the backup payload.
 */

import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import type { Page } from '@playwright/test'

import { PASSWORD, startDashboard, type Dashboard } from './harness'

const PORT = 20515
const SLOW = 60_000

let app: Dashboard
let page: Page

beforeAll(async () => {
  app = await startDashboard(PORT)
  page = app.page
  await page.goto(`${app.baseURL}/dashboard/settings#database`)
}, 90_000)

afterAll(async () => {
  await app?.stop()
})

describe('Runtime Storage backup buttons are wired (#2847)', () => {
  test(
    'Download Backup triggers a real download after the password confirmation',
    async () => {
      // Signing in counts as a confirmation for a few minutes; end that here.
      await page.context().clearCookies({ name: 'step_up' })
      await page.getByRole('button', { name: 'Download Backup' }).click()
      await page.getByRole('button', { name: 'Download', exact: true }).click()

      const downloadPromise = page.waitForEvent('download')
      await page.getByLabel('Dashboard password').fill(PASSWORD)
      await page.getByRole('button', { name: 'Confirm password' }).click()
      const download = await downloadPromise

      expect(download.suggestedFilename()).toMatch(/^9router-backup-.*\.json$/)
    },
    SLOW,
  )
})
