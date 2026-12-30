package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
	"9router/proxy/internal/models"
)

func TestEnvelopeContextIsolationAndShadowing(t *testing.T) {
	const workers = 32
	var wg sync.WaitGroup
	errs := make(chan string, workers)

	handler := RequestID(
		MaxBodyByPath(1024, nil)(
			CaptureClientIP(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ctx := r.Context()
					env := envelopeFromContext(ctx)
					if env == nil {
						errs <- "missing envelopeContext"
						return
					}
					if got := GetRequestIDFromContext(ctx); got == "" || got != ctx.Value(log.RequestIDKey) {
						errs <- "requestID mismatch"
						return
					}
					if lim, ok := BodyLimitFromContext(ctx); !ok || lim != 1024 {
						errs <- "bodyLimit mismatch"
						return
					}
					if meta := handlerutil.ClientMetaFromContext(ctx); meta.IP == "" {
						errs <- "clientMeta missing"
						return
					}
					// Stamp API key into envelope, then verify child context shadowing works.
					k1 := &models.APIKey{ID: "key-1"}
					env.apiKey = k1
					if got := AuthenticatedApiKeyFromContext(ctx); got != k1 {
						errs <- "envelope apiKey mismatch"
						return
					}
					k2 := &models.APIKey{ID: "key-2"}
					child := context.WithValue(ctx, ApiKeyContextKey, k2)
					if got := AuthenticatedApiKeyFromContext(child); got != k2 {
						errs <- "child shadowing failed"
						return
					}
					if got := AuthenticatedApiKeyFromContext(ctx); got != k1 {
						errs <- "parent mutated by child"
						return
					}
					w.WriteHeader(http.StatusOK)
				}),
			),
		),
	)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
			req.RemoteAddr = "127.0.0.1:12345"
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				errs <- "non-200 status"
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}
