package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func cookieFor(t *testing.T, target, peer string) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, nil)
	req.RemoteAddr = peer
	req.TLS = nil
	rec := httptest.NewRecorder()
	SetCookie(rec, req, "token", 0)
	return rec.Result().Cookies()[0]
}

// A session cookie without Secure is sent over plain HTTP, where anyone on the
// network path can read it. Forgetting to configure anything must not do that.
func TestSessionCookieIsSecureUnlessOnThisMachine(t *testing.T) {
	t.Setenv("AUTH_COOKIE_SECURE", "")
	t.Setenv("TRUST_PROXY", "")
	t.Setenv("TRUSTED_PROXIES", "")
	for _, tc := range []struct {
		name, target, peer string
		secure             bool
	}{
		{"public name behind an unconfigured proxy", "http://router.example.com/", "127.0.0.1:1", true},
		{"address on the network", "http://192.168.1.10:20130/", "192.168.1.20:1", true},
		{"localhost", "http://localhost:20130/", "127.0.0.1:1", false},
		{"loopback address", "http://127.0.0.1:20130/", "127.0.0.1:1", false},
		{"a remote peer claiming localhost", "http://localhost:20130/", "203.0.113.5:1", true},
	} {
		if got := cookieFor(t, tc.target, tc.peer).Secure; got != tc.secure {
			t.Errorf("%s: Secure = %v, want %v", tc.name, got, tc.secure)
		}
	}
}

func TestOnlyAnExplicitFalseTurnsSecureOff(t *testing.T) {
	for value, secure := range map[string]bool{"false": false, "true": true, "no idea": true} {
		t.Setenv("AUTH_COOKIE_SECURE", value)
		if got := cookieFor(t, "http://192.168.1.10:20130/", "192.168.1.20:1").Secure; got != secure {
			t.Errorf("AUTH_COOKIE_SECURE=%s: Secure = %v, want %v", value, got, secure)
		}
	}
}

// TRUST_PROXY=true used to trust every private address, so any machine on the
// same network could name its own client address and dodge the login limit.
func TestTrustProxyTrustsOnlyThisMachine(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "")
	t.Setenv("TRUST_PROXY", "true")
	for peer, want := range map[string]string{
		"127.0.0.1:1":    "198.51.100.7",
		"[::1]:1":        "198.51.100.7",
		"192.168.1.20:1": "192.168.1.20",
		"10.0.0.5:1":     "10.0.0.5",
		"172.17.0.1:1":   "172.17.0.1",
	} {
		req := httptest.NewRequest(http.MethodPost, "http://router.example.com/", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", "198.51.100.7")
		if got := LoginClientIP(req); got != want {
			t.Errorf("peer %s: client = %s, want %s", peer, got, want)
		}
	}
}

// Without proxy trust, toggling X-Forwarded-For must NOT move the login lockout
// bucket (A-01 / CWE-307): an attacker must not double their attempt budget by
// adding or removing an untrusted header. With TRUST_PROXY=true, visitors behind
// a local reverse proxy are bucketed by their real IP and do not lock out the
// machine owner.
func TestLoginBucketStableWithoutProxyTrustAndIsolatedWithTrust(t *testing.T) {
	t.Run("untrusted XFF does not shift login bucket", func(t *testing.T) {
		ResetLoginLimiter()
		t.Cleanup(ResetLoginLimiter)
		t.Setenv("TRUST_PROXY", "")
		t.Setenv("TRUSTED_PROXIES", "")

		cases := []struct {
			name, remote, xff, wantKey string
		}{
			{"loopback without XFF", "127.0.0.1:1", "", "127.0.0.1"},
			{"loopback with XFF stays same bucket", "127.0.0.1:1", "9.9.9.9", "127.0.0.1"},
			{"non-loopback without XFF", "198.51.100.4:1", "", "198.51.100.4"},
			{"non-loopback ignores XFF", "198.51.100.4:1", "203.0.113.9", "198.51.100.4"},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodPost, "http://router.example.com/api/auth/login", nil)
			req.RemoteAddr = tc.remote
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := LoginClientKey(req); got != tc.wantKey {
				t.Errorf("%s: LoginClientKey = %q, want %q", tc.name, got, tc.wantKey)
			}
		}

		reqNoXFF := httptest.NewRequest(http.MethodPost, "http://localhost:20130/api/auth/login", nil)
		reqNoXFF.RemoteAddr = "127.0.0.1:1"
		for range maxLoginFailsBeforeLock {
			RecordLoginFail(LoginClientKey(reqNoXFF))
		}
		reqWithXFF := httptest.NewRequest(http.MethodPost, "http://localhost:20130/api/auth/login", nil)
		reqWithXFF.RemoteAddr = "127.0.0.1:2"
		reqWithXFF.Header.Set("X-Forwarded-For", "9.9.9.9")
		if locked, _ := LoginLocked(LoginClientKey(reqWithXFF)); !locked {
			t.Fatal("adding untrusted X-Forwarded-For bypassed the login lockout")
		}
	})

	t.Run("trusted proxy isolates visitor from local owner", func(t *testing.T) {
		ResetLoginLimiter()
		t.Cleanup(ResetLoginLimiter)
		t.Setenv("TRUST_PROXY", "true")
		t.Setenv("TRUSTED_PROXIES", "")

		visitor := httptest.NewRequest(http.MethodPost, "http://router.example.com/api/auth/login", nil)
		visitor.RemoteAddr = "127.0.0.1:1"
		visitor.Header.Set("X-Forwarded-For", "203.0.113.9")
		for range maxLoginFailsBeforeLock {
			RecordLoginFail(LoginClientKey(visitor))
		}
		if locked, _ := LoginLocked(LoginClientKey(visitor)); !locked {
			t.Fatal("the visitor is not limited")
		}
		owner := httptest.NewRequest(http.MethodPost, "http://localhost:20130/api/auth/login", nil)
		owner.RemoteAddr = "127.0.0.1:2"
		if locked, _ := LoginLocked(LoginClientKey(owner)); locked {
			t.Error("the owner on this machine is locked out by a visitor behind a trusted proxy")
		}
	})
}
