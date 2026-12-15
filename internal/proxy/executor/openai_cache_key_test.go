package executor

import (
	"context"
	json "encoding/json/v2"
	"strings"
	"testing"

	"9router/proxy/internal/handlerutil"
)

func TestWithOpenAIPromptCacheKey(t *testing.T) {
	body := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`)
	keyOf := func(t *testing.T, b []byte) string {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("body is not JSON: %v", err)
		}
		k, _ := m["prompt_cache_key"].(string)
		return k
	}

	t.Run("derived conversation key", func(t *testing.T) {
		ctx := handlerutil.WithConversationKey(context.Background(), "conv:abc")
		first := keyOf(t, withOpenAIPromptCacheKey(ctx, body))
		again := keyOf(t, withOpenAIPromptCacheKey(ctx, body))
		if first == "" || first != again {
			t.Fatalf("key %q then %q, want one stable key", first, again)
		}
		other := keyOf(t, withOpenAIPromptCacheKey(handlerutil.WithConversationKey(context.Background(), "conv:xyz"), body))
		if other == first {
			t.Fatal("two conversations share a prompt_cache_key")
		}
	})

	t.Run("session id is hashed, not forwarded", func(t *testing.T) {
		ctx := handlerutil.WithSessionID(context.Background(), "secret-session-123")
		k := keyOf(t, withOpenAIPromptCacheKey(ctx, body))
		if k == "" || strings.Contains(k, "secret-session-123") {
			t.Fatalf("key %q leaks or is missing", k)
		}
	})

	t.Run("client key wins", func(t *testing.T) {
		own := []byte(`{"model":"gpt-5","prompt_cache_key":"mine","messages":[]}`)
		ctx := handlerutil.WithConversationKey(context.Background(), "conv:abc")
		if got := keyOf(t, withOpenAIPromptCacheKey(ctx, own)); got != "mine" {
			t.Fatalf("client key replaced with %q", got)
		}
	})

	t.Run("no identity leaves the body alone", func(t *testing.T) {
		if got := withOpenAIPromptCacheKey(context.Background(), body); string(got) != string(body) {
			t.Fatalf("body changed without an identity: %s", got)
		}
	})

	t.Run("GPT-5.6+ keeps automatic cache routing without key partitioning", func(t *testing.T) {
		ctx := handlerutil.WithSessionID(context.Background(), "sess-shared-prefix")
		for _, model := range []string{"gpt-5.6-sol", "gpt-6", "gpt-6-luna", "openai/gpt-6-luna:flex", "gpt-5.10"} {
			b := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`)
			if got := withOpenAIPromptCacheKey(ctx, b); string(got) != string(b) {
				t.Errorf("%s: body changed, want automatic routing left untouched: %s", model, got)
			}
		}
	})

	t.Run("pre-5.6 GPT models still receive derived key", func(t *testing.T) {
		ctx := handlerutil.WithSessionID(context.Background(), "sess-old")
		for _, model := range []string{"gpt-5", "gpt-5.5-mini", "gpt-4o", "gpt-4.1"} {
			b := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`)
			if got := keyOf(t, withOpenAIPromptCacheKey(ctx, b)); got == "" {
				t.Errorf("%s: expected derived prompt_cache_key", model)
			}
		}
	})
}
