### Changed

- **The Security page is split into four tabs:** Sign-in, Traffic & Blocking, Guardrails and Encryption. Each section loads and fails on its own, and errors appear next to the action that caused them.
- **Two-factor setup shows a QR code** and copies the key and backup codes.
- **Guardrail policies can be switched off without deleting them,** and their target is chosen from the real keys, combos, providers and models.
- **Changing the master key** generates one on request and says when `ROUTER_MASTER_KEY` has to be updated before the next restart.

### Fixed

- **The Security page no longer stops responding** when one client sends two requests in the same second.
- **Guardrail policies for a provider or a combo are applied.** They were saved but never matched. Policies for a model now also check the prompt, not only the answer.
- **The traffic ranking loads faster:** one pass over the log replaces several.
- **Moving a policy to a target that already has one** answers 409 with a reason instead of a database error.
- Programs on the gateway's own machine no longer get a Block button that always failed.
