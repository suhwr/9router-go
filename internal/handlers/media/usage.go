package media

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/handlers/chat"
	"9router/proxy/internal/handlers/shared"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/translator"
	"9router/proxy/internal/usagetracker"
)

// mediaRequestedModel returns the name the client asked for: the combo name
// when a combo served the request, otherwise the concrete model.
func mediaRequestedModel(r *http.Request, fallback string) string {
	if r != nil {
		if v := strings.TrimSpace(translator.RequestedModelFromContext(r.Context())); v != "" {
			return v
		}
	}
	return strings.TrimSpace(fallback)
}

// mediaUsageLogInfo builds the shared usage row context for one media lane.
// RequestedModel and ComboName come from the request context so every lane,
// including dedicated provider handlers and combo members, attributes the row
// to the caller-facing name instead of the resolved member.
func (h *MediaHandler) mediaUsageLogInfo(r *http.Request, provider, model, connID, apiKey, endpoint string) *shared.UsageLogInfo {
	if h == nil || h.ChatH == nil {
		return nil
	}
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	info := &shared.UsageLogInfo{
		Provider:       provider,
		Model:          model,
		ConnectionID:   connID,
		APIKey:         apiKey,
		Endpoint:       endpoint,
		RequestedModel: mediaRequestedModel(r, model),
	}
	if r != nil {
		info.ComboName = strings.TrimSpace(handlerutil.GetComboName(r.Context()))
	}
	return info
}

// logMediaUsage records one served media request through the chat usage
// writer, so usageHistory, usageDaily, requestDetails and the live recent ring
// all stay consistent with the chat lane. Real upstream JSON usage is recorded
// as reported; missing input/output sides fall back to content-aware estimation.
func (h *MediaHandler) logMediaUsage(r *http.Request, provider, model, connID, apiKey, endpoint string, latencyMs int64, body []byte) {
	if r != nil && handlerutil.IsProbeContext(r.Context()) {
		return
	}
	info := h.mediaUsageLogInfo(r, provider, model, connID, apiKey, endpoint)
	if info == nil {
		return
	}
	reqCT := ""
	if r != nil {
		reqCT = r.Header.Get("Content-Type")
	}
	usage, inReported, outReported := extractMediaUsage(endpoint, reqCT, body, mediaRespCaptureFromRequest(r))
	ctx := chat.WithMediaUsageEvidence(r.Context(), inReported, outReported)
	h.ChatH.LogUsage(ctx, info, usage, latencyMs, body, nil)
}

// trackMediaPending publishes an in-flight media request on the same live
// tracker the chat lane uses, including the combo name so the topology card
// can attribute combo traffic.
func (h *MediaHandler) trackMediaPending(r *http.Request, provider, model, connID string, started, isError bool) {
	if r != nil && handlerutil.IsProbeContext(r.Context()) {
		return
	}
	requested := mediaRequestedModel(r, model)
	combo := ""
	if r != nil {
		combo = strings.TrimSpace(handlerutil.GetComboName(r.Context()))
	}
	usagetracker.GetTracker().TrackPendingRequested(requested, combo, model, provider, connID, started, isError)
}

// logMediaLaneSuccess runs one dedicated media handler under pending tracking
// and writes its usage row only when it returned successfully.
func (h *MediaHandler) runMediaLane(r *http.Request, info *chat.ModelInfo, endpoint string, body []byte, fn func() error) error {
	if info == nil {
		return fn()
	}
	hasOuterPending := r != nil && r.Context().Value(mediaPendingContextKey{}) != nil
	if !hasOuterPending {
		h.trackMediaPending(r, info.Provider, info.Model, info.ConnectionID, true, false)
	}
	h.recordMediaPendingTarget(r, info.Provider, info.Model, info.ConnectionID)
	start := time.Now()
	err := fn()
	if !hasOuterPending {
		h.trackMediaPending(r, info.Provider, info.Model, info.ConnectionID, false, err != nil)
	}
	if err != nil {
		return err
	}
	h.logMediaUsage(r, info.Provider, info.Model, info.ConnectionID, "", endpoint, time.Since(start).Milliseconds(), body)
	return nil
}

// mediaUsageKind returns the service kind stored on the request context. Media
// handlers set it at entry; direct callers in tests fall back to endpoint
// classification.
func mediaUsageKind(r *http.Request, endpoint string) string {
	if r != nil {
		if k := strings.TrimSpace(handlerutil.GetServiceKind(r.Context())); k != "" {
			return k
		}
	}
	return ""
}

// logMediaFailure records a media request that reached an upstream and failed.
// Unlike the generic funnel's 4xx paths (which return an upstream attempt
// error without writing a row) this keeps moderation, STT and other media
// failures visible in the ledger and recent ring, matching the chat lane.
func (h *MediaHandler) logMediaFailure(r *http.Request, provider, model, connID, apiKey, endpoint string, latencyMs int64, body []byte, err error) {
	if err == nil || (r != nil && handlerutil.IsProbeContext(r.Context())) {
		return
	}
	info := h.mediaUsageLogInfo(r, provider, model, connID, apiKey, endpoint)
	if info == nil {
		return
	}
	h.ChatH.LogFailure(r.Context(), info, nil, err, latencyMs, body, nil)
}

type mediaPendingContextKey struct{}

type mediaPendingContext struct {
	mu       sync.Mutex
	provider string
	model    string
	connID   string
	// opened is true once a bucket has been counted for this request, even one
	// with an empty provider (a combo name resolves without a concrete
	// provider). Without it the first target switch skipped closing that
	// bucket and the topology card kept it animating forever.
	opened bool
}

func (p *mediaPendingContext) set(provider, model, connID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.provider, p.model, p.connID = provider, model, connID
	p.opened = true
	p.mu.Unlock()
}

func (p *mediaPendingContext) snapshot() (string, string, string) {
	if p == nil {
		return "", "", ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.provider, p.model, p.connID
}

// recordMediaPendingTarget moves the in-flight topology entry to the concrete
// provider/model/connection currently serving the request (combo fallback,
// dedicated lane). The outer pending guard started under the initially resolved
// model, so switching target must close the previous counter before opening the
// new one; otherwise the old provider would stay active until the pending
// sweep and the final decrement would hit a bucket that was never opened.
func (h *MediaHandler) recordMediaPendingTarget(r *http.Request, provider, model, connID string) {
	if r == nil {
		return
	}
	p, ok := r.Context().Value(mediaPendingContextKey{}).(*mediaPendingContext)
	if !ok {
		return
	}
	oldProvider, oldModel, oldConnID := p.snapshot()
	if oldProvider == provider && oldModel == model && oldConnID == connID {
		return
	}
	p.mu.Lock()
	opened := p.opened
	p.mu.Unlock()
	if opened {
		h.trackMediaPending(r, oldProvider, oldModel, oldConnID, false, false)
	}
	p.set(provider, model, connID)
	h.trackMediaPending(r, provider, model, connID, true, false)
}
