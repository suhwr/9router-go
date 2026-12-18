package providers

import "testing"

func TestNanoGPTProvider_ConfigAndRegistry(t *testing.T) {
	cfg, ok := KnownProviders["nanogpt"]
	if !ok {
		t.Fatal("expected KnownProviders to contain 'nanogpt'")
	}
	if cfg.BaseURL != "https://api.nano-gpt.com/api/v1/chat/completions" {
		t.Errorf("nanogpt BaseURL = %q", cfg.BaseURL)
	}
	if cfg.AuthHeader != "Authorization" || cfg.AuthScheme != "bearer" {
		t.Errorf("nanogpt auth = %s/%s", cfg.AuthHeader, cfg.AuthScheme)
	}
	meta, ok := ProviderRegistry["nanogpt"]
	if !ok {
		t.Fatal("expected ProviderRegistry to contain 'nanogpt'")
	}
	if meta.Category != CategoryAPIKey || meta.AuthType != "apikey" {
		t.Errorf("nanogpt meta = %+v", meta)
	}
	if meta.Color != "#14B8A6" {
		t.Errorf("nanogpt color = %q, want the readable teal brand color", meta.Color)
	}
	if !meta.PassthroughModels {
		t.Error("nanogpt must accept passthrough model ids")
	}
	if meta.ModelsFetcher == nil || meta.ModelsFetcher.URL != "https://api.nano-gpt.com/api/v1/models?detailed=true" {
		t.Errorf("nanogpt modelsFetcher = %+v", meta.ModelsFetcher)
	}
	if got := ResolveAlias("nano-gpt"); got != "nanogpt" {
		t.Errorf("ResolveAlias(nano-gpt) = %q", got)
	}
	if got := ModelsListURL("nanogpt"); got != "https://api.nano-gpt.com/api/v1/models?detailed=true" {
		t.Errorf("ModelsListURL(nanogpt) = %q", got)
	}
	if pol := DefaultRateLimitPolicy("nanogpt"); pol.Mode != RateLimitModeModel {
		t.Errorf("nanogpt rate policy = %+v, want model", pol)
	}
}

func TestNormalizeNanoGPTModels(t *testing.T) {
	items := []any{
		map[string]any{
			"id":                "google/gemma-4-26b-a4b-it",
			"name":              "Gemma 4",
			"context_length":    float64(262144),
			"max_output_tokens": float64(131072),
			"capabilities":      map[string]any{"vision": true, "reasoning": true, "tool_calling": true},
			"pricing":           map[string]any{"prompt": 0.0354},
		},
		map[string]any{
			"id":        "paused/model",
			"available": false,
		},
		map[string]any{
			"id":             "qwen/qwen3.7-flash",
			"context_length": float64(991808),
			"capabilities":   map[string]any{"vision": true, "reasoning": true},
		},
	}
	out := NormalizeNanoGPTModels(items)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2 (paused entry dropped)", len(out))
	}
	first := out[0]
	if first["contextLength"] != 262144 || first["maxOutputTokens"] != 131072 {
		t.Errorf("limits not normalized: %+v", first)
	}
	if first["isVL"] != true || first["isReasoning"] != true || first["kind"] != "llm" {
		t.Errorf("caps not normalized: %+v", first)
	}
	if _, ok := first["pricing"]; !ok {
		t.Error("pricing metadata should be preserved")
	}
	if out[1]["name"] != "qwen/qwen3.7-flash" {
		t.Errorf("missing name fallback: %+v", out[1])
	}
}
