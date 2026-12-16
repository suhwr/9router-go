package providers

import (
	json "encoding/json/v2"
	"strings"
)

// NormalizeNanoGPTModels converts NanoGPT's detailed /api/v1/models?detailed=true
// entries into the dashboard catalogue shape:
//   - drops paused entries marked available:false,
//   - exposes contextLength / maxOutputTokens (camelCase) from NanoGPT's
//     context_length / max_output_tokens,
//   - exposes isVL / isReasoning from the detailed capabilities block,
//   - preserves pricing, description, and reasoning metadata untouched.
func NormalizeNanoGPTModels(models any) []map[string]any {
	items := nanoGPTItemsAsMaps(models)
	out := make([]map[string]any, 0, len(items))
	for _, raw := range items {
		if raw == nil {
			continue
		}
		id, _ := raw["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if available, ok := raw["available"].(bool); ok && !available {
			continue
		}
		entry := make(map[string]any, len(raw)+6)
		for k, v := range raw {
			entry[k] = v
		}
		if _, exists := entry["contextLength"]; !exists {
			if n := nanogptFirstPositiveInt(raw, "context_length", "contextLength", "context_window", "contextWindow"); n > 0 {
				entry["contextLength"] = n
			}
		}
		if _, exists := entry["maxOutputTokens"]; !exists {
			if n := nanogptFirstPositiveInt(raw, "max_output_tokens", "maxOutputTokens", "max_completion_tokens", "maxOutput"); n > 0 {
				entry["maxOutputTokens"] = n
			}
		}
		if caps, ok := raw["capabilities"].(map[string]any); ok {
			if _, exists := entry["isVL"]; !exists {
				if vision, ok := caps["vision"].(bool); ok {
					entry["isVL"] = vision
				}
			}
			if _, exists := entry["isReasoning"]; !exists {
				if reasoning, ok := caps["reasoning"].(bool); ok {
					entry["isReasoning"] = reasoning
				}
			}
			if _, exists := entry["kind"]; !exists {
				if tools, ok := caps["tool_calling"].(bool); ok {
					entry["supportsTools"] = tools
				}
			}
		}
		if name, _ := entry["name"].(string); strings.TrimSpace(name) == "" {
			entry["name"] = id
		}
		// Keep a stable category/type label the dashboard picker understands.
		if _, exists := entry["kind"]; !exists {
			entry["kind"] = "llm"
		}
		out = append(out, entry)
	}
	return out
}

func nanoGPTItemsAsMaps(models any) []map[string]any {
	switch typed := models.(type) {
	case nil:
		return nil
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	raw, err := json.Marshal(models)
	if err != nil {
		return nil
	}
	var out []map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func nanogptFirstPositiveInt(m map[string]any, keys ...string) int {
	for _, key := range keys {
		v, ok := m[key]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			if n > 0 {
				return int(n)
			}
		case float32:
			if n > 0 {
				return int(n)
			}
		case int:
			if n > 0 {
				return n
			}
		case int64:
			if n > 0 {
				return int(n)
			}
		}
	}
	return 0
}
