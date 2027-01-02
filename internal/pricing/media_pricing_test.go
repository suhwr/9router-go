package pricing

import (
	"math"
	"testing"
)

func TestGetPricingForMediaModels(t *testing.T) {
	cases := []struct {
		provider   string
		model      string
		wantFound  bool
		wantInput  float64
		wantOutput float64
	}{
		{"openai", "whisper-1", true, 6.25, 0},
		{"requesty", "deepinfra/openai/whisper-large-v3-turbo", true, 0.21, 0},
		{"requesty", "deepinfra/openai/whisper-large-v3", true, 0.47, 0},
		{"gemini", "gemini-3.1-flash-tts-preview/Kore", true, 0.5, 10.0},
		{"gemini", "gemini-2.5-pro-preview-tts/Zephyr", true, 1.0, 20.0},
		{"gemini", "gemini-9.0-flash-tts-exp/Orus", true, 0.5, 10.0},
		{"openai", "gpt-4o-mini-tts", true, 0.6, 12.0},
		{"openai", "text-embedding-3-small", true, 0.02, 0},
		{"openai", "gpt-image-1", true, 5.0, 40.0},
		{"openai-compatible-custom", "gpt-image-2.5-sunburst-ext", true, 5.0, 40.0},
		{"openai", "omni-moderation-latest", true, 0, 0},
	}

	for _, tc := range cases {
		t.Run(tc.provider+"/"+tc.model, func(t *testing.T) {
			p, ok := GetPricingForModel(tc.provider, tc.model)
			if ok != tc.wantFound {
				t.Fatalf("GetPricingForModel(%q, %q) found=%v, want %v", tc.provider, tc.model, ok, tc.wantFound)
			}
			if !ok {
				return
			}
			if p.InputPer1M != tc.wantInput || p.OutputPer1M != tc.wantOutput {
				t.Errorf("GetPricingForModel(%q, %q) = (in=%v, out=%v), want (in=%v, out=%v)",
					tc.provider, tc.model, p.InputPer1M, p.OutputPer1M, tc.wantInput, tc.wantOutput)
			}
		})
	}
}

func TestEstimateCostMediaModels(t *testing.T) {
	// 1000 tokens of whisper-1 at $6.25/1M = $0.00625
	whisperCost := EstimateCost("openai", "whisper-1", TokenCounts{PromptTokens: 1000})
	if math.Abs(whisperCost-0.00625) > 1e-9 {
		t.Errorf("whisper-1 cost = %v, want 0.00625", whisperCost)
	}

	// gemini-3.1-flash-tts-preview/Kore: 1000 in ($0.5/1M) + 500 out ($10/1M) = $0.0055
	ttsCost := EstimateCost("gemini", "gemini-3.1-flash-tts-preview/Kore", TokenCounts{
		PromptTokens:     1000,
		CompletionTokens: 500,
	})
	if math.Abs(ttsCost-0.0055) > 1e-9 {
		t.Errorf("gemini tts cost = %v, want 0.0055", ttsCost)
	}

	// omni-moderation-latest is explicit zero.
	modCost := EstimateCost("openai", "omni-moderation-latest", TokenCounts{PromptTokens: 5000})
	if modCost != 0 {
		t.Errorf("omni-moderation-latest cost = %v, want 0", modCost)
	}
}
