import { describe, expect, test } from 'bun:test'
import { loginErrorText, waitsForSsoCode } from './ssoLogin'

describe('SSO answers on the login page', () => {
  test('codes from the redirect become sentences', () => {
    for (const code of ['sso_allowlist_required', 'sso_not_allowed', 'sso_email_unverified', 'oidc_token_exchange_failed', 'saml_invalid_response']) {
      const text = loginErrorText(code)
      expect(text).not.toContain('_')
      expect(text.length).toBeGreaterThan(20)
    }
  })

  // ?error= is part of a link anybody can send, so its text must not be shown
  // as if the gateway had said it.
  test('text that is not a known code is not repeated', () => {
    expect(loginErrorText('Call +1 555 0100 to unlock your account')).toBe(
      'Sign-in failed. Try again, or use the dashboard password.'
    )
  })

  test('only the pending second step asks for a code', () => {
    expect(waitsForSsoCode('?sso=totp')).toBe(true)
    expect(waitsForSsoCode('?error=sso_not_allowed')).toBe(false)
  })
})
