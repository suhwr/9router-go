package providers

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// RequestyFailoverMaxPriceRatio bounds internal auto-failover inside Requesty:
// if the #1 cheapest variant is unavailable, the smart router may only fall
// back to another hosting variant whose effective session cost is within this
// multiplier of the cheapest candidate. Variants above this ceiling are never
// auto-selected on failover so a down cheap host cannot silently blow the bill
// on a 3-4x more expensive host; instead, the error bubbles out to 9router's
// Combo fallback.
const RequestyFailoverMaxPriceRatio = 1.75

// RequestyLatencyHysteresisMs is the EWMA TTFT threshold (in milliseconds)
// above which a host starts receiving a latency degradation penalty. Keeping a
// generous floor prevents ping-ponging between hosts over minor 100-300ms
// jitter, which would otherwise break Prompt Cache HITs.
const RequestyLatencyHysteresisMs = 5000.0

// RequestyPriceTier represents one prompt-token pricing tier from Requesty's
// /v1/models `pricing` array.
type RequestyPriceTier struct {
	PromptTokensThreshold int      `json:"prompt_tokens_threshold"`
	InputPrice            float64  `json:"input_price"`
	OutputPrice           float64  `json:"output_price"`
	CachedPrice           *float64 `json:"cached_price,omitempty"`
	CachingPrice          *float64 `json:"caching_price,omitempty"`
}

// RequestyModelEntry is one upstream hosting variant from
// https://router.requesty.ai/v1/models (e.g. "deepinfra/deepseek-v4.1-flash-1017").
type RequestyModelEntry struct {
	ID                    string              `json:"id"`
	Provider              string              `json:"-"` // derived prefix before "/"
	CanonicalName         string              `json:"model_canonical_name"`
	ModelLab              string              `json:"model_lab"`
	API                   string              `json:"api"`
	HasRegionSuffix       bool                `json:"-"`
	InputPrice            float64             `json:"input_price"`
	OutputPrice           float64             `json:"output_price"`
	CachedPrice           *float64            `json:"cached_price,omitempty"`
	CachingPrice          *float64            `json:"caching_price,omitempty"`
	Pricing               []RequestyPriceTier `json:"pricing,omitempty"`
	ContextWindow         int                 `json:"context_window"`
	MaxOutputTokens       int                 `json:"max_output_tokens"`
	SupportsCaching       bool                `json:"supports_caching"`
	SupportsToolCalling   bool                `json:"supports_tool_calling"`
	SupportsVision        bool                `json:"supports_vision"`
	SupportsReasoning     bool                `json:"supports_reasoning"`
	SupportsJSONObject    bool                `json:"supports_output_json_object"`
	SupportsJSONSchema    bool                `json:"supports_output_json_schema"`
	Retires               string              `json:"retires,omitempty"`
	Quantization          string              `json:"quantization,omitempty"`
	Geolocation           string              `json:"geolocation,omitempty"`
}

// Normalize derives Provider, CanonicalName fallback, and HasRegionSuffix.
func (e *RequestyModelEntry) Normalize() {
	e.ID = strings.TrimSpace(e.ID)
	e.ModelLab = strings.ToLower(strings.TrimSpace(e.ModelLab))
	e.API = strings.ToLower(strings.TrimSpace(e.API))
	e.Quantization = strings.ToLower(strings.TrimSpace(e.Quantization))
	if idx := strings.Index(e.ID, "/"); idx > 0 {
		e.Provider = strings.ToLower(strings.TrimSpace(e.ID[:idx]))
		rest := e.ID[idx+1:]
		e.HasRegionSuffix = strings.Contains(rest, "@")
		if strings.TrimSpace(e.CanonicalName) == "" {
			if at := strings.Index(rest, "@"); at > 0 {
				rest = rest[:at]
			}
			e.CanonicalName = rest
		}
	} else {
		e.HasRegionSuffix = strings.Contains(e.ID, "@")
		if strings.TrimSpace(e.CanonicalName) == "" {
			e.CanonicalName = e.ID
		}
	}
	e.CanonicalName = strings.TrimSpace(e.CanonicalName)
}

// IsRetired reports whether the entry has a `retires` timestamp in the past.
func (e RequestyModelEntry) IsRetired(now time.Time) bool {
	if strings.TrimSpace(e.Retires) == "" {
		return false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, strings.TrimSpace(e.Retires)); err == nil {
			return !t.After(now)
		}
	}
	return false
}

