package translator

import "testing"

func FuzzTranslateClaudeToOpenAI(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{"model":"claude-3-5-sonnet","max_tokens":1024,"messages":[{"role":"user","content":"hello"}]}`),
		[]byte(`{"model":"claude-3-5-sonnet","system":[{"type":"text","text":"sys"}],"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]}`),
		[]byte(`{"model":"m","messages":null,"tools":[{"name":"fn","input_schema":{"type":"object"}}]}`),
		[]byte(`{}`),
		[]byte(`not-json`),
		[]byte(`[[[[[[[[[[`),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		_, _ = TranslateClaudeToOpenAI(body, "openai", "gpt-4o")
	})
}
