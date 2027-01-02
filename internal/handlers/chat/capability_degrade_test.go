package chat

import (
	"encoding/json"
	"testing"
)

func TestCapabilityRejection(t *testing.T) {
	cap422 := []byte(`{"error":{"code":"unsupported_capability"}}`)
	bud400 := []byte(`{"error":{"code":"invalid_output_budget"}}`)
	if capabilityRejection(422, cap422) != "capability" || capabilityRejection(400, bud400) != "budget" {
		t.Fatal("typed refusals not recognised")
	}
	if capabilityRejection(500, cap422) != "" || capabilityRejection(422, []byte(`{"error":"x"}`)) != "" {
		t.Fatal("unrelated failure classified as capability refusal")
	}
}

func TestDegradeChatBody(t *testing.T) {
	in := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":32000,"reasoning_effort":"high","tools":[{"type":"function","function":{"name":"f"}}],"tool_choice":"auto"}`)
	has := func(b []byte, k string) bool {
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		_, ok := m[k]
		return ok
	}
	s1 := degradeChatBody(in, "capability", 1)
	if s1 == nil || has(s1, "reasoning_effort") || !has(s1, "tools") {
		t.Fatalf("step 1 should drop knobs only: %s", s1)
	}
	s2 := degradeChatBody(s1, "capability", 2)
	if s2 == nil || has(s2, "tools") || has(s2, "tool_choice") || !has(s2, "messages") {
		t.Fatalf("step 2 should drop tools: %s", s2)
	}
	if degradeChatBody(s2, "capability", 2) != nil || degradeChatBody(s2, "capability", 3) != nil {
		t.Fatal("nothing left to degrade must return nil")
	}
	b := degradeChatBody(in, "budget", 1)
	if b == nil || has(b, "max_tokens") || !has(b, "tools") {
		t.Fatalf("budget should drop only the output cap: %s", b)
	}
}
