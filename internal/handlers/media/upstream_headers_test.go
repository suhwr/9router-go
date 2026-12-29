package media

import (
	"net/http"
	"testing"
)

// The answer is served from the dashboard's own origin, so a provider must not
// be able to set its cookies or loosen the gateway's browser protections.
func TestCopyUpstreamHeadersKeepsBrowserPolicyWithTheGateway(t *testing.T) {
	dst := http.Header{
		"Content-Security-Policy": {"default-src 'self'"},
		"X-Frame-Options":         {"DENY"},
	}
	copyUpstreamHeaders(dst, http.Header{
		"Set-Cookie":                       {"auth_token=evil"},
		"Content-Security-Policy":          {"default-src *"},
		"X-Frame-Options":                  {"ALLOWALL"},
		"Access-Control-Allow-Origin":      {"https://evil.example"},
		"Access-Control-Allow-Credentials": {"true"},
		"Clear-Site-Data":                  {"*"},
		"Content-Type":                     {"audio/mpeg"},
		"X-Request-Id":                     {"abc"},
	})
	for _, name := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Clear-Site-Data"} {
		if v, ok := dst[name]; ok {
			t.Errorf("%s from the provider was relayed: %q", name, v)
		}
	}
	if dst.Get("Content-Security-Policy") != "default-src 'self'" || dst.Get("X-Frame-Options") != "DENY" {
		t.Errorf("the provider replaced the gateway's policy: %v", dst)
	}
	if dst.Get("Content-Type") != "audio/mpeg" || dst.Get("X-Request-Id") != "abc" {
		t.Errorf("ordinary headers must still pass: %v", dst)
	}
}
