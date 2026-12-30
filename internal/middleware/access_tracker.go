package middleware

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"9router/proxy/internal/audit"
	"9router/proxy/internal/auth"
	"9router/proxy/internal/db"
	chiMiddleware "github.com/go-chi/chi/v5/middleware"
)

const (
	maxTrackedIPs       = 256
	maxPathsPerIP       = 8
	maxRecentAccessEvs  = 60
	maxAuditThrottleLen = 512
	maxTrackedPathLen   = 96
	maxTrackedUALen     = 120
	auditDeniedCooldown = 60 * time.Second
)

type blockedFlagKey struct{}

type blockedFlag struct {
	blocked bool
}

func markRequestBlocked(ctx context.Context) {
	if f, ok := ctx.Value(blockedFlagKey{}).(*blockedFlag); ok && f != nil {
		f.blocked = true
	}
}

// AccessIPSummary aggregates non-LLM backend hits for one client IP in memory.
type AccessIPSummary struct {
	IP          string    `json:"ip"`
	Requests    int64     `json:"requests"`
	Denied      int64     `json:"denied"`
	NotFound    int64     `json:"notFound"`
	BlockedHits int64     `json:"blockedHits"`
	UserAgent   string    `json:"userAgent"`
	Paths       []string  `json:"paths"`
	FirstSeen   time.Time `json:"firstSeen"`
	LastSeen    time.Time `json:"lastSeen"`
}

