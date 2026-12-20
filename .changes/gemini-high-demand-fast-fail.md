### Fixed
- Gemini's 503 "This model is currently experiencing high demand. Spikes in demand are usually temporary." response is now classified as a model-wide unavailable error. `retryTransientUpstream` skips its per-account sleep retries, the single-provider fallback stops after the first refusal instead of walking every API key, and the model is parked for the short pause window; the provider breaker stays exempt so healthy sibling models keep serving.
- Applied after syncing upstream `1624644d`, whose `connect_budget` timer now stops at `GotConn` so slow Gemini response headers are no longer cut at 45s.
- Added regression coverage in `internal/providers/model_fit_error_test.go` and `internal/handlers/chat/gemini_high_demand_test.go`.
