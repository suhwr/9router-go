package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The deployment this covers is client -> Cloudflare -> local reverse proxy ->
// router. The socket peer is the local proxy and the last forwarded hop is a
// Cloudflare edge, so the client is only named by CF-Connecting-IP.
func TestLoginClientIPProxyChain(t *testing.T) {
	const edge = "172.70.1.9"
	loopback := map[string]string{"TRUSTED_PROXIES": "127.0.0.1/32,::1/128", "TRUST_CLOUDFLARE": "true"}

	for _, tt := range []struct {
		name, remote, xff, cf, country string
		env                            map[string]string
		wantIP, wantCountry            string
	}{
		{"client behind cloudflare and local proxy", "127.0.0.1:1", edge, "203.0.113.9", "id", loopback, "203.0.113.9", "ID"},
		{"ipv6 client", "[::1]:1", edge, "2001:db8::7", "ID", loopback, "2001:db8::7", "ID"},
		{"TRUST_PROXY alone does not trust cloudflare headers", "127.0.0.1:1", edge, "203.0.113.9", "ID", map[string]string{"TRUST_PROXY": "true"}, edge, ""},
		{"TRUST_PROXY with TRUST_CLOUDFLARE covers the same chain", "127.0.0.1:1", edge, "203.0.113.9", "ID", map[string]string{"TRUST_PROXY": "true", "TRUST_CLOUDFLARE": "true"}, "203.0.113.9", "ID"},
		{"origin reached without cloudflare ignores forged headers", "127.0.0.1:1", "198.51.100.4", "203.0.113.9", "ID", loopback, "198.51.100.4", ""},
		{"forged hop in front of the real one is not used", "127.0.0.1:1", edge + ", 198.51.100.4", "203.0.113.9", "ID", loopback, "198.51.100.4", ""},
		{"cloudflare not trusted keeps the edge", "127.0.0.1:1", edge, "203.0.113.9", "ID", map[string]string{"TRUSTED_PROXIES": "127.0.0.1"}, edge, ""},
		{"no trusted proxy keeps the socket peer", "127.0.0.1:1", edge, "203.0.113.9", "ID", map[string]string{"TRUST_CLOUDFLARE": "true"}, "127.0.0.1", ""},
		{"malformed client header falls back to the edge", "127.0.0.1:1", edge, "not-an-ip", "ID", loopback, edge, "ID"},
		{"malformed hop fails closed", "127.0.0.1:1", "garbage", "203.0.113.9", "ID", loopback, "127.0.0.1", ""},
		{"local caller without headers", "127.0.0.1:1", "", "", "", loopback, "127.0.0.1", ""},
		{"local caller cannot claim a cloudflare address without a hop", "127.0.0.1:1", "", "203.0.113.9", "ID", loopback, "127.0.0.1", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			r.RemoteAddr = tt.remote
			for k, v := range map[string]string{"X-Forwarded-For": tt.xff, "CF-Connecting-IP": tt.cf, "CF-IPCountry": tt.country} {
				if v != "" {
					r.Header.Set(k, v)
				}
			}
			if got := LoginClientIP(r); got != tt.wantIP {
				t.Errorf("client ip = %q, want %q", got, tt.wantIP)
			}
			if got := ClientCountry(r); got != tt.wantCountry {
				t.Errorf("country = %q, want %q", got, tt.wantCountry)
			}
		})
	}
}
