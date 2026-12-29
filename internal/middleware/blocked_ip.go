package middleware

import (
	"net/http"
	"net/netip"
	"strings"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
)

// EnforceBlockedIP checks whether the incoming client IP is on the blacklist.
// Answers 503 when the list was never readable; exempts loopback and dashboard
// routes. An
// authenticated operator (valid session cookie or local CLI token) is exempt
// only on the exact blocklist-management recovery route (DELETE
// /api/blocked-ips), so a self-banned operator can unblock an IP in-band.
// Every other path — all engine traffic included — stays enforced even when
// the request carries dashboard credentials.
func EnforceBlockedIP(repo *db.Repo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			// Authenticated operator recovery: an already signed-in operator
			// (valid session cookie or local CLI token) who accidentally banned
			// their own remote IP can still view /dashboard and lift the ban
			// via DELETE /api/blocked-ips. Unauthenticated requests from a
			// blocked IP — including /api/auth/login — are refused with 403.
			isOperator := auth.SessionValid(r) || auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader))
			if isOperator && (strings.HasPrefix(path, "/dashboard") ||
				(r.Method == http.MethodDelete && path == "/api/blocked-ips")) {
				next.ServeHTTP(w, r)
				return
			}

			ip := auth.LoginClientIP(r)
			if ip == "" || ip == "unknown" {
				next.ServeHTTP(w, r)
				return
			}
			if addr, err := netip.ParseAddr(ip); err != nil || addr.Unmap().IsLoopback() {
				next.ServeHTTP(w, r)
				return
			}

			if DefaultAutoBan().IsBanned(ip, time.Now()) {
				markRequestBlocked(r.Context())
				handlerutil.WriteJSONError(w, http.StatusForbidden, "Access denied")
				return
			}

			if repo != nil {
				blocked, err := repo.IsIPBlockedContext(r.Context(), ip)
				if err != nil {
					log.Warn("blocked_ip", "the blocklist cannot be read; refusing the request", "ip", ip, "error", err)
					handlerutil.WriteJSONError(w, http.StatusServiceUnavailable, "Temporarily unavailable")
					return
				}
				if blocked {
					markRequestBlocked(r.Context())
					handlerutil.WriteJSONError(w, http.StatusForbidden, "Access denied")
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}
