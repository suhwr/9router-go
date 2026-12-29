---
section: Security
---
Replace the uniform 10-minute password+2FA step-up prompt with a 4-tier confirmation policy so daily dashboard edits no longer interrupt workflows while critical actions remain strongly protected:

- Tier 1 (session only): routine non-security actions (combos, prompts, variants, model breaker resets, cache clears, capability overrides, vacuum, and 1-click API key disable).
- Tier 2 (password only, 60 min): moderate operational/account edits (adding/updating/deleting connections or proxy pools, OAuth flows, IP blocklist, guardrails, system restart, and default-deny for newly added routes).
- Tier 3 (password + 2FA when enabled, 30 min): critical security actions (creating/importing/rotating/deleting/re-enabling gateway API keys, TOTP management, database backup/import, lengthening `sessionTimeout`, sealed secrets, and changing the dashboard password while 2FA is active).
- Tier 4 (password + 2FA + `9router-go allow-web-changes`): host/takeover actions, including `POST /api/oauth/*/auto-import`.

The `step_up` cookie now HMAC-authenticates its assurance level (`p` vs `2`) bound to the session token so a password-only confirmation can never be forged, upgraded, or used to bypass Tier 3/4 guards.
