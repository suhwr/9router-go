package providers

import (
	"testing"
	"time"
)

func f64ptr(v float64) *float64 { return &v }

func TestRankRequestyCandidates_AntiBoncosCheapestCacheAware(t *testing.T) {
	now := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	entries := []RequestyModelEntry{
		{
			// First-party DeepSeek: 3-4x pricier + 4x cache write surcharge!
			ID: "deepseek/deepseek-v4.1-flash-1017", CanonicalName: "deepseek-v4.1-flash-1017", ModelLab: "deepseek",
			InputPrice: 3e-7, OutputPrice: 1.2e-6, CachedPrice: f64ptr(6e-9), CachingPrice: f64ptr(1.2e-6),
			SupportsCaching: true, SupportsToolCalling: true, ContextWindow: 1000000,
		},
		{
			// DeepInfra: cheap input/output, ultra-cheap cached read, no write surcharge.
			ID: "deepinfra/deepseek-v4.1-flash-1017", CanonicalName: "deepseek-v4.1-flash-1017", ModelLab: "deepseek",
			InputPrice: 9.8e-8, OutputPrice: 2.94e-7, CachedPrice: f64ptr(2.94e-9),
			SupportsCaching: true, SupportsToolCalling: true, ContextWindow: 1000000,
		},
		{
			// Relace: slightly cheaper raw input but pricier output & cached read.
			ID: "relace/deepseek-v4.1-flash-1017", CanonicalName: "deepseek-v4.1-flash-1017", ModelLab: "deepseek",
			InputPrice: 7e-8, OutputPrice: 5e-7, CachedPrice: f64ptr(8e-9), CachingPrice: f64ptr(7e-8),
			SupportsCaching: true, SupportsToolCalling: true, ContextWindow: 1000000,
		},
	}

	ranked := RankRequestyCandidates(entries, RequestyRequestRequirements{NeedsTools: true}, nil, now)
	if len(ranked) != 3 {
		t.Fatalf("got %d ranked candidates, want 3", len(ranked))
	}
	if ranked[0].Entry.ID != "deepinfra/deepseek-v4.1-flash-1017" {
		t.Fatalf("winner = %s, want deepinfra/deepseek-v4.1-flash-1017", ranked[0].Entry.ID)
	}
	if !ranked[0].WithinPriceBudget {
		t.Error("expected winner to be WithinPriceBudget")
	}
	// Expensive 4x first-party must be outside auto-failover price budget!
	for _, c := range ranked {
		if c.Entry.ID == "deepseek/deepseek-v4.1-flash-1017" && c.WithinPriceBudget {
			t.Errorf("expected expensive deepseek/ variant (eff=$%.4f vs min=$%.4f) to be outside WithinPriceBudget",
				c.EffectiveCostPer1M, ranked[0].EffectiveCostPer1M)
		}
	}
}

func TestRankRequestyCandidates_FirstPartyTieBreakerAndNoRegion(t *testing.T) {
	now := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	entries := []RequestyModelEntry{
		{
			ID: "bedrock/claude-sonnet-5-5@eu-central-1", CanonicalName: "claude-sonnet-5-5", ModelLab: "anthropic",
			InputPrice: 2.2e-6, OutputPrice: 1.1e-5, CachedPrice: f64ptr(1.1e-7), CachingPrice: f64ptr(2.75e-6),
			SupportsCaching: true, ContextWindow: 200000,
		},
		{
			ID: "bedrock/claude-sonnet-5-5", CanonicalName: "claude-sonnet-5-5", ModelLab: "anthropic",
			InputPrice: 2e-6, OutputPrice: 1e-5, CachedPrice: f64ptr(1e-7), CachingPrice: f64ptr(2.5e-6),
			SupportsCaching: true, ContextWindow: 200000,
		},
		{
			ID: "vertex/claude-sonnet-5-5", CanonicalName: "claude-sonnet-5-5", ModelLab: "anthropic",
			InputPrice: 2e-6, OutputPrice: 1e-5, CachedPrice: f64ptr(1e-7), CachingPrice: f64ptr(2.5e-6),
			SupportsCaching: true, ContextWindow: 200000,
		},
		{
			ID: "anthropic/claude-sonnet-5-5", CanonicalName: "claude-sonnet-5-5", ModelLab: "anthropic",
			InputPrice: 2e-6, OutputPrice: 1e-5, CachedPrice: f64ptr(1e-7), CachingPrice: f64ptr(2.5e-6),
			SupportsCaching: true, ContextWindow: 200000,
		},
	}

	ranked := RankRequestyCandidates(entries, RequestyRequestRequirements{}, nil, now)
	if len(ranked) != 4 {
		t.Fatalf("got %d ranked, want 4", len(ranked))
	}
	if ranked[0].Entry.ID != "anthropic/claude-sonnet-5-5" {
		t.Fatalf("winner = %s, want anthropic/claude-sonnet-5-5", ranked[0].Entry.ID)
	}
	if ranked[len(ranked)-1].Entry.ID != "bedrock/claude-sonnet-5-5@eu-central-1" {
		t.Fatalf("last = %s, want regional bedrock variant last", ranked[len(ranked)-1].Entry.ID)
	}
}

