package chat

import (
	"encoding/json"
	"strings"
)

// capabilityRejection names the typed refusals an OpenAI-compatible upstream
// answers when the chosen model cannot honour part of the request: a feature it
// lacks (tools, reasoning, response_format) or an output budget it will not
// grant. Both are facts about the model, so the same model serves the same
// request once the offending fields are gone.
func capabilityRejection(status int, body []byte) string {
	if status != 400 && status != 422 {
		return ""
	}
	text := strings.ToLower(string(body))
	switch {
	case strings.Contains(text, "unsupported_capability"):
		return "capability"
	case strings.Contains(text, "invalid_output_budget"):
		return "budget"
	}
	return ""
}

// maxCapabilityDegradeSteps bounds the retries on one model: each step removes
// more, so a model is asked at most this many extra times.
const maxCapabilityDegradeSteps = 3

// degradeChatBody returns the request with the next tier of fields removed, or
// nil when there is nothing left to remove for this kind of refusal.
//
// capability: 1 drops the optional knobs a lean model often lacks; 2 drops the
// tool surface and flattens tool history into prose (as combo fusion does for
// panel models); budget: 1 drops the client's output cap so the upstream's own
// default applies.
func degradeChatBody(body []byte, kind string, step int) []byte {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return nil
	}
	changed := false
	drop := func(keys ...string) {
		for _, k := range keys {
			if _, ok := obj[k]; ok {
				delete(obj, k)
				changed = true
			}
		}
	}
	switch kind {
	case "budget":
		if step != 1 {
			return nil
		}
		drop("max_tokens", "max_completion_tokens")
	case "capability":
		switch step {
		case 1:
			drop("reasoning_effort", "reasoning", "thinking", "response_format",
				"parallel_tool_calls", "stream_options", "logprobs", "top_logprobs",
				"logit_bias", "frequency_penalty", "presence_penalty", "seed",
				"max_completion_tokens", "store", "metadata", "service_tier", "prediction")
		case 2:
			if _, ok := obj["tools"]; !ok {
				if _, ok := obj["tool_choice"]; !ok {
					return nil
				}
			}
			stripped := stripToolsForNonToolModel(body)
			var out map[string]any
			if json.Unmarshal(stripped, &out) != nil || out == nil {
				return nil
			}
			obj, changed = out, true
		default:
			return nil
		}
	default:
		return nil
	}
	if !changed {
		return nil
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	return out
}
