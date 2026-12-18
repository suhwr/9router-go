### Changed
- **NanoGPT joins the readable provider palette.** Its catalog color moved from near-black `#111827` to teal `#14B8A6` (matching its artwork), so active topology labels stay readable without a special fallback.
- **Topology animations kept, made cheaper.** Radar rings now animate `transform`/`opacity` on CSS compositor layers instead of SMIL geometry attributes, and the gateway glow animates the opacity of a pre-painted layer instead of repainting `box-shadow` every frame.
- **Recent Requests is compact, fixed-column and aligned.** A shared header row (`Model / In / Out / Cache / tok/s`) and fixed column widths keep every row from shifting; the cache column now shows both hit tokens and the hit percentage of input tokens. Failed and canceled requests are included with a red status, error label and short error message, and old history rows get latency from `requestDetails`.
- **Cache hit wording is clearer on the Usage page.** The Overview KPI shows cached tokens as a percentage of input tokens; the breakdown tables show the same percentage; Cache Analytics combines cache read/write into one `Cache Tokens` card and clarifies Cache Rate vs token Cache Hit Rate.
### Fixed
- **Usage trend chart bands stack smoothly.** The lower edge of each stacked area reads the reversed bucket's cumulative value, and both edges use monotone cubic curves instead of straight segments, so bands no longer twist or look like sharp mountain peaks.
- **Recent request latency persists across restarts.** `latency_ms`/`ttft_ms` are stored beside token counts and exposed as `latencyMs`/`ttftMs` on recent-request rows; the SSE/REST merge keeps richer fields instead of blanking them.
### Tests
- Unit tests for topology text contrast, stacked-area geometry, cache hit percentage and stored recent latency parsing.
- e2e `usageTopologyChartCache.test.ts`: radar rings remain animated via CSS, active NanoGPT label stays readable, stacked chart bands meet at the right edge, cache KPI explains the hit share, and recent requests show cache/in/out/speed.
