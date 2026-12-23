package chat

import (
	"context"
	"errors"
	"net/http"
	"time"

	"9router/proxy/internal/providers"
)

const (
	affinityRetryMaxAttempts = 2
	affinityRetryFirstDelay  = 120 * time.Millisecond
	affinityRetrySecondDelay = 300 * time.Millisecond
)

// currentSessionAffinity returns the account this conversation was already
// pinned to when the turn started. Callers snapshot it before connection
// selection because selection optimistically binds a new conversation; a
// first-turn failure is not a pinned-account failure.
func (h *ChatHandler) currentSessionAffinity(ctx context.Context, provider, model string) string {
	if h == nil || ctx == nil {
		return ""
	}
	sessionID := affinitySessionID(ctx)
	if sessionID == "" {
		return ""
	}
	boundID, ok := h.getSessionAffinity().Get(provider, model, sessionID)
	if !ok {
		return ""
	}
	return boundID
}

func isTransientAffinityStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// affinityRetryDelay returns how long to wait before retrying the pinned
// account for a transient upstream failure. Retries are bounded so a real
// outage does not stall failover to another account.
func affinityRetryDelay(provider string, err error, retry int) (time.Duration, bool) {
	if retry >= affinityRetryMaxAttempts {
		return 0, false
	}
	var ue *upstreamError
	if !errors.As(err, &ue) || ue == nil || ue.Local || isClassifiedEmptyContentError(ue) {
		return 0, false
	}
	// Only a 429 window that looks short or a 503 overload is worth holding the
	// conversation on its warm cache account for. Other statuses and local
	// refusals move on immediately.
	if ue.StatusCode != http.StatusTooManyRequests && ue.StatusCode != http.StatusServiceUnavailable {
		return 0, false
	}
	if isProxyEgressRefusal(err) || isModelBreakerRefusal(ue) || isOpencodeFreeTierRefusal(provider, ue) || isGuardrailBlock(err) {
		return 0, false
	}
	// Another key usually answers an overloaded model at once, and a spent
	// daily quota cannot come back within a turn.
	if providers.IsModelOverloadedError(ue.StatusCode, ue.Body) || providers.IsDailyQuotaExhausted(ue.StatusCode, ue.Body) {
		return 0, false
	}
	if ue.StatusCode == http.StatusTooManyRequests {
		if wait, ok := retryAfterWait(ue); ok && wait > time.Second {
			return 0, false
		}
	}
	if retry == 0 {
		return affinityRetryFirstDelay, true
	}
	return affinityRetrySecondDelay, true
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// retryPinnedTransientAttempt prefers retrying the pinned account with bounded
// backoff on transient 429/503 failures so the conversation stays on its warm
// prompt-cache prefix instead of immediately failing over to a cold account.
func retryPinnedTransientAttempt(ctx context.Context, provider string, pinned bool, initialErr error, retry func() error) error {
	if !pinned || initialErr == nil || ctx == nil {
		return initialErr
	}
	err := initialErr
	for attempt := 0; ; attempt++ {
		delay, ok := affinityRetryDelay(provider, err, attempt)
		if !ok {
			return err
		}
		if !sleepWithContext(ctx, delay) {
			return err
		}
		err = retry()
		if err == nil {
			return nil
		}
	}
}
