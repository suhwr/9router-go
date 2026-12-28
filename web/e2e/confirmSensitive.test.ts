/**
 * A copied session cookie must not be enough to change who controls the
 * gateway. The server refuses such a change with 403 `step_up_required`, and
 * the dashboard has to turn that into one question instead of an error.
 */
import { afterAll, beforeAll, describe, expect, test } from 'bun:test'
import type { Dashboard } from './harness'

import { PASSWORD, startDashboard } from './harness'

const SLOW = 30_000
let app: Dashboard

const dialog = () => app.page.getByRole('dialog', { name: 'Confirm your password' })
const password = () => dialog().getByLabel('Dashboard password')

/** Ends the grace period that signing in started. */
const forgetConfirmation = () => app.page.context().clearCookies({ name: 'step_up' })

async function askForBackup() {
  await app.page.getByRole('button', { name: 'Download Backup' }).click()
  await app.page.getByRole('dialog', { name: 'Confirm Download' }).getByRole('button', { name: 'Download', exact: true }).click()
}

beforeAll(async () => {
  app = await startDashboard(20701)
  await app.page.goto(`${app.baseURL}/dashboard/settings#database`)
  await app.page.getByRole('button', { name: 'Download Backup' }).waitFor()
}, 60_000)

afterAll(async () => {
  await app.stop()
})

describe('confirming a sensitive action', () => {
  test('a wrong password keeps the dialog open, the right one finishes the download', async () => {
    await forgetConfirmation()
    await askForBackup()
    await password().fill('not the password')
    await password().press('Enter')
    await dialog().getByRole('alert').waitFor()
    expect(await dialog().getByRole('alert').innerText()).toContain('Wrong password')

    const download = app.page.waitForEvent('download')
    await password().fill(PASSWORD)
    await dialog().getByRole('button', { name: 'Confirm password' }).click()
    expect((await download).suggestedFilename()).toStartWith('9router-backup-')
    await dialog().waitFor({ state: 'hidden' })
  }, SLOW)

  test('the next action within the grace period is not asked again', async () => {
    const download = app.page.waitForEvent('download')
    await askForBackup()
    await download
    expect(await dialog().count()).toBe(0)
  }, SLOW)

  test('Escape gives up without doing it', async () => {
    await forgetConfirmation()
    let failure = ''
    app.page.once('dialog', async (d) => {
      failure = d.message()
      await d.accept()
    })
    await askForBackup()
    await password().waitFor()
    expect(await password().evaluate((el) => el === document.activeElement)).toBe(true)
    await app.page.keyboard.press('Escape')
    await dialog().waitFor({ state: 'hidden' })
    await app.page.waitForTimeout(300)
    expect(failure).toContain('Confirm your password')
  }, SLOW)
})

describe('single sign-on screens', () => {
  test('the allowlist says that empty means nobody, and is saved', async () => {
    await app.page.getByRole('button', { name: /Security & Access/ }).click()
    await app.page.getByLabel('Authentication Mode').selectOption('oidc')
    const list = app.page.getByLabel('Allowed users')
    await app.page.getByText('nobody can sign in through SSO yet').waitFor()
    await list.fill('you@example.com\n@example.org')
    expect(await app.page.getByText('nobody can sign in through SSO yet').count()).toBe(0)
    await app.page.getByLabel('Authentication Mode').selectOption('password')

    await forgetConfirmation()
    const save = app.page.getByRole('button', { name: 'Save', exact: true }).last()
    await save.click()
    await password().fill(PASSWORD)
    await password().press('Enter')
    // Who may sign in is not decided by the password alone.
    await app.page.getByRole('dialog').getByText('9router-go allow-web-changes').waitFor()
    app.allowWebChanges()
    const saved = app.page.waitForResponse((r) => r.request().method() !== 'GET' && r.url().endsWith('/api/settings') && r.ok())
    await app.page.getByRole('dialog').getByRole('button', { name: 'Try again' }).click()
    await saved
    await app.page.reload()
    await app.page.getByLabel('Authentication Mode').selectOption('oidc')
    expect(await list.inputValue()).toBe('you@example.com\n@example.org')

    // The form sends every field, and used to send "login not required" for an
    // install where nobody had chosen.
    const status = await fetch(`${app.baseURL}/api/auth/status`).then((r) => r.json())
    expect(status.requireLogin).toBe(true)
  }, SLOW)

  test('the login page explains a refusal and never repeats text from the link', async () => {
    const visitor = await app.page.context().browser()!.newPage({ viewport: { width: 390, height: 844 } })
    await visitor.goto(`${app.baseURL}/login?error=sso_not_allowed`)
    await visitor.getByText('not on the list of allowed users').waitFor()
    await visitor.goto(`${app.baseURL}/login?error=Call+555+0100+to+unlock`)
    await visitor.getByText('Sign-in failed.').waitFor()
    expect(await visitor.getByText('555').count()).toBe(0)
    await visitor.close()
  }, SLOW)

  test('the second step asks for the code, and leads back to the password', async () => {
    const visitor = await app.page.context().browser()!.newPage({ viewport: { width: 390, height: 844 } })
    await visitor.goto(`${app.baseURL}/login?sso=totp`)
    await visitor.getByLabel('Authenticator or backup code').fill('000000')
    await visitor.getByRole('button', { name: 'Finish sign-in' }).click()
    await visitor.getByRole('alert').waitFor()
    expect(await visitor.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await visitor.getByRole('button', { name: 'Use another way to sign in' }).click()
    await visitor.locator('#login-password').waitFor()
    await visitor.close()
  }, SLOW)
})
