package dashboard

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9router/proxy/internal/auth"
)

type countedBody struct {
	io.Reader
	read int
}

func (c *countedBody) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.read += n
	return n, err
}

// Anyone can reach the login route, and the body is read before the password
// check that slows guesses down.
func TestLoginStopsReadingAnOversizedBody(t *testing.T) {
	authTestEnv(t)
	auth.ResetLoginLimiter()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	storePassword(t, repo, "correct-horse-battery")

	body := &countedBody{Reader: strings.NewReader(`{"password":"` + strings.Repeat("a", 4<<20) + `"}`)}
	rec := httptest.NewRecorder()
	NewDashboardHandler(repo).HandleAuthLogin(rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", body))
	if body.read > 64<<10 {
		t.Fatalf("read %d bytes of an anonymous login", body.read)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}
