package proxy

import "testing"

func FuzzStreamToolCallIDFill(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{"choices":[{"delta":{"content":"hello"},"finish_reason":null}]}`),
		[]byte(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"search","arguments":"{\"q\":\"hi\"}"}}]},"finish_reason":null}]}`),
		[]byte(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"a\":1}"}}]},"finish_reason":null}]}`),
		[]byte(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`),
		[]byte(`not json`),
		[]byte(`{"choices":"bad"}`),
		[]byte(`{}`),
		[]byte(``),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, payload []byte) {
		filler := NewStreamToolCallIDFill()
		_, _ = filler.Fill(payload)
		filler.DiscardHeld()
	})
}
