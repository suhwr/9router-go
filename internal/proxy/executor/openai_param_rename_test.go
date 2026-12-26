package executor

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The openai provider rule from upstream paramSupport (7c42d8f8): current
// OpenAI models answer 400 "Use 'max_completion_tokens' instead", and clients
// send max_tokens.

func TestRenameMaxTokensBody(t *testing.T) {
	var m map[string]jsontext.Value

	out := renameMaxTokensBody([]byte(`{"model":"gpt-6.1","max_tokens":1024,"messages":[]}`))
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("renamed body does not parse: %v", err)
	}
	if _, ok := m["max_tokens"]; ok {
		t.Error("max_tokens must be removed")
	}
	if string(m["max_completion_tokens"]) != "1024" {
		t.Errorf("max_completion_tokens = %s, want 1024", m["max_completion_tokens"])
	}

	out = renameMaxTokensBody([]byte(`{"max_tokens":1024,"max_completion_tokens":2048}`))
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("body does not parse: %v", err)
	}
	if string(m["max_completion_tokens"]) != "2048" {
		t.Errorf("explicit max_completion_tokens = %s, want kept 2048", m["max_completion_tokens"])
	}
	if _, ok := m["max_tokens"]; ok {
		t.Error("max_tokens must be removed even when a target value exists")
	}

	untouched := []byte(`{"model":"gpt-4o","max_completion_tokens":512}`)
	if got := renameMaxTokensBody(untouched); string(got) != string(untouched) {
		t.Errorf("body without max_tokens changed: %s", got)
	}
	if got := renameMaxTokensBody([]byte(`not json`)); string(got) != "not json" {
		t.Errorf("unparsable body changed: %s", got)
	}
}

func TestSanitizeGeminiOpenAICompatBody(t *testing.T) {
	in := []byte(`{"model":"gemini-3.8-flash","messages":[{"role":"user","content":"hi"}],"frequency_penalty":0.5,"presence_penalty":0.3,"logit_bias":{"1":2},"logprobs":true,"top_logprobs":5,"temperature":0.7}`)
	out := SanitizeGeminiOpenAICompatBody(in)

	var m map[string]jsontext.Value
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("sanitized body does not parse: %v", err)
	}
	for _, key := range []string{"frequency_penalty", "presence_penalty", "logit_bias", "logprobs", "top_logprobs"} {
		if _, exists := m[key]; exists {
			t.Errorf("expected %s to be stripped", key)
		}
	}
	if string(m["model"]) != `"gemini-3.8-flash"` {
		t.Errorf("model changed: %s", m["model"])
	}
	if string(m["temperature"]) != "0.7" {
		t.Errorf("temperature changed: %s", m["temperature"])
	}

	untouched := []byte(`{"model":"gemini-3.8-flash","messages":[]}`)
	if got := SanitizeGeminiOpenAICompatBody(untouched); string(got) != string(untouched) {
		t.Errorf("body without unsupported fields changed: %s", got)
	}
}

