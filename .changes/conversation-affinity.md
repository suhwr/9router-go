### Added
- **Conversation affinity (`conversationAffinity`, on by default).** Every turn of one conversation now stays on the combo member and the account that served it, so the upstream prompt cache for the conversation's prefix is read back instead of rebuilt on another member.
  - A client that sends no session header and no Claude metadata session is identified by `conversationFingerprint` (its opening typed message). The derived identity has its own context slot: the session slot also scopes the per-model rate limiter, and a per-conversation scope there would let one key multiply its budget.
  - Account affinity (`connections.go`, `fallback.go`) and the smart router's sticky model read the derived identity when no explicit session exists.
  - Combos with a rotating strategy (round-robin, sticky, random, strict-random, least-used, lkgp, pace) rotate on the combo-wide state, so new conversations still spread across members, and the conversation's pinned member leads. Before, round-robin moved a conversation to the next member on every new user turn.
  - The pin records the member that actually served. After a failover the conversation stays on the new member instead of bouncing back and paying for its prefix twice.
  - Priority strategies (fallback, cascade, capacity) keep the operator's order. Conversation-bound providers (free-pi) keep their existing seat pin.
  - The pin store is bounded (8192 conversations, 6 h idle TTL).
- Set `"conversationAffinity": false` in settings to restore per-request rotation.
