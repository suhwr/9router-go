package middleware

import (
	"net/http"
	"net/url"
	"os"
	"strings"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/handlerutil"
)

// DefaultContentSecurityPolicy restricts script execution to same-origin files
// (no 'unsafe-inline' scripts) while allowing inline styles needed by Tailwind
// and Svelte runtime styling, plus HTTPS/data/blob media assets.
const DefaultContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data: https:; connect-src 'self' ws: wss: https:; object-src 'none'; base-uri 'self'; frame-ancestors 'none'"

var (
	hdrNosniff      = []string{"nosniff"}[:1:1]
	hdrFrameDeny    = []string{"DENY"}[:1:1]
	hdrReferrerNone = []string{"no-referrer"}[:1:1]
	hdrPermissions  = []string{"camera=(), microphone=(), geolocation=(), payment=()"}[:1:1]
	hdrDefaultCSP   = []string{DefaultContentSecurityPolicy}[:1:1]
	hdrHSTS         = []string{"max-age=31536000; includeSubDomains"}[:1:1]
)

// SecurityHeaders sets defensive HTTP response headers on every response.
// Callers serving specialized documents (such as the rewritten headroom
// dashboard) may override Content-Security-Policy downstream.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h["X-Content-Type-Options"] = hdrNosniff
		h["X-Frame-Options"] = hdrFrameDeny
		h["Referrer-Policy"] = hdrReferrerNone
		h["Permissions-Policy"] = hdrPermissions
		if len(h["Content-Security-Policy"]) == 0 {
			h["Content-Security-Policy"] = hdrDefaultCSP
		}
		if r.TLS != nil {
			h["Strict-Transport-Security"] = hdrHSTS
		}
		next.ServeHTTP(w, r)
	})
}

func allowsMultipartDashboardPath(path string) bool {
	switch path {
	case "/api/settings/logo", "/api/jailbreak/presets/upload", "/api/settings/database",
		"/audio/transcriptions", "/v1/audio/transcriptions",
		"/audio/translations", "/v1/audio/translations",
		"/images/edits", "/v1/images/edits":
		return true
	default:
		return false
	}
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// isSameOriginDashboardRequest verifies browser-supplied origin metadata on
// state-changing management requests. CLI-token requests are exempt because
// browsers cannot attach x-9r-cli-token cross-site without a CORS preflight.
func isSameOriginDashboardRequest(r *http.Request) bool {
	if !isStateChangingMethod(r.Method) {
		return true
	}
	if auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader)) {
		return true
	}

	// Reject browser cross-site simple-request content types on dashboard mutations.
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if ct == "text/plain" || ct == "application/x-www-form-urlencoded" ||
		(ct == "multipart/form-data" && !allowsMultipartDashboardPath(r.URL.Path)) {
		return false
	}

	// Sec-Fetch-Site is set by modern browsers and cannot be spoofed by page JS.
	if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site == "cross-site" {
		return false
	}

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if strings.EqualFold(origin, "null") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	originHost := strings.ToLower(u.Host)
	reqHost := strings.ToLower(strings.TrimSpace(r.Host))
	if reqHost != "" && originHost == reqHost {
		return true
	}
	// Compare hostnames when default port differences or proxy port mapping exist.
	if reqHost != "" && strings.EqualFold(u.Hostname(), hostOnly(reqHost)) {
		// Still require matching port when both are explicitly specified.
		if u.Port() == portOnly(reqHost) {
			return true
		}
	}
	if base := strings.TrimSpace(os.Getenv("BASE_URL")); base != "" {
		if bu, err := url.Parse(base); err == nil && bu.Host != "" && strings.EqualFold(bu.Host, u.Host) {
			return true
		}
	}
	return false
}

func hostOnly(hostport string) string {
	h := hostport
	if strings.HasPrefix(h, "[") {
		if end := strings.IndexByte(h, ']'); end != -1 {
			return h[1:end]
		}
		return h
	}
	if colon := strings.LastIndexByte(h, ':'); colon != -1 {
		return h[:colon]
	}
	return h
}

func portOnly(hostport string) string {
	if strings.HasPrefix(hostport, "[") {
		if end := strings.IndexByte(hostport, ']'); end != -1 && end+1 < len(hostport) && hostport[end+1] == ':' {
			return hostport[end+2:]
		}
		return ""
	}
	if colon := strings.LastIndexByte(hostport, ':'); colon != -1 {
		return hostport[colon+1:]
	}
	return ""
}

// RejectCrossSiteDashboardMutation returns true (and writes 403) when a
// state-changing management request violates same-origin CSRF checks.
func RejectCrossSiteDashboardMutation(w http.ResponseWriter, r *http.Request) bool {
	if isSameOriginDashboardRequest(r) {
		return false
	}
	handlerutil.WriteJSONError(w, http.StatusForbidden, "Cross-site request rejected")
	return true
}