// RequestyRequestRequirements describes what capabilities and prompt size the
// incoming chat request needs so the smart router never picks a host that
// lacks tools, vision, structured output, or enough context window.
type RequestyRequestRequirements struct {
	NeedsTools            bool
	NeedsVision           bool
	NeedsJSONSchema       bool
	NeedsJSONObject       bool
	NeedsReasoning        bool
	EstimatedPromptTokens int
}

// RequestyRuntimeStats is the live per-variant telemetry snapshot fed into the
// scorer by the executor. Zero value means "no runtime observations yet".
type RequestyRuntimeStats struct {
	EWMAFirstTokenMs    float64
	Samples             int
	ConsecutiveFailures int
	CooldownUntil       time.Time
	CacheObserved       bool
	CacheHitRate        float64 // 0..1 EWMA of cached_tokens / prompt_tokens
}

// IsSeverelyDegraded reports whether live telemetry shows sustained latency
// degradation severe enough to break sticky session affinity.
func (s RequestyRuntimeStats) IsSeverelyDegraded() bool {
	return s.Samples >= 3 && s.EWMAFirstTokenMs > RequestyLatencyHysteresisMs*1.4
}

// RankedRequestyCandidate is one scored hosting variant for a canonical model.
type RankedRequestyCandidate struct {
	Entry               RequestyModelEntry
	EffectiveCostPer1M  float64 // cache-aware simulated session cost (USD / 1M tokens)
	InputPer1M          float64
	OutputPer1M         float64
	CachedPer1M         float64 // effective cached read cost (USD / 1M tokens)
	Score               float64 // composite score (lower is better)
	InCooldown          bool
	WithinPriceBudget   bool
	FirstParty          bool
}

// RequestyCatalog indexes Requesty's /v1/models by canonical model name
// (lowercased) and by full wire ID.
type RequestyCatalog struct {
	ByCanonical map[string][]RequestyModelEntry
	ByID        map[string]RequestyModelEntry
	FetchedAt   time.Time
}

// LookupCanonical returns all hosting variants for a canonical model name
// (case-insensitive).
func (c *RequestyCatalog) LookupCanonical(canonical string) []RequestyModelEntry {
	if c == nil {
		return nil
	}
	return c.ByCanonical[strings.ToLower(strings.TrimSpace(canonical))]
}

