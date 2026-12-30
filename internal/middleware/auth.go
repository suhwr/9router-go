package middleware

import (
	"9router/proxy/internal/log"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/keikey"
	"9router/proxy/internal/models"
)

// apiKeyVerifyFlight coalesces concurrent Argon2id verifications for the same
// key + repo on cache miss so a burst of requests after TTL expiry runs at most
// one 64 MiB KDF instead of N×64 MiB.
var apiKeyVerifyFlight singleflight.Group

// ContextKey is a custom type for context keys to avoid collisions.
type ContextKey string

// ApiKeyContextKey is the context key for the authenticated API key object.
const ApiKeyContextKey ContextKey = "apiKey"

// RequireApiKey creates a middleware handler that authenticates requests using client API keys.
// It checks the Authorization header (Bearer <key>) and the query parameter `key`.
// Valid keys are retrieved from the SQLite database; inactive or disabled keys are rejected with 401.
func RequireApiKey(repo *db.Repo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiKeyString := ExtractApiKey(r)
			if apiKeyString == "" {
				handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Authentication required. Provide an API key via Authorization: Bearer <key> header or ?key=<key> query parameter.")
				return
			}

			// Validate via cache fast path; on miss, coalesce concurrent Argon2id
			// verifications for the same key via singleflight so bursts cannot
			// stampede memory or CPU.
			lookup := keikey.LookupHash(apiKeyString)
			apiKeyObj, err := authenticateApiKey(r.Context(), repo, lookup, apiKeyString)
			if err != nil {
				log.Error("auth", "DB lookup error", "error", err)
				handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Internal server error")
				return
			}
			if apiKeyObj == nil {
				handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Invalid API key.")
				return
			}

			if apiKeyObj.IsActive != 1 {
				handlerutil.WriteJSONError(w, http.StatusUnauthorized, "Invalid or inactive API key.")
				return
			}

			// F-14: Check key expiry
			if isApiKeyExpired(apiKeyObj, time.Now()) {
				handlerutil.WriteJSONError(w, http.StatusUnauthorized, "API key expired.")
				return
			}

			// F-14 usage accounting. Best-effort: the row write must never turn
			// a served request into a failure, and a failed write only means the
			// resale bookkeeping undercounts. The count is accumulated in memory
			// and flushed as one delta per key per interval, so this no longer
			// costs a SQLite write on every request.
			//
			// It runs after every check that can reject, so a request refused for
			// a bad key, a disabled key, or an expired contract is never counted
			// as usage.
			if apiKeyObj.ID != "" {
				repo.RecordApiKeyUsage(apiKeyObj.ID)
			}

			// Inject API Key info into the request context for downstream handlers/logging
			if env := envelopeFromContext(r.Context()); env != nil && env.apiKey == nil {
				env.apiKey = apiKeyObj
				next.ServeHTTP(w, r)
				return
			}
			ctx := context.WithValue(r.Context(), ApiKeyContextKey, apiKeyObj)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func authenticateApiKey(ctx context.Context, repo *db.Repo, lookup, plaintext string) (*models.APIKey, error) {
	if cached, ok := keikey.DefaultAuthCache().Get(lookup); ok {
		if k, ok := cached.(*models.APIKey); ok && k != nil {
			cp := *k
			return &cp, nil
		}
	}
	if lookup == "" {
		apiKeyObj, _, err := resolveApiKey(ctx, repo, lookup, plaintext)
		if err != nil || apiKeyObj == nil {
			return nil, err
		}
		if !verifyApiKey(plaintext, apiKeyObj) {
			return nil, nil
		}
		return apiKeyObj, nil
	}
	flightKey := fmt.Sprintf("%p:%s", repo, lookup)
	v, err, _ := apiKeyVerifyFlight.Do(flightKey, func() (any, error) {
		if cached, ok := keikey.DefaultAuthCache().Get(lookup); ok {
			if k, ok := cached.(*models.APIKey); ok && k != nil {
				cp := *k
				return &cp, nil
			}
		}
		// Capture cache generation before DB lookup + Argon2id so a concurrent
		// key revocation/edit cannot be overwritten by this in-flight verify.
		genBefore := keikey.DefaultAuthCache().Gen()
		// Use a detached timeout so one caller cancelling mid-KDF does not abort
		// sibling callers coalesced on the same key.
		lookupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		apiKeyObj, fromCache, err := resolveApiKey(lookupCtx, repo, lookup, plaintext)
		if err != nil || apiKeyObj == nil {
			return nil, err
		}
		if !fromCache {
			if !verifyApiKey(plaintext, apiKeyObj) {
				return nil, nil
			}
			cachedCopy := *apiKeyObj
			keikey.DefaultAuthCache().SetIfGen(lookup, &cachedCopy, genBefore)
		}
		return apiKeyObj, nil
	})
	if err != nil || v == nil {
		return nil, err
	}
	k := v.(*models.APIKey)
	cp := *k
	return &cp, nil
}

// resolveApiKey finds the row for an incoming key. Since issue #199 the
// plaintext column is the primary path again, matching upstream; the argon2id
// lookup remains only so a row created under F-6 keeps authenticating after the
// upgrade. There is no self-heal in either direction: rewriting a row would
// destroy the one property the dashboard now depends on, which is that the
// secret can be read back.
func resolveApiKey(ctx context.Context, repo *db.Repo, lookup, plaintext string) (*models.APIKey, bool, error) {
	if cached, ok := keikey.DefaultAuthCache().Get(lookup); ok {
		if k, ok := cached.(*models.APIKey); ok && k != nil {
			cp := *k
			return &cp, true, nil
		}
	}
	apiKey, err := repo.GetApiKeyByKeyContext(ctx, plaintext)
	if err != nil || apiKey == nil {
		if err != nil {
			return nil, false, err
		}
		k, err := repo.FindApiKeyByLookupContext(ctx, lookup)
		return k, false, err
	}
	return apiKey, false, nil
}

func verifyApiKey(plaintext string, apiKey *models.APIKey) bool {
	if apiKey.KeyHash == nil || *apiKey.KeyHash == "" {
		return true
	}
	return keikey.Verify(plaintext, *apiKey.KeyHash)
}

func isApiKeyExpired(apiKey *models.APIKey, now time.Time) bool {
	if apiKey == nil || apiKey.ExpiresAt == nil || *apiKey.ExpiresAt == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339, *apiKey.ExpiresAt)
	// Fail closed: an unparseable ExpiresAt is a corrupted row, and expiry
	// denies access rather than granting it.
	return err != nil || now.After(expires)
}

