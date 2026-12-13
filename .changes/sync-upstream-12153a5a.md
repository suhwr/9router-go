### Changed
- Synced merged `luqman-v1/9router-go` changes through `12153a5a` (upstream 1.9.19-exp.7, 175 commits). The fork's release metadata (`VERSION`, `CHANGELOG.md`, `updater.CurrentVersion`) stays at 1.9.18-exp.10, as in the af101894 sync.
- 19 conflicts resolved keeping the fork's behaviour and adding upstream's:
  - `internal/proxy/openai.go`: the fork's OpenAI/Anthropic SDK transport is kept; upstream's header-carried quota capture (#2137) runs in `captureHeaderQuota` on every SDK lane.
  - `internal/proxy/executor/openai.go`: the fork's provider-hook design is kept; signed-thinking recovery (#2141) is tried inside `repairOpenAIUpstreamError` before the Anthropic guard. The delivery code upstream moved to `openai_response.go` is no longer duplicated.
  - Chat/combo fallback: upstream's conversation-ownership refusal (Free-Pi) is honoured ahead of the fork's local admission refusal, pass-scoped in the combo loop.
  - Media: one `mediaForwardURL` builder on the fork's `cleanMediaBaseURL` rules for both lanes. Gateway credentials (`Authorization`, `X-Api-Key`, `Cookie`, `Proxy-Authorization`) are always dropped before the provider auth is set. Desearch joins `prepareWebMediaForwardRequest`. The fork's Gemini TTS lane is kept and now builds upstream's `speech_config` payload.
  - `router_routes.go`: upstream's split is taken; the fork's provider-node icon routes move to `router_dashboard_routes.go`.
  - Dashboard: Quota Tracker keeps the fork UI and gains upstream's provider ordering and ZCode claim/reset modals. The combo picker always lists named custom models (#2109). Add Connection gains the Azure deployment-pool check.
- Dependencies: Go toolchain 1.27.5, `golang.org/x/crypto` 0.60.0, `golang.org/x/net` 0.64.0, `beevik/etree` 1.7.1 (govulncheck advisories); the fork's `anthropic-sdk-go` and `openai-go` stay.
### Fixed
- `TestCombo_RegularPausedFailsOverAndAllCooldownReturns503` re-parks the accounts after the health reset, because the reset now clears the account cooldown too (upstream 7bc93a5c).
