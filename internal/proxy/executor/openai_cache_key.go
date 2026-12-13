package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"

	"9router/proxy/internal/handlerutil"
)

// withOpenAIPromptCacheKey sets prompt_cache_key on a request to the official
// OpenAI API when the client did not set one. OpenAI routes requests that
// share a prefix and a prompt_cache_key to the same cache, so every turn of
// one conversation carrying the same key raises its cache hit rate.
//
// The key is a hash of the conversation identity (the client's session, or
// the gateway's derived conversation key), never the raw session id, and a
// client's own prompt_cache_key always wins. A request with no conversation
// identity is left unchanged.
func withOpenAIPromptCacheKey(ctx context.Context, body []byte) []byte {
	if bytes.Contains(body, []byte(`"prompt_cache_key"`)) {
		return body
	}
	identity := handlerutil.AffinityKey(ctx)
	if identity == "" {
		return body
	}
	var m map[string]jsontext.Value
	if err := json.Unmarshal(body, &m); err != nil || m == nil {
		return body
	}
	if _, ok := m["prompt_cache_key"]; ok {
		return body
	}
	sum := sha256.Sum256([]byte("9router-prompt-cache:" + identity))
	key, err := json.Marshal("9r-" + hex.EncodeToString(sum[:16]))
	if err != nil {
		return body
	}
	m["prompt_cache_key"] = key
	out, err := marshalStable(m)
	if err != nil {
		return body
	}
	return out
}
