package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"

	"9router/proxy/internal/log"
)

const maxRequestIDLen = 64

func isSafeRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// RequestID returns a middleware that injects a unique request ID (Correlation ID)
// into each request context and response header (X-Request-Id).
// Only a single client-supplied header matching ^[A-Za-z0-9._-]{1,64}$ is
// accepted; duplicate headers or unsafe values are replaced with a fresh
// server-generated ID so log and audit correlation cannot be spoofed or split.
// It also installs the per-request envelopeContext so downstream middlewares
// can stamp their metadata in place without repeated http.Request copies.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vals := r.Header.Values("X-Request-ID")
		var reqID string
		if len(vals) == 1 && isSafeRequestID(vals[0]) {
			reqID = vals[0]
		} else {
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
