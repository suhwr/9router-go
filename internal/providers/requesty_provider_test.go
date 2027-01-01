package providers

import (
	"slices"
	"testing"
)

func TestRequestyProvider_Config(t *testing.T) {
	cfg, ok := KnownProviders["requesty"]
	if !ok {
		t.Fatal("expected KnownProviders to contain 'requesty'")
	}
	if cfg.BaseURL != "https://router.requesty.ai/v1/chat/completions" {
		t.Errorf("requesty BaseURL = %q, want https://router.requesty.ai/v1/chat/completions", cfg.BaseURL)
	}
	if cfg.AuthHeader != "Authorization" || cfg.AuthScheme != "bearer" {
		t.Errorf("requesty auth = %s/%s, want Authorization/bearer", cfg.AuthHeader, cfg.AuthScheme)
	}
	if cfg.STTURL != "https://router.requesty.ai/v1/audio/transcriptions" {
		t.Errorf("requesty STTURL = %q, want https://router.requesty.ai/v1/audio/transcriptions", cfg.STTURL)
	}
}

func TestRequestyProvider_Registry(t *testing.T) {
	meta, ok := ProviderRegistry["requesty"]
	if !ok {
		t.Fatal("expected ProviderRegistry to contain 'requesty'")
	}
	if meta.Category != CategoryAPIKey {
		t.Errorf("requesty category = %q, want %q", meta.Category, CategoryAPIKey)
	}
	if meta.AuthType != "apikey" {
		t.Errorf("requesty AuthType = %q, want apikey", meta.AuthType)
	}
	if meta.ModelsFetcher == nil || meta.ModelsFetcher.URL != "https://router.requesty.ai/v1/models" {
		t.Errorf("requesty modelsFetcher = %+v, want live /v1/models catalogue", meta.ModelsFetcher)
	}
	if !meta.PassthroughModels {
		t.Error("requesty must accept arbitrary passthrough model ids")
	}
	if len(meta.ServiceKinds) == 0 {
		t.Error("requesty must publish at least one service kind")
	}
	if !slices.Contains(meta.ServiceKinds, "stt") {
		t.Errorf("requesty ServiceKinds = %v, want stt", meta.ServiceKinds)
	}
}

func TestRequestyProvider_ModelsAndAlias(t *testing.T) {
	for _, key := range []string{"requesty", "rq"} {
		models := GetProviderModels(key)
		for _, want := range []string{
			"anthropic/claude-sonnet-4-5",
			"anthropic/claude-haiku-4-5",
			"openai/gpt-4o",
			"google/gemini-2.5-flash",
			"deepseek/deepseek-chat",
			"deepinfra/openai/whisper-large-v3",
			"deepinfra/openai/whisper-large-v3-turbo",
			"scaleway/whisper-large-v3",
		} {
			found := false
			for _, m := range models {
				if m == want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("GetProviderModels(%q) is missing %q", key, want)
			}
		}
	}
	if got := ResolveAlias("rq"); got != "requesty" {
		t.Errorf("ResolveAlias(\"rq\") = %q, want requesty", got)
	}
	if got := ModelsListURL("requesty"); got != "https://router.requesty.ai/v1/models" {
		t.Errorf("ModelsListURL(\"requesty\") = %q, want https://router.requesty.ai/v1/models", got)
	}
}
