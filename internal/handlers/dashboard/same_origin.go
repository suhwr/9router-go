package dashboard

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

func isSameOriginOrLocal(r *http.Request) bool {
	// Sec-Fetch-Site: browser-enforced metadata. Reject cross-site requests immediately.
	if site := strings.ToLower(r.Header.Get("Sec-Fetch-Site")); site == "cross-site" {
		return false
	}

	// Origin header: sent by modern browsers on all cross-origin requests and state-changing POSTs.
	if origin := r.Header.Get("Origin"); origin != "" {
		return isLoopbackURLHost(origin)
	}

	// Referer fallback: if Origin is omitted, ensure Referer (if present) is loopback.
	if referer := r.Header.Get("Referer"); referer != "" {
		return isLoopbackURLHost(referer)
	}

	return true
}

func isLoopbackURLHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.Trim(strings.ToLower(u.Hostname()), "[]")
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return host == "localhost"
}