func TestRankRequestyCandidates_CapabilityAndTieredPricing(t *testing.T) {
	now := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	entries := []RequestyModelEntry{
		{
			ID: "cheap-novision/m1", CanonicalName: "m1", ModelLab: "lab",
			InputPrice: 1e-7, OutputPrice: 2e-7, SupportsCaching: true, SupportsVision: false, ContextWindow: 256000,
		},
		{
			ID: "vision-tiered/m1", CanonicalName: "m1", ModelLab: "lab",
			InputPrice: 2e-7, OutputPrice: 4e-7, SupportsCaching: true, SupportsVision: true, ContextWindow: 256000,
			Pricing: []RequestyPriceTier{
				{PromptTokensThreshold: 0, InputPrice: 2e-7, OutputPrice: 4e-7, CachedPrice: f64ptr(2e-8)},
				{PromptTokensThreshold: 128000, InputPrice: 1e-6, OutputPrice: 2e-6, CachedPrice: f64ptr(5e-7)},
			},
		},
		{
			ID: "vision-flat/m1", CanonicalName: "m1", ModelLab: "lab",
			InputPrice: 3e-7, OutputPrice: 6e-7, CachedPrice: f64ptr(3e-8), SupportsCaching: true, SupportsVision: true, ContextWindow: 256000,
		},
	}

	// Short prompt with vision: vision-tiered wins (and cheap-novision is filtered out).
	short := RankRequestyCandidates(entries, RequestyRequestRequirements{NeedsVision: true, EstimatedPromptTokens: 4000}, nil, now)
	if len(short) != 2 || short[0].Entry.ID != "vision-tiered/m1" {
		t.Fatalf("short vision winner = %+v, want vision-tiered/m1", short)
	}

	// Long prompt (>128k) with vision: vision-flat wins because vision-tiered jumps 5x!
	long := RankRequestyCandidates(entries, RequestyRequestRequirements{NeedsVision: true, EstimatedPromptTokens: 150000}, nil, now)
	if len(long) != 2 || long[0].Entry.ID != "vision-flat/m1" {
		t.Fatalf("long vision winner = %+v, want vision-flat/m1", long)
	}
}

func TestRankRequestyCandidates_LatencyHysteresisAndCooldown(t *testing.T) {
	now := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	entries := []RequestyModelEntry{
		{
			ID: "a/m1", CanonicalName: "m1", ModelLab: "lab",
			InputPrice: 1e-7, OutputPrice: 3e-7, CachedPrice: f64ptr(1e-8), SupportsCaching: true,
		},
		{
			ID: "b/m1", CanonicalName: "m1", ModelLab: "lab",
			InputPrice: 1.2e-7, OutputPrice: 3.6e-7, CachedPrice: f64ptr(1.2e-8), SupportsCaching: true,
		},
	}

	// Minor jitter (800ms vs 250ms) MUST NOT flip the cheaper winner (protects Prompt Cache).
	minorStats := func(id string) RequestyRuntimeStats {
		if id == "a/m1" {
			return RequestyRuntimeStats{Samples: 10, EWMAFirstTokenMs: 800}
		}
		return RequestyRuntimeStats{Samples: 10, EWMAFirstTokenMs: 250}
	}
	r1 := RankRequestyCandidates(entries, RequestyRequestRequirements{}, minorStats, now)
	if r1[0].Entry.ID != "a/m1" {
		t.Fatalf("minor latency jitter flipped winner to %s, want a/m1", r1[0].Entry.ID)
	}

	// Sustained severe slowness (9500ms TTFT) DOES demote a/m1 to b/m1.
	slowStats := func(id string) RequestyRuntimeStats {
		if id == "a/m1" {
			return RequestyRuntimeStats{Samples: 5, EWMAFirstTokenMs: 9500}
		}
		return RequestyRuntimeStats{Samples: 5, EWMAFirstTokenMs: 400}
	}
	r2 := RankRequestyCandidates(entries, RequestyRequestRequirements{}, slowStats, now)
	if r2[0].Entry.ID != "b/m1" {
		t.Fatalf("severe latency did not demote a/m1: winner = %s", r2[0].Entry.ID)
	}

	// Cooldown moves a/m1 behind b/m1 immediately.
	coolStats := func(id string) RequestyRuntimeStats {
		if id == "a/m1" {
			return RequestyRuntimeStats{CooldownUntil: now.Add(time.Minute)}
		}
		return RequestyRuntimeStats{}
	}
	r3 := RankRequestyCandidates(entries, RequestyRequestRequirements{}, coolStats, now)
	if r3[0].Entry.ID != "b/m1" || !r3[1].InCooldown {
		t.Fatalf("cooldown did not demote a/m1: %+v", r3)
	}
}

func TestGroupRequestyCanonicalModels(t *testing.T) {
	now := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	raw := []any{
		map[string]any{
			"id": "deepseek/deepseek-v4.1-flash-1017", "model_canonical_name": "deepseek-v4.1-flash-1017", "model_lab": "deepseek",
			"input_price": 3e-7, "output_price": 1.2e-6, "cached_price": 6e-9, "caching_price": 1.2e-6,
			"supports_caching": true, "supports_vision": true, "supports_reasoning": true, "context_window": 1000000, "max_output_tokens": 64000,
		},
		map[string]any{
			"id": "deepinfra/deepseek-v4.1-flash-1017", "model_canonical_name": "deepseek-v4.1-flash-1017", "model_lab": "deepseek",
			"input_price": 9.8e-8, "output_price": 2.94e-7, "cached_price": 2.94e-9,
			"supports_caching": true, "supports_vision": true, "supports_reasoning": true, "context_window": 1000000, "max_output_tokens": 64000,
		},
	}

	grouped := GroupRequestyCanonicalModels(raw, now)
	if len(grouped) != 1 {
		t.Fatalf("got %d canonical models, want 1", len(grouped))
	}
	if grouped[0]["id"] != "deepseek-v4.1-flash-1017" {
		t.Fatalf("canonical id = %v", grouped[0]["id"])
	}
	meta, _ := grouped[0]["smart_meta"].(map[string]any)
	if meta["winner"] != "deepinfra/deepseek-v4.1-flash-1017" {
		t.Fatalf("smart winner = %v, want deepinfra/deepseek-v4.1-flash-1017", meta["winner"])
	}
}
