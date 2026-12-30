package guardrails

import (
	"bytes"
	"testing"
)

func hasSecretShapeReference(raw []byte) bool {
	lowered := bytes.ToLower(raw)
	for _, literal := range secretGateLiterals {
		if bytes.Contains(lowered, literal) {
			return true
		}
	}
	return false
}

func FuzzHasSecretShape(f *testing.F) {
	seeds := [][]byte{
		[]byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello world"}]}`),
		[]byte(`{"content":"my key is SK-1234567890abcdef123456"}`),
		[]byte(`{"content":"halo 🚀 Bearer tok_1234567890"}`),
		[]byte(`{"content":"AKIAIOSFODNN7EXAMPLE"}`),
		[]byte(`{"content":"ghp_123456789012345678901234567890123456"}`),
		bytes.Repeat([]byte("A"), 5000),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got := HasSecretShape(raw)
		want := hasSecretShapeReference(raw)
		if got != want {
			t.Fatalf("HasSecretShape fast-path diverged on %q: got=%v want=%v", raw, got, want)
		}
	})
}

func FuzzRedactStoredPII(f *testing.F) {
	seeds := []string{
		"contact alice@example.com or +1-555-010-1234",
		"normal assistant text without pii",
		"SSN 123-45-6789 and card 4111-1111-1111-1111",
		"",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		_, _, _ = RedactStoredPII(map[string]any{"text": text})
	})
}
