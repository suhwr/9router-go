/**
 * Conversation affinity toggle and the cache-friendly strategy picker,
 * driven through the real dashboard (AGENTS.md §6.H).
 *
 * - The Token Saver "Caching" section shows the Conversation affinity toggle,
 *   on by default, and a flip survives a reload (it is saved server-side as
 *   settings.conversationAffinity).
 * - The combo strategy picker groups its options: Fallback and Round Robin
 *   under "Common", everything else under "Advanced".
 */

import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import type { Page } from '@playwright/test'
import { startDashboard, type Dashboard } from './harness'

const PORT = 20583

let app: Dashboard
let page: Page

beforeAll(async () => {
  app = await startDashboard(PORT)
  page = app.page
}, 120_000)

afterAll(async () => {
  await app.stop()
})

function affinityToggle(page: Page) {
  return page.getByRole('switch', { name: 'Conversation affinity' })
}

describe('conversation affinity toggle', () => {
  test('is on by default and a flip persists across a reload', async () => {
    await page.goto(`${app.baseURL}/dashboard/token-saver`)
    const toggle = affinityToggle(page)
    await toggle.waitFor({ timeout: 15_000 })
    await expect(toggle.getAttribute('aria-checked')).resolves.toBe('true')

    await toggle.click()
    await expect(toggle.getAttribute('aria-checked')).resolves.toBe('false')
    await page.waitForTimeout(500)

    await page.reload()
    const reloaded = affinityToggle(page)
    await reloaded.waitFor({ timeout: 15_000 })
    await page.waitForTimeout(500)
    await expect(reloaded.getAttribute('aria-checked')).resolves.toBe('false')

    const settings = await page.evaluate(async () => (await fetch('/api/settings')).json())
    expect(settings.conversationAffinity).toBe(false)
  }, 60_000)
})

describe('combo strategy picker', () => {
  test('leads with Common modes and lists the rest under Advanced', async () => {
    await page.goto(`${app.baseURL}/dashboard/combos`)
    await page.waitForTimeout(1000)
    await page.getByRole('button', { name: /Create Combo/ }).first().click()
    await page.waitForTimeout(500)
    await page.locator('input[placeholder="my-combo"]').fill('e2e-affinity')
    await page.getByRole('button', { name: 'Create Combo', exact: true }).last().click()
    await page.waitForTimeout(1500)
    await page.goto(`${app.baseURL}/dashboard/combos/all`)
    await page.getByLabel('Strategy for e2e-affinity').first().waitFor({ timeout: 15_000 })

    const sel = page.getByLabel('Strategy for e2e-affinity').first()
    const groups = await sel.locator('optgroup').evaluateAll((els) => els.map((e) => e.getAttribute('label')))
    expect(groups).toEqual(['Common', 'Advanced'])
    for (const value of ['fallback', 'round-robin']) {
      await expect(sel.locator(`optgroup[label="Common"] option[value="${value}"]`).count()).resolves.toBe(1)
    }
    await expect(sel.locator('optgroup[label="Advanced"] option[value="smart"]').count()).resolves.toBe(1)

    await sel.selectOption('round-robin')
    await expect(sel.inputValue()).resolves.toBe('round-robin')
  }, 60_000)
})
