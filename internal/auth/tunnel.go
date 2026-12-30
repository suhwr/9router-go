package auth

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"9router/proxy/internal/tunnel"
)

// TunnelLoginBlocked mirrors upstream's tunnel gate (login/route.js
// isTunnelRequest + dashboardGuard's dashboard branch): when tunnel dashboard
// access is not explicitly enabled, a request arriving via the configured
// tunnel/tailscale hostname must not log in (or view the dashboard).
func TunnelLoginBlocked(r *http.Request, raw map[string]any) bool {
	if v, ok := raw["tunnelDashboardAccess"].(bool); ok && v {
		return false
	}
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = strings.Trim(h, "[]")
	}
	if host == "" {
		return false
	}
	matchesHost := func(candidate string) bool {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			return false
		}
		if strings.Contains(candidate, "://") {
			u, err := url.Parse(candidate)
			if err != nil {
				return false
			}
			candidate = u.Hostname()
		} else if h, _, err := net.SplitHostPort(candidate); err == nil {
			candidate = strings.Trim(h, "[]")
		}
		candidate = strings.ToLower(strings.TrimSuffix(candidate, "."))
		return candidate != "" && host == candidate
	}
	for _, key := range []string{"tunnelUrl", "tailscaleUrl", "tunnelCustomDomain"} {
		rawVal, _ := raw[key].(string)
		if matchesHost(rawVal) {
			return true
		}
	}
	// Live Cloudflare tunnel URLs live in the tunnel state file rather than
	// settings (so rotations stay accurate). Check both current and previous URL.
	if st := tunnel.LoadState(); st != nil {
		if matchesHost(st.TunnelURL) || matchesHost(st.PreviousURL) {
			return true
		}
	}
	return false
}
