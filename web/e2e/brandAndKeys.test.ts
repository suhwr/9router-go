/**
 * Three things an upstream merge or a refactor removed without any test
 * noticing: the settings tabs with the login background, the operator's name on
 * the first frame, and the new secret after a key is regenerated.
 */
import { afterAll, beforeAll, describe, expect, test } from 'bun:test'

import { createKey, openRowMenu, startDashboard, type Dashboard } from './harness'

const SLOW = 60_000
const PIXEL = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==',
  'base64',
)
let app: Dashboard
let page: Dashboard['page']

beforeAll(async () => {
  app = await startDashboard(20713)
  page = app.page
}, SLOW)

afterAll(async () => {
  await app?.stop()
})

describe('settings tabs', () => {
  test('one group is shown at a time and a reload keeps it', async () => {
    await page.goto(`${app.baseURL}/dashboard/profile`)
    const heading = (name: string) => page.getByRole('heading', { name })
    await heading('Rebranding & White-Labeling').waitFor()
    expect(await heading('Runtime Storage').count()).toBe(0)
    await page.getByRole('button', { name: /Storage & Database/ }).click()
    await heading('Runtime Storage').waitFor()
    expect(await heading('Rebranding & White-Labeling').count()).toBe(0)
    await page.reload()
    await heading('Runtime Storage').waitFor()
  }, SLOW)

  test('an uploaded login background and a new name reach the login page', async () => {
    await page.goto(`${app.baseURL}/dashboard/profile#rebranding`)
    await page.reload()
    await page.getByRole('textbox', { name: 'Application Name Displayed' }).fill('Acme Gate')
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await page.getByRole('heading', { name: 'Acme Gate' }).waitFor()

    const chooser = page.waitForEvent('filechooser')
    await page.getByRole('button', { name: 'Upload Wallpaper' }).click()
    await (await chooser).setFiles({ name: 'bg.png', mimeType: 'image/png', buffer: PIXEL })
    await page.getByAltText('Background preview').waitFor()

    const status = await (await fetch(`${app.baseURL}/api/auth/status`)).json()
    expect(status.appName).toBe('Acme Gate')
    expect(status.loginBgUrl).toContain('/uploads/login-bg')
  }, SLOW)

  test('the operator name is there before any answer from the gateway', async () => {
    const held = Promise.withResolvers<void>()
    await page.route('**/api/settings', async (route) => {
      await held.promise
      await route.continue()
    })
    await page.goto(`${app.baseURL}/dashboard/endpoint`, { waitUntil: 'commit' })
    await page.locator('aside h1').waitFor()
    expect(await page.locator('aside h1').innerText()).toBe('Acme Gate')
    held.resolve()
    await page.unrouteAll({ behavior: 'wait' })
  }, SLOW)

  test('the version stays, with the commit, when the project name is hidden', async () => {
    await page.goto(`${app.baseURL}/dashboard/profile#rebranding`)
    await page.reload()
    await page.getByRole('switch', { name: 'Hide brand footer' }).click()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await page.waitForTimeout(500)
    await page.reload()
    const version = page.locator('aside').getByText(/^v\d+\.\d+\.\d+ · [0-9a-f]{8}$/)
    await version.waitFor()
    await page.waitForTimeout(3500) // past the delayed update check
    expect(await version.count()).toBe(1)
  }, SLOW)
})

test('regenerating a key shows the new secret, and it works', async () => {
  await page.goto(`${app.baseURL}/dashboard/endpoint`)
  const key = await createKey(page, 'Rotate Me')
  page.once('dialog', (d) => d.accept())
  await openRowMenu(page, key)
  await page.getByRole('menuitem', { name: 'Regenerate secret' }).click()
  const dialog = page.getByRole('dialog', { name: 'Your New API Key' })
  await dialog.getByRole('button', { name: 'Copy' }).waitFor()
  const secret = await dialog.getByLabel('New API key').inputValue()
  expect(secret).toStartWith('sk-')
  const res = await fetch(`${app.baseURL}/v1/models`, { headers: { Authorization: `Bearer ${secret}` } })
  expect(res.status).toBe(200)
  await dialog.getByRole('button', { name: 'Done' }).click()
  await dialog.waitFor({ state: 'detached' })
}, SLOW)
