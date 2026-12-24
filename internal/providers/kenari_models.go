package providers

import "slices"

// NormalizeKenariModels maps kenari.id catalogue rows onto the fields the
// dashboard import reads. Kenari states its output limit, modalities and free
// tier under its own names, and lists image, video, music and audio models that
// this gateway's kenari lane, a chat endpoint, cannot serve; those are dropped.
func NormalizeKenariModels(items []any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if endpoints, ok := m["endpoints"].([]any); ok && len(endpoints) > 0 && !slices.Contains(endpoints, any("chat")) {
			continue
		}
		if limit, ok := m["max_output_tokens"]; ok && limit != nil {
			m["maxOutputTokens"] = limit
		}
		modalities, _ := m["modalities"].(map[string]any)
		input, _ := modalities["input"].([]any)
		reasoning, _ := m["reasoning"].(bool)
		pricing, _ := m["pricing"].(map[string]any)
		free, _ := pricing["free"].(bool)
		m["capabilities"] = map[string]bool{
			"vision":    slices.Contains(input, any("image")),
			"reasoning": reasoning,
			"free":      free,
		}
		out = append(out, m)
	}
	return out
}
