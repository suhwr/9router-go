package executor

import (
	"bytes"
	"net/http"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/providers"
	"encoding/json/jsontext"
	json "encoding/json/v2"
)

func renameMaxTokensBody(body []byte) []byte {
	var m map[string]jsontext.Value
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	raw, ok := m["max_tokens"]
	if !ok {
		return body
	}
	if _, exists := m["max_completion_tokens"]; !exists {
		m["max_completion_tokens"] = raw
	}
	delete(m, "max_tokens")
	out, err := marshalStable(m)
	if err != nil {
		return body
	}
	return out
}

// isStrictOpenAIReasoningModel reports whether model on OpenAI rejects custom
// sampling parameters (top_p, penalties, logprobs, and non-default temperature).
func isStrictOpenAIReasoningModel(model string, hasEffort bool, effort string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 {
		m = m[idx+1:]
	}
	if idx := strings.IndexByte(m, '['); idx >= 0 {
		m = m[:idx]
	}
	switch {
	case m == "o1" || strings.HasPrefix(m, "o1-"),
		m == "o3" || strings.HasPrefix(m, "o3-"),
		m == "o4" || strings.HasPrefix(m, "o4-"):
		return true
	case m == "gpt-5" || strings.HasPrefix(m, "gpt-5-2025"),
		strings.HasPrefix(m, "gpt-5-mini"),
		strings.HasPrefix(m, "gpt-5-nano"),
		strings.HasPrefix(m, "gpt-5-pro"),
		strings.HasPrefix(m, "gpt-5-codex"):
		return true
	case strings.HasPrefix(m, "gpt-5") && !strings.HasPrefix(m, "gpt-5-chat"):
		return hasEffort && effort != "" && effort != "none"
	default:
		return false
	}
}

