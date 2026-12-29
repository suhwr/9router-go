/**
 * The Security page, driven end to end. It once broke on ordinary traffic: two
 * requests of one client in the same second gave two rows the same key, and
 * Svelte stopped updating the whole page.
 */
import { Database } from 'bun:sqlite'
import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import { createHmac } from 'node:crypto'
import { join } from 'node:path'

import { PASSWORD, startDashboard, type Dashboard } from './harness'

const SLOW = 40_000
const REMOTE = '203.0.113.7'
let app: Dashboard
let page: Dashboard['page']
const crashes: string[] = []
let backupCode = ''

const tab = (name: string) => page.getByRole('navigation', { name: 'Security sections' }).getByRole('button', { name })
const item = (text: string) => page.getByRole('listitem').filter({ hasText: text })

function totp(secret: string): string {
  const bits = [...secret.replace(/=+$/, '')]
    .map((c) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0'))
    .join('')
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)))
  const step = Buffer.alloc(8)
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000)))
  const mac = createHmac('sha1', key).update(step).digest()
  const at = mac[19] & 15
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0')
}

beforeAll(async () => {
  app = await startDashboard(20711)
  page = app.page
  page.on('pageerror', (err) => crashes.push(err.message))
  const db = new Database(join(app.dataDir, 'db', 'data.sqlite'))
  db.run('PRAGMA busy_timeout = 5000')
  const now = Date.now() * 1000
  const add = db.prepare(
    `INSERT INTO spam_requests (ts, client_ip, country, masked_key, status, status_code) VALUES (?, ?, '', 'sk-...test', ?, ?)`
  )
  for (let i = 0; i < 6; i++) add.run(now, '127.0.0.1', 'success', 200)
  for (let i = 0; i < 3; i++) add.run(now, REMOTE, 'error', 429)
  db.close()
  await page.goto(`${app.baseURL}/dashboard/security`)
  await tab('Sign-in').waitFor()
}, 60_000)

afterAll(async () => {
  await app?.stop()
})