// ParseRequestyCatalog parses the JSON body of GET /v1/models into an indexed
// RequestyCatalog.
func ParseRequestyCatalog(raw []byte) (*RequestyCatalog, error) {
	var resp struct {
		Data []RequestyModelEntry `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return buildRequestyCatalog(resp.Data), nil
}

// ParseRequestyCatalogItems converts a decoded `[]any` slice (from
// connections_models.go) into a RequestyCatalog.
func ParseRequestyCatalogItems(items []any) *RequestyCatalog {
	if len(items) == 0 {
		return &RequestyCatalog{
			ByCanonical: map[string][]RequestyModelEntry{},
			ByID:        map[string]RequestyModelEntry{},
			FetchedAt:   time.Now(),
		}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return &RequestyCatalog{
			ByCanonical: map[string][]RequestyModelEntry{},
			ByID:        map[string]RequestyModelEntry{},
			FetchedAt:   time.Now(),
		}
	}
	var entries []RequestyModelEntry
	_ = json.Unmarshal(raw, &entries)
	return buildRequestyCatalog(entries)
}

func buildRequestyCatalog(entries []RequestyModelEntry) *RequestyCatalog {
	cat := &RequestyCatalog{
		ByCanonical: make(map[string][]RequestyModelEntry, len(entries)/3+1),
		ByID:        make(map[string]RequestyModelEntry, len(entries)),
		FetchedAt:   time.Now(),
	}
	for i := range entries {
		e := entries[i]
		e.Normalize()
		if e.ID == "" || e.CanonicalName == "" {
			continue
		}
		cat.ByID[e.ID] = e
		key := strings.ToLower(e.CanonicalName)
		cat.ByCanonical[key] = append(cat.ByCanonical[key], e)
	}
	return cat
}

// selectRequestyPriceTier picks the active pricing tier for estPromptTokens.
func selectRequestyPriceTier(e RequestyModelEntry, estPromptTokens int) (in, out float64, cached, caching *float64) {
	in = e.InputPrice
	out = e.OutputPrice
	cached = e.CachedPrice
	caching = e.CachingPrice
	if len(e.Pricing) == 0 {
		return in, out, cached, caching
	}
	bestIdx := -1
	bestThreshold := -1
	for i, tier := range e.Pricing {
		if tier.PromptTokensThreshold <= estPromptTokens && tier.PromptTokensThreshold >= bestThreshold {
			bestThreshold = tier.PromptTokensThreshold
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		// Fall back to the lowest-threshold tier.
		minThreshold := math.MaxInt
		for i, tier := range e.Pricing {
			if tier.PromptTokensThreshold < minThreshold {
				minThreshold = tier.PromptTokensThreshold
				bestIdx = i
			}
		}
	}
	if bestIdx >= 0 {
		t := e.Pricing[bestIdx]
		if t.InputPrice > 0 || in == 0 {
			in = t.InputPrice
		}
		if t.OutputPrice > 0 || out == 0 {
			out = t.OutputPrice
		}
		if t.CachedPrice != nil {
			cached = t.CachedPrice
		}
		if t.CachingPrice != nil {
			caching = t.CachingPrice
		}
	}
	return in, out, cached, caching
}

// EffectiveSessionCostPer1M estimates the real-world cost (USD per 1M tokens)
// over a multi-turn agentic/chat session (1 cache write + ~5 cached turns +
// fresh user/tool inputs + assistant outputs).
//
// Why this matters:
//   - Some hosts charge 4x input_price for caching_price (cache write surcharge)
//     while another host for the exact same model has zero write surcharge and
//     a 10x cheaper cached_price.
//   - Hosts with supports_caching == false pay full input_price every turn and
//     receive a 1.35x penalty so cache-capable hosts win unless dramatically
//     more expensive.
func EffectiveSessionCostPer1M(e RequestyModelEntry, estPromptTokens int) (effectivePer1M, inputPer1M, outputPer1M, cachedPer1M float64) {
	in, out, cachedPtr, cachingPtr := selectRequestyPriceTier(e, estPromptTokens)
	inputPer1M = in * 1_000_000
	outputPer1M = out * 1_000_000

	if e.SupportsCaching {
		cacheRead := in * 0.5
		if cachedPtr != nil {
			cacheRead = *cachedPtr
		}
		cacheWrite := in
		if cachingPtr != nil {
			cacheWrite = *cachingPtr
		}
		cachedPer1M = cacheRead * 1_000_000
		// Multi-turn session weights:
		// 62% cached read + 13% amortized cache write + 10% fresh input + 15% output
		unit := 0.62*cacheRead + 0.13*cacheWrite + 0.10*in + 0.15*out
		effectivePer1M = unit * 1_000_000
		return effectivePer1M, inputPer1M, outputPer1M, cachedPer1M
	}

	cachedPer1M = inputPer1M
	unit := (0.85*in + 0.15*out) * 1.35
	effectivePer1M = unit * 1_000_000
	return effectivePer1M, inputPer1M, outputPer1M, cachedPer1M
}

// RankRequestyCandidates filters and scores all hosting variants of a
// canonical Requesty model for the given request requirements and live
// telemetry snapshot.
//
// Lower Score wins. Cooldown variants are kept at the tail so callers can
// inspect them or use them only as a last resort.
func RankRequestyCandidates(
	entries []RequestyModelEntry,
	req RequestyRequestRequirements,
	statsFn func(id string) RequestyRuntimeStats,
	now time.Time,
) []RankedRequestyCandidate {
	if len(entries) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	// Filter 1: drop retired & non-chat entries.
	base := make([]RequestyModelEntry, 0, len(entries))
	for _, e := range entries {
		e.Normalize()
		if e.ID == "" || e.IsRetired(now) {
			continue
		}
		if e.API != "" && e.API != "chat" {
			continue
		}
		base = append(base, e)
	}
	if len(base) == 0 {
		return nil
	}

	// Filter 2: capability-aware filter (tools, vision, json_schema, json_object,
	// context window). If a metadata flag would eliminate *every* candidate,
	// gracefully relax only that flag so we never fail unnecessarily due to
	// incomplete catalog metadata.
	filtered := applyRequestyCapFilter(base, req)

	ranked := make([]RankedRequestyCandidate, 0, len(filtered))
	for _, e := range filtered {
		eff, in1M, out1M, cached1M := EffectiveSessionCostPer1M(e, req.EstimatedPromptTokens)
		score := eff
		if score <= 0 {
			// Free / zero-priced entries still need deterministic ordering.
			score = 0.0001
		}

		firstParty := e.ModelLab != "" && strings.EqualFold(e.Provider, e.ModelLab)
		// Slight 5% tie-breaker for first-party hosts (breaks ties when prices
		// are equal like anthropic/ vs bedrock/ vs vertex/, without ever
		// overriding a meaningfully cheaper third-party host).
		if firstParty {
			score *= 0.95
		}
		// Prefer global endpoints over regional @eu-* / @us-* suffixes when
		// pricing is identical.
		if e.HasRegionSuffix {
			score *= 1.06
		}
		// Mild penalty for aggressive 4-bit quantization when full/fp8 exists.
		if strings.Contains(e.Quantization, "int4") || strings.Contains(e.Quantization, "fp4") {
			score *= 1.08
		}
		// Slight context-window headroom preference on near-ties (up to ~2%).
		if e.ContextWindow >= 200000 {
			score *= 0.99
		}

		var st RequestyRuntimeStats
		if statsFn != nil {
			st = statsFn(e.ID)
		}
		inCooldown := !st.CooldownUntil.IsZero() && now.Before(st.CooldownUntil)

		// Hysteresis latency penalty: only penalize sustained slowness above
		// RequestyLatencyHysteresisMs (5s TTFT) so normal jitter never flips
		// hosts and destroys Prompt Cache HITs.
		if st.Samples >= 3 && st.EWMAFirstTokenMs > RequestyLatencyHysteresisMs {
			excess := (st.EWMAFirstTokenMs - RequestyLatencyHysteresisMs) / RequestyLatencyHysteresisMs
			if excess > 2.0 {
				excess = 2.0
			}
			score *= 1.0 + excess
		}
		// Observed cache-miss penalty: if a host advertises caching but has
		// delivered near-zero cache hits over >=5 real turns, nudge away.
		if e.SupportsCaching && st.Samples >= 5 && st.CacheObserved && st.CacheHitRate < 0.05 {
			score *= 1.25
		}

		ranked = append(ranked, RankedRequestyCandidate{
			Entry:              e,
			EffectiveCostPer1M: eff,
			InputPer1M:         in1M,
			OutputPer1M:        out1M,
			CachedPer1M:        cached1M,
			Score:              score,
			InCooldown:         inCooldown,
			FirstParty:         firstParty,
		})
	}

	sort.SliceStable(ranked, func(i, j int) bool {
		// Healthy candidates always rank before cooled-down candidates.
		if ranked[i].InCooldown != ranked[j].InCooldown {
			return !ranked[i].InCooldown
		}
		if math.Abs(ranked[i].Score-ranked[j].Score) > 1e-9 {
			return ranked[i].Score < ranked[j].Score
		}
		// Deterministic final tie-breaker by ID.
		return ranked[i].Entry.ID < ranked[j].Entry.ID
	})

	// Anti-boncos price budget: anchor to the lowest effective cost among all
	// capability-eligible candidates (not just healthy ones, so if the cheap
	// host is in cooldown we still refuse to silently jump to a 4x host!).
	minCost := math.MaxFloat64
	for _, c := range ranked {
		if c.EffectiveCostPer1M < minCost {
			minCost = c.EffectiveCostPer1M
		}
	}
	for i := range ranked {
		if minCost <= 0 {
			ranked[i].WithinPriceBudget = ranked[i].EffectiveCostPer1M <= 0.05
		} else {
			ranked[i].WithinPriceBudget = ranked[i].EffectiveCostPer1M <= minCost*RequestyFailoverMaxPriceRatio
		}
	}
	return ranked
}

func applyRequestyCapFilter(entries []RequestyModelEntry, req RequestyRequestRequirements) []RequestyModelEntry {
	cur := entries
	filter := func(pred func(RequestyModelEntry) bool) {
		matched := make([]RequestyModelEntry, 0, len(cur))
		for _, e := range cur {
			if pred(e) {
				matched = append(matched, e)
			}
		}
		if len(matched) > 0 {
			cur = matched
		}
	}
	if req.NeedsTools {
		filter(func(e RequestyModelEntry) bool { return e.SupportsToolCalling })
	}
	if req.NeedsVision {
		filter(func(e RequestyModelEntry) bool { return e.SupportsVision })
	}
	if req.NeedsJSONSchema {
		filter(func(e RequestyModelEntry) bool { return e.SupportsJSONSchema })
	} else if req.NeedsJSONObject {
		filter(func(e RequestyModelEntry) bool { return e.SupportsJSONObject || e.SupportsJSONSchema })
	}
	if req.NeedsReasoning {
		filter(func(e RequestyModelEntry) bool { return e.SupportsReasoning })
	}
	if req.EstimatedPromptTokens > 0 {
		filter(func(e RequestyModelEntry) bool {
			return e.ContextWindow <= 0 || e.ContextWindow >= req.EstimatedPromptTokens
		})
	}
	return cur
}

// formatPriceCompact formats a USD-per-1M-tokens price cleanly for UI badges.
func formatPriceCompact(per1M float64) string {
	switch {
	case per1M <= 0:
		return "$0"
	case per1M < 0.01:
		return fmt.Sprintf("$%.4f", per1M)
	case per1M < 1.0:
		return fmt.Sprintf("$%.2f", per1M)
	default:
		s := fmt.Sprintf("$%.2f", per1M)
		return strings.TrimSuffix(s, ".00")
	}
}

// GroupRequestyCanonicalModels collapses Requesty's raw /v1/models list (~796
// host-prefixed entries) into canonical smart-routed model entries (~212
// models), enriched with the smart-selected primary host, pricing summary,
// cache support, context window, and capabilities for the dashboard import UI.
func GroupRequestyCanonicalModels(rawItems []any, now time.Time) []map[string]any {
	cat := ParseRequestyCatalogItems(rawItems)
	if len(cat.ByCanonical) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	keys := make([]string, 0, len(cat.ByCanonical))
	for k := range cat.ByCanonical {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		ranked := RankRequestyCandidates(cat.ByCanonical[k], RequestyRequestRequirements{}, nil, now)
		if len(ranked) == 0 {
			continue
		}
		win := ranked[0]
		var fallbacks []string
		hasVision := win.Entry.SupportsVision
		hasReasoning := win.Entry.SupportsReasoning
		for _, cand := range ranked[1:] {
			if cand.WithinPriceBudget && len(fallbacks) < 3 {
				fallbacks = append(fallbacks, cand.Entry.Provider)
			}
			if cand.WithinPriceBudget {
				hasVision = hasVision || cand.Entry.SupportsVision
				hasReasoning = hasReasoning || cand.Entry.SupportsReasoning
			}
		}

		badge := fmt.Sprintf("%s · %s/%s", win.Entry.Provider, formatPriceCompact(win.InputPer1M), formatPriceCompact(win.OutputPer1M))
		if win.Entry.SupportsCaching {
			badge += " · cache"
		}

		item := map[string]any{
			"id":            win.Entry.CanonicalName,
			"object":        "model",
			"owned_by":      win.Entry.ModelLab,
			"smart_route":   badge,
			"smart_meta": map[string]any{
				"winner":          win.Entry.ID,
				"provider":        win.Entry.Provider,
				"inputPer1M":      win.InputPer1M,
				"outputPer1M":     win.OutputPer1M,
				"cachedPer1M":     win.CachedPer1M,
				"effectivePer1M":  win.EffectiveCostPer1M,
				"supportsCaching": win.Entry.SupportsCaching,
				"variantsCount":   len(ranked),
				"fallbacks":       fallbacks,
			},
			"capabilities": map[string]any{
				"vision":    hasVision,
				"reasoning": hasReasoning,
			},
		}
		if win.Entry.ContextWindow > 0 {
			item["context_length"] = win.Entry.ContextWindow
		}
		if win.Entry.MaxOutputTokens > 0 {
			item["max_completion_tokens"] = win.Entry.MaxOutputTokens
		}
		if win.EffectiveCostPer1M == 0 {
			item["isFree"] = true
		}
		out = append(out, item)
	}
	return out
}
