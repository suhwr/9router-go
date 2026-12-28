package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
)

const weakButLongPassword = "Password1234!"

func TestSetupRefusesGuessablePassword(t *testing.T) {
	authTestEnv(t)
	t.Setenv("INITIAL_PASSWORD", "")
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(`{"password":"`+weakButLongPassword+`"}`))
	req.RemoteAddr = "127.0.0.1:50000"
	req.Host = "localhost:20130"
	rec := httptest.NewRecorder()
	NewDashboardHandler(repo).HandlePostSetup(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("setup with a guessable password = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if raw, _ := repo.GetSettingsRaw(); hasStoredPassword(raw) {
		t.Fatal("a refused password was stored")
	}
}

func TestPasswordChangeRefusesGuessablePassword(t *testing.T) {
	authTestEnv(t)
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "correct-horse-battery")

	h := NewDashboardHandler(repo)
	if err := h.changeDashboardPassword("correct-horse-battery", weakButLongPassword); err == nil {
		t.Fatal("a guessable new password was accepted")
	}
	raw, _ := repo.GetSettingsRaw()
	if hash, _ := raw["password"].(string); !auth.VerifyPassword("correct-horse-battery", hash) {
		t.Fatal("the old password must keep working after a refused change")
	}
}
