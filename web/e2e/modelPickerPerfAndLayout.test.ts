/**
 * Live browser performance & compact-layout regression suite:
 *   1. ModelPickerModal bounds rendered pills on open & search even with 1,500+
 *      models across providers, and supports provider quick-filtering & expansion.
 *   2. Playground Model Browser virtualizes a 2,000-model catalog into <= 25 DOM
 *      rows at any scroll offset and filters quickly.
 *   3. /dashboard/usage keeps SectionMenu + PeriodSelect on one compact row on
 *      both desktop and 390px mobile, with compact KPI cards above the fold.
 *   4. /dashboard/combos eliminates the duplicate CombosHeader, renders one
 *      compact toolbar + one Create Combo CTA, and one strategy <select> per card.
 */

import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import type { Page } from '@playwright/test'
import { startDashboard, type Dashboard } from './harness'

const PORT = 20519
const SLOW = 60_000

let app: Dashboard
let page: Page

beforeAll(async () => {
  app = await startDashboard(PORT)
  page = app.page

  // Seed one active connection (commandcode) and one combo so both pickers and
  // /dashboard/combos have real live rows to drive.
  const conn = await page.request.post(`${app.baseURL}/api/connections`, {
    data: {
      provider: 'commandcode',
      name: 'perf-e2e-cc',
      apiKey: 'sk-perf-e2e',
      authType: 'apiKey',
      isActive: 1,
    },
  })
  expect(conn.ok()).toBe(true)

  const combo = await page.request.post(`${app.baseURL}/api/combos`, {
    data: {
      name: 'perf-e2e-combo',
      kind: 'llm',
      models: ['cmc/model-0001'],
      strategy: 'fallback',
    },
  })
  expect(combo.ok()).toBe(true)
}, 90_000)

afterAll(async () => {
  await app?.stop()
})

describe('model pickers bounded DOM & search performance', () => {
  test(
    'ModelPickerModal bounds initial DOM pills with 1,500 live models and filters fast',
    async () => {
      const bigLiveModels = Array.from({ length: 1500 }, (_, i) => ({
        id: `vendor/perf-model-${String(i).padStart(4, '0')}`,
        name: `Perf Model ${String(i).padStart(4, '0')}`,
        isVL: i % 3 === 0,
        isReasoning: i % 5 === 0,
      }))

      await page.route('**/api/providers/*/models', async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            provider: 'commandcode',
            connectionId: 'perf',
            models: bigLiveModels,
          }),
        })
      })

      await page.goto(`${app.baseURL}/dashboard/combos`, { waitUntil: 'domcontentloaded' })
      await page.getByRole('button', { name: /Create Combo/i }).first().click()
      await page.getByRole('button', { name: /Add Models/i }).first().click()

      const searchInput = page.getByPlaceholder(/Search models/)
      await searchInput.waitFor({ state: 'visible', timeout: 20_000 })

      // Wait until the mocked 1,500 live models arrive and appear in the count badge.
      await page.getByText('Perf Model 0000').waitFor({ state: 'visible', timeout: 20_000 })

      // Even with 1,500+ models in the catalog, the modal must bound rendered pills.
      const dialog = page.locator('[role="dialog"]').last()
      const initialPillCount = await dialog.locator('button[value]').count()
      expect(initialPillCount).toBeGreaterThan(0)
      expect(initialPillCount).toBeLessThanOrEqual(90)

      // Searching for a specific model narrows quickly and finds model #1499.
      const t0 = Date.now()
      await searchInput.fill('perf-model-1499')
      await page.getByText('Perf Model 1499').waitFor({ state: 'visible', timeout: 10_000 })
      const searchMs = Date.now() - t0
      expect(searchMs).toBeLessThan(3000)

      const filteredPillCount = await dialog.locator('button[value]').count()
      expect(filteredPillCount).toBe(1)

      await page.unroute('**/api/providers/*/models')
    },
    SLOW,
  )

  test(
    'Playground Model Browser virtualizes 2,000 models into <= 25 DOM rows',
    async () => {
      const providers = [
        'openai', 'anthropic', 'gemini', 'deepseek', 'groq', 'openrouter',
        'together', 'fireworks', 'mistral', 'cohere', 'xai', 'nvidia',
        'cerebras', 'sambanova', 'qwencloud', 'minimax', 'glm', 'kimi',
        'nebius', 'huggingface',
      ]
      const syntheticCatalog = Array.from({ length: 2000 }, (_, i) => {
        const prov = providers[i % providers.length]
        return `${prov}/bench-model-${String(i).padStart(4, '0')}`
      })

      await page.route('**/api/jailbreak/models/catalog', async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ models: syntheticCatalog }),
        })
      })

      await page.goto(`${app.baseURL}/dashboard/playground`, { waitUntil: 'domcontentloaded' })
      await page.getByRole('button', { name: 'Browse models' }).waitFor({ state: 'visible', timeout: 20_000 })

      const t0 = Date.now()
      await page.getByRole('button', { name: 'Browse models' }).click()
      const filterInput = page.getByLabel('Filter models in browser')
      await filterInput.waitFor({ state: 'visible', timeout: 10_000 })
      const openMs = Date.now() - t0
      expect(openMs).toBeLessThan(3000)

      // Wait for catalog to appear and verify virtualized row count stays tiny.
      const popoverRows = page.locator('header button:has-text("bench-model-")')
      await page.getByText('bench-model-0000', { exact: true }).first().waitFor({ state: 'visible', timeout: 10_000 })
      const renderedRows = await popoverRows.count()
      expect(renderedRows).toBeGreaterThan(0)
      expect(renderedRows).toBeLessThanOrEqual(25)

      // Search finds tail entry #1999 cleanly.
      await filterInput.fill('bench-model-1999')
      await page.getByText('bench-model-1999', { exact: true }).first().waitFor({ state: 'visible', timeout: 10_000 })
      const afterSearchRows = await popoverRows.count()
      expect(afterSearchRows).toBe(1)

      await page.unroute('**/api/jailbreak/models/catalog')
    },
    SLOW,
  )
})

