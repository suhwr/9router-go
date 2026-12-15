package chat

import (
	"context"
	"net/http"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/models"
	"9router/proxy/internal/providers"
)

// Rate-limit policy (account / model / off) replacing the binary
// ignoreRateLimit toggle as the operator control.
//
//   - account: historical behaviour — lock the requested model and park the
//     whole connection via rateLimitedUntil.
//   - model: lock only the requested model (modelLock_<model>) with a per-model
//     backoff counter, never writing rateLimitedUntil. Sibling models on the
//     same connection keep serving. Requesty defaults to model because its
//     limits are per upstream model/variant.
//   - off: write no rate-limit cooldown; record the error for the dashboard and
//     exclude the connection for the current turn only. The legacy
//     ignoreRateLimit boolean maps to off when no explicit mode is stored.
//
// Credential failures (401/OAuth reauth) and account bans remain account-wide
// in every mode — waiting or model-scoping cannot repair a dead key or a ban.

func rateLimitPolicyForConn(c *models.ProviderConnection, provider string) providers.RateLimitPolicy {
	if c == nil {
		return providers.DefaultRateLimitPolicy(provider)
	}
	if provider == "" {
		provider = c.Provider
	}
	return providers.ResolveRateLimitPolicy(
		provider,
		db.ConnectionRateLimitMode(c.Data),
		db.ConnectionRateLimitMaxCooldownSec(c.Data),
		db.ConnectionIgnoresRateLimit(c.Data),
	)
}

func rateLimitPolicyForData(connData *ConnectionData, provider string) providers.RateLimitPolicy {
	if connData == nil {
		return providers.DefaultRateLimitPolicy(provider)
	}
	return providers.ResolveRateLimitPolicy(
		provider,
		connData.RateLimitMode,
		connData.RateLimitMaxCooldownSec,
		connData.IgnoreRateLimit,
	)
}

func ignoresRateLimit(c *models.ProviderConnection) bool {
	return rateLimitPolicyForConn(c, "").Mode == providers.RateLimitModeOff
}

// accountParkBlocked is the selector's account-cooldown question with the
// policy applied: off bypasses rateLimitedUntil, and model mode ignores a
// legacy 429 rateLimitedUntil written before the policy existed (auth 401 and
// billing 402 parks stay binding).
func accountParkBlocked(c *models.ProviderConnection, now time.Time) (time.Time, bool) {
	if c == nil {
		return time.Time{}, false
	}
	pol := rateLimitPolicyForConn(c, c.Provider)
	if pol.Mode == providers.RateLimitModeOff {
		return time.Time{}, false
	}
	if pol.Mode == providers.RateLimitModeModel {
		if status, _ := db.ConnectionErrorStatus(c.Data); status == http.StatusTooManyRequests {
			return time.Time{}, false
		}
	}
	return db.ConnectionAccountCooldownUntil(c.Data)
}

// bindingParkBlocked reports the earliest park the policy must never lift: a
// rejected OAuth grant (oauthLockedUntil) and an account-ban lockout
// (accountLockedUntil). Neither is repaired by waiting it out.
func bindingParkBlocked(c *models.ProviderConnection, now time.Time) (time.Time, bool) {
	earliest, found := time.Time{}, false
	if until, ok := db.ConnectionOAuthLockUntil(c.Data); ok && until.After(now) && (!found || until.Before(earliest)) {
		earliest, found = until, true
	}
	if until, ok := db.ConnectionAccountLockUntil(c.Data); ok && until.After(now) && (!found || until.Before(earliest)) {
		earliest, found = until, true
	}
	return earliest, found
}

// ignoredAccountPark returns the park an off-mode connection carries, for the
// caller that wants to log the window it chose to ride out. Zero when the
// connection is not off or carries no cooldown.
func ignoredAccountPark(c *models.ProviderConnection, now time.Time) time.Time {
	if !ignoresRateLimit(c) {
		return time.Time{}
	}
	until, ok := db.ConnectionAccountCooldownUntil(c.Data)
	if !ok || !until.After(now) {
		return time.Time{}
	}
	return until
}

// connectionRateLimitPolicyByID resolves the effective policy for a connection
// id when the failure loop no longer holds the parsed connection data.
func (h *ChatHandler) connectionRateLimitPolicyByID(ctx context.Context, provider, connID string) providers.RateLimitPolicy {
	if h == nil || h.Repo == nil || connID == "" || connID == "noauth" {
		return providers.DefaultRateLimitPolicy(provider)
	}
	conn, err := h.Repo.GetProviderConnectionByID(connID)
	if err != nil || conn == nil {
		return providers.DefaultRateLimitPolicy(provider)
	}
	if provider == "" {
		provider = conn.Provider
	}
	return rateLimitPolicyForConn(conn, provider)
}
