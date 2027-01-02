package middleware

import (
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/log"
)

func writeAutoBanResponse(w http.ResponseWriter, entry AutoBanEntry, now time.Time) {
	remaining := int(math.Ceil(entry.ExpiresAt.Sub(now).Seconds()))
	if remaining < 1 {
		remaining = 1
	}
	until := entry.ExpiresAt.UTC().Format(time.RFC3339)
	w.Header().Set("Retry-After", strconv.Itoa(remaining))
	w.Header().Set("Cache-Control", "no-store")
	handlerutil.WriteJSON(w, http.StatusTooManyRequests, map[string]any{
		"code":         "ip_banned",
		"blockedUntil": until,
		"error": map[string]any{
			"message":      "IP temporarily banned",
			"type":         "ip_banned",
			"code":         "ip_banned",
			"blockedUntil": until,
		},
	})
}

// EnforceBlockedIP checks whether the incoming client IP is on the blacklist.
// Answers 503 when the list was never readable; exempts loopback for manual
// blocks and allows an authenticated operator (valid session cookie or local
// CLI token) on the blocklist-management recovery routes (GET/DELETE
// /api/blocked-ips and /dashboard), so a self-banned operator can inspect and
// lift a ban in-band. Every other path — all engine traffic included — stays
// enforced even when the request carries dashboard credentials.
func EnforceBlockedIP(repo *db.Repo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			// Authenticated operator recovery: an already signed-in operator
			// (valid session cookie or local CLI token) who accidentally banned
			// their own remote IP can still view /dashboard and inspect/lift the
			// ban via GET/DELETE /api/blocked-ips. Unauthenticated requests from
			// a blocked IP — including /api/auth/login — are refused.
			isOperator := auth.SessionValid(r) || auth.ValidCLIToken(r.Header.Get(auth.CLITokenHeader))
			if isOperator && (strings.HasPrefix(path, "/dashboard") ||
				((r.Method == http.MethodDelete || r.Method == http.MethodGet) && path == "/api/blocked-ips")) {
				next.ServeHTTP(w, r)
				return
			}

			ip := auth.LoginClientIP(r)
			if ip == "" || ip == "unknown" {
				next.ServeHTTP(w, r)
				return
			}
			addr, err := netip.ParseAddr(ip)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}

			now := time.Now()
			if entry, banned := DefaultAutoBan().Lookup(ip, now); banned {
				markRequestBlocked(r.Context())
				writeAutoBanResponse(w, entry, now)
				return
			}

			if addr.Unmap().IsLoopback() {
				next.ServeHTTP(w, r)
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
					handlerutil.WriteJSONErrorCode(w, http.StatusForbidden, "ip_banned", "IP address is blocked")
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}
