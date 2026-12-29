package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAutoBanLoginLockoutAndIPv6Slash64(t *testing.T) {
	ab := NewAutoBan()
	now := time.Now()

	// Loopback must never be auto-banned.
	if ab.RecordLoginLockout("127.0.0.1", now) || ab.IsBanned("127.0.0.1", now) {
		t.Fatal("loopback IPv4 must never be auto-banned")
	}
	if ab.RecordLoginLockout("::1", now) || ab.IsBanned("::1", now) {
		t.Fatal("loopback IPv6 must never be auto-banned")
	}

	// Banning one IPv6 address bans its entire /64 prefix.
	if !ab.RecordLoginLockout("2a00:23c6:9b4a:b501:133c:676e:527c:5e08", now) {
		t.Fatal("expected first login lockout to enact ban")
	}
	if !ab.IsBanned("2a00:23c6:9b4a:b501:ffff::9", now.Add(time.Minute)) {
		t.Fatal("another host in the same /64 must also be banned")
	}
	if ab.IsBanned("2a00:23c6:9b4a:b502::1", now.Add(time.Minute)) {
		t.Fatal("different /64 subnet must not be banned")
	}
	if ab.IsBanned("2a00:23c6:9b4a:b501::1", now.Add(autoBanInitialDuration+time.Second)) {
		t.Fatal("initial ban must expire after autoBanInitialDuration")
	}

	// Second strike escalates duration to autoBanRepeatDuration.
	secondAt := now.Add(autoBanInitialDuration + time.Minute)
	if !ab.RecordLoginLockout("2a00:23c6:9b4a:b501::2", secondAt) {
		t.Fatal("expected repeat lockout to enact escalated ban")
	}
	if !ab.IsBanned("2a00:23c6:9b4a:b501::3", secondAt.Add(autoBanInitialDuration+time.Minute)) {
		t.Fatal("escalated ban must outlive initial duration")
	}

	// Unban works with either the /64 key or a host IP in that /64.
	if !ab.Unban("2a00:23c6:9b4a:b501::99") {
		t.Fatal("expected Unban to clear /64 entry")
	}
	if ab.IsBanned("2a00:23c6:9b4a:b501::1", secondAt) {
		t.Fatal("unbanned /64 must no longer be banned")
	}
}

func TestAutoBanUnauthorizedBurstEnforcedInMiddleware(t *testing.T) {
	DefaultAutoBan().Reset()
	t.Cleanup(DefaultAutoBan().Reset)

	tracker := NewAccessTracker()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := TrackBackendAccessWith(nil, tracker)(EnforceBlockedIP(nil)(mux))

	// First 7 unauthorized hits return 401; 8th triggers auto-ban.
	for i := range autoBanUnauthorizedCap {
		req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
		req.RemoteAddr = "198.51.100.88:12345"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("hit %d = %d, want 401", i+1, rec.Code)
		}
	}

	// Subsequent request (even to /api/auth/login) is immediately refused 403.
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "198.51.100.88:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("post-autoban request = %d, want 403", rec.Code)
	}
}
