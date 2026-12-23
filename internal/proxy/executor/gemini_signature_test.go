package executor

import (
	"strings"
	"testing"
)

func TestSanitizeGeminiOpenAICompatBody_FillsMissingThoughtSignature(t *testing.T) {
	const sig = `"extra_content":{"google":{"thought_signature":"skip_thought_signature_validator"}}`
	call := func(id, extra string) string {
		return `{"id":"` + id + `","type":"function","function":{"name":"f","arguments":"{}"}` + extra + `}`
	}
	body := func(calls string) []byte {
		return []byte(`{"model":"gemini-3.5-flash-lite","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":null,"tool_calls":[` + calls + `]},{"role":"tool","tool_call_id":"a","content":"1"}]}`)
	}

	got := string(SanitizeGeminiOpenAICompatBody(body(call("a", "") + "," + call("b", ""))))
	if strings.Count(got, sig) != 1 || strings.Index(got, sig) > strings.Index(got, `"id":"b"`) {
		t.Errorf("want the placeholder on the first call only: %s", got)
	}
	if again := string(SanitizeGeminiOpenAICompatBody([]byte(got))); again != got {
		t.Errorf("rewrite is not stable, which would break the prompt cache:\n%s\n%s", got, again)
	}
	signed := body(call("a", `,"extra_content":{"google":{"thought_signature":"real"}}`) + "," + call("b", ""))
	if got := string(SanitizeGeminiOpenAICompatBody(signed)); got != string(signed) {
		t.Errorf("a signed batch must pass through unchanged: %s", got)
	}
}