// GetAuthenticatedApiKey retrieves the authenticated APIKey object from the request context.
func GetAuthenticatedApiKey(r *http.Request) *models.APIKey {
	val := r.Context().Value(ApiKeyContextKey)
	if val == nil {
		return nil
	}
	keyObj, ok := val.(*models.APIKey)
	if !ok {
		return nil
	}
	return keyObj
}

// AuthenticatedApiKeyFromContext retrieves the authenticated API key from a
// context rather than a request.
//
// The usage ledger needs it after the response is written, when the request
// object is gone (#365): a per-key token budget is measured from what the
// caller spent, so the row has to name the caller. The auth middleware already
// stores the key on the request context, so this is the same value the request
// path sees, read through the only handle the writer still holds.
func AuthenticatedApiKeyFromContext(ctx context.Context) *models.APIKey {
	if ctx == nil {
		return nil
	}
	val := ctx.Value(ApiKeyContextKey)
	if val == nil {
		return nil
	}
	keyObj, ok := val.(*models.APIKey)
	if !ok {
		return nil
	}
	return keyObj
}

// ExtractApiKey extracts the client API key from the request.
// For standard API routes, only header-based auth is accepted to avoid leaks.
// For EventSource / SSE stream endpoints (where browsers cannot set custom headers),
// query parameters `key` or `apiKey` are accepted as a fallback.
func ExtractApiKey(r *http.Request) string {
	// 1. Try Authorization header
	authHeader := r.Header.Get("Authorization")
	if authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.ToLower(parts[0]) == "bearer" {
			return strings.TrimSpace(parts[1])
		}
	}

	// 2. Try custom X-API-Key header as fallback
	if xApiKey := r.Header.Get("X-API-Key"); xApiKey != "" {
		return xApiKey
	}

	// 3. For EventSource / SSE endpoints, accept query parameter key or apiKey
	if strings.HasSuffix(r.URL.Path, "/stream") {
		if qKey := r.URL.Query().Get("key"); qKey != "" {
			return qKey
		}
		if qKey := r.URL.Query().Get("apiKey"); qKey != "" {
			return qKey
		}
	}

	return ""
}
