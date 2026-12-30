package middleware

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	"9router/proxy/internal/models"
)

func TestRequireEngineAuth_DashboardSessionTesting(t *testing.T) {
	database, cleanup := setupTestDB(t)
	defer cleanup()
	repo := db.NewRepo(database)
	if err := repo.CreateApiKeyWithLimits(context.Background(), db.CreateApiKeyParams{
		ID:   "key-active",
		Key:  "sk-dashboard-test-active-key-123456",
		Name: "Media Tester Key",
	}); err != nil {
		t.Fatalf("create active key: %v", err)
	}
	if err := repo.CreateApiKeyWithLimits(context.Background(), db.CreateApiKeyParams{
		ID:   "key-disabled",
		Key:  "sk-dashboard-test-disabled-key-123456",
		Name: "Disabled Key",
	}); err != nil {
		t.Fatalf("create disabled key: %v", err)
	}
	if _, err := database.Exec(`UPDATE apiKeys SET isActive = 0 WHERE id = ?`, "key-disabled"); err != nil {
		t.Fatalf("disable key: %v", err)
	}

	token, err := auth.Sign(auth.Secret(), time.Now(), time.Hour)
	if err != nil {
		t.Fatalf("sign session: %v", err)
	}
	sessionCookie := &http.Cookie{Name: auth.CookieName, Value: token}

	var capturedKey *models.APIKey
	handler := RequireEngineAuth(repo)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedKey = GetAuthenticatedApiKey(r)
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Same-origin dashboard session + X-9Router-Dashboard: 1 succeeds without raw API key.
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{"model":"openai/gpt-image-1","prompt":"cat"}`))
	req.Host = "ai-gateway.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://ai-gateway.example.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(DashboardEngineHeader, "1")
	req.AddCookie(sessionCookie)
	rec := httptest.NewRecorder()
	capturedKey = nil
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin dashboard image test = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if capturedKey != nil {
		t.Fatalf("expected nil scoped key when X-9Router-Key-Id omitted, got %v", capturedKey.ID)
	}

	// 2. Multipart Whisper/STT upload succeeds with valid session + X-9Router-Dashboard + X-9Router-Key-Id.
	req = httptest.NewRequest(http.MethodPost, "/audio/transcriptions", bytes.NewBufferString("--b--\r\n"))
	req.Host = "ai-gateway.example.com"
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	req.Header.Set("Origin", "https://ai-gateway.example.com")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set(DashboardEngineHeader, "1")
	req.Header.Set(DashboardKeyIDHeader, "key-active")
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	capturedKey = nil
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin dashboard multipart STT = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if capturedKey == nil || capturedKey.ID != "key-active" {
		t.Fatalf("expected scoped key key-active, got %+v", capturedKey)
	}

	// 3. Missing X-9Router-Dashboard header must still fail with 401 (no silent cookie auth).
	req = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{}`))
	req.Host = "ai-gateway.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing dashboard header = %d %s, want 401", rec.Code, rec.Body.String())
	}

	// 4. Cross-site Origin / Sec-Fetch-Site must be rejected with 403 (CSRF protection).
	req = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{}`))
	req.Host = "ai-gateway.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set(DashboardEngineHeader, "1")
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site dashboard engine request = %d %s, want 403", rec.Code, rec.Body.String())
	}

	// 5. Inactive or unknown X-9Router-Key-Id must fail closed (400), never downgrade to global scope.
	for _, badID := range []string{"key-disabled", "non-existent"} {
		req = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{}`))
		req.Host = "ai-gateway.example.com"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://ai-gateway.example.com")
		req.Header.Set(DashboardEngineHeader, "1")
		req.Header.Set(DashboardKeyIDHeader, badID)
		req.AddCookie(sessionCookie)
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad X-9Router-Key-Id %q = %d %s, want 400", badID, rec.Code, rec.Body.String())
		}
	}

	// 6. Without a valid session cookie, X-9Router-Dashboard: 1 is rejected with 401.
	req = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{}`))
	req.Host = "ai-gateway.example.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(DashboardEngineHeader, "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous request with dashboard header = %d %s, want 401", rec.Code, rec.Body.String())
	}
}
