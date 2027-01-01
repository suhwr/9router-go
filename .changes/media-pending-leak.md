### Fix stuck "active stream" animation on Routing Topology for media combos

- **Backend (`internal/handlers/media/usage.go`, `media_forward.go`)**: a media request routed through a combo (`/v1/search`, audio transcription) opened its in-flight counter under the combo's provider-less target, and `recordMediaPendingTarget` only closed the previous bucket when its provider was non-empty. The first bucket was never decremented, so the topology card kept animating Bing/Requesty until a restart. The pending context now tracks whether a bucket was opened (`opened`) and is seeded with the initial target.
- Regression test: `TestRecordMediaPendingTargetClosesEmptyProviderBucket`.
- No upstream reference; local bug fix.
