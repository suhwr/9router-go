package middleware

import (
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestAutoBanLoginLockoutAndIPv6Slash64(t *testing.T) {
	ab := NewAutoBan()
	now := time.Now()

	// When proxy trust is configured, genuine loopback stays exempt.
	t.Run("loopback exempt when proxy trust configured", func(t *testing.T) {
		t.Setenv("TRUST_PROXY", "true")
		t.Setenv("TRUSTED_PROXIES", "")
		if ab.RecordLoginLockout("127.0.0.1", now) || ab.IsBanned("127.0.0.1", now) {
			t.Fatal("loopback IPv4 must stay exempt when proxy trust is configured")
		}
		if ab.RecordLoginLockout("::1", now) || ab.IsBanned("::1", now) {
			t.Fatal("loopback IPv6 must stay exempt when proxy trust is configured")
		}
	})

	// When proxy trust is empty (default install), loopback collapses to a
	// stable "loopback" key so brute-force/scanning bursts still enact a ban.
	t.Run("loopback maps to stable key when proxy trust empty", func(t *testing.T) {
		t.Setenv("TRUST_PROXY", "")
		t.Setenv("TRUSTED_PROXIES", "")
		if got := autoBanKey("127.0.0.1"); got != "loopback" {
			t.Fatalf("autoBanKey(127.0.0.1) = %q, want loopback", got)
		}
		if got := autoBanKey("::1"); got != "loopback" {
			t.Fatalf("autoBanKey(::1) = %q, want loopback", got)
		}
		lb := NewAutoBan()
		if !lb.RecordLoginLockout("127.0.0.1", now) || !lb.IsBanned("127.0.0.1", now) {
			t.Fatal("expected loopback lockout to enact ban when proxy trust is empty")
		}
		if !lb.Unban("loopback") || lb.IsBanned("127.0.0.1", now) {
			t.Fatal("expected Unban(loopback) to clear loopback ban")
		}
	})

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

	// Subsequent request (even to /api/auth/login) is immediately refused 429
	// with Retry-After <= autoBanInitialDuration, code "ip_banned", and blockedUntil.
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "198.51.100.88:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("post-autoban request = %d, want 429 (body: %s)", rec.Code, rec.Body.String())
	}
	ra, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || ra <= 0 || ra > int(autoBanInitialDuration.Seconds()) {
		t.Fatalf("Retry-After = %q, want 1..%d", rec.Header().Get("Retry-After"), int(autoBanInitialDuration.Seconds()))
	}
	var body struct {
		Code         string `json:"code"`
		BlockedUntil string `json:"blockedUntil"`
		Error        struct {
			Code         string `json:"code"`
			BlockedUntil string `json:"blockedUntil"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode autoban body: %v", err)
	}
	if body.Code != "ip_banned" || body.Error.Code != "ip_banned" {
		t.Fatalf("code = %q / %q, want ip_banned", body.Code, body.Error.Code)
	}
	if _, err := time.Parse(time.RFC3339, body.BlockedUntil); err != nil {
		t.Fatalf("blockedUntil %q is not RFC3339: %v", body.BlockedUntil, err)
	}
}

func TestAutoBanLoopbackBurstWithoutProxyTrust(t *testing.T) {
	t.Setenv("TRUST_PROXY", "")
	t.Setenv("TRUSTED_PROXIES", "")
	DefaultAutoBan().Reset()
	t.Cleanup(DefaultAutoBan().Reset)

	tracker := NewAccessTracker()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	handler := TrackBackendAccessWith(nil, tracker)(EnforceBlockedIP(nil)(mux))

	// 12x401 from loopback with empty trust triggers a ban entry and 429.
	var got429 bool
	for range 12 {
		req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
		req.RemoteAddr = "127.0.0.1:45678"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			got429 = true
		}
	}
	if !got429 {
		t.Fatal("expected 12x401 from loopback without proxy trust to trigger 429 auto-ban")
	}
	bans := DefaultAutoBan().List(time.Now())
	if len(bans) == 0 || bans[0].Key != "loopback" {
		t.Fatalf("expected active loopback ban entry, got %+v", bans)
	}
}