describe('security page', () => {
  test('traffic: same-second requests are all listed, and a caller is blocked and unblocked', async () => {
    await tab('Traffic & Blocking').click()
    await item(REMOTE).first().waitFor()
    expect(await item('sk-...test').count()).toBe(11) // 2 addresses and 9 requests
    expect(new URL(page.url()).hash).toBe('#traffic')

    // The gateway cannot block its own machine, so it does not offer to.
    await page.getByText('Programs on this server').waitFor()
    expect(await page.getByTitle('Refuse every request from 127.0.0.1').count()).toBe(0)

    await page.getByTitle(`Refuse every request from ${REMOTE}`).click()
    await page.getByRole('button', { name: 'Block address' }).click()
    await page.getByTitle(`Allow ${REMOTE} again`).click()
    await page.getByText('No address is blocked.').waitFor()
  }, SLOW)

  test('traffic: a refused address says why, next to the field', async () => {
    await page.getByLabel('Block an address').fill('127.0.0.1')
    await page.locator('form').getByRole('button', { name: 'Block' }).click()
    await page.getByRole('button', { name: 'Block address' }).click()
    await page.locator('form').getByText('cannot block loopback').waitFor()
  }, SLOW)

  test('guardrails: a problem is shown in the editor, and a policy can be switched off and on', async () => {
    await tab('Guardrails').click()
    await page.getByRole('button', { name: 'New policy' }).click()
    const editor = page.getByRole('dialog', { name: 'New guardrail policy' })
    await editor.getByRole('button', { name: 'Create policy' }).click()
    expect(await editor.getByRole('alert').innerText()).toContain('name')
    await editor.getByLabel('Name').fill('Only one model')
    await editor.getByLabel('Applies to').selectOption('model')
    await editor.getByRole('button', { name: 'Create policy' }).click()
    await editor.getByText('Choose what the policy applies to.').waitFor()
    await editor.getByLabel('Which model').fill('gpt-4o')
    await editor.getByRole('button', { name: 'Create policy' }).click()

    const off = item('Only one model').getByRole('switch')
    await off.click()
    await page.waitForFunction(() => document.querySelector('li [role=switch]')?.getAttribute('aria-checked') === 'false')
    await page.reload()
    await item('Only one model').waitFor() // it used to vanish from the list
    expect(await off.getAttribute('aria-checked')).toBe('false')
  }, SLOW)

  test('guardrails: a second policy for the same target names the conflict', async () => {
    await page.getByRole('button', { name: 'New policy' }).click()
    const editor = page.getByRole('dialog', { name: 'New guardrail policy' })
    await editor.getByLabel('Name').fill('Again')
    await editor.getByLabel('Applies to').selectOption('model')
    await editor.getByLabel('Which model').fill('gpt-4o')
    await editor.getByRole('button', { name: 'Create policy' }).click()
    await editor.getByText('already exists').waitFor()
    await editor.getByRole('button', { name: 'Cancel' }).click()

    await page.getByTitle('Delete Only one model').click()
    await page.getByRole('button', { name: 'Delete policy' }).click()
    await page.getByText('No policies.').waitFor()
  }, SLOW)

  test('sign-in: two-factor is set up with a QR code, then turned off', async () => {
    await tab('Sign-in').click()
    await page.getByRole('button', { name: 'Set up two-factor' }).click()
    const qr = page.getByAltText('QR code for the authenticator app')
    await qr.waitFor()
    expect(await qr.evaluate((img: HTMLImageElement) => img.naturalWidth)).toBeGreaterThan(50)
    const secret = await page.locator('code').first().innerText()
    backupCode = await page.locator('span').getByText(/^[A-Z0-9]{4}-[A-Z0-9]{4}$/).first().innerText()

    await page.getByLabel('Code from the app').fill('000000')
    await page.getByRole('button', { name: 'Turn on' }).click()
    await page.locator('form').getByText(/invalid|wrong/i).waitFor()

    await page.getByLabel('Code from the app').fill(totp(secret))
    await page.getByRole('button', { name: 'Turn on' }).click()
    await page.getByRole('button', { name: 'Turn off' }).waitFor()
  }, SLOW)

  test('signing in with two-factor: the code has its own step, and only a wrong code is an error', async () => {
    const visitor = await page.context().browser()!.newPage({ viewport: { width: 390, height: 844 } })
    await visitor.goto(`${app.baseURL}/login`)
    await visitor.locator('#login-password').fill(PASSWORD)
    await visitor.getByRole('button', { name: 'Login', exact: true }).click()
    const code = visitor.getByLabel('Authenticator or backup code')
    await code.waitFor()
    expect(await visitor.getByRole('alert').count()).toBe(0)
    expect(await visitor.locator('#login-password').count()).toBe(0)
    expect(await code.evaluate((el) => el === document.activeElement)).toBe(true)
    if (process.env.LOGIN_SHOT) await visitor.screenshot({ path: process.env.LOGIN_SHOT })

    await code.fill('000000')
    await visitor.getByRole('button', { name: 'Finish sign-in' }).click()
    await visitor.getByRole('alert').getByText('Invalid authenticator code').waitFor()

    // Simulate a low-end phone closing/reloading the tab while switching to an
    // authenticator app: /login must resume on the code step without re-typing
    // the password.
    await visitor.reload()
    await code.waitFor()
    expect(await visitor.locator('#login-password').count()).toBe(0)

    // Going back cancels the pending step cleanly so password login works again.
    await visitor.getByRole('button', { name: 'Back to password' }).click()
    await visitor.locator('#login-password').fill(PASSWORD)
    await visitor.getByRole('button', { name: 'Login', exact: true }).click()
    await code.waitFor()

    // Reload once more and finish sign-in with only the backup code (no password in memory).
    await visitor.reload()
    await code.waitFor()
    await code.fill(backupCode)
    await visitor.getByRole('button', { name: 'Finish sign-in' }).click()
    await visitor.waitForURL('**/dashboard/**')
    await visitor.close()
  }, SLOW)

  test('audit log: earlier steps are listed, searchable and unaltered', async () => {
    await tab('Audit log').click()
    await item('Two-factor settings').first().waitFor()
    expect(await item('127.0.0.1').count()).toBeGreaterThan(0)

    await page.getByLabel('Search the audit log').fill('no-such-action')
    await page.getByRole('button', { name: 'Search', exact: true }).click()
    await page.getByText('Nothing matches.').waitFor()
    await page.getByLabel('Search the audit log').fill('blocked-ips')
    await page.getByRole('button', { name: 'Search', exact: true }).click()
    await item('blocked-ips').first().waitFor()

    await page.getByLabel('Result').selectOption('Failed')
    await item('Failed').first().waitFor()
    await page.getByRole('button', { name: 'Check for tampering' }).click()
    await page.getByText(/entries are unchanged/).waitFor()
  }, SLOW)

  test('encryption: the page states where the key is and offers no way to change it', async () => {
    await tab('Encryption').click()
    await page.getByText('In the data folder', { exact: true }).waitFor()
    await page.getByText('9router-go rotate-key', { exact: true }).waitFor()
    expect(await page.locator('main input').count()).toBe(0)
    const res = await page.request.post(`${app.baseURL}/api/vault/rotate`, { data: { masterKey: 'x' } })
    expect([404, 405]).toContain(res.status())
  }, SLOW)

  test('a section that fails to load says so and can be retried, the rest still works', async () => {
    await page.route('**/api/auth/totp', (route) => route.fulfill({ status: 500, json: { error: 'database is locked' } }))
    await tab('Sign-in').click()
    await page.getByRole('alert').getByText('database is locked').waitFor()
    await page.getByText('Nobody is locked out.').waitFor()
    await page.unroute('**/api/auth/totp')
    await page.getByRole('button', { name: 'Try again' }).click()
    await page.getByRole('button', { name: 'Turn off' }).waitFor()
  }, SLOW)

  test('nothing crashed along the way', () => expect(crashes).toEqual([]))
})
