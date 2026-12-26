package chat

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/providers"
)

// parkModelAccountPause handles a model the provider paused for one account:
// that account's lock on the model lasts as long as the pause, and its other
// models stay in rotation. It returns the failure to report in place of ue, or
// nil when ue is something else.
//
// Providers send the pause as a 400, which a client reads as its own malformed
// request. The returned error keeps their message but says 503 with the wait.
func (h *ChatHandler) parkModelAccountPause(ctx context.Context, provider, model, connID string, ue *upstreamError) *upstreamError {
	if ue == nil || ue.Local {
		return nil
	}
	sec, paused := providers.ModelAccountPause(ue.StatusCode, ue.Body, time.Now())
	if !paused {
		return nil
	}
	if h.Repo != nil && connID != "" && !handlerutil.IsProbeContext(ctx) &&
		h.connectionRateLimitPolicyByID(ctx, provider, connID).Mode != providers.RateLimitModeOff {
		lockKey := canonicalLockModel(provider, model)
		if err := h.Repo.LockConnectionModelScoped(ctx, connID, lockKey, sec, 0); err != nil {
			log.Warn("cooldown", "account pause lock failed", "conn", connID, "provider", provider, "model", model, "error", err)
		} else {
			if lockKey != model {
				_ = h.Repo.LockConnectionModelScoped(ctx, connID, model, sec, 0)
			}
			log.Warn("cooldown", "model paused for this account, parked", "provider", provider, "model", model, "conn", connID, "lock_s", sec)
		}
	}
	return &upstreamError{
		StatusCode: http.StatusServiceUnavailable,
		Body:       ue.Body,
		Header:     http.Header{"Retry-After": []string{strconv.Itoa(sec)}},
	}
}
