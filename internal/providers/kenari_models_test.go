package providers

import "testing"

func TestNormalizeKenariModels(t *testing.T) {
	got := NormalizeKenariModels([]any{
		map[string]any{
			"id": "glm:free", "endpoints": []any{"chat"}, "max_output_tokens": float64(131072), "reasoning": true,
			"modalities": map[string]any{"input": []any{"text", "image"}}, "pricing": map[string]any{"free": true},
		},
		map[string]any{"id": "gpt-image-2", "endpoints": []any{"images"}},
		map[string]any{"id": "bare"},
		"not an object",
	})
	if len(got) != 2 || got[0]["id"] != "glm:free" || got[1]["id"] != "bare" {
		t.Fatalf("models = %v, want glm:free and bare", got)
	}
	if got[0]["maxOutputTokens"] != float64(131072) {
		t.Errorf("maxOutputTokens = %v, want 131072", got[0]["maxOutputTokens"])
	}
	caps := got[0]["capabilities"].(map[string]bool)
	if !caps["vision"] || !caps["reasoning"] || !caps["free"] {
		t.Errorf("capabilities = %v, want all true", caps)
	}
	if caps := got[1]["capabilities"].(map[string]bool); caps["vision"] || caps["reasoning"] || caps["free"] {
		t.Errorf("bare capabilities = %v, want all false", caps)
	}
}
