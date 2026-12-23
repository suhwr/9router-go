package chat

import (
	"context"
	"time"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/providers"
)

// overloadAttemptCap bounds how many keys one request spends on a model that is
// shedding load. Three independent tries recover almost every such request and
// still return well inside a client's deadline when the model is really down.
const overloadAttemptCap = 3

// parkSpentDailyQuota locks one key's model until the provider refills its
// daily quota and reports whether it did. The generic path would lock it for
// minutes, so a spent key kept costing a failed attempt all day.
func (h *ChatHandler) parkSpentDailyQuota(ctx context.Context, provider, model, connID string, ue *upstreamError) bool {
	if h.Repo == nil || connID == "" || ue == nil || ue.Local || handlerutil.IsProbeContext(ctx) ||
		!providers.IsDailyQuotaExhausted(ue.StatusCode, ue.Body) {
		return false
	}
	if h.connectionRateLimitPolicyByID(ctx, provider, connID).Mode == providers.RateLimitModeOff {
		return false
	}
	sec := providers.DailyQuotaResetSec(time.Now())
	lockKey := canonicalLockModel(provider, model)
	if err := h.Repo.LockConnectionModelScoped(ctx, connID, lockKey, sec, 0); err != nil {
		log.Warn("cooldown", "daily quota lock failed", "conn", connID, "provider", provider, "model", model, "error", err)
		return false
	}
	if lockKey != model {
		_ = h.Repo.LockConnectionModelScoped(ctx, connID, model, sec, 0)
	}
	log.Info("cooldown", "daily quota spent, key parked until reset", "provider", provider, "model", model, "conn", connID, "lock_s", sec)
	return true
}
