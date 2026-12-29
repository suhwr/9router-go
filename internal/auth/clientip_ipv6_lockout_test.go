package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLoginClientKeyNormalizesIPv6ToSlash64(t *testing.T) {
	ResetLoginLimiter()
	t.Cleanup(ResetLoginLimiter)

	reqA := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	reqA.RemoteAddr = "[2a00:23c6:9b4a:b501:133c:676e:527c:5e08]:44321"
	reqB := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	reqB.RemoteAddr = "[2a00:23c6:9b4a:b501:ffff:1111:2222:3333]:44322"
	reqOtherSubnet := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	reqOtherSubnet.RemoteAddr = "[2a00:23c6:9b4a:b502::1]:44323"
	reqLoopback := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	reqLoopback.RemoteAddr = "[::1]:44324"

	keyA := LoginClientKey(reqA)
	keyB := LoginClientKey(reqB)
	if keyA != "2a00:23c6:9b4a:b501::/64" || keyA != keyB {
		t.Fatalf("same /64 IPv6 hosts must share lockout bucket: got %q and %q", keyA, keyB)
	}
	if LoginClientKey(reqOtherSubnet) == keyA {
		t.Fatalf("different /64 subnet must have distinct bucket")
	}
	if got := LoginClientKey(reqLoopback); got != "::1" {
		t.Fatalf("IPv6 loopback bucket = %q, want ::1", got)
	}

	// Rotating host bits inside one /64 must still trigger the 5-failure lockout.
	for range 3 {
		RecordLoginFail(LoginClientKey(reqA))
	}
	for range 2 {
		RecordLoginFail(LoginClientKey(reqB))
	}
	if locked, _ := LoginLocked(LoginClientKey(reqB)); !locked {
		t.Fatal("IPv6 /64 rotation evaded login lockout")
	}
}
