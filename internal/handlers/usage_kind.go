package handlers

import "strings"

// Usage kinds separate LLM chat traffic from the media lanes that share the
// same gateway and ledger. Moderation and transcription tokens are estimated
// from request bodies (and never hit prompt cache), so folding them into the
// chat totals made cache-hit and token evaluation misleading.
const (
	UsageKindLLM        = "llm"
	UsageKindSTT        = "stt"
	UsageKindTTS        = "tts"
	UsageKindImage      = "image"
	UsageKindVideo      = "video"
	UsageKindEmbedding  = "embedding"
	UsageKindModeration = "moderation"
	UsageKindWebSearch  = "webSearch"
	UsageKindWebFetch   = "webFetch"
	UsageKindSystemOne  = "systemone"
)

// usageKindFromEndpoint maps a usageHistory/requestDetails endpoint to the
// usage category the dashboard separates. Unknown and empty endpoints fall
// back to llm because legacy rows predate media tracking and were chat calls.
func usageKindFromEndpoint(endpoint string) string {
	e := strings.ToLower(strings.TrimSpace(endpoint))
	if e == "" {
		return UsageKindLLM
	}
	if i := strings.IndexByte(e, '?'); i >= 0 {
		e = e[:i]
	}
	switch {
	case strings.Contains(e, "/audio/transcriptions"), strings.Contains(e, "/audio/translations"):
		return UsageKindSTT
	case strings.Contains(e, "/audio/speech"), strings.Contains(e, "/audio/music"), strings.Contains(e, "/audio/sound-generation"):
		return UsageKindTTS
	case strings.Contains(e, "/images/generations"), strings.Contains(e, "/images/edits"):
		return UsageKindImage
	case strings.Contains(e, "/videos/"):
		return UsageKindVideo
	case strings.Contains(e, "embeddings"), strings.Contains(e, "/rerank"):
		return UsageKindEmbedding
	case strings.Contains(e, "/moderations"):
		return UsageKindModeration
	case strings.Contains(e, "/systemone"):
		return UsageKindSystemOne
	case strings.Contains(e, "/web/fetch"), strings.Contains(e, "/scrape"):
		return UsageKindWebFetch
	case strings.Contains(e, "/search"):
		return UsageKindWebSearch
	default:
		return UsageKindLLM
	}
}
