package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"

	"9router/proxy/internal/log"
)

func isSafeRequestID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == ':') {
			return false
		}
	}
	return true
}

// RequestID returns a middleware that injects a unique request ID (Correlation ID)
// into each request context and response header (X-Request-ID).
// It also installs the per-request envelopeContext so downstream middlewares
// can stamp their metadata in place without repeated http.Request copies.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := r.Header.Get("X-Request-ID")
		if !isSafeRequestID(reqID) {
			reqID = generateRequestID()
		}

		w.Header()["X-Request-Id"] = []string{reqID}
		env := newEnvelopeContext(r.Context(), reqID)
		next.ServeHTTP(w, r.WithContext(env))
	})
}

// GetRequestID retrieves the request ID from an http.Request.
func GetRequestID(r *http.Request) string {
	if r == nil {
		return ""
	}
	return GetRequestIDFromContext(r.Context())
}

// GetRequestIDFromContext retrieves the request ID from a context.Context.
func GetRequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	val := ctx.Value(log.RequestIDKey)
	if val == nil {
		return ""
	}
	reqID, ok := val.(string)
	if !ok {
		return ""
	}
	return reqID
}

func generateRequestID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "req_unknown"
	}
	return "req_" + hex.EncodeToString(b)
}
