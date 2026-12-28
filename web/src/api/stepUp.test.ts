import { afterEach, describe, expect, test } from 'bun:test'
import { ApiError, request } from './runtime'
import { fetchConfirmed, onConfirmationNeeded, type Confirmation } from './stepUp'

const realFetch = globalThis.fetch
let stop = () => {}

afterEach(() => {
  globalThis.fetch = realFetch
  stop()
})

const refusal = { error: 'Confirm your password to continue', code: 'step_up_required', method: 'password', totpRequired: true }

// A gateway that refuses until the password was confirmed.
function gateway(answer: { confirmed: boolean }) {
  const calls: { path: string; body: unknown }[] = []
  globalThis.fetch = (async (path: string, init?: RequestInit) => {
    calls.push({ path, body: init?.body })
    return answer.confirmed ? Response.json({ ok: true }) : Response.json(refusal, { status: 403 })
  }) as typeof fetch
  return calls
}

describe('confirming a sensitive change', () => {
  test('asks once, then repeats the same request', async () => {
    const state = { confirmed: false }
    const calls = gateway(state)
    const asked: Confirmation[] = []
    stop = onConfirmationNeeded(async (what) => {
      asked.push(what)
      state.confirmed = true
      return true
    })
    const result = await request<{ ok: boolean }>('/api/settings', { method: 'PATCH', body: '{"a":1}' })
    expect(result.ok).toBe(true)
    expect(asked).toEqual([{ method: 'password', totpRequired: true }])
    expect(calls.map((c) => c.body)).toEqual(['{"a":1}', '{"a":1}'])
  })

  test('a change that needs the server asks for that next, and again until it is allowed', async () => {
    const answers = [
      Response.json(refusal, { status: 403 }),
      Response.json({ error: 'Allow it', code: 'server_approval_required' }, { status: 403 }),
      Response.json({ error: 'Allow it', code: 'server_approval_required' }, { status: 403 }),
      Response.json({ ok: true }),
    ]
    globalThis.fetch = (async () => answers.shift()!) as unknown as typeof fetch
    const asked: string[] = []
    stop = onConfirmationNeeded(async (what) => {
      asked.push(what.method)
      return true
    })
    expect((await fetchConfirmed('/api/settings', { method: 'PATCH' })).ok).toBe(true)
    expect(asked).toEqual(['password', 'server', 'server'])
  })

  test('cancelling reports the refusal and changes nothing', async () => {
    const calls = gateway({ confirmed: false })
    stop = onConfirmationNeeded(async () => false)
    const failure = await request('/api/settings', { method: 'PATCH' }).catch((e) => e)
    expect(failure).toBeInstanceOf(ApiError)
    expect(failure.status).toBe(403)
    expect(failure.message).toBe('Confirm your password to continue')
    expect(calls.length).toBe(1)
  })

  test('several refused requests share one question', async () => {
    const state = { confirmed: false }
    gateway(state)
    let asked = 0
    stop = onConfirmationNeeded(async () => {
      asked++
      await new Promise((r) => setTimeout(r, 5))
      state.confirmed = true
      return true
    })
    const all = await Promise.all([1, 2, 3].map(() => fetchConfirmed('/api/keys', { method: 'POST' })))
    expect(all.every((r) => r.ok)).toBe(true)
    expect(asked).toBe(1)
  })

  test('any other 403 is passed on untouched', async () => {
    globalThis.fetch = (async () => Response.json({ error: 'Access denied' }, { status: 403 })) as unknown as typeof fetch
    let asked = 0
    stop = onConfirmationNeeded(async () => (asked++, true))
    const res = await fetchConfirmed('/api/settings')
    expect(await res.json()).toEqual({ error: 'Access denied' })
    expect(asked).toBe(0)
  })
})
