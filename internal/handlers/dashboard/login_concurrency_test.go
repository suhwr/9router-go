package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"9router/proxy/internal/auth"
)

// blockedBody hands over the request body only after release is closed.
type blockedBody struct {
	reading chan struct{}
	release chan struct{}
	body    *strings.Reader
	once    sync.Once
}

func (b *blockedBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.reading) })
	<-b.release
	return b.body.Read(p)
}

// The lock was read when a request arrived and the password checked later, so
// guesses already on their way kept being answered after the lockout.
func TestLoginLockoutAppliesToRequestsAlreadyInFlight(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "correct-horse-battery")

	body := &blockedBody{
		reading: make(chan struct{}), release: make(chan struct{}),
		body: strings.NewReader(`{"password":"correct-horse-battery"}`),
	}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", body)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewDashboardHandler(repo).HandleAuthLogin(rec, req)
	}()
	<-body.reading
	for range 5 {
		auth.RecordLoginFail(auth.LoginClientIP(req))
	}
	close(body.release)
	<-done
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("a guess checked after the lockout = %d, want 429: %s", rec.Code, rec.Body.String())
	}
}

// The password-change form takes the current password, so without the lockout
// a stolen session could guess it there without limit.
func TestPasswordChangeCountsWrongCurrentPassword(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupSettingsTestDB(t)
	defer cleanup()
	storePassword(t, repo, "correct-horse-battery")
	h := NewDashboardHandler(repo)

	put := func(current string) int {
		req := httptest.NewRequest(http.MethodPut, "/api/settings",
			strings.NewReader(`{"currentPassword":"`+current+`","newPassword":"another-good-phrase"}`))
		rec := httptest.NewRecorder()
		h.HandleUpdateSettings(rec, req)
		return rec.Code
	}
	for range 5 {
		if code := put("wrong-guess"); code == http.StatusOK {
			t.Fatal("a wrong current password was accepted")
		}
	}
	if code := put("correct-horse-battery"); code != http.StatusTooManyRequests {
		t.Fatalf("status after five wrong guesses = %d, want 429", code)
	}
}