// stripOpenAISamplingParams deletes sampling fields unsupported by OpenAI
// reasoning models, preserving temperature only when it equals 1.
func stripOpenAISamplingParams(body []byte, force bool) ([]byte, bool) {
	var m map[string]jsontext.Value
	if err := json.Unmarshal(body, &m); err != nil || len(m) == 0 {
		return body, false
	}
	if !force {
		var model string
		if rawModel, ok := m["model"]; ok {
			_ = json.Unmarshal(rawModel, &model)
		}
		var effort string
		var hasEffort bool
		if rawEffort, ok := m["reasoning_effort"]; ok {
			_ = json.Unmarshal(rawEffort, &effort)
			hasEffort = true
		} else if rawReasoning, ok := m["reasoning"]; ok {
			var r struct {
				Effort string `json:"effort"`
			}
			if json.Unmarshal(rawReasoning, &r) == nil && r.Effort != "" {
				effort = r.Effort
				hasEffort = true
			}
		}
		if !isStrictOpenAIReasoningModel(model, hasEffort, effort) {
			return body, false
		}
	}
	changed := false
	for _, key := range []string{"top_p", "frequency_penalty", "presence_penalty", "logprobs", "top_logprobs"} {
		if _, ok := m[key]; ok {
			delete(m, key)
			changed = true
		}
	}
	if rawTemp, ok := m["temperature"]; ok {
		var temp float64
		if err := json.Unmarshal(rawTemp, &temp); err != nil || temp != 1 {
			delete(m, "temperature")
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	out, err := marshalStable(m)
	if err != nil {
		return body, false
	}
	return out, true
}

func sanitizeOpenAIReasoningBody(body []byte) []byte {
	out, changed := stripOpenAISamplingParams(body, false)
	if !changed {
		return body
	}
	return out
}

func repairUnsupportedOpenAISamplingParams(body, detail []byte) ([]byte, bool) {
	lower := strings.ToLower(string(detail))
	if !strings.Contains(lower, "unsupported parameter") &&
		!strings.Contains(lower, "only the default (1) value is supported") &&
		!strings.Contains(lower, "not supported with this model") {
		return nil, false
	}
	mentionsSamplingParam := false
	for _, name := range []string{"temperature", "top_p", "frequency_penalty", "presence_penalty", "logprobs", "top_logprobs"} {
		if strings.Contains(lower, name) {
			mentionsSamplingParam = true
			break
		}
	}
	if !mentionsSamplingParam {
		return nil, false
	}
	out, changed := stripOpenAISamplingParams(body, true)
	if !changed {
		return nil, false
	}
	return out, true
}

// SanitizeGeminiOpenAICompatBody removes parameters rejected by Google's
// /v1beta/openai/chat/completions endpoint (frequency_penalty, presence_penalty,
// logit_bias, logprobs, top_logprobs) and folds multiple leading/stray
// system/developer messages into one system message. Google's OpenAI-compatible
// endpoint keeps only the last system message, silently dropping earlier
// instructions (e.g. a static persona prompt followed by an epoch snapshot), so
// merging preserves every instruction and makes usage accounting include them.
func SanitizeGeminiOpenAICompatBody(body []byte) []byte {
	var m map[string]jsontext.Value
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	changed := false
	for _, key := range []string{"frequency_penalty", "presence_penalty", "logit_bias", "logprobs", "top_logprobs"} {
		if _, ok := m[key]; ok {
			delete(m, key)
			changed = true
		}
	}
	if mergeGeminiOpenAICompatSystemMessages(m) {
		changed = true
	}
	if fillGeminiThoughtSignatures(m) {
		changed = true
	}
	if !changed {
		return body
	}
	out, err := marshalStable(m)
	if err != nil {
		return body
	}
	return out
}

// fillGeminiThoughtSignatures gives the first tool call of an assistant message
// the placeholder signature Google accepts when the client did not keep the
// real one. Gemini 3 answers 400 to a replayed call without any signature. Only
// the first call of a parallel batch carries one, so a signed batch is left as is.
func fillGeminiThoughtSignatures(m map[string]jsontext.Value) bool {
	raw, ok := m["messages"]
	if !ok || !bytes.Contains(raw, []byte(`"tool_calls"`)) {
		return false
	}
	var msgs []map[string]jsontext.Value
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return false
	}
	changed := false
	for _, msg := range msgs {
		rawCalls, ok := msg["tool_calls"]
		if !ok || bytes.Contains(rawCalls, []byte(`"thought_signature"`)) {
			continue
		}
		var calls []map[string]jsontext.Value
		if err := json.Unmarshal(rawCalls, &calls); err != nil || len(calls) == 0 || calls[0] == nil {
			continue
		}
		calls[0]["extra_content"] = jsontext.Value(`{"google":{"thought_signature":"` + googleAiPlanSkipSignature + `"}}`)
		out, err := marshalStable(calls)
		if err != nil {
			continue
		}
		msg["tool_calls"] = out
		changed = true
	}
	if !changed {
		return false
	}
	out, err := marshalStable(msgs)
	if err != nil {
		return false
	}
	m["messages"] = out
	return true
}

// geminiSystemMessageText extracts plain text from a system/developer message
// content value. It accepts the usual string form and an array of text parts;
// any other shape returns false so the caller leaves the body untouched.
func geminiSystemMessageText(msg map[string]jsontext.Value) (string, bool) {
	rawContent, ok := msg["content"]
	if !ok {
		return "", false
	}
	var text string
	if err := json.Unmarshal(rawContent, &text); err == nil {
		return text, true
	}
	var parts []map[string]jsontext.Value
	if err := json.Unmarshal(rawContent, &parts); err != nil {
		return "", false
	}
	var b strings.Builder
	for i, part := range parts {
		typ := ""
		if rawType, ok := part["type"]; ok {
			_ = json.Unmarshal(rawType, &typ)
		}
		if typ != "" && typ != "text" {
			return "", false
		}
		rawText, ok := part["text"]
		if !ok {
			return "", false
		}
		var partText string
		if err := json.Unmarshal(rawText, &partText); err != nil {
			return "", false
		}
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(partText)
	}
	return b.String(), true
}

// mergeGeminiOpenAICompatSystemMessages collapses all system/developer messages
// into one message at the position of the first one, preserving their order and
// content. Returns true only when at least two such messages were merged.
func mergeGeminiOpenAICompatSystemMessages(m map[string]jsontext.Value) bool {
	rawMessages, ok := m["messages"]
	if !ok {
		return false
	}
	var messages []map[string]jsontext.Value
	if err := json.Unmarshal(rawMessages, &messages); err != nil || len(messages) < 2 {
		return false
	}
	var texts []string
	systemCount := 0
	for _, msg := range messages {
		role := ""
		if rawRole, ok := msg["role"]; ok {
			_ = json.Unmarshal(rawRole, &role)
		}
		if role != "system" && role != "developer" {
			continue
		}
		text, ok := geminiSystemMessageText(msg)
		if !ok {
			return false
		}
		texts = append(texts, text)
		systemCount++
	}
	if systemCount < 2 {
		return false
	}
	mergedContent, err := json.Marshal(strings.Join(texts, "\n\n"))
	if err != nil {
		return false
	}
	merged := map[string]jsontext.Value{
		"role":    jsontext.Value(`"system"`),
		"content": jsontext.Value(mergedContent),
	}
	mergedMessages := make([]map[string]jsontext.Value, 0, len(messages)-systemCount+1)
	mergedMessages = append(mergedMessages, merged)
	for _, msg := range messages {
		role := ""
		if rawRole, ok := msg["role"]; ok {
			_ = json.Unmarshal(rawRole, &role)
		}
		if role == "system" || role == "developer" {
			continue
		}
		mergedMessages = append(mergedMessages, msg)
	}
	encoded, err := marshalStable(mergedMessages)
	if err != nil {
		return false
	}
	m["messages"] = jsontext.Value(encoded)
	return true
}

// volcengineArkGLM5OutputCeiling is Volcengine Ark's output-token ceiling for
// GLM-5 models. Ark answers HTTP 400 for a GLM-5 request that asks for more
// than this, so a client budget above it is folded down before dispatch.
const volcengineArkGLM5OutputCeiling = 4096

// volcengineArkKimiOutputCeiling is Volcengine Ark's output-token ceiling for
// the Kimi family. Mirrors upstream paramSupport.js: the Kimi-K2.7-Code
// catalogue advertises maxOutput 262144, but Ark caps the family at 32768 and
// answers 400 "integer above maximum value, expected <= 32768" for a larger
// budget. clampToModelMaxOutput alone leaves it uncapped precisely because the
// advertised ceiling is far above the endpoint's, so the endpoint cap is
// pinned here and min() with the model ceiling still applies when a variant
// declares something lower.
const volcengineArkKimiOutputCeiling = 32768

func clampVolcengineArkOutputTokens(provider string, body []byte) []byte {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	model, _ := m["model"].(string)
	ceiling, ok := volcengineArkOutputCeilingFor(model)
	if !ok {
		return body
	}
	// The endpoint ceiling, further bounded by the model's declared maxOutput
	// from the capability registry when that is lower.
	maxOutputCap := ceiling
	if maxOutput := providers.GetCapabilitiesForModel(provider, model).MaxOutput; maxOutput > 0 && maxOutput < maxOutputCap {
		maxOutputCap = maxOutput
	}
	changed := false
	for _, field := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		v, ok := m[field]
		if !ok {
			continue
		}
		n, ok := outputBudgetOf(v)
		if !ok || n <= int64(maxOutputCap) {
			continue
		}
		m[field] = maxOutputCap
		changed = true
	}
	if !changed {
		return body
	}
	out, err := marshalStable(m)
	if err != nil {
		return body
	}
	return out
}

