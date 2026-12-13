### Added
- **Adaptive combo member order.** A member whose upstream keeps answering with a gateway fault (500–504, 529) moves to the back of the combo order for a window that doubles with each consecutive fault: 30 s, 1 m, 2 m, … up to 10 m. Its first success clears it. A fault more than 30 minutes after the previous one starts a fresh streak.
  - **Why:** the DB model lock for a gateway fault is a flat 30 s (`providers.GatewayFaultModelLockSec`), so a member that stays down was retried every half minute. Production showed two such members failing 711 and 564 times in about four hours, at ~11 s per failed try.
  - **What is not demoted:** a demoted member is moved, never removed, so it is still tried when every other member fails.
  - **What does not count as a fault:** response timeouts keep their own operator-set grace, and a 4xx, a rate limit, a client cancel, or a member that was skipped without an attempt do not count. Only a member's own attempts (read from the fallback attempt recorder) decide its outcome.
  - **Scope:** the state is in memory, per member entry, and shared across combos.
- Conversation pins and member health live in one store per `ChatHandler`, so handlers (and tests) do not share state.
