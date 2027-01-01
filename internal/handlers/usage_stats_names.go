package handlers

import (
	"9router/proxy/internal/db"
	"math"
	"strings"
)

func loadUsageStatsNames(repo *db.Repo) (connMap, nodeNameMap, keyNames map[string]string) {
	// Load connection mapping for friendly account names
	connMap = make(map[string]string)
	if conns, err := repo.GetProviderConnections("", true); err == nil {
		for _, c := range conns {
			name := c.ID
			if c.Name != nil && *c.Name != "" {
				name = *c.Name
			} else if c.Email != nil && *c.Email != "" {
				name = *c.Email
			}
			connMap[c.ID] = name
		}
	}

	// Load provider nodes for custom reverse-proxy display names
	nodeNameMap = make(map[string]string)
	if nodes, err := repo.GetProviderNodes(); err == nil {
		for _, n := range nodes {
			if n.ID != "" && n.Name != nil && *n.Name != "" {
				nodeNameMap[n.ID] = *n.Name
			}
		}
	}

	// Friendly names for the API-key breakdown. The stored value is not
	// uniform across the shared database: rows this build writes keep only
	// the masked key, while rows the Next.js dashboard wrote keep the full
	// one. Index both forms so a stored row resolves either way.
	keyNames = make(map[string]string)
	if keys, err := repo.GetApiKeys(); err == nil {
		for _, k := range keys {
			if k.Name == nil || *k.Name == "" {
				continue
			}
			if db.IsHashedKeyRow(k) {
				if m := maskAPIKeyForStats(k.Key); m != "" && m != "***" {
					keyNames[m] = *k.Name
				}
				continue
			}
			trimmed := strings.TrimSpace(k.Key)
			if trimmed != "" {
				keyNames[trimmed] = *k.Name
				if m := maskAPIKeyForStats(trimmed); m != "" {
					keyNames[m] = *k.Name
				}
			}
			keyNames[k.Key] = *k.Name
			if m := maskAPIKeyForStats(k.Key); m != "" {
				keyNames[m] = *k.Name
			}
		}
	}
	return connMap, nodeNameMap, keyNames
}

// applyUsageStatsTotals rolls the per-provider buckets up into the response
// totals. A bucket's requests already include its failures, whichever store the
// window was read from.
func applyUsageStatsTotals(resp *UsageStatsResponse) {
	for _, p := range resp.ByProvider {
		resp.TotalRequests += p.Requests
		resp.TotalErrors += p.Errors
		resp.TotalPromptTokens += p.PromptTokens
		resp.TotalCompletionTokens += p.CompletionTokens
		resp.TotalCachedTokens += p.CachedTokens
		resp.TotalCost += p.Cost
	}
	// Split the window into LLM and media totals. Media lanes (moderation,
	// STT/TTS, image, embeddings, web tools) are request-counted but carry no
	// LLM token/cache numbers, so the KPI row can evaluate cache-hit rate on
	// LLM traffic alone without folding media zero rows into the denominator.
	for kind, k := range resp.ByKind {
		if kind == UsageKindLLM || kind == "" {
			resp.LLMTotals.Requests += k.Requests
			resp.LLMTotals.Errors += k.Errors
			resp.LLMTotals.PromptTokens += k.PromptTokens
			resp.LLMTotals.CompletionTokens += k.CompletionTokens
			resp.LLMTotals.CachedTokens += k.CachedTokens
			resp.LLMTotals.Cost += k.Cost
		} else {
			resp.MediaTotals.Requests += k.Requests
			resp.MediaTotals.Errors += k.Errors
			resp.MediaTotals.PromptTokens += k.PromptTokens
			resp.MediaTotals.CompletionTokens += k.CompletionTokens
			resp.MediaTotals.CachedTokens += k.CachedTokens
			resp.MediaTotals.Cost += k.Cost
		}
	}
	if resp.TotalRequests > 0 {
		successful := max(resp.TotalRequests-resp.TotalErrors, 0)
		rate := math.Round(float64(successful)/float64(resp.TotalRequests)*1000) / 10
		resp.SuccessRate = &rate
	}
}
