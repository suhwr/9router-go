---
section: Features
---
Prevent duplicate API keys within the same provider on create, overwrite, update, and bulk-add:

- Compare trimmed API keys within the same canonical provider using SHA-256 + `crypto/subtle.ConstantTimeCompare` (`findDuplicateAPIKeyConnection`), keeping Vault-sealed credentials decrypted in memory and strictly preserving cross-provider isolation.
- Reject duplicates on `POST /api/connections` (including `allowOverwrite` against a different row) and `PUT /api/connections/{id}` / `PUT /api/providers/{id}` with `409 Conflict` (`code: "API_KEY_DUPLICATE"`), naming the existing connection without ever echoing the raw key.
- Run the duplicate check strictly after `requireStepUp` / `requireServer` so an un-confirmed session cannot probe key existence, and require server approval if `replace: true` attempts to redirect a stored key to another destination.
- Deduplicate repeated lines in `AddConnectionModal.svelte` bulk-add and report skipped duplicates separately from failures.
