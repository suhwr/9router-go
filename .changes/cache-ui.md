### Changed
- **Combo strategy picker leads with the everyday modes.** Fallback and Round Robin (plus Inherit) sit under "Common"; every other strategy is under "Advanced". No strategy was removed.
- **Random and Strict Random are no longer offered for a new choice.** A per-request shuffle moves each turn to a different member and discards the provider prompt cache. A combo already on one still shows it and keeps working.
- **Cache analytics no longer prints 0% for an upstream that never reports cache fields.** Such a row now reads "not reported", with a hint, since a 0% there claims a miss the data cannot show.

### Added
- **Conversation affinity toggle** in Token Saver → Caching (`settings.conversationAffinity`, default on).

### Tests
- e2e `conversationAffinity.test.ts`: the toggle defaults on and a flip persists across a reload; the picker shows Common/Advanced groups.
- e2e `comboOrderStrategies.test.ts` updated for upstream's group-based Combos page. It was already stale after the sync: the modal button is now "Create Combo", and cards render on `/dashboard/combos/all`.
