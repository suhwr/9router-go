package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestHeadToGetMiddleware(t *testing.T) {
	r := chi.NewRouter()
	r.Use(HeadToGet)
	r.Get("/api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Get("/api/usage/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: ping\n\n"))
	})
	r.Post("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/health = %d, want 200", getRec.Code)
	}

	headRec := httptest.NewRecorder()
	r.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, "/api/health", nil))
	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD /api/health = %d, want 200", headRec.Code)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD /api/health returned body %q, want empty", headRec.Body.String())
	}
	wantLen := strconv.Itoa(getRec.Body.Len())
	if got := headRec.Header().Get("Content-Length"); got != wantLen {
		t.Fatalf("HEAD /api/health Content-Length = %q, want %q", got, wantLen)
	}

	// SSE routes must not accept HEAD.
	sseRec := httptest.NewRecorder()
	r.ServeHTTP(sseRec, httptest.NewRequest(http.MethodHead, "/api/usage/stream", nil))
	if sseRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD /api/usage/stream = %d, want 405", sseRec.Code)
	}

	// POST-only routes still return 405 for HEAD.
	postRec := httptest.NewRecorder()
	r.ServeHTTP(postRec, httptest.NewRequest(http.MethodHead, "/api/auth/login", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD /api/auth/login = %d, want 405", postRec.Code)
	}
}