func TestSanitizeGeminiOpenAICompatBodyMergesSystemMessages(t *testing.T) {
	in := []byte(`{"model":"gemini-3.8-flash","messages":[{"role":"system","content":"PERSONA_SENTINEL"},{"role":"system","content":"EPOCH_SENTINEL"},{"role":"user","content":"hi"}]}`)
	out := SanitizeGeminiOpenAICompatBody(in)
	var m struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("sanitized body does not parse: %v", err)
	}
	if len(m.Messages) != 2 {
		t.Fatalf("messages = %d, want 2: %s", len(m.Messages), out)
	}
	if m.Messages[0].Role != "system" {
		t.Fatalf("merged role = %q, want system", m.Messages[0].Role)
	}
	if !strings.Contains(m.Messages[0].Content, "PERSONA_SENTINEL") || !strings.Contains(m.Messages[0].Content, "EPOCH_SENTINEL") {
		t.Fatalf("merged system content dropped an instruction: %q", m.Messages[0].Content)
	}
	if strings.Index(m.Messages[0].Content, "PERSONA_SENTINEL") > strings.Index(m.Messages[0].Content, "EPOCH_SENTINEL") {
		t.Fatalf("system message order changed: %q", m.Messages[0].Content)
	}
	if m.Messages[1].Role != "user" || m.Messages[1].Content != "hi" {
		t.Fatalf("user message changed: %+v", m.Messages[1])
	}
	// Deterministic output across repeated calls.
	if again := SanitizeGeminiOpenAICompatBody(in); string(again) != string(out) {
		t.Fatalf("sanitizer not deterministic:\n%s\n%s", out, again)
	}
	// Developer role is folded as well and part arrays keep their text.
	dev := []byte(`{"model":"gemini-3.8-flash","messages":[{"role":"developer","content":[{"type":"text","text":"DEV_A"}]},{"role":"system","content":"DEV_B"},{"role":"user","content":"hi"}]}`)
	outDev := SanitizeGeminiOpenAICompatBody(dev)
	var md struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(outDev, &md); err != nil {
		t.Fatalf("developer merge body does not parse: %v", err)
	}
	if len(md.Messages) != 2 || md.Messages[0].Role != "system" || !strings.Contains(md.Messages[0].Content, "DEV_A") || !strings.Contains(md.Messages[0].Content, "DEV_B") {
		t.Fatalf("developer merge failed: %s", outDev)
	}
	// A single system message stays byte-identical to the untouched body.
	single := []byte(`{"model":"gemini-3.8-flash","messages":[{"role":"system","content":"PERSONA"}]}`)
	if got := SanitizeGeminiOpenAICompatBody(single); string(got) != string(single) {
		t.Fatalf("single-system body changed: %s", got)
	}
}

func TestSanitizeOpenAIReasoningBody(t *testing.T) {
	in := []byte(`{"model":"gpt-5-nano","messages":[{"role":"user","content":"hi"}],"temperature":0.55,"top_p":0.9,"frequency_penalty":0.2,"presence_penalty":0.4,"logprobs":true,"top_logprobs":3}`)
	out := sanitizeOpenAIReasoningBody(in)

	var m map[string]jsontext.Value
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("sanitized body does not parse: %v", err)
	}
	for _, key := range []string{"temperature", "top_p", "frequency_penalty", "presence_penalty", "logprobs", "top_logprobs"} {
		if _, exists := m[key]; exists {
			t.Errorf("expected %s to be stripped on gpt-5-nano", key)
		}
	}

	tempOne := []byte(`{"model":"gpt-5-nano","messages":[],"temperature":1,"top_p":0.8}`)
	outOne := sanitizeOpenAIReasoningBody(tempOne)
	if err := json.Unmarshal(outOne, &m); err != nil {
		t.Fatalf("parse outOne: %v", err)
	}
	if string(m["temperature"]) != "1" {
		t.Errorf("expected default temperature=1 preserved, got %s", m["temperature"])
	}
	if _, exists := m["top_p"]; exists {
		t.Error("expected top_p stripped even when temperature=1")
	}

	gpt4o := []byte(`{"model":"gpt-4o","messages":[],"temperature":0.55,"top_p":0.9,"presence_penalty":0.1}`)
	if got := sanitizeOpenAIReasoningBody(gpt4o); string(got) != string(gpt4o) {
		t.Errorf("gpt-4o body modified unexpectedly: %s", got)
	}

	repaired, ok := repairUnsupportedOpenAISamplingParams(gpt4o, []byte(`{"error":{"message":"Unsupported parameter: 'presence_penalty' is not supported with this model."}}`))
	if !ok {
		t.Fatal("expected repairUnsupportedOpenAISamplingParams to repair sampling params")
	}
	m = nil
	if err := json.Unmarshal(repaired, &m); err != nil {
		t.Fatalf("parse repaired: %v", err)
	}
	for _, key := range []string{"temperature", "top_p", "presence_penalty"} {
		if _, exists := m[key]; exists {
			t.Errorf("expected %s stripped on repair", key)
		}
	}
}

func TestShouldProactivelyStripPenalties(t *testing.T) {
	if !shouldProactivelyStripPenalties("nanogpt", "meta/muse-ember-1.1") {
		t.Error("expected nanogpt meta/muse-ember-1.1 to proactively strip penalties")
	}
	if !shouldProactivelyStripPenalties("NanoGPT", "META/MUSE-EMBER") {
		t.Error("expected case-insensitive match for nanogpt muse-ember")
	}
	if shouldProactivelyStripPenalties("nanogpt", "google/gemma-4-26b-a4b-it") {
		t.Error("did not expect gemma-4-26b-a4b-it to proactively strip penalties")
	}
	if shouldProactivelyStripPenalties("openai", "meta/muse-ember-1.1") {
		t.Error("did not expect non-nanogpt provider to match")
	}
}

