package executor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strconv"
	"strings"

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
	// GPT-5.6 and newer route prompt-cache hits automatically and treat a
	// distinct prompt_cache_key as a separate cache partition. Injecting a
	// per-conversation key there would prevent shared system/tool prefixes
	// from hitting across conversations, so leave the body alone for those
	// models (an explicit client key still wins because of the check above).
	if modelUsesAutomaticOpenAICacheRouting(body) {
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

// modelUsesAutomaticOpenAICacheRouting reports whether the request model is an
// OpenAI GPT-5.6+ model, where cache routing is automatic and a per-session
// prompt_cache_key splits shared-prefix caches instead of helping them.
func modelUsesAutomaticOpenAICacheRouting(body []byte) bool {
	var meta struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(meta.Model))
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	if !strings.HasPrefix(name, "gpt-") {
		return false
	}
	rest := name[len("gpt-"):]
	majorStr := leadingDigits(rest)
	if majorStr == "" {
		return false
	}
	major, err := strconv.Atoi(majorStr)
	if err != nil {
		return false
	}
	if major > 5 {
		return true
	}
	if major < 5 {
		return false
	}
	after := rest[len(majorStr):]
	if !strings.HasPrefix(after, ".") {
		return false
	}
	minorStr := leadingDigits(after[1:])
	if minorStr == "" {
		return false
	}
	minor, err := strconv.Atoi(minorStr)
	if err != nil {
		return false
	}
	return minor >= 6
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}
