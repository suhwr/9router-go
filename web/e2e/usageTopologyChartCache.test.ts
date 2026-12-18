/**
 * Usage page regressions: topology label legibility, idle topology animation,
 * the stacked chart's band geometry, and the cache-hit KPI wording.
 */
import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import type { Dashboard } from './harness'
import { openUsageTrend, startDashboard } from './harness'

const SLOW = 20_000
let streamActive: { provider: string; model: string }[] = []

const STATS_FIXTURE = {
  totalRequests: 12,
  totalPromptTokens: 1000,
  totalCompletionTokens: 200,
  totalCachedTokens: 250,
  totalCost: 0.12,
  totalErrors: 0,
  successRate: 100,
  byProvider: {
    nanogpt: { requests: 12, promptTokens: 1000, completionTokens: 200, cachedTokens: 250, cost: 0.12 },
  },
  byModel: {},
  byAccount: {},
  byApiKey: {},
  byEndpoint: {},
  activeRequests: [],
  recentRequests: [
    {
      timestamp: new Date().toISOString(),
      model: 'qwen/qwen3.7-flash',
      provider: 'nanogpt',
      promptTokens: 1000,
      completionTokens: 200,
      cachedTokens: 250,
      latencyMs: 4000,
      ttftMs: 1000,
      status: 'ok',
    },
    {
      timestamp: new Date(Date.now() - 60_000).toISOString(),
      model: 'qwen/qwen3.7-flash',
      provider: 'nanogpt',
      promptTokens: 0,
      completionTokens: 0,
      cachedTokens: 0,
      latencyMs: 1500,
      status: 'error',
      error: 'upstream 503 unavailable',
    },
  ],
  errorProvider: '',
  pending: {},
}

const CHART_FIXTURE = [
  { label: 'Oct 19', tokens: 1200, cost: 0.42, byModel: { claude: 1200 } },
  { label: 'Oct 20', tokens: 3400, cost: 1.15, byModel: { claude: 2000, gpt: 1400 } },
  { label: 'Oct 21', tokens: 5000, cost: 1.5, byModel: { claude: 4000, gpt: 1000 } },
]

let app: Dashboard

beforeAll(async () => {
  app = await startDashboard(20559)
  await app.page.route('**/api/usage/stats**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ ...STATS_FIXTURE, activeRequests: streamActive }),
    }),
  )
  await app.page.route('**/api/usage/stream**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: `data: ${JSON.stringify({ activeRequests: streamActive, recentRequests: [] })}\n\n`,
    }),
  )
  await app.page.route('**/api/usage/chart*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(CHART_FIXTURE),
    }),
  )
  await app.page.route('**/api/usage/dashboard', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ daily: [], nodes: [], models: [], lifetime: null }),
    }),
  )
  await app.page.route('**/api/usage/request-details**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ details: [], total: 0, limit: 20, offset: 0 }),
    }),
  )
}, SLOW)

afterAll(async () => {
  await app.stop()
})

describe('usage overview regressions', () => {
  test(
    'standby topology has no looping SVG animation',
    async () => {
      streamActive = []
      await app.page.goto(`${app.baseURL}/dashboard/usage`)
      await app.page.getByText('Routing Topology').waitFor({ timeout: SLOW })
      await app.page.getByText('NanoGPT').first().waitFor({ timeout: SLOW })
      const animated = await app.page
        .locator('[aria-label="Provider topology map"] svg animate')
        .count()
      expect(animated).toBe(0)
      const rings = app.page.locator('.topology-radar-ring')
      expect(await rings.count()).toBe(2)
      const ringAnimation = await rings.first().evaluate((el) => {
        const style = getComputedStyle(el)
        return `${style.animationName}|${style.animationDuration}|${style.animationIterationCount}`
      })
      expect(ringAnimation).toContain('topology-radar')
      expect(ringAnimation).toContain('4.4s')
      expect(ringAnimation).toContain('infinite')
    },
    SLOW,
  )

  test(
    'active NanoGPT keeps a readable name on the dark topology card',
    async () => {
      streamActive = [{ provider: 'nanogpt', model: 'qwen/qwen3.7-flash' }]
      await app.page.goto(`${app.baseURL}/dashboard/usage`)
      const node = app.page
        .locator('[aria-label="Provider topology map"] [role="button"]')
        .filter({ hasText: 'NanoGPT' })
        .first()
      await node.waitFor({ timeout: SLOW })
      await node.getByText('Live').waitFor({ timeout: SLOW })
      const label = node.locator('[title="NanoGPT"]').first()
      const color = await label.evaluate((el) => getComputedStyle(el).color)
      expect(color).not.toBe('rgb(17, 24, 39)')
      expect(color).toBe('rgb(20, 184, 166)')
    },
    SLOW,
  )

  test(
    'stacked chart bands use smooth curves instead of sharp peaks',
    async () => {
      streamActive = []
      await app.page.goto(`${app.baseURL}/dashboard/usage`)
      await openUsageTrend(app.page)
      const paths = app.page.locator('svg[aria-label="Usage trend chart"] path')
      expect(await paths.count()).toBe(2)
      const ds = await paths.evaluateAll((els) => els.map((el) => el.getAttribute('d') || ''))
      for (const d of ds) {
        expect(d).toContain(' C ')
      }
      // Band 1's bottom edge starts at the rightmost bucket and meets band 0's
      // top there; the old path read the forward bucket and twisted.
      expect(ds[1]).toContain('L 666,')
      expect(ds[0]).toContain(' 666,')
    },
    SLOW,
  )

  test(
    'cache hit KPI explains cached tokens as a share of input',
    async () => {
      streamActive = []
      await app.page.goto(`${app.baseURL}/dashboard/usage`)
      await app.page.getByText('Cache Hit Tokens').first().waitFor({ timeout: SLOW })
      await app.page.getByText('25% of input tokens').first().waitFor({ timeout: SLOW })
      await app.page.getByText('Prompt · 25% cache hit').first().waitFor({ timeout: SLOW })
    },
    SLOW,
  )

  test(
    'recent requests show cache hit tokens, in/out tokens and output speed',
    async () => {
      streamActive = []
      await app.page.goto(`${app.baseURL}/dashboard/usage`)
      await app.page.getByText('Recent Requests').waitFor({ timeout: SLOW })
      const input = app.page.locator('[title^="Input tokens:"]').first()
      await input.waitFor({ timeout: SLOW })
      expect(await input.innerText()).toContain('1,000')
      const output = app.page.locator('[title^="Output tokens:"]').first()
      expect(await output.innerText()).toContain('200')
      const cache = app.page.locator('[title="Cache hit 25% of input tokens"]').first()
      expect(await cache.innerText()).toContain('250')
      expect(await cache.innerText()).toContain('25%')
      await app.page.getByText('66.7/s').first().waitFor({ timeout: SLOW })
      await app.page.getByText('upstream 503 unavailable').first().waitFor({ timeout: SLOW })
      await app.page.getByText('Error', { exact: true }).first().waitFor({ timeout: SLOW })
    },
    SLOW,
  )
})