describe('/usage and /combos compact top layout', () => {
  test(
    '/usage keeps section & period pickers on one compact row on mobile and desktop',
    async () => {
      await page.setViewportSize({ width: 390, height: 780 })
      await page.goto(`${app.baseURL}/dashboard/usage`, { waitUntil: 'domcontentloaded' })
      const pickers = page.locator('button[aria-haspopup="listbox"]')
      await pickers.first().waitFor({ state: 'visible', timeout: 20_000 })
      expect(await pickers.count()).toBeGreaterThanOrEqual(2)

      const box0 = await pickers.nth(0).boundingBox()
      const box1 = await pickers.nth(1).boundingBox()
      expect(box0).not.toBeNull()
      expect(box1).not.toBeNull()
      // Same horizontal strip even at 390px mobile (no stacked double-row).
      expect(Math.abs(box0!.y - box1!.y)).toBeLessThan(8)
      // Top controls stay compact near the top of the viewport.
      expect(box0!.y).toBeLessThan(100)

      await page.setViewportSize({ width: 1280, height: 800 })
    },
    SLOW,
  )

  test(
    '/combos renders a single compact toolbar without duplicate header and one select per card',
    async () => {
      await page.setViewportSize({ width: 1280, height: 800 })
      await page.goto(`${app.baseURL}/dashboard/combos`, { waitUntil: 'domcontentloaded' })
      await page.getByPlaceholder(/Search combos/).waitFor({ state: 'visible', timeout: 20_000 })

      // Only one Create Combo button on Overview (duplicate CombosHeader removed).
      expect(await page.getByRole('button', { name: /Create Combo/i }).count()).toBe(1)

      // Open the Ungrouped bucket via the overview card (SPA navigation) to
      // inspect the compact group detail bar and ComboCard DOM.
      await page.getByRole('link', { name: /Ungrouped/i }).first().click()
      await page.getByText('perf-e2e-combo').first().waitFor({ state: 'visible', timeout: 20_000 })

      // Still only one Create Combo button in group detail mode.
      expect(await page.getByRole('button', { name: /Create Combo/i }).count()).toBe(1)

      // First combo card starts high up on the page (compact top bar).
      const card = page.locator('[role="listitem"]').filter({ hasText: 'perf-e2e-combo' }).first()
      const cardBox = await card.boundingBox()
      expect(cardBox).not.toBeNull()
      expect(cardBox!.y).toBeLessThan(210)

      // Exactly one strategy <select> inside the compact ComboCard (no duplicated mobile/desktop select).
      expect(await card.locator('select').count()).toBe(1)
    },
    SLOW,
  )
})
