/**
 * The per-connection rate-limit policy control must round-trip through the
 * real dashboard.
 *
 * Two controls replaced the old binary "Ignore rate limit" checkbox: a scope
 * select (`account`, `model`, `off`, or provider default) and an optional
 * cooldown ceiling in seconds. The backend unit tests cover merge semantics,
 * and `bun test src` covers types — but neither renders the component, so a
 * wiring typo in either modal (a state variable never sent, a seeded value
 * never read back) ships silently (§6.H.1).
 *
 * The contract pinned here: the Edit modal reads the stored mode/ceiling from
 * the row, changing them and saving writes rateLimitMode/rateLimitMaxCooldownSec
 * to the server, they survive a reload, and clearing restores the provider
 * default. The Add modal's separate state/submit path is covered too.
 */

import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import type { Page } from '@playwright/test'

import { startDashboard, type Dashboard } from './harness'

const PORT = 20453

/** A key-auth provider: the Edit modal opens without an OAuth dance. */
const PROVIDER_ID = 'deepseek'
/** A second key-auth provider with no rows, so the Add modal's empty state renders. */
const PROVIDER_ID_EMPTY = 'cohere'
const CONNECTION_NAME = 'rl-e2e'
/** A second row, so the add-modal test does not collide with the edit test. */
const CONNECTION_NAME_ADDED = 'rl-e2e-added'

let app: Dashboard
let page: Page

interface ConnectionRow {
  provider: string
  name: string | null
  ignoreRateLimit?: unknown
  rateLimitMode?: unknown
  rateLimitMaxCooldownSec?: unknown
}

async function waitForRow(provider: string, name: string, timeoutMs = 10_000): Promise<ConnectionRow> {
  const deadline = Date.now() + timeoutMs
  for (;;) {
    const res = await page.request.get(`${app.baseURL}/api/connections`)
    if (!res.ok()) throw new Error(`GET /api/connections = ${res.status()}`)
    const rows = (await res.json()) as ConnectionRow[]
    const row = rows.find((r) => r.provider === provider && r.name === name)
    if (row) return row
    if (Date.now() > deadline) throw new Error(`row ${provider}/${name} not returned by the server`)
    await page.waitForTimeout(150)
  }
}

/** Opens the provider page and the Edit modal for the seeded connection. */
async function openEditModal(): Promise<void> {
  await page.goto(`${app.baseURL}/dashboard/providers/${PROVIDER_ID}`)
  await page.getByRole('button', { name: 'Actions for this connection' }).first().waitFor({ state: 'visible' })
  await page.getByRole('button', { name: 'Actions for this connection' }).first().click()
  await page.getByRole('menuitem', { name: 'Edit' }).click()
  // The modal carries no dialog role; its Save button is the stable anchor.
  await page.getByRole('button', { name: 'Save' }).waitFor({ state: 'visible' })
}

beforeAll(async () => {
  app = await startDashboard(PORT)
  page = app.page

  // Seeded through the same API the dashboard saves with, so the row exists
  // in the state an operator sees after adding a connection.
  const created = await page.request.post(`${app.baseURL}/api/connections`, {
    data: { provider: PROVIDER_ID, authType: 'apikey', name: CONNECTION_NAME, apiKey: 'sk-e2e-not-a-real-key' },
  })
  expect(created.ok()).toBe(true)
}, 90_000)

afterAll(async () => {
  await app?.stop()
})

describe('per-connection rate-limit policy', () => {
  /**
   * The Add modal probes the key before saving (`/api/providers/validate`);
   * the "not supported" answer is the honest one for a fake key and keeps the
   * suite off the real provider host.
   */
  function interceptProviderProbe(): void {
    page.route('**/api/providers/validate', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ supported: false }),
      }),
    )
  }

  test('a connection added with mode=off carries the policy', async () => {
    interceptProviderProbe()

    await page.goto(`${app.baseURL}/dashboard/providers/${PROVIDER_ID_EMPTY}`)
    await page.getByRole('button', { name: 'Add Connection' }).first().click()

    await page.locator('#connName').fill(CONNECTION_NAME_ADDED)
    await page.locator('#connApiKey').fill('sk-e2e-not-a-real-key')
    await page.locator('#connRateLimitMode').selectOption('off')
    await page.getByRole('button', { name: 'Save' }).click()
    await page.getByRole('button', { name: 'Save' }).waitFor({ state: 'hidden' })

    const row = await waitForRow(PROVIDER_ID_EMPTY, CONNECTION_NAME_ADDED)
    expect(row.rateLimitMode).toBe('off')
    expect(row.ignoreRateLimit).toBe(true)
  }, 120_000)

  test('the mode and ceiling round-trip through the server and survive a reload', async () => {
    const mode = () => page.locator('#edit-conn-rate-limit-mode')
    const max = () => page.locator('#edit-conn-rate-limit-max')

    await openEditModal()
    // The row was seeded without a policy, so the select starts at provider default.
    await expect(mode().inputValue()).resolves.toBe('')

    await mode().selectOption('model')
    await max().fill('30')
    await page.getByRole('button', { name: 'Save' }).click()
    await page.getByRole('button', { name: 'Save' }).waitFor({ state: 'hidden' })

    // The values reached the server, not just the client state.
    let row = await waitForRow(PROVIDER_ID, CONNECTION_NAME)
    expect(row.rateLimitMode).toBe('model')
    expect(row.rateLimitMaxCooldownSec).toBe(30)

    // And they come back from the server: a reload drops every piece of
    // client state before the modal is opened again.
    await page.reload()
    await page.getByRole('button', { name: 'Actions for this connection' }).first().waitFor({ state: 'visible' })
    await openEditModal()
    await expect(mode().inputValue()).resolves.toBe('model')
    await expect(max().inputValue()).resolves.toBe('30')

    // mode=off is the replacement for the old ignore-rate-limit toggle.
    await mode().selectOption('off')
    await page.getByRole('button', { name: 'Save' }).click()
    await page.getByRole('button', { name: 'Save' }).waitFor({ state: 'hidden' })
    row = await waitForRow(PROVIDER_ID, CONNECTION_NAME)
    expect(row.rateLimitMode).toBe('off')
    expect(row.ignoreRateLimit).toBe(true)

    // Clearing restores the provider default.
    await openEditModal()
    await mode().selectOption('')
    await max().fill('0')
    await page.getByRole('button', { name: 'Save' }).click()
    await page.getByRole('button', { name: 'Save' }).waitFor({ state: 'hidden' })
    row = await waitForRow(PROVIDER_ID, CONNECTION_NAME)
    expect(row.rateLimitMode).toBeUndefined()
    expect(row.rateLimitMaxCooldownSec).toBeUndefined()
  }, 120_000)
})
