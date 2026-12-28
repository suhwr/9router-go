import { describe, expect, it } from 'bun:test'
import { allowedUsersText, oidcClientSecretUpdate } from './oidcSettings'

// Issue #1749: a blank secret field must preserve the stored secret, so the
// settings payload carries the secret only when the operator typed one.
describe('oidcClientSecretUpdate', () => {
  const cases: { name: string; input: string; expected: Record<string, string> }[] = [
    { name: 'empty string sends nothing', input: '', expected: {} },
    { name: 'whitespace-only sends nothing', input: '   ', expected: {} },
    { name: 'a typed secret is sent', input: 'new-secret', expected: { oidcClientSecret: 'new-secret' } },
    {
      name: 'a typed secret is trimmed before sending',
      input: '  new-secret  ',
      expected: { oidcClientSecret: 'new-secret' },
    },
  ]

  for (const { name, input, expected } of cases) {
    it(name, () => {
      expect(oidcClientSecretUpdate(input)).toEqual(expected)
    })
  }

  it('never sends a blank secret that would clear the stored value', () => {
    expect('oidcClientSecret' in oidcClientSecretUpdate('')).toBe(false)
  })
})

it('the allowlist form shows a stored array one entry per line', () => {
  expect(allowedUsersText(['you@example.com', '@example.com'])).toBe('you@example.com\n@example.com')
  expect(allowedUsersText('you@example.com')).toBe('you@example.com')
  expect(allowedUsersText(undefined)).toBe('')
})
