package handlers

import "testing"

func TestUsageKindFromEndpoint(t *testing.T) {
	cases := map[string]string{
		"/v1/chat/completions":       UsageKindLLM,
		"/v1/responses":              UsageKindLLM,
		"/v1/moderations":            UsageKindModeration,
		"/moderations?x=1":           UsageKindModeration,
		"/v1/audio/transcriptions":   UsageKindSTT,
		"/v1/audio/translations":     UsageKindSTT,
		"/v1/audio/speech":           UsageKindTTS,
		"/v1/audio/music":            UsageKindTTS,
		"/v1/audio/sound-generation": UsageKindTTS,
		"/v1/images/generations":     UsageKindImage,
		"/v1/images/edits":           UsageKindImage,
		"/v1/videos/generations":     UsageKindVideo,
		"/v1/embeddings":             UsageKindEmbedding,
		"/v1/multimodal-embeddings":  UsageKindEmbedding,
		"/v1/rerank":                 UsageKindEmbedding,
		"/v1/systemone":              UsageKindSystemOne,
		"/v1/search":                 UsageKindWebSearch,
		"/v1/web/fetch":              UsageKindWebFetch,
		"/v1/scrape":                 UsageKindWebFetch,
		"":                           UsageKindLLM,
	}
	for endpoint, want := range cases {
		if got := usageKindFromEndpoint(endpoint); got != want {
			t.Errorf("usageKindFromEndpoint(%q) = %q, want %q", endpoint, got, want)
		}
	}
}

func TestApplyUsageStatsTotalsSplitsLLMAndMedia(t *testing.T) {
	resp := &UsageStatsResponse{
		ByProvider: map[string]ProviderUsageItem{
			"openai": {Requests: 3, Errors: 1, PromptTokens: 100, CompletionTokens: 40, CachedTokens: 20, Cost: 0.5},
		},
		ByKind: map[string]KindUsageItem{
			UsageKindLLM:        {Requests: 2, Errors: 1, PromptTokens: 100, CompletionTokens: 40, CachedTokens: 20, Cost: 0.5},
			UsageKindModeration: {Requests: 1},
		},
	}
	applyUsageStatsTotals(resp)
	if resp.LLMTotals.Requests != 2 || resp.LLMTotals.PromptTokens != 100 || resp.LLMTotals.CachedTokens != 20 {
		t.Errorf("llm totals = %+v, want LLM-only 2 requests / 100 prompt / 20 cached", resp.LLMTotals)
	}
	if resp.MediaTotals.Requests != 1 || resp.MediaTotals.PromptTokens != 0 {
		t.Errorf("media totals = %+v, want 1 request with zero tokens", resp.MediaTotals)
	}
	if resp.TotalRequests != 3 || resp.TotalPromptTokens != 100 {
		t.Errorf("overall totals = %+v, want both lanes counted", resp)
	}
}
