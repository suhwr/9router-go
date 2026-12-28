// What the login page says after an SSO redirect. The gateway sends short codes
// (internal/handlers/sso), never text.

const RETRY = 'Sign-in failed. Try again, or use the dashboard password.'

const TEXTS: Record<string, string> = {
  sso_allowlist_required:
    'SSO is not open yet: nobody is on the list of allowed users. Sign in with the password and fill in Settings, Single Sign-On.',
  sso_not_allowed: 'This account is not on the list of allowed users. Ask the owner of this gateway to add it.',
  sso_email_unverified:
    'Your SSO provider has not verified this email address. Verify it there, or ask the owner to allow your account by its subject id.',
  sso_settings_unavailable: 'The gateway could not read its settings. Try again in a moment.',
  sso_session_failed: 'The gateway could not start your session. Try again in a moment.',
  oidc_not_configured: 'OIDC sign-in is not fully set up. Use the dashboard password.',
  oidc_base_url_required: 'OIDC sign-in needs the public address of this gateway in its settings.',
  oidc_discovery_failed: 'The gateway could not reach your OIDC provider. Try again in a moment.',
  oidc_invalid_state: 'This sign-in link expired. Start again.',
  saml_not_configured: 'SAML sign-in is not fully set up. Use the dashboard password.',
  saml_base_url_required: 'SAML sign-in needs the public address of this gateway in its settings.',
  saml_invalid_state: 'This sign-in link expired. Start again.',
  tunnel_dashboard_disabled: 'The dashboard is switched off for this address. Open it on the local network instead.',
}

export function loginErrorText(code: string): string {
  if (Object.hasOwn(TEXTS, code)) return TEXTS[code]
  if (/^(oidc|saml)_[a-z_]+$/.test(code)) return 'Your SSO provider sent an answer this gateway could not accept. Start again.'
  return RETRY
}

/** The provider confirmed the account and the gateway waits for its own code. */
export function waitsForSsoCode(search: string): boolean {
  return new URLSearchParams(search).get('sso') === 'totp'
}