func TestStripPenaltyParams(t *testing.T) {
	in := []byte(`{"model":"meta/muse-ember-1.1","messages":[{"role":"user","content":"hi"}],"temperature":0.85,"top_p":0.95,"frequency_penalty":0.08,"presence_penalty":0.03}`)
	out, changed := stripPenaltyParams(in, "frequency_penalty", "presence_penalty")
	if !changed {
		t.Fatal("expected changed=true")
	}
	var m map[string]jsontext.Value
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("parse out: %v", err)
	}
	for _, key := range []string{"frequency_penalty", "presence_penalty"} {
		if _, exists := m[key]; exists {
			t.Errorf("expected %s stripped", key)
		}
	}
	for _, key := range []string{"model", "messages", "temperature", "top_p"} {
		if _, exists := m[key]; !exists {
			t.Errorf("expected %s preserved", key)
		}
	}
}

func TestRepairAggregatorUnsupportedPenalties(t *testing.T) {
	in := []byte(`{"model":"meta/muse-ember-1.1","messages":[{"role":"user","content":"hi"}],"temperature":0.85,"top_p":0.95,"frequency_penalty":0.08,"presence_penalty":0.03}`)
	detail := []byte(`{"error":{"message":"No provider that supports ` + "`frequency_penalty`, `presence_penalty`" + ` is available for this model right now. Retry, or remove or change ` + "`frequency_penalty`, `presence_penalty`" + `.","type":"service_unavailable","code":"all_fallbacks_failed"}}`)

	out, stripped, ok := repairAggregatorUnsupportedPenalties(in, http.StatusServiceUnavailable, detail)
	if !ok {
		t.Fatal("expected repairAggregatorUnsupportedPenalties to match NanoGPT 503 payload")
	}
	if len(stripped) != 2 || stripped[0] != "frequency_penalty" || stripped[1] != "presence_penalty" {
		t.Fatalf("unexpected stripped keys: %v", stripped)
	}
	var m map[string]jsontext.Value
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("parse out: %v", err)
	}
	if _, exists := m["frequency_penalty"]; exists {
		t.Error("expected frequency_penalty stripped")
	}
	if _, exists := m["presence_penalty"]; exists {
		t.Error("expected presence_penalty stripped")
	}
	if _, exists := m["temperature"]; !exists {
		t.Error("expected temperature preserved")
	}
	if _, exists := m["top_p"]; !exists {
		t.Error("expected top_p preserved")
	}

	if _, _, ok := repairAggregatorUnsupportedPenalties(in, http.StatusServiceUnavailable, []byte(`{"error":{"message":"service unavailable"}}`)); ok {
		t.Error("did not expect generic 503 to trigger penalty strip")
	}
}

func TestPenaltyStripCache(t *testing.T) {
	cache := &penaltyStripCache{entries: make(map[string]penaltyStripEntry)}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

	if got := cache.keys("nanogpt", "meta/muse-ember-1.1", now); len(got) != 0 {
		t.Fatalf("expected empty cache, got %v", got)
	}
	cache.mark("nanogpt", "meta/muse-ember-1.1", []string{"frequency_penalty"}, now)
	cache.mark("NanoGPT", "META/MUSE-EMBER-1.1", []string{"presence_penalty", "frequency_penalty"}, now.Add(time.Minute))

	got := cache.keys("nanogpt", "meta/muse-ember-1.1", now.Add(2*time.Minute))
	if len(got) != 2 || got[0] != "frequency_penalty" || got[1] != "presence_penalty" {
		t.Fatalf("expected merged keys, got %v", got)
	}
	if expired := cache.keys("nanogpt", "meta/muse-ember-1.1", now.Add(penaltyStripTTL+2*time.Minute)); len(expired) != 0 {
		t.Fatalf("expected expired cache entry to return empty, got %v", expired)
	}
}