// AccessRecentEvent is one bounded recent non-LLM security event kept in memory.
type AccessRecentEvent struct {
	Time       time.Time `json:"time"`
	IP         string    `json:"ip"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	StatusCode int       `json:"statusCode"`
	Blocked    bool      `json:"blocked,omitempty"`
	UserAgent  string    `json:"userAgent"`
}

// AccessSnapshot is the read-only view returned by DefaultAccessTracker().Snapshot.
type AccessSnapshot struct {
	ByIP   []AccessIPSummary   `json:"byIp"`
	Recent []AccessRecentEvent `json:"recent"`
	Totals AccessTotals        `json:"totals"`
}

// AccessTotals summarizes tracked non-LLM security traffic since process start.
type AccessTotals struct {
	Requests    int64 `json:"requests"`
	Denied      int64 `json:"denied"`
	NotFound    int64 `json:"notFound"`
	BlockedHits int64 `json:"blockedHits"`
	UniqueIPs   int   `json:"uniqueIps"`
}

type trackedIP struct {
	ip          string
	requests    int64
	denied      int64
	notFound    int64
	blockedHits int64
	userAgent   string
	paths       []string
	pathSet     map[string]struct{}
	firstSeen   time.Time
	lastSeen    time.Time
}

// AccessTracker keeps a strictly bounded, in-memory summary of non-LLM backend
// traffic (probing 404s, unauthorized 401/403s, blocked-IP hits, and dashboard
// access) so Traffic & Blocking stays focused on LLM API usage while every
// other endpoint remains visible without bloating SQLite.
type AccessTracker struct {
	mu            sync.Mutex
	ips           map[string]*trackedIP
	recent        []AccessRecentEvent
	totals        AccessTotals
	auditThrottle map[string]time.Time
}

var defaultAccessTracker = NewAccessTracker()

// DefaultAccessTracker returns the process-wide lightweight access tracker.
func DefaultAccessTracker() *AccessTracker { return defaultAccessTracker }

// NewAccessTracker constructs an empty bounded AccessTracker.
func NewAccessTracker() *AccessTracker {
	return &AccessTracker{
		ips:           make(map[string]*trackedIP),
		recent:        make([]AccessRecentEvent, 0, maxRecentAccessEvs),
		auditThrottle: make(map[string]time.Time),
	}
}

// Reset clears all in-memory counters (used by tests).
func (t *AccessTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ips = make(map[string]*trackedIP)
	t.recent = t.recent[:0]
	t.totals = AccessTotals{}
	t.auditThrottle = make(map[string]time.Time)
}

func isStaticAssetPath(path string) bool {
	if path == "/favicon.ico" || path == "/favicon.svg" || path == "/icons.svg" ||
		path == "/manifest.json" || path == "/manifest.webmanifest" || path == "/sw.js" {
		return true
	}
	return strings.HasPrefix(path, "/assets/") ||
		strings.HasPrefix(path, "/icons/") ||
		strings.HasPrefix(path, "/uploads/")
}

func shouldSkipTracker(method, path string, status int, blocked bool) bool {
	if method == http.MethodOptions {
		return true
	}
	if isStaticAssetPath(path) && status < 400 && !blocked {
		return true
	}
	// Normal LLM engine traffic is already tracked by Traffic & Blocking.
	// Keep 401/403 and blocked hits on engine paths because they never reach
	// usage recording.
	if (isEnginePath(path) || (method == http.MethodPost && path == "/api/chat")) &&
		!blocked && status != http.StatusUnauthorized && status != http.StatusForbidden {
		return true
	}
	return false
}

func truncateTracked(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit]
}

// Record stores one non-LLM backend event in the bounded in-memory tracker.
func (t *AccessTracker) Record(now time.Time, ip, method, path, userAgent string, status int, blocked bool) {
	if ip == "" {
		ip = "unknown"
	}
	path = truncateTracked(path, maxTrackedPathLen)
	userAgent = truncateTracked(strings.TrimSpace(userAgent), maxTrackedUALen)

	isDenied := !blocked && (status == http.StatusUnauthorized || status == http.StatusForbidden)
	isNotFound := status == http.StatusNotFound || status == http.StatusMethodNotAllowed

	t.mu.Lock()
	defer t.mu.Unlock()

	t.totals.Requests++
	if blocked {
		t.totals.BlockedHits++
	} else if isDenied {
		t.totals.Denied++
	}
	if isNotFound {
		t.totals.NotFound++
	}

	entry, ok := t.ips[ip]
	if !ok {
		if len(t.ips) >= maxTrackedIPs {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range t.ips {
				if oldestKey == "" || v.lastSeen.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.lastSeen
				}
			}
			if oldestKey != "" {
				delete(t.ips, oldestKey)
			}
		}
		entry = &trackedIP{
			ip:        ip,
			pathSet:   make(map[string]struct{}, maxPathsPerIP),
			firstSeen: now,
		}
		t.ips[ip] = entry
	}
	entry.requests++
	if blocked {
		entry.blockedHits++
	} else if isDenied {
		entry.denied++
	}
	if isNotFound {
		entry.notFound++
	}
	if userAgent != "" {
		entry.userAgent = userAgent
	}
	entry.lastSeen = now
	if _, seen := entry.pathSet[path]; !seen {
		if len(entry.paths) >= maxPathsPerIP {
			delete(entry.pathSet, entry.paths[0])
			copy(entry.paths, entry.paths[1:])
			entry.paths[len(entry.paths)-1] = path
		} else {
			entry.paths = append(entry.paths, path)
		}
		entry.pathSet[path] = struct{}{}
	}
	t.totals.UniqueIPs = len(t.ips)

	// Keep recent timeline focused on security-notable events so polling GETs
	// never push out probing/denied/blocked alerts.
	if blocked || status == http.StatusUnauthorized || status == http.StatusForbidden ||
		status == http.StatusNotFound || status == http.StatusTooManyRequests ||
		strings.HasPrefix(path, "/api/auth/") || path == "/login" {
		ev := AccessRecentEvent{
			Time:       now.UTC(),
			IP:         ip,
			Method:     method,
			Path:       path,
			StatusCode: status,
			Blocked:    blocked,
			UserAgent:  userAgent,
		}
		if len(t.recent) >= maxRecentAccessEvs {
			copy(t.recent, t.recent[1:])
			t.recent[len(t.recent)-1] = ev
		} else {
			t.recent = append(t.recent, ev)
		}
	}
}

func (t *AccessTracker) allowAudit(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.auditThrottle[key]; ok && now.Sub(last) < auditDeniedCooldown {
		return false
	}
	if len(t.auditThrottle) >= maxAuditThrottleLen {
		for k, ts := range t.auditThrottle {
			if now.Sub(ts) >= auditDeniedCooldown {
				delete(t.auditThrottle, k)
			}
		}
		if len(t.auditThrottle) >= maxAuditThrottleLen {
			var oldestK string
			var oldestT time.Time
			for k, ts := range t.auditThrottle {
				if oldestK == "" || ts.Before(oldestT) {
					oldestK, oldestT = k, ts
				}
			}
			delete(t.auditThrottle, oldestK)
		}
	}
	t.auditThrottle[key] = now
	return true
}

// Snapshot returns a copy of the tracked IPs (ordered by suspicious activity,
// then most recent) and newest-first recent security events.
func (t *AccessTracker) Snapshot(maxIPs, maxRecent int) AccessSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	byIP := make([]AccessIPSummary, 0, len(t.ips))
	for _, entry := range t.ips {
		paths := make([]string, len(entry.paths))
		copy(paths, entry.paths)
		byIP = append(byIP, AccessIPSummary{
			IP:          entry.ip,
			Requests:    entry.requests,
			Denied:      entry.denied,
			NotFound:    entry.notFound,
			BlockedHits: entry.blockedHits,
			UserAgent:   entry.userAgent,
			Paths:       paths,
			FirstSeen:   entry.firstSeen.UTC(),
			LastSeen:    entry.lastSeen.UTC(),
		})
	}
	sort.Slice(byIP, func(i, j int) bool {
		scoreI := byIP[i].BlockedHits*4 + byIP[i].Denied*3 + byIP[i].NotFound*2
		scoreJ := byIP[j].BlockedHits*4 + byIP[j].Denied*3 + byIP[j].NotFound*2
		if scoreI != scoreJ {
			return scoreI > scoreJ
		}
		return byIP[i].LastSeen.After(byIP[j].LastSeen)
	})
	if maxIPs > 0 && len(byIP) > maxIPs {
		byIP = byIP[:maxIPs]
	}

	recentCount := len(t.recent)
	if maxRecent > 0 && recentCount > maxRecent {
		recentCount = maxRecent
	}
	recent := make([]AccessRecentEvent, 0, recentCount)
	for i := len(t.recent) - 1; i >= len(t.recent)-recentCount; i-- {
		recent = append(recent, t.recent[i])
	}

	totals := t.totals
	totals.UniqueIPs = len(t.ips)
	return AccessSnapshot{ByIP: byIP, Recent: recent, Totals: totals}
}

func skipsDeniedAudit(path string) bool {
	return path == "/api/auth/login" || path == "/api/auth/step-up" || path == "/api/auth/sso/totp"
}

// TrackBackendAccess mounts the lightweight non-LLM access tracker at the root
// of the HTTP router (before EnforceBlockedIP) and writes throttled permanent
// audit_log entries for blocked-IP hits and unauthorized 401 rejections that
// would otherwise bounce before reaching dashboard AuditMiddleware.
func TrackBackendAccess(repo *db.Repo) func(http.Handler) http.Handler {
	return TrackBackendAccessWith(repo, defaultAccessTracker)
}

// TrackBackendAccessWith is the testable form of TrackBackendAccess.
func TrackBackendAccessWith(repo *db.Repo, tracker *AccessTracker) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tracker == nil {
				next.ServeHTTP(w, r)
				return
			}
			var flag *blockedFlag
			req := r
			if env := envelopeFromContext(r.Context()); env != nil && !env.hasBlocked {
				env.hasBlocked = true
				flag = &env.blockedFlag
			} else {
				flag = &blockedFlag{}
				req = r.WithContext(context.WithValue(r.Context(), blockedFlagKey{}, flag))
			}
			ww := chiMiddleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, req)

			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			path := r.URL.Path
			if shouldSkipTracker(r.Method, path, status, flag.blocked) {
				return
			}
			now := time.Now()
			ip := auth.LoginClientIP(r)
			tracker.Record(now, ip, r.Method, path, r.UserAgent(), status, flag.blocked)

			// Automatic temporary ban for repeat attackers:
			//   - login brute-force lockout (429 on auth routes) -> immediate ban
			//   - repeated unauthorized 401 scanning on /api/* or /admin/* -> burst ban
			var autoBanned bool
			if !flag.blocked {
				switch {
				case status == http.StatusTooManyRequests && skipsDeniedAudit(path):
					autoBanned = DefaultAutoBan().RecordLoginLockout(ip, now)
				case status == http.StatusUnauthorized &&
					(strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/admin/")) &&
					!skipsDeniedAudit(path):
					autoBanned = DefaultAutoBan().RecordUnauthorized(ip, now)
				}
			}

			if repo == nil {
				return
			}
			rec := repo.AuditRecorder()
			if rec == nil {
				return
			}
			safePath := truncateTracked(path, maxTrackedPathLen)
			if autoBanned {
				rec.Record(audit.Event{
					TenantID:     db.AuditTenant,
					ActorType:    audit.ActorDashboard,
					Action:       "ip.auto_banned",
					ResourceType: "auth",
					Outcome:      audit.OutcomeDenied,
					ClientIP:     ip,
					UserAgent:    truncateTracked(r.UserAgent(), maxTrackedUALen),
					Method:       r.Method,
					Route:        safePath,
					StatusCode:   status,
					RequestID:    GetRequestIDFromContext(r.Context()),
					Details:      map[string]string{},
				})
			}
			var action string
			switch {
			case flag.blocked:
				action = "ip.blocked"
			case status == http.StatusUnauthorized &&
				(strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/admin/")) &&
				!skipsDeniedAudit(path):
				action = "auth.denied"
			}
			if action == "" {
				return
			}
			throttleKey := ip + "|" + action + "|" + safePath
			if !tracker.allowAudit(throttleKey, now) {
				return
			}
			rec.Record(audit.Event{
				TenantID:     db.AuditTenant,
				ActorType:    audit.ActorDashboard,
				Action:       action,
				ResourceType: "auth",
				Outcome:      audit.OutcomeDenied,
				ClientIP:     ip,
				UserAgent:    truncateTracked(r.UserAgent(), maxTrackedUALen),
				Method:       r.Method,
				Route:        safePath,
				StatusCode:   status,
				RequestID:    GetRequestIDFromContext(r.Context()),
				TraceID:      "",
				Details:      map[string]string{},
			})
		})
	}
}