func volcengineArkOutputCeilingFor(model string) (int, bool) {
	lower := strings.ToLower(model)
	switch {
	case strings.Contains(lower, "glm-5"):
		return volcengineArkGLM5OutputCeiling, true
	case strings.Contains(lower, "kimi"):
		return volcengineArkKimiOutputCeiling, true
	default:
		return 0, false
	}
}

// DowngradeJsonSchemaToJSONObject downgrades response_format from "json_schema"
// to {"type":"json_object"} for providers like DeepSeek or openai-compatible nodes
// that do not support OpenAI Structured Outputs (upstream decolua/9router PR #5304).
func DowngradeJsonSchemaToJSONObject(body []byte) []byte {
	var m map[string]jsontext.Value
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	rawRF, ok := m["response_format"]
	if !ok || len(rawRF) == 0 {
		return body
	}
	var rf struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(rawRF, &rf); err != nil {
		return body
	}
	if rf.Type != "json_schema" {
		return body
	}
	m["response_format"] = jsontext.Value(`{"type":"json_object"}`)
	if out, err := json.Marshal(m); err == nil {
		return out
	}
	return body
}

func normalizeGroqGPTOSSRequest(body []byte) []byte {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	model, _ := m["model"].(string)
	if !isGroqGPTOSSModel(model) {
		return body
	}
	changed := false
	if clamped, ok := clampGroqReasoningEffort(m["reasoning_effort"]); ok {
		m["reasoning_effort"] = clamped
		changed = true
	}
	if rf, ok := m["response_format"]; ok {
		if rfMap, ok := rf.(map[string]any); ok {
			if rfType, _ := rfMap["type"].(string); rfType == "json_object" || rfType == "json_schema" {
				if _, exists := m["reasoning_format"]; !exists {
					m["reasoning_format"] = "parsed"
					changed = true
				}
			}
		}
	}
	if !changed {
		return body
	}
	if out, err := marshalStable(m); err == nil {
		return out
	}
	return body
}

