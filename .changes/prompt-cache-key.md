### Added
- **`prompt_cache_key` on the official OpenAI lane.** When the client did not set one, requests to the `openai` provider carry a `prompt_cache_key`. OpenAI routes requests that share a prefix and a key to the same cache, so the turns of one conversation read back the same cache.
  - The key is a SHA-256 hash of the conversation identity: the client's session, or the derived conversation key. The raw session id is never sent.
  - A client's own `prompt_cache_key` always wins. A request with no conversation identity is unchanged.
- The derived conversation key moved to `handlerutil` (`WithConversationKey`, `GetConversationKey`, `AffinityKey`), so executors can read it without importing the chat handler.

### Tests
- `TestRTKKeepsEarlierTurnsStable` pins that RTK leaves every earlier message byte-identical when a conversation grows. A tool-output filter that treated the newest result differently would move the prefix every turn and make every turn a prompt-cache miss.
