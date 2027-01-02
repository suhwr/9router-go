package handlers

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"9router/proxy/internal/db"
)

func TestSetupServerRouter_HeadHealthAndWellKnownRoutes(t *testing.T) {
	database, err := db.OpenDatabase(":memory:")
	if err != nil {
		t.Fatalf("OpenDatabase: %v", err)
	}
	defer database.Close()

	r := chi.NewRouter()
	SetupServerRouter(r, db.NewRepo(database), nil)

	for _, path := range []string{"/health", "/api/health"} {
		getRec := httptest.NewRecorder()
		r.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, path, nil))
		if getRec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, getRec.Code)
		}

		headRec := httptest.NewRecorder()
		r.ServeHTTP(headRec, httptest.NewRequest(http.MethodHead, path, nil))
		if headRec.Code != http.StatusOK {
			t.Fatalf("HEAD %s = %d, want 200", path, headRec.Code)
		}
		if headRec.Body.Len() != 0 {
			t.Fatalf("HEAD %s returned non-empty body %q", path, headRec.Body.String())
		}
		if got, want := headRec.Header().Get("Content-Length"), strconv.Itoa(getRec.Body.Len()); got != want {
			t.Fatalf("HEAD %s Content-Length = %q, want %q", path, got, want)
		}
	}

	// /.well-known/security.txt (RFC 9116)
	secRec := httptest.NewRecorder()
	r.ServeHTTP(secRec, httptest.NewRequest(http.MethodGet, "/.well-known/security.txt", nil))
	if secRec.Code != http.StatusOK {
		t.Fatalf("GET /.well-known/security.txt = %d, want 200", secRec.Code)
	}
	secBody := secRec.Body.String()
	for _, field := range []string{"Contact:", "Expires:", "Policy:"} {
		if !strings.Contains(secBody, field) {
			t.Errorf("security.txt missing %q:\n%s", field, secBody)
		}
	}

	// /robots.txt
	robRec := httptest.NewRecorder()
	r.ServeHTTP(robRec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if robRec.Code != http.StatusOK {
		t.Fatalf("GET /robots.txt = %d, want 200", robRec.Code)
	}
	robBody := robRec.Body.String()
	if !strings.Contains(robBody, "Disallow: /api/") || !strings.Contains(robBody, "Allow: /.well-known/security.txt") {
		t.Errorf("robots.txt missing expected directives:\n%s", robBody)
	}

	// HEAD on SSE stream stays 405 Method Not Allowed.
	sseRec := httptest.NewRecorder()
	r.ServeHTTP(sseRec, httptest.NewRequest(http.MethodHead, "/api/usage/stream", nil))
	if sseRec.Code == http.StatusOK {
		t.Fatalf("HEAD /api/usage/stream must not return 200")
	}
}
