package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"

	"github.com/go-chi/chi/v5"
)

// TestSetupServerRouter_ProviderNodeIconRoutesAreLive pins the provider-node
// icon endpoints on SetupServerRouter so production traffic never 404s when
// dashboard.RegisterRoutes has them mounted.
func TestSetupServerRouter_ProviderNodeIconRoutesAreLive(t *testing.T) {
	t.Setenv("JWT_SECRET", "provider-icon-router-test-secret")
	t.Setenv("DATA_DIR", t.TempDir())
	database, cleanup := setupTestDB(t)
	defer cleanup()
	repo := db.NewRepo(database)

	r := chi.NewRouter()
	SetupServerRouter(r, repo, nil)

	token, err := auth.Sign("provider-icon-router-test-secret", time.Now(), auth.TokenTTL)
	if err != nil {
		t.Fatalf("sign session token: %v", err)
	}

	// GET on an uncached node answers JSON {"error":"icon not found"} (or
	//chi 404 JSON if route missing — verify POST detect answers {"error":"provider node not found"}
	// rather than chi's plain "404 page not found").
	postReq := httptest.NewRequest(http.MethodPost, "/api/provider-nodes/missing-node/icon/detect", nil)
	postReq.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	postRec := httptest.NewRecorder()
	r.ServeHTTP(postRec, postReq)
	if !strings.Contains(postRec.Body.String(), "provider node not found") {
		t.Errorf("POST /api/provider-nodes/{id}/icon/detect not wired on production router: status=%d body=%s", postRec.Code, postRec.Body.String())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/api/provider-nodes/missing-node/icon", nil)
	getReq.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if !strings.Contains(getRec.Body.String(), "icon not found") {
		t.Errorf("GET /api/provider-nodes/{id}/icon not wired on production router: status=%d body=%s", getRec.Code, getRec.Body.String())
	}
}