func clampGroqReasoningEffort(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		if v == nil {
			return "", false
		}
		return "medium", true
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low", "medium", "high":
		return "", false
	case "", "none", "minimal", "default":
		return "low", true
	case "xhigh", "max", "ultra":
		return "high", true
	}
	return "medium", true
}

func isGroqGPTOSSModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(lower, "gpt-oss")
}

type penaltyStripEntry struct {
	keys    []string
	expires time.Time
}

// penaltyStripCache remembers (provider|model) pairs whose upstream rejected
// sampling penalties so subsequent requests omit them before hitting upstream.
type penaltyStripCache struct {
	mu      sync.RWMutex
	entries map[string]penaltyStripEntry
}

const penaltyStripTTL = 30 * time.Minute

var defaultPenaltyStripCache = &penaltyStripCache{
	entries: make(map[string]penaltyStripEntry),
}

func (c *penaltyStripCache) cacheKey(provider, model string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "|" + strings.ToLower(strings.TrimSpace(model))
}

func (c *penaltyStripCache) keys(provider, model string, now time.Time) []string {
	if provider == "" || model == "" {
		return nil
	}
	k := c.cacheKey(provider, model)
	c.mu.RLock()
	entry, ok := c.entries[k]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expires) || len(entry.keys) == 0 {
		return nil
	}
	out := make([]string, len(entry.keys))
	copy(out, entry.keys)
	return out
}

func (c *penaltyStripCache) mark(provider, model string, keys []string, now time.Time) {
	if provider == "" || model == "" || len(keys) == 0 {
		return
	}
	k := c.cacheKey(provider, model)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= 1024 {
		for ek, entry := range c.entries {
			if !now.Before(entry.expires) {
				delete(c.entries, ek)
			}
		}
	}
	merged := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	if prev, ok := c.entries[k]; ok && now.Before(prev.expires) {
		for _, pk := range prev.keys {
			if _, dup := seen[pk]; !dup {
				seen[pk] = struct{}{}
				merged = append(merged, pk)
			}
		}
	}
	for _, nk := range keys {
		if _, dup := seen[nk]; !dup {
			seen[nk] = struct{}{}
			merged = append(merged, nk)
		}
	}
	c.entries[k] = penaltyStripEntry{
		keys:    merged,
		expires: now.Add(penaltyStripTTL),
	}
}

// shouldProactivelyStripPenalties reports whether provider/model should omit
// frequency_penalty and presence_penalty before forwarding. NanoGPT filters
// backend providers when those penalties are set on meta/muse-ember* and can
// hang ~40-45s before returning 503 all_fallbacks_failed.
func shouldProactivelyStripPenalties(provider, model string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), "nanogpt") &&
		strings.Contains(strings.ToLower(model), "muse-ember")
}

func stripPenaltyParams(body []byte, keys ...string) ([]byte, bool) {
	if len(keys) == 0 {
		return body, false
	}
	var m map[string]jsontext.Value
	if err := json.Unmarshal(body, &m); err != nil || len(m) == 0 {
		return body, false
	}
	changed := false
	for _, key := range keys {
		if _, ok := m[key]; ok {
			delete(m, key)
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	out, err := marshalStable(m)
	if err != nil {
		return body, false
	}
	return out, true
}

func repairAggregatorUnsupportedPenalties(body []byte, status int, detail []byte) ([]byte, []string, bool) {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity && status != http.StatusServiceUnavailable {
		return nil, nil, false
	}
	lower := strings.ToLower(string(detail))
	if !strings.Contains(lower, "no provider that supports") &&
		!strings.Contains(lower, "unsupported parameter") &&
		!strings.Contains(lower, "not supported") {
		return nil, nil, false
	}
	var mentioned []string
	for _, name := range []string{"frequency_penalty", "presence_penalty"} {
		if strings.Contains(lower, name) {
			mentioned = append(mentioned, name)
		}
	}
	if len(mentioned) == 0 {
		return nil, nil, false
	}
	out, changed := stripPenaltyParams(body, mentioned...)
	if !changed {
		return nil, nil, false
	}
	return out, mentioned, true
}
