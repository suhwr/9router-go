package handlerutil

import "strings"

// HashedKeyPrefix marks an apiKeys.key value that holds a hash, not a secret.
// The NUL byte keeps it from colliding with any key a client could send.
const HashedKeyPrefix = "\x00argon2id:"

// MaskAPIKey returns the form of an API key that is safe to persist and display.
//
// The tail is kept because every key an instance mints shares the same
// `sk-{machineId}` prefix, so a prefix-only mask collapses a whole team key set
// into one row in the usage breakdown. Upstream made the same change
// (open-sse/../src/lib/db/repos/usageRepo.js maskApiKey, v0.5.91).
//
// Keys too short to have a distinguishing tail collapse to a fixed "***" — they
// are never real keys, and the previous "***" sentinel is kept so existing
// no-key usage rows stay in the same bucket instead of splitting.
//
// A gateway key is stored hashed, with this mask kept beside the hash. Masking
// the stored form returns that same mask, so ledger rows, quotas and budgets
// match whether the caller holds the secret or the row.
func MaskAPIKey(key string) string {
	if rest, hashed := strings.CutPrefix(key, HashedKeyPrefix); hashed {
		if _, mask, ok := strings.Cut(rest, ":"); ok {
			return mask
		}
	}
	trimmed := strings.TrimSpace(key)
	if RuneCount(trimmed) <= 8 {
		return "***"
	}
	return RunePrefix(trimmed, 8) + "***" + RuneSuffix(trimmed, 4)
}
