package middleware

import (
	"context"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/models"
)

type envelopeCtxKey struct{}

// envelopeContext consolidates the outer middleware chain's per-request values
// into a single context.Context node installed once in RequestID. Downstream
// middlewares (MaxBodyByPath, TrackBackendAccessWith, CaptureClientIP,
// RequireApiKey) populate their fields in place instead of shallow-copying
// http.Request via r.WithContext on every hop, while still answering standard
// ctx.Value lookups in O(1).
//
// Strictly per-request: allocated fresh per incoming request and never pooled
// or shared across requests. Fields are only populated sequentially on the
// request goroutine when unset; if already set, callers fall back to wrapping
// a new child context so outer frames are never mutated.
type envelopeContext struct {
	context.Context
	requestID    string
	bodyLimit    int64
	hasBodyLimit bool
	blockedFlag  blockedFlag
	hasBlocked   bool
	clientMeta   handlerutil.ClientMeta
	hasClient    bool
	apiKey       *models.APIKey
}

func newEnvelopeContext(parent context.Context, requestID string) *envelopeContext {
	return &envelopeContext{
		Context:   parent,
		requestID: requestID,
	}
}

func envelopeFromContext(ctx context.Context) *envelopeContext {
	if ctx == nil {
		return nil
	}
	env, _ := ctx.Value(envelopeCtxKey{}).(*envelopeContext)
	return env
}

func (e *envelopeContext) Value(key any) any {
	switch key {
	case envelopeCtxKey{}:
		return e
	case log.RequestIDKey:
		if e.requestID != "" {
			return e.requestID
		}
	case bodyLimitKey{}:
		if e.hasBodyLimit {
			return e.bodyLimit
		}
	case blockedFlagKey{}:
		if e.hasBlocked {
			return &e.blockedFlag
		}
	case ApiKeyContextKey:
		if e.apiKey != nil {
			return e.apiKey
		}
	default:
		if e.hasClient && key == handlerutil.ClientMetaContextKey() {
			return e.clientMeta
		}
	}
	return e.Context.Value(key)
}
